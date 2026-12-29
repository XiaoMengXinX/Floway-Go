package common

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func stageHost(t *testing.T, ctx context.Context) *pipeline.Host {
	t.Helper()
	host := pipeline.NewHost(ctx, pipeline.HostOptions{OnBackgroundError: func(err error, source pipeline.BackgroundErrorSource) error {
		t.Errorf("background %s: %v", source, err)
		return err
	}})
	t.Cleanup(func() {
		if err := host.Close(); err != nil {
			t.Error(err)
		}
		host.DrainBackground()
	})
	return host
}

func stageCall(t *testing.T, host *pipeline.Host, services any, req pipeline.Record, response pipeline.Spec, stages ...pipeline.Stage) *pipeline.Call {
	t.Helper()
	request := pipeline.Spec{}
	for key := range req.All() {
		request = append(request, pipeline.NewKey[any](key).Required())
	}
	entry, err := pipeline.Compile(pipeline.MustCompose(pipeline.PipelineDef{
		Name: "stage-test", Spaces: []*pipeline.Space{GatewaySpace}, Request: request, Response: response, Stages: stages,
	}))
	if err != nil {
		t.Fatal(err)
	}
	call := host.Run(entry, req, services)
	t.Cleanup(func() {
		if err := host.Cancel(call); err != nil {
			t.Error(err)
		}
	})
	return call
}

func stageResult(t *testing.T, call *pipeline.Call) pipeline.Record {
	t.Helper()
	res, err := call.Wait()
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func stageTail(response pipeline.Spec, execute func(context.Context, pipeline.Record, *pipeline.StageScope) (pipeline.Record, error)) *pipeline.Terminal {
	return pipeline.MustTerminal(pipeline.TerminalDef{Name: "mock", Response: response, Execute: execute})
}

func stringTail(failure error) *pipeline.Terminal {
	return stageTail(GatewayCoreResponse, func(_ context.Context, req pipeline.Record, p *pipeline.StageScope) (pipeline.Record, error) {
		if req.Len() != 0 {
			return pipeline.Record{}, errors.New("unexpected request fields")
		}
		body, err := pipeline.NewStream(p, pipeline.StreamOptions{}, func(_ context.Context, _ *pipeline.StageScope, y pipeline.Yield[string]) error {
			y.Ok("a")
			y.Ok("b")
			if failure != nil {
				y.Err(failure)
			}
			return nil
		})
		return pipeline.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 206}, body))), err
	})
}

func readStageStream[T any](t *testing.T, host *pipeline.Host, value any) ([]T, error) {
	t.Helper()
	stream, ok := pipeline.AsStream[T](value)
	if !ok {
		t.Fatalf("wanted stream, got %T", value)
	}
	r, err := stream.Open(host)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Discard()
	var items []T
	for item, err := range r.All() {
		if err != nil {
			return items, err
		}
		if item.Err != nil {
			return items, item.Err
		}
		items = append(items, item.Value)
	}
	return items, nil
}

