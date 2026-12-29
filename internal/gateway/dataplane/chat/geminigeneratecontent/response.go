package geminigeneratecontent

import (
	"context"
	"errors"

	cc "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	g "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

var replaceResponse = p.Edge{Needs: c.GatewayCoreResponse, Provides: c.GatewayCoreResponse}
var targetNeeds = p.Spec{core.RequestModel.Required(), core.Payload.Required()}

func replaceStream(r p.Record, out cc.EventStream) p.Record {
	return r.With(core.Response.Of(core.OperationOK(core.Response.Get(r).Value.Head, out)))
}
func eventStream(r p.Record) cc.EventStream {
	s, _ := p.AsStream[object](core.Response.Get(r).Value.Body)
	return s
}
func parts(candidate object) *j.Array { return arr(field(candidate, "content"), "parts") }
func hasEventPayload(e object) bool {
	return arr(e, "candidates").Len() > 0 || has(e, "usageMetadata") || has(e, "modelVersion") || has(e, "responseId") || has(e, "promptFeedback") || has(e, "modelStatus")
}
func suppressThoughts(e object) object {
	if g.IsErrorEvent(e) {
		return e
	}
	if candidates := arr(e, "candidates"); candidates != nil {
		out := j.NewArray()
		for _, v := range candidates.All() {
			candidate := as(v)
			a := parts(candidate)
			if a == nil {
				out.Append(candidate)
				continue
			}
			kept := j.NewArray()
			for _, part := range a.All() {
				if as(part).Field("thought") != true {
					kept.Append(part)
				}
			}
			if kept.Len() > 0 || has(candidate, "finishReason") {
				out.Append(with(candidate, "content", with(field(candidate, "content"), "parts", kept)))
			}
		}
		e = with(e, "candidates", out)
	}
	if !hasEventPayload(e) {
		return nil
	}
	return e
}

var suppressStage = p.MustStep(p.StepDef{Name: prefix + "suppress-thoughts", Request: p.Edge{Needs: targetNeeds}, Response: replaceResponse,
	Execute: func(_ context.Context, r p.Record, s *p.StepScope) (p.Record, error) {
		payload := core.ObjectPayload.Get(r)
		res, err := s.Next(r).Wait()
		if err != nil || !core.Response.Get(res).OK() {
			return res, err
		}
		target, err := pickTarget(core.RequestModel.Get(r), payload)
		if err != nil {
			return p.Record{}, err
		}
		if target == op || isImageTarget(target) || field(field(payload, "generationConfig"), "thinkingConfig").Field("includeThoughts") == true {
			return res, nil
		}
		stream, err := p.TransformStream(s, eventStream(res), func(e object, out *p.Emitter[object]) error {
			if next := suppressThoughts(e); next != nil {
				out.Emit(next)
			}
			return nil
		})
		if err != nil {
			return p.Record{}, err
		}
		return replaceStream(res, stream), nil
	}})

func plainText(part object, signed bool) bool {
	text, ok := part.String("text")
	if !ok {
		return false
	}
	n := 1
	if part.Field("thought") == false {
		n++
	}
	if signed {
		if _, ok := part.String("thoughtSignature"); !ok || text == "" {
			return false
		}
		n++
	}
	return part.Len() == n
}
func coalesce(result object) (object, error) {
	candidates := arr(result, "candidates")
	var changed *j.Array
	for i, v := range candidates.All() {
		cand := as(v)
		a := parts(cand)
		out := j.NewArray()
		for _, part := range a.All() {
			n := out.Len()
			signed := n > 0 && plainText(as(part), true)
			if n > 0 && (part == nil || signed && out.At(n-1) == nil) {
				return nil, j.TypeErrorf("Cannot read properties of null (reading 'text')")
			}
			if signed && plainText(as(out.At(n-1)), false) {
				prior := as(out.At(n - 1))
				merged := j.NewObject(j.M("text", str(prior, "text")+str(as(part), "text")), j.M("thought", prior.Field("thought")), j.M("thoughtSignature", as(part).Field("thoughtSignature")))
				out.Set(n-1, merged)
			} else {
				out.Append(part)
			}
		}
		if out.Len() != a.Len() {
			if changed == nil {
				changed = candidates.ShallowCopy()
			}
			changed.Set(i, with(cand, "content", with(field(cand, "content"), "parts", out)))
		}
	}
	if changed == nil {
		return result, nil
	}
	return with(result, "candidates", changed), nil
}
func dumpFrame(d *dump.DumpAccumulator, e object) {
	d.Frame(j.NewObject(j.M("type", "event"), j.M("event", e)))
}

func collector(head core.ResponseHead, d *dump.DumpAccumulator) c.StreamCollector[object, object] {
	a := g.NewEventAccumulator()
	var failure object
	return c.StreamCollector[object, object]{
		Push: func(e object) error {
			if d != nil {
				dumpFrame(d, e)
			}
			if failure != nil {
				return nil
			}
			if g.IsErrorEvent(e) {
				failure = e
				return nil
			}
			return a.Accept(e)
		},
		Finish: func() (p.Result[object], error) {
			if failure != nil {
				e := field(failure, "error")
				if d != nil {
					if err := d.Failed(errors.New(str(e, "status") + ": " + str(e, "message"))); err != nil {
						return p.Result[object]{}, err
					}
				}
				return p.Err[object](core.ProtocolErrorResult(wire.GoogleRPCHTTPStatusCode(e.Field("code")), failure, head.Headers).Err), nil
			}
			result, err := coalesce(a.Result())
			if err != nil {
				return p.Result[object]{}, err
			}
			return p.Ok(result), nil
		}}
}

var collectStage = c.NewCollectStreamStage(op, c.CollectStreamOptions[object, object]{CreateCollector: collector, RenderStreamError: func(err error) core.OperationResult {
	return core.ProtocolErrorResult(502, c.InternalGeminiRPCErrorPayload(502, shared.ToInternalDebugError(err)), nil)
}})
var keepAlive = wire.NewSSERawFrame("\n\n")

func encodeFailure(err error, s *p.StageScope) []wire.SSEFrame {
	e := c.InternalGeminiRPCErrorPayload(500, shared.ToInternalDebugError(err))
	if d := p.ServicesOf[*c.GatewayServices](s).Dump; d != nil {
		dumpFrame(d, e)
	}
	frame, _ := g.FrameToSSE(wire.EventFrame(e))
	return []wire.SSEFrame{frame}
}

var encodeStage = c.NewEncodeInboundProtocolResponseStage(c.EncodeProtocolResponseOptions[object]{Name: prefix + "encode-protocol-response", RenderError: renderError, KeepAliveFrame: &keepAlive,
	CreateSSEHandlers: func(p.Record, *p.StageScope) c.SSEStreamHandlers[object, *p.StageScope] {
		return c.SSEStreamHandlers[object, *p.StageScope]{
			PanicLogMessage: "Mid-stream panic while encoding Gemini GenerateContent SSE response",
			OnError:         encodeFailure,
			OnEvent: func(e object, s *p.StageScope) ([]wire.SSEFrame, error) {
				if d := p.ServicesOf[*c.GatewayServices](s).Dump; d != nil {
					dumpFrame(d, e)
					if g.IsErrorEvent(e) {
						if err := d.Failed(errors.New("Upstream SSE reported an error")); err != nil {
							return nil, err
						}
					}
				}
				frame, _ := g.FrameToSSE(wire.EventFrame(e))
				return []wire.SSEFrame{frame}, nil
			}}
	}})
var encodeCountStage = c.NewEncodeProtocolResponseStage(c.EncodeProtocolResponseOptions[object]{Name: countPrefix + "encode-protocol-response", WrapNonJSON: func(text string, status int) object {
	msg := j.Trim(text)
	if msg == "" {
		msg = "Upstream token counting request failed."
	}
	return rpc(status, msg)
}})
