package common_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestSSEKeepAlive(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		host := pipeline.NewHost(t.Context(), pipeline.HostOptions{})
		defer host.DrainBackground()
		scope := &host.Scope
		source, err := pipeline.NewStream(scope, pipeline.StreamOptions{}, func(_ context.Context, _ *pipeline.Scope, y pipeline.Yield[protocol.SSEFrame]) error {
			time.Sleep(2*common.DownstreamKeepAliveInterval + time.Second)
			y.Ok(protocol.NewSSEFrame("first"))
			time.Sleep(common.DownstreamKeepAliveInterval - time.Second)
			y.Ok(protocol.NewSSEFrame("last"))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		frames, err := common.WithSSEKeepAlive(scope, source, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		reader, err := frames.Open(host)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for item, err := range reader.All() {
			if err != nil || item.Err != nil {
				t.Fatal(err, item.Err)
			}
			s, err := item.Value.Serialize()
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, s)
		}
		if err := host.Close(); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, []string{": keepalive\n\n", ": keepalive\n\n", ": keepalive\n\n", "data: first\n\n", "data: last\n\n"}) {
			t.Fatal(got)
		}
	})
}

func TestSSEKeepAliveCancellation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		host := pipeline.NewHost(ctx, pipeline.HostOptions{})
		defer host.DrainBackground()
		scope := &host.Scope
		source, err := pipeline.NewStream(scope, pipeline.StreamOptions{}, func(ctx context.Context, _ *pipeline.Scope, y pipeline.Yield[protocol.SSEFrame]) error {
			<-ctx.Done()
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		frames, err := common.WithSSEKeepAlive(scope, source, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		reader, err := frames.Open(host)
		if err != nil {
			t.Fatal(err)
		}
		pending := reader.Start()
		synctest.Wait()
		cause := errors.New("closed")
		cancel(cause)
		item, ok, err := pending.Wait()
		if err != nil || !ok || !errors.Is(item.Err, cause) {
			t.Fatal(item, ok, err)
		}
		if err := reader.Discard(); err != nil {
			t.Fatal(err)
		}
		if err := host.Close(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestStreamTranslationAndFraming(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure error
		want    []string
	}{
		{"done", nil, []string{"text", "eof"}},
		{"source error", &protocol.StreamError{Kind: protocol.StreamIncomplete, Message: "missing end"}, []string{"text", "missing end"}},
		{"abort", &protocol.StreamError{Kind: protocol.StreamAborted, Cause: errors.New("closed")}, []string{"text", "abort"}},
		{"handler error", nil, []string{"conversion failed"}},
		{"handler panic", nil, []string{"panicked"}},
		{"translator panic", &protocol.StreamError{Kind: protocol.StreamIncomplete, Message: "incomplete"}, []string{"text", "incomplete"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			terminal := pipeline.MustTerminal(pipeline.TerminalDef{Name: "frames", Request: pipeline.Spec{}, Response: common.InboundHTTPResponse,
				Execute: func(_ context.Context, _ pipeline.Record, scope *pipeline.StageScope) (pipeline.Record, error) {
					stream, err := pipeline.NewStream(scope, pipeline.StreamOptions{}, func(_ context.Context, _ *pipeline.StageScope, y pipeline.Yield[string]) error {
						y.Ok("text")
						if tc.failure != nil {
							y.Err(tc.failure)
						}
						return nil
					})
					if err != nil {
						return pipeline.Record{}, err
					}
					translated, err := common.BridgeTranslatedStream(scope, stream, common.TranslateStreamOptions[string, string]{
						UnwrapTargetEvent: func(v string) *j.Object { return obj("value", v) },
						WrapSourceEvent:   func(v *j.Object) string { return str(v.Field("value")) },
						TranslateEvents: func(in composition.Frames) composition.Frames {
							return func(send func(protocol.ProtocolFrame[*j.Object], error) bool) {
								for f, err := range in {
									if !send(f, err) || f.Done {
										return
									}
								}
								if tc.name == "translator panic" {
									panic("translator failed")
								}
								send(protocol.ProtocolFrame[*j.Object]{}, errors.New("translator EOF"))
							}
						},
					})
					if err != nil {
						return pipeline.Record{}, err
					}
					frames, err := common.FrameSSEStream(scope, translated, func(*pipeline.StageScope) common.SSEStreamHandlers[string, *pipeline.StageScope] {
						return common.SSEStreamHandlers[string, *pipeline.StageScope]{
							PanicLogMessage: "frame error",
							OnEvent: func(v string, _ *pipeline.StageScope) ([]protocol.SSEFrame, error) {
								if tc.name == "handler panic" {
									panic(errors.New("panicked"))
								}
								if tc.name == "handler error" {
									return nil, errors.New("conversion failed")
								}
								return []protocol.SSEFrame{protocol.NewSSEFrame(v)}, nil
							},
							OnError: func(err error, _ *pipeline.StageScope) []protocol.SSEFrame {
								return []protocol.SSEFrame{protocol.NewSSEFrame(err.Error())}
							},
							OnEOF: func(*pipeline.StageScope) ([]protocol.SSEFrame, error) {
								return []protocol.SSEFrame{protocol.NewSSEFrame("eof")}, nil
							},
						}
					})
					if err != nil {
						return pipeline.Record{}, err
					}
					value := common.InboundHTTPResponseValue(core.ResponseHead{Status: 200}, protocol.BufferedHTTPBody{}, &frames)
					return pipeline.NewRecord(common.InboundHTTPResponseKey.Of(value)), nil
				}})
			compiled, err := pipeline.Compile(pipeline.MustCompose(pipeline.PipelineDef{Name: "frame", Spaces: []*pipeline.Space{common.GatewaySpace}, Request: pipeline.Spec{}, Response: common.InboundHTTPResponse, Stages: []pipeline.Stage{terminal}}))
			if err != nil {
				t.Fatal(err)
			}
			host := pipeline.NewHost(t.Context(), pipeline.HostOptions{OnLog: func(pipeline.LogEntry) {}, OnBackgroundError: func(err error, _ pipeline.BackgroundErrorSource) error { t.Error(err); return err }})
			defer host.DrainBackground()
			defer func() {
				if err := host.Close(); err != nil {
					t.Error(err)
				}
			}()
			call := host.Run(compiled, pipeline.Record{}, &common.GatewayServices{})
			defer host.Cancel(call)
			result, err := call.Wait()
			if err != nil {
				t.Fatal(err)
			}
			reader, err := common.InboundHTTPResponseKey.Get(result).Stream.Open(host)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Discard()
			var got []string
			for item, err := range reader.All() {
				if err != nil {
					t.Fatal(err)
				}
				if item.Err != nil {
					if !common.IsAbortedOperationStreamError(item.Err) || !errors.Is(item.Err, errors.Unwrap(tc.failure)) {
						t.Fatal(item.Err)
					}
					got = append(got, "abort")
				} else {
					got = append(got, item.Value.Data)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Fatal(got)
			}
		})
	}
}