func TestStageCollectStream(t *testing.T) {
	t.Parallel()
	broken := errors.New("broken")
	for _, tc := range []struct {
		name    string
		stream  bool
		failure error
		want    core.FailureKind
	}{
		{"collect", false, nil, ""},
		{"passthrough", true, broken, ""},
		{"transport", false, protocol.TransportStreamError(broken), core.FailureProtocol},
		{"abort", false, &protocol.StreamError{Kind: protocol.StreamAborted, Cause: broken}, core.FailureAborted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			host := stageHost(t, t.Context())
			created, rendered, finished := false, false, false
			stage := NewCollectStreamStage(core.OpenAIChatCompletions, CollectStreamOptions[string, string]{
				CreateCollector: func(h core.ResponseHead, d *dump.DumpAccumulator) StreamCollector[string, string] {
					created = true
					if h.Status != 206 || d == nil {
						t.Error("missing head or dump")
					}
					var text string
					return StreamCollector[string, string]{
						Push:   func(s string) error { text += s; return nil },
						Finish: func() (pipeline.Result[string], error) { finished = true; return pipeline.Ok(text), nil },
					}
				},
				RenderStreamError: func(e error) core.OperationResult {
					rendered = true
					if e != broken {
						t.Errorf("cause: %v", e)
					}
					return core.ProtocolErrorResult(502, "failed", nil)
				},
			})
			call := stageCall(t, host, &GatewayServices{Dump: &dump.DumpAccumulator{}}, pipeline.NewRecord(Stream.Of(tc.stream)), pipeline.Spec{InboundResponse.Required()}, stage, stringTail(tc.failure))
			got := InboundResponse.Get(stageResult(t, call))
			if created == tc.stream || rendered != (tc.want == core.FailureProtocol) || finished != (tc.failure == nil) {
				t.Fatalf("create=%v render=%v finish=%v", created, rendered, finished)
			}
			if tc.stream {
				items, err := readStageStream[string](t, host, got.Value.Body)
				if err != broken || !slices.Equal(items, []string{"a", "b"}) {
					t.Fatalf("items=%v err=%v", items, err)
				}
			} else if tc.want != "" {
				e := core.OperationErrorOf(got)
				if e == nil || e.Kind != tc.want || e.Cause != nil {
					t.Fatalf("failure: %#v", e)
				}
			} else if got.Value.Body != "ab" || got.Value.Head.Status != 206 {
				t.Fatalf("collected: %+v", got)
			}
		})
	}
}

func TestStageStampResponse(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"stream", "scalar", "error", "missing scalar stamp"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			host := stageHost(t, t.Context())
			count := 0
			o := StampResponseIDOptions[string]{GenerateID: func() string { count++; return "-id" }, StampEvent: func(v, id string) string { return v + id }}
			if mode == "scalar" {
				o.StampScalar = func(v any, id string) any { return v.(string) + id }
			}
			failure := errors.New("failed item")
			tail := stringTail(failure)
			if mode != "stream" {
				tail = stageTail(GatewayCoreResponse, func(context.Context, pipeline.Record, *pipeline.StageScope) (pipeline.Record, error) {
					reply := core.OperationOK(core.ResponseHead{Status: 200}, "text")
					if mode == "error" {
						reply = core.ProtocolErrorResult(400, "bad", nil)
					}
					return pipeline.NewRecord(core.Response.Of(reply)), nil
				})
			}
			stage := NewStampResponseIDStage(core.OpenAICompletions, o)
			res, err := stageCall(t, host, nil, pipeline.Record{}, GatewayCoreResponse, stage, tail).Wait()
			if mode == "missing scalar stamp" {
				if err == nil || err.Error() != stage.Name()+": expected stream response" || count != 1 {
					t.Fatalf("err=%v count=%d", err, count)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			result := core.Response.Get(res)
			if mode == "error" {
				if result.OK() || count != 0 {
					t.Fatal("stamped a failure")
				}
				return
			}
			if mode == "stream" {
				items, err := readStageStream[string](t, host, result.Value.Body)
				if err != failure || !slices.Equal(items, []string{"a-id", "b-id"}) {
					t.Fatalf("items=%v err=%v", items, err)
				}
			} else if result.Value.Body != "text-id" {
				t.Fatal(result)
			}
			if count != 1 {
				t.Fatalf("generated %d ids", count)
			}
		})
	}
}

