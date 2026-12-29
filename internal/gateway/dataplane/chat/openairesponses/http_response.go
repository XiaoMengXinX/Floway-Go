package openairesponses

import (
	"context"
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	api "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func recordFrame(d *dump.DumpAccumulator, e *j.Object) {
	if d != nil {
		d.Frame(j.NewObject(j.M("type", "event"), j.M("event", e)))
	}
}
func errorStatus(e *j.Object) int {
	if nested := obj(e, "error"); nested != nil {
		return c.OpenAIErrorHTTPStatus(nested)
	}
	return c.OpenAIErrorHTTPStatus(without(e, "type", "sequence_number"))
}
func errorWithoutSequence(e *j.Object) *j.Object { return without(e, "sequence_number") }
func streamFailure(err error) core.OperationResult {
	return c.ProtocolError(502, c.OpenAIInternalErrorPayload(err), nil)
}
func collector(d *dump.DumpAccumulator, record bool) c.StreamCollector[*j.Object, *j.Object] {
	a := api.NewEventAccumulator()
	return c.StreamCollector[*j.Object, *j.Object]{
		Push: func(e *j.Object) error {
			if record {
				recordFrame(d, e)
			}
			return a.Accept(e)
		},
		Finish: func() (p.Result[*j.Object], error) {
			terminal, failure, err := a.Outcome()
			if err != nil {
				return p.Result[*j.Object]{}, err
			}
			if terminal != nil {
				r := obj(terminal, "response")
				if r.Field("status") == "failed" && d != nil {
					err = d.Failed("OpenAI Responses response.failed")
				}
				return p.Ok(r), err
			}
			if failure != nil {
				if d != nil {
					err = d.Failed(stated("message", failure, obj(failure, "error"), nil))
				}
				return p.Err[*j.Object](c.ProtocolError(errorStatus(failure), errorWithoutSequence(failure), nil).Err), err
			}
			missing := errors.New(api.MissingTerminalMessage)
			if d != nil {
				err = d.Failed(missing)
			}
			return p.Err[*j.Object](streamFailure(missing).Err), err
		}}
}
func collectOptions(record bool) c.CollectStreamOptions[*j.Object, *j.Object] {
	return c.CollectStreamOptions[*j.Object, *j.Object]{CreateCollector: func(_ core.ResponseHead, d *dump.DumpAccumulator) c.StreamCollector[*j.Object, *j.Object] {
		return collector(d, record)
	}, RenderStreamError: streamFailure}
}

var collectStage = c.NewCollectStreamStage(op, collectOptions(true))
var collectCompactStage = p.MustStep(p.StepDef{Name: compactName + ":collect-stream",
	Response: p.Edge{Needs: c.GatewayCoreResponse, Consumes: p.Keys{core.Response}, Provides: p.Spec{c.InboundResponse.Required()}},
	Execute: func(_ context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		res, err := s.Next(req).Wait()
		if err != nil {
			return p.Record{}, err
		}
		r, err := c.CollectOperationStreamResponse(&s.StageScope, core.Response.Get(res), collectOptions(false))
		if err != nil {
			return p.Record{}, err
		}
		if r.OK() {
			body, err := completeCompaction(r.Value.Body.(*j.Object), p.ServicesOf[*c.GatewayServices](s).StartedAt.Unix())
			if err != nil {
				return p.Record{}, err
			}
			r = core.OperationOK(r.Value.Head, body)
		}
		return res.Without(core.Response).With(c.InboundResponse.Of(r)), nil
	}})
var (
	doneFrame = protocol.NewSSEFrame("[DONE]")
	pingFrame = protocol.NewNamedSSEFrame(`{"type":"ping"}`, "ping")
)

