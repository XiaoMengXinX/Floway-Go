package common

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestStageEarlyStream(t *testing.T) {
	for _, mode := range []string{"fast", "disabled", "nonstream", "inbound", "events", "transport", "scalar", "panic", "aborted", "cancel waiting", "cancel committed", "discard unopened"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				host := stageHost(t, ctx)
				cause := errors.New("disconnected")
				op := core.OpenAIChatCompletions
				settings := contracts.ResolveClientSettings(&contracts.ClientSettingsOverrides{EarlyStreamResponse: &contracts.EarlyStreamOverride{All: mode != "disabled"}}, nil, nil)
				s := &GatewayServices{Auth: &GatewayAuth{ClientSettings: &settings}}
				o := EarlyStreamOptions[string]{ToErrorEvent: func(e *core.OperationError) string { return e.Protocol.(string) }}
				key := core.Response
				stage := NewEarlyStreamStage(op, o)
				if mode == "inbound" {
					key = InboundResponse
					stage = NewInboundEarlyStreamStage(op, o)
				}
				started := time.Now()
				stopped := make(chan struct{})
				tail := stageTail(pipeline.Spec{key.Required()}, func(ctx context.Context, r pipeline.Record, p *pipeline.StageScope) (pipeline.Record, error) {
					if _, ok := Stream.Lookup(r); ok != (mode == "inbound") {
						return pipeline.Record{}, errors.New("stream key mismatch")
					}
					switch mode {
					case "cancel waiting", "cancel committed", "discard unopened":
						<-ctx.Done()
						close(stopped)
						return pipeline.NewRecord(key.Of(core.AbortedErrorResult(ctx, nil))), nil
					case "fast":
						time.Sleep(4 * time.Second)
					default:
						time.Sleep(6 * time.Second)
					}
					result := core.ProtocolErrorResult(429, "slow", pipeline.Headers{pipeline.Plain("Retry-After", "2")})
					switch mode {
					case "events":
						stream, err := pipeline.NewStream(p, pipeline.StreamOptions{}, func(_ context.Context, _ *pipeline.StageScope, y pipeline.Yield[string]) error {
							y.Ok("ok")
							y.Err(cause)
							return nil
						})
						if err != nil {
							return pipeline.Record{}, err
						}
						result = core.OperationOK(core.ResponseHead{Status: 202}, stream)
					case "transport":
						result = core.TransportErrorResult(cause, nil)
					case "aborted":
						result = core.AbortedErrorResult(ctx, cause)
					case "scalar":
						result = core.OperationOK(core.ResponseHead{Status: 200}, "ok")
					case "panic":
						return pipeline.Record{}, cause
					}
					return pipeline.NewRecord(key.Of(result)), nil
				})
				call := stageCall(t, host, s, pipeline.NewRecord(Stream.Of(mode != "nonstream")), pipeline.Spec{key.Required(), InboundHTTPEarlyStreamCommitted.Optional()}, stage, tail)
				if mode == "cancel waiting" {
					synctest.Wait()
					cancel(cause)
				}
				res := stageResult(t, call)
				reply := key.Get(res)
				early, present := InboundHTTPEarlyStreamCommitted.Lookup(res)
				switch mode {
				case "fast", "disabled", "nonstream":
					f := core.OperationErrorOf(reply)
					if present || f == nil || f.Head.Status != 429 || !f.Head.Headers.Has("retry-after") {
						t.Fatalf("lost original response: %+v", reply)
					}
					return
				case "cancel waiting":
					f := core.OperationErrorOf(reply)
					if present || f == nil || f.Kind != core.FailureAborted || f.Cause != cause {
						t.Fatal(reply)
					}
					<-stopped
					return
				}
				if !early || !reply.OK() || reply.Value.Head.Status != 200 || len(reply.Value.Head.Headers) != 0 || time.Since(started) != 5*time.Second {
					t.Fatalf("at %s: %+v", time.Since(started), reply)
				}
				if mode == "discard unopened" {
					if err := host.Discard(reply.Value.Body.(pipeline.Stream[string])); err != nil {
						t.Fatal(err)
					}
					<-stopped
					return
				}
				if mode == "cancel committed" {
					cancel(cause)
				}
				items, err := readStageStream[string](t, host, reply.Value.Body)
				switch mode {
				case "aborted", "cancel committed":
					if !IsAbortedOperationStreamError(err) || AbortedOperationStreamReason(err) != cause {
						t.Fatalf("abort: %v", err)
					}
				case "transport":
					var e *protocol.StreamError
					var transport *core.TransportFailure
					if !errors.As(err, &e) || e.Kind != protocol.StreamTransport || !errors.As(e.Cause, &transport) || transport.Cause != cause {
						t.Fatalf("transport: %v", err)
					}
				case "scalar":
					if err == nil || err.Error() != "Expected streaming response after early-stream commit for openaiChatCompletions" {
						t.Fatal(err)
					}
				case "events":
					if !slices.Equal(items, []string{"ok"}) || err != cause {
						t.Fatal(items, err)
					}
				case "panic":
					if err != cause {
						t.Fatal(err)
					}
				default:
					if !slices.Equal(items, []string{"slow"}) || err != nil {
						t.Fatal(items, err)
					}
				}
			})
		})
	}
}