func TestStageEncodeResponse(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"json", "raw", "sse", "early", "unexpected stream"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			host := stageHost(t, t.Context())
			o := EncodeProtocolResponseOptions[string]{
				Name: "encode", Needs: pipeline.Spec{ModelID.Required()}, Consumes: pipeline.Keys{ModelID},
				SSEStatus: 200, WrapNonJSON: WrapNonJSONAPIError,
				OKHeaders: func(h pipeline.Headers) pipeline.Headers { return h.With(pipeline.Plain("X-Header", "test")) },
				KeepAliveFrameFor: func(*contracts.ClientSettings) *protocol.SSEFrame {
					f := protocol.NewSSECommentFrame("ping")
					return &f
				},
			}
			if kind != "unexpected stream" {
				o.CreateSSEHandlers = func(needed pipeline.Record, _ *pipeline.StageScope) SSEStreamHandlers[string, *pipeline.StageScope] {
					return SSEStreamHandlers[string, *pipeline.StageScope]{OnEvent: func(v string, _ *pipeline.StageScope) ([]protocol.SSEFrame, error) {
						return []protocol.SSEFrame{protocol.NewSSEFrame(ModelID.Get(needed) + v)}, nil
					}}
				}
			}
			encode := NewEncodeProtocolResponseStage(o)
			tail := stringTail(nil)
			if kind == "json" || kind == "raw" {
				encode = NewEncodeInboundProtocolResponseStage(o)
				tail = stageTail(pipeline.Spec{InboundResponse.Required()}, func(_ context.Context, req pipeline.Record, _ *pipeline.StageScope) (pipeline.Record, error) {
					if req.Len() != 0 {
						return pipeline.Record{}, errors.New("model leaked")
					}
					head := core.ResponseHead{Status: 201, Headers: pipeline.Headers{pipeline.Plain("Set-Cookie", "c"), pipeline.Plain("Content-Type", "text/plain")}}
					result := core.OperationOK(head, "v")
					if kind == "raw" {
						head.Status = 503
						result = core.RawErrorResult(head, protocol.BufferedHTTPBody{Kind: protocol.BodyText, Text: "down"})
					}
					return pipeline.NewRecord(InboundResponse.Of(result)), nil
				})
			}
			if kind == "early" {
				tail = stageTail(GatewayCoreResponse.With(InboundHTTPEarlyStreamCommitted.Optional()), func(_ context.Context, _ pipeline.Record, s *pipeline.StageScope) (pipeline.Record, error) {
					body, err := pipeline.NewStream(s, pipeline.StreamOptions{}, func(_ context.Context, _ *pipeline.StageScope, y pipeline.Yield[string]) error { y.Ok("x"); return nil })
					return pipeline.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 202}, body)), InboundHTTPEarlyStreamCommitted.Of(true)), err
				})
			}
			services := &GatewayServices{Auth: &GatewayAuth{ClientSettings: &contracts.ClientSettings{}}}
			res, err := stageCall(t, host, services, pipeline.NewRecord(ModelID.Of("m")), InboundHTTPResponse, EncodeHTTPStage, encode, tail).Wait()
			if kind == "unexpected stream" {
				if err == nil || err.Error() != "encode: expected scalar response" {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := InboundHTTPResponseKey.Get(res)
			h := got.Head.Headers
			if got.Stream == nil {
				content, _, _ := h.Get("content-type")
				if content != "application/json" || got.Body.Kind != protocol.BodyJSON || h.Has("set-cookie") {
					t.Fatalf("response: %+v", got)
				}
				if kind == "json" && (got.Head.Status != 201 || got.Body.Value != "v" || !h.Has("x-header")) {
					t.Fatal(got)
				}
				if kind == "raw" && (got.Head.Status != 503 || h.Has("x-header")) {
					t.Fatal(got)
				}
				return
			}
			items, err := readStageStream[protocol.SSEFrame](t, host, *got.Stream)
			if err != nil || got.Head.Status != 200 || len(items) != 2 || !h.Has("x-header") {
				t.Fatalf("items=%v err=%v response=%+v", items, err, got)
			}
			if kind == "early" {
				if items[0].Type != protocol.SSEComment || items[0].Data != "ping" || items[1].Data != "mx" || !h.Has("x-accel-buffering") {
					t.Fatal(items, h)
				}
			} else if items[0].Data != "ma" || items[1].Data != "mb" || h.Has("x-accel-buffering") {
				t.Fatal(items, h)
			}
		})
	}
}

func TestCollectStreamExplicitEmptyName(t *testing.T) {
	stage := NewCollectStreamStage(core.OpenAIChatCompletions, CollectStreamOptions[string, string]{Name: ""})
	if stage.Name() != "" {
		t.Fatal(stage.Name())
	}
}
