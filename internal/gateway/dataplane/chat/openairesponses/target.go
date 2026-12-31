package openairesponses

import (
	"context"
	"errors"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	api "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/lowering"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const (
	baseName    = "gateway:openai-responses"
	compactName = baseName + "-compact"
	wsName      = baseName + "-websocket"
	op          = core.OpenAIResponses
)

var (
	spaces       = []*p.Space{c.GatewaySpace, op.Space()}
	payloadSpec  = p.Spec{core.Payload.Required()}
	modelPayload = payloadSpec.With(core.RequestModel.Required())
	responseEdge = p.Edge{Needs: c.GatewayCoreResponse, Provides: c.GatewayCoreResponse}
)

func nextStream(s *p.StepScope, req p.Record, wrap func(chat.EventStream) (chat.EventStream, error)) (p.Record, error) {
	res, err := s.Next(req).Wait()
	if err != nil {
		return p.Record{}, err
	}
	r := core.Response.Get(res)
	if !r.OK() {
		return res, nil
	}
	source, _ := p.AsStream[*j.Object](r.Value.Body)
	stream, err := wrap(source)
	if err != nil {
		return p.Record{}, err
	}
	return res.With(core.Response.Of(core.OperationOK(r.Value.Head, stream))), nil
}
func nextPayload(s *p.StepScope, req p.Record, payload *j.Object) (p.Record, error) {
	if core.ObjectPayload.Get(req) != payload {
		req = req.With(core.ObjectPayload.Of(payload))
	}
	return s.Next(req).Wait()
}
func nextEvents(s *p.StepScope, req p.Record, transform func(*j.Object) (*j.Object, error)) (p.Record, error) {
	return nextStream(s, req, func(source chat.EventStream) (chat.EventStream, error) {
		return p.TransformStream(&s.StageScope, source, func(e *j.Object, out *p.Emitter[*j.Object]) error {
			v, err := transform(e)
			if err != nil {
				return err
			}
			out.Emit(v)
			return nil
		})
	})
}
func loweringStage(operation core.ProtocolOp, suffix, option string, lower func(*j.Object) (*j.Object, error)) *p.Step {
	apiName := baseName
	if operation == countOp {
		apiName = countName
	}
	def := p.StepDef{Name: apiName + ":shim-" + suffix, Request: p.Edge{Needs: modelPayload, Provides: payloadSpec}, ShortCircuit: c.GatewayCoreResponse}
	if lower == nil && operation == op {
		def.Response = responseEdge
	}
	def.Execute = func(ctx context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		if obj(core.RequestModel.Get(req), "options").Field(option) != "shim" {
			return s.Next(req).Wait()
		}
		payload := core.ObjectPayload.Get(req)
		var err error
		var plan *lowering.ResponsesCustomTools
		if lower != nil {
			payload, err = lower(payload)
		} else {
			unspilled, e := j.UnspillFields(ctx, payload, p.ServicesOf[*c.GatewayServices](s).FileStore, func(o *j.Object, k string) bool {
				return k == "input" && o.Field("type") == "custom_tool_call" && j.IsLazyText(o.Field(k))
			})
			if e != nil {
				return p.Record{}, e
			}
			plan, err = lowering.LowerResponsesCustomTools(unspilled.(*j.Object))
		}
		if e, ok := errors.AsType[*lowering.RequestError](err); ok {
			return p.NewRecord(core.Response.Of(InputError(j.NewObject(j.M("message", e.Message), j.M("param", e.Param))))), nil
		}
		if err != nil {
			return p.Record{}, err
		}
		if plan == nil {
			return nextPayload(s, req, payload)
		}
		if operation == countOp {
			return nextPayload(s, req, plan.Payload)
		}
		return nextStream(s, req.With(core.ObjectPayload.Of(plan.Payload)), func(stream chat.EventStream) (chat.EventStream, error) {
			restorer := plan.NewStreamRestorer(func() string { return api.GenerateItemID(api.CustomToolCallItem) }, nil)
			return chat.RestoreLoweredStream(&s.StageScope, stream, restorer)
		})
	}
	return p.MustStep(def)
}

var (
	agentMessageStage = loweringStage(op, "agent-message", "openaiResponsesAgentMessages", func(payload *j.Object) (*j.Object, error) {
		return lowering.LowerResponsesAgentMessages(payload, api.IsCodexAudioReference)
	})
	standaloneToolStage  = loweringStage(op, "standalone-tool-output", "openaiResponsesStandaloneToolOutput", lowering.LowerResponsesStandaloneToolOutputs)
	countCustomToolStage = loweringStage(countOp, "custom-tool", "openaiResponsesCustomTools", nil)
	customToolStage      = loweringStage(op, "custom-tool", "openaiResponsesCustomTools", nil)
)
var shapeStage = p.MustStep(p.StepDef{Name: baseName + ":shape-request", Request: p.Edge{Needs: modelPayload.With(c.Candidate.Required(), core.Action.Required()), Provides: payloadSpec},
	Execute: func(_ context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		payload := core.ObjectPayload.Get(req)
		opts := obj(core.RequestModel.Get(req), "options")
		if input := arr(payload, "input"); input != nil {
			normalized, err := normalizeAssistantInputText(input)
			if err != nil {
				return p.Record{}, err
			}
			if normalized != input {
				payload = with(payload, "input", normalized)
			}
		}
		payload = emptyToolsChoice(payload, opts)
		payload = stripPromptCacheKey(payload, opts)
		payload = chat.PrefixCacheBreak(payload, opts, op)
		payload = roleCompatibility(nullUnresolvedNamespace(payload, opts), opts)
		payload = chat.MergeConsecutiveMessages(payload, opts, op)
		if rules := c.Candidate.Get(req).Rules; rules != nil {
			next, err := chat.ApplyRulesToOpenAIResponses(payload, rules)
			if err != nil {
				return p.Record{}, err
			}
			payload = next
		}
		payload = normalizeQwen(chat.ApplyMinMaxTokens(payload, opts, op), opts)
		if core.Action.Get(req) == core.ActionCompact {
			if payload.Has("store") || payload.Has("stream") {
				payload = without(payload, "store", "stream")
			}
		} else {
			payload = forceStoreFalse(payload, opts)
		}
		return nextPayload(s, req, payload)
	}})
var remapStage = p.MustStep(p.StepDef{Name: baseName + ":remap-persistent-effort", Request: p.Edge{Needs: core.UpstreamRequest, Provides: payloadSpec},
	Execute: func(_ context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		payload, err := remapPersistent(core.ObjectPayload.Get(req), core.Upstream.Get(req).Kind, core.RequestModel.Get(req))
		if err != nil {
			return p.Record{}, err
		}
		return nextPayload(s, req, payload)
	}})
var normalizeUsageStage = p.MustStep(p.StepDef{Name: baseName + ":normalize-usage", Request: p.Edge{Needs: p.Spec{core.Upstream.Required(), core.RequestModel.Required()}}, Response: responseEdge,
	Execute: func(_ context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		model := core.RequestModel.Get(req)
		exclusive := obj(model, "options").Field("usageCachedTokensAccounting") == "exclusive"
		identity := core.Upstream.Get(req).ID + "/" + str(model, "id")
		return nextEvents(s, req, func(e *j.Object) (*j.Object, error) {
			return rewriteUsage(e, exclusive, identity, str(obj(model, "options"), "usageReasoningTokensAccounting"))
		})
	}})
var Target = p.MustCompose(p.PipelineDef{Name: baseName + ":target", Spaces: spaces, Request: chat.ChatOpenAIResponsesTargetRequest, Response: c.GatewayCoreResponse, Stages: []p.Stage{
	agentMessageStage, standaloneToolStage, customToolStage,
	c.NewRetainAttemptStage(op), c.NewRecordMeteringStage(op, c.RecordMeteringOptions{Operation: "chat", Needs: p.Spec{core.Action.Required()}, MeasureStreamingTiming: func(req p.Record) bool { return core.Action.Get(req) != core.ActionCompact }, IsFirstOutputToken: func(v any) bool { return chat.IsOpenAIResponsesFirstOutputToken(v.(*j.Object)) }, IsInBandError: func(v any) bool { t := str(v.(*j.Object), "type"); return t == "error" || t == "response.failed" }, Usage: usageOptions}),
	shapeStage, normalizeUsageStage,
	chat.NewEnforceStreamCompletenessStage(op, chat.EnforceStreamCompletenessOptions[*j.Object]{MissingTerminalMessage: api.MissingTerminalMessage, CreateTracker: newTracker}),
	c.NewDispatchUpstreamStage(op, c.DispatchUpstreamOptions{UnsupportedUpstreamError: c.OpenAIUnsupportedUpstreamError(op)}),
}})
