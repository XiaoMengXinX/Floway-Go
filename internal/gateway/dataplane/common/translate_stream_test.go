package common

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func openTranslatedStream(t *testing.T, ctx context.Context, services *GatewayServices, produce pipeline.Producer[string, *pipeline.StageScope], translate func(composition.Frames) composition.Frames) *pipeline.Reader[string] {
	t.Helper()
	host := stageHost(t, ctx)
	tail := stageTail(GatewayCoreResponse, func(_ context.Context, _ pipeline.Record, scope *pipeline.StageScope) (pipeline.Record, error) {
		target, err := pipeline.NewStream(scope, pipeline.StreamOptions{}, produce)
		if err != nil {
			return pipeline.Record{}, err
		}
		stream, err := BridgeTranslatedStream(scope, target, TranslateStreamOptions[string, string]{
			TranslateEvents:   translate,
			UnwrapTargetEvent: func(s string) *j.Object { return j.NewObject(j.M("text", s)) },
			WrapSourceEvent:   func(o *j.Object) string { return o.Field("text").(string) },
		})
		return pipeline.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, stream))), err
	})
	result := stageResult(t, stageCall(t, host, services, pipeline.Record{}, GatewayCoreResponse, tail))
	stream := core.Response.Get(result).Value.Body.(pipeline.Stream[string])
	reader, err := stream.Open(host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reader.Discard(); err != nil {
			t.Error(err)
		}
	})
	return reader
}

func TestBridgeTranslatedStreamEarlyEnd(t *testing.T) {
	for _, end := range []string{"return", "done"} {
		t.Run(end, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var saved stageDump
				services := saved.services(t)
				services.Dump.SetUpstreamTargetAPI("target")
				release := make(chan struct{})
				produce := func(_ context.Context, _ *pipeline.StageScope, y pipeline.Yield[string]) error {
					y.Ok("visible")
					y.Ok("usage")
					<-release
					if end == "done" {
						y.Err(errors.New("late item error"))
					}
					return nil
				}
				translate := func(in composition.Frames) composition.Frames {
					return func(send func(protocol.ProtocolFrame[*j.Object], error) bool) {
						for frame, err := range in {
							if send(frame, err) && end == "done" {
								send(protocol.DoneFrame[*j.Object](), nil)
							}
							return
						}
					}
				}
				reader := openTranslatedStream(t, t.Context(), services, produce, translate)
				if item, ok, err := reader.Next(); err != nil || !ok || item.Value != "visible" {
					t.Fatal(item, ok, err)
				}
				eof := reader.Start()
				synctest.Wait()
				select {
				case <-eof.Done():
					t.Error("translation ended before target finished")
				default:
				}
				close(release)
				if item, ok, err := eof.Wait(); err != nil || ok {
					t.Fatal(item, ok, err)
				}
				if err := services.Dump.WriteCaptured(t.Context(), dump.ResponseSnapshot{}); err != nil {
					t.Fatal(err)
				}
				upstream := saved.record.Response.Upstream
				if upstream == nil || len(upstream.Body.Events) != 1 {
					t.Fatalf("expected only the translated input in dump, got %+v", upstream)
				}
				frame, _ := upstream.Body.Events[0].Object("frame")
				event, _ := frame.Object("event")
				if event.Field("text") != "visible" {
					t.Fatal(event)
				}
			})
		})
	}
}

func TestBridgeTranslatedStreamDrainFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel bool
	}{{"propagate", false}, {"cancelled", true}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			failure := errors.New("target read failed")
			produce := func(ctx context.Context, _ *pipeline.StageScope, _ pipeline.Yield[string]) error {
				if tc.cancel {
					cancel()
					<-ctx.Done()
				}
				return failure
			}
			translate := func(composition.Frames) composition.Frames {
				return func(send func(protocol.ProtocolFrame[*j.Object], error) bool) {
					send(protocol.DoneFrame[*j.Object](), nil)
				}
			}
			reader := openTranslatedStream(t, ctx, &GatewayServices{}, produce, translate)
			_, ok, err := reader.Next()
			var want error = failure
			if tc.cancel {
				want = nil
			}
			if ok || !errors.Is(err, want) {
				t.Fatalf("next returned ok=%t, err=%v, want EOF with %v", ok, err, want)
			}
		})
	}
}

func TestBridgeTranslatedStreamStopsDrainingOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		release := make(chan struct{})
		produce := func(ctx context.Context, _ *pipeline.StageScope, y pipeline.Yield[string]) error {
			<-ctx.Done()
			y.Ok("late")
			<-release
			return nil
		}
		translate := func(composition.Frames) composition.Frames {
			return func(func(protocol.ProtocolFrame[*j.Object], error) bool) {}
		}
		reader := openTranslatedStream(t, ctx, &GatewayServices{}, produce, translate)
		eof := reader.Start()
		synctest.Wait()
		select {
		case <-eof.Done():
			t.Error("target was not drained")
		default:
		}
		cancel()
		synctest.Wait()
		select {
		case <-eof.Done():
		default:
			t.Error("bridge kept reading after cancellation")
		}
		close(release)
		if item, ok, err := eof.Wait(); err != nil || ok {
			t.Fatal(item, ok, err)
		}
	})
}

func TestBridgeTranslatedStreamTranslationFailure(t *testing.T) {
	failure := errors.New("translation failed")
	started := make(chan struct{})
	produce := func(context.Context, *pipeline.StageScope, pipeline.Yield[string]) error {
		close(started)
		return nil
	}
	translate := func(composition.Frames) composition.Frames {
		return func(send func(protocol.ProtocolFrame[*j.Object], error) bool) {
			send(protocol.ProtocolFrame[*j.Object]{}, failure)
		}
	}
	reader := openTranslatedStream(t, t.Context(), &GatewayServices{}, produce, translate)
	if _, ok, err := reader.Next(); ok || !errors.Is(err, failure) {
		t.Fatal(ok, err)
	}
	select {
	case <-started:
		t.Error("translation failure started an unread target")
	default:
	}
}