func failureFromEvent(e *j.Object) *j.Object {
	src := obj(e, "error")
	nested := src != nil
	if !nested {
		src = e
		if !e.Has("message") {
			return j.NewObject(j.M("code", "server_error"), j.M("message", "OpenAI Responses stream error"))
		}
	}
	failure := j.NewObject(j.M("code", stated("code", src, nil, "server_error")), j.M("message", src.Field("message")))
	if nested {
		failure.Set("type", src.Field("type"))
	}
	failure.Set("provider_specific_fields", src.Field("provider_specific_fields"))
	return failure
}
func sseHandlers(_ p.Record, scope *p.StageScope) c.SSEStreamHandlers[*j.Object, *p.StageScope] {
	d := p.ServicesOf[*c.GatewayServices](scope).Dump
	var announced, failure *j.Object
	var next int64
	terminal := false
	a := api.NewEventAccumulator()
	frame := func(e *j.Object) protocol.SSEFrame { recordFrame(d, e); return api.FrameToSSE(protocol.EventFrame(e)) }
	trailer := func() []protocol.SSEFrame {
		if announced == nil {
			return []protocol.SSEFrame{doneFrame}
		}
		r := with(announced, "status", "failed")
		r.Set("output", j.NewArray(a.OutputItems()...))
		r.Set("incomplete_details", nil)
		r.Set("error", failure)
		e := j.NewObject(j.M("type", "response.failed"), j.M("sequence_number", j.Int(next)), j.M("response", r))
		next++
		return []protocol.SSEFrame{frame(e), doneFrame}
	}
	return c.SSEStreamHandlers[*j.Object, *p.StageScope]{PanicLogMessage: "OpenAI Responses streaming panic",
		OnEvent: func(e *j.Object, _ *p.StageScope) ([]protocol.SSEFrame, error) {
			if terminal {
				return nil, nil
			}
			if e.Field("sequence_number") == j.Undefined {
				e = with(e, "sequence_number", j.Int(next))
			}
			if n, ok := j.ReadSafeInteger(e.Field("sequence_number")); ok {
				next = max(next, n+1)
			}
			if e.Has("response") {
				announced = obj(e, "response")
			}
			if err := a.Accept(e); err != nil {
				return nil, err
			}
			if api.IsErrorEvent(e) {
				failure = failureFromEvent(e)
				if d != nil {
					if err := d.Failed(failure.Field("message")); err != nil {
						return nil, err
					}
				}
			}
			frames := []protocol.SSEFrame{frame(e)}
			if api.IsTerminalEvent(e) {
				terminal = true
				frames = append(frames, doneFrame)
				if e.Field("type") == "response.failed" && d != nil {
					if err := d.Failed(stated("message", obj(announced, "error"), nil, "OpenAI Responses response.failed")); err != nil {
						return nil, err
					}
				}
			}
			return frames, nil
		},
		OnEOF: func(*p.StageScope) ([]protocol.SSEFrame, error) {
			if terminal || failure == nil {
				return nil, nil
			}
			return trailer(), nil
		},
		OnError: func(err error, _ *p.StageScope) []protocol.SSEFrame {
			if failure != nil {
				return trailer()
			}
			debug := shared.ToInternalDebugError(err)
			failure = j.NewObject(j.M("code", "internal_error"), j.M("message", debug.Field("message")), j.M("provider_specific_fields", shared.InternalDebugErrorFields(debug)))
			e := errorEvent(next, failure)
			next++
			return append([]protocol.SSEFrame{frame(e)}, trailer()...)
		}}
}

var encodeStage = c.NewEncodeInboundProtocolResponseStage(c.EncodeProtocolResponseOptions[*j.Object]{
	Name: baseName + ":encode-protocol-response", WrapNonJSON: wrapNonJSON, CreateSSEHandlers: sseHandlers,
	OKHeaders: func(h p.Headers) p.Headers { return h.With(p.Plain(reasoningHeader, reasoningValue)) },
	KeepAliveFrameFor: func(settings *contracts.ClientSettings) *protocol.SSEFrame {
		if settings.OpenAIResponsesPingKeepAlive.Value {
			return &pingFrame
		}
		return nil
	},
})
var encodeCompactStage = c.NewEncodeInboundProtocolResponseStage(c.EncodeProtocolResponseOptions[*j.Object]{Name: compactName + ":encode-protocol-response", WrapNonJSON: wrapNonJSON})
