package openaichatcompletions

import (
	"context"
	"errors"
	"log/slog"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/lowering"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const op = core.OpenAIChatCompletions
const prefix = "gateway:openai-chat-completions"

var responseEdge = p.Edge{Needs: common.GatewayCoreResponse, Provides: common.GatewayCoreResponse}

var ShapeRequestStage = p.MustStep(p.StepDef{
	Name:    prefix + ":shape-request",
	Request: p.Edge{Needs: p.Spec{common.Candidate.Required(), core.RequestModel.Required(), core.Payload.Required()}, Provides: p.Spec{core.Payload.Required()}},
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		options := child(core.RequestModel.Get(req), "options")
		payload, err := applyJSONSchemaFallback(ShapeRequestPayload(core.ObjectPayload.Get(req), options), options)
		if err != nil {
			return p.Record{}, err
		}
		payload = chat.PrefixCacheBreak(payload, options, op)
		payload, err = ApplyRoleCompatibility(payload, options)
		if err != nil {
			return p.Record{}, err
		}
		if options.Field("openaiChatCompletionsToolResultMedia") != "inline" {
			payload = hoistToolResultMedia(payload)
		}
		payload = chat.MergeConsecutiveMessages(payload, options, op)
		if rules := common.Candidate.Get(req).Rules; rules != nil {
			payload, err = chat.ApplyRulesToOpenAIChatCompletions(payload, rules)
			if err != nil {
				return p.Record{}, err
			}
		}
		payload = chat.ApplyMinMaxTokens(payload, options, op)
		payload = applyDisableThinkingStyle(payload, options)
		payload = applyMaxTokensParam(payload, options)
		payload, err = applyStrictFieldWhitelist(payload, options)
		if err != nil {
			return p.Record{}, err
		}
		return scope.Next(req.With(core.ObjectPayload.Of(payload))).Wait()
	},
})

type streamWrapper func(chat.EventStream) (chat.EventStream, error)

func wrapResponse(call *p.Call, wrap streamWrapper) (p.Record, error) {
	res, err := call.Wait()
	if err != nil {
		return p.Record{}, err
	}
	result := core.Response.Get(res)
	if !result.OK() {
		return res, nil
	}
	stream, _ := p.AsStream[*j.Object](result.Value.Body)
	wrapped, err := wrap(stream)
	if err != nil {
		return p.Record{}, err
	}
	return res.With(core.Response.Of(core.OperationOK(result.Value.Head, wrapped))), nil
}

var ShimCustomToolStage = p.MustStep(p.StepDef{
	Name:     prefix + ":shim-custom-tool",
	Request:  p.Edge{Needs: p.Spec{core.RequestModel.Required(), core.Payload.Required()}, Provides: p.Spec{core.Payload.Required()}},
	Response: responseEdge, ShortCircuit: common.GatewayCoreResponse,
	Execute: func(ctx context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		if child(core.RequestModel.Get(req), "options").Field("openaiChatCompletionsCustomTools") != "shim" {
			return scope.Next(req).Wait()
		}
		payload, err := j.UnspillFields(ctx, core.Payload.Get(req), p.ServicesOf[*common.GatewayServices](scope).FileStore, func(parent *j.Object, key string) bool { return key == "custom" && parent.Field("type") == "custom" })
		if err != nil {
			return p.Record{}, err
		}
		plan, err := lowering.LowerChatCustomTools(object(payload))
		if problem, ok := errors.AsType[*lowering.RequestError](err); ok {
			return p.NewRecord(core.Response.Of(InputError(problem.Message, &problem.Param))), nil
		}
		if err != nil {
			return p.Record{}, err
		}
		if plan == nil {
			return scope.Next(req).Wait()
		}
		return wrapResponse(scope.Next(req.With(core.ObjectPayload.Of(plan.Payload))), func(stream chat.EventStream) (chat.EventStream, error) {
			return chat.RestoreLoweredStream(&scope.StageScope, stream, plan.NewStreamRestorer(slog.Default()))
		})
	},
})

func normalizeEvents(exclusive bool, identity, reasoningAccounting string) func(*j.Object, *p.Emitter[*j.Object]) error {
	return func(event *j.Object, out *p.Emitter[*j.Object]) error {
		if wire.IsErrorEvent(event) {
			out.Emit(event)
			return nil
		}
		rawUsage := event.Field("usage")
		usage, isObject := rawUsage.(*j.Object)
		_, isArray := rawUsage.(*j.Array)
		if !isObject && !isArray {
			out.Emit(event)
			return nil
		}
		zero := isObject && IsZeroTotalUsage(usage)
		choices := event.Field("choices")
		object, err := protocol.ReadableObject(choices, "length")
		if err != nil {
			return err
		}
		var hasChoices bool
		if object != nil {
			hasChoices = zodx.ToNumber(object.Field("length")) > 0
		} else {
			hasChoices = hasLength(choices)
		}
		normalized := rawUsage
		changed := false
		if !zero && isObject {
			var err error
			normalized, err = NormalizeUsageObject(usage, exclusive, identity, reasoningAccounting)
			if err != nil {
				return err
			}
			changed = normalized != rawUsage
		}
		if hasChoices {
			event = event.ShallowCopy()
			event.Delete("usage")
			out.Emit(event)
		}
		if !zero {
			if hasChoices || changed {
				event = event.ShallowCopy()
				if hasChoices {
					event.Set("choices", j.NewArray())
				}
				event.Set("usage", normalized)
			}
			out.Emit(event)
		}
		return nil
	}
}

var NormalizeStreamStage = p.MustStep(p.StepDef{
	Name:    prefix + ":normalize-stream",
	Request: p.Edge{Needs: p.Spec{core.Upstream.Required(), core.RequestModel.Required()}}, Response: responseEdge,
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		model := core.RequestModel.Get(req)
		options := child(model, "options")
		normalize := normalizeEvents(options.Field("usageCachedTokensAccounting") == "exclusive", core.Upstream.Get(req).ID+"/"+text(model, "id"), text(options, "usageReasoningTokensAccounting"))
		return wrapResponse(scope.Next(req), func(source chat.EventStream) (chat.EventStream, error) {
			return p.TransformStream(&scope.StageScope, source, normalize)
		})
	},
})

var Target = p.MustCompose(p.PipelineDef{
	Name: prefix + ":target", Spaces: []*p.Space{common.GatewaySpace, core.UpstreamSpace, op.Space()},
	Request: chat.ChatTargetRequest, Response: common.GatewayCoreResponse,
	Stages: []p.Stage{
		ShimCustomToolStage,
		common.NewRetainAttemptStage(op), common.NewRecordMeteringStage(op, common.RecordMeteringOptions{
			Operation:          "chat",
			Usage:              UsageOptions,
			IsFirstOutputToken: func(e any) bool { return chat.IsOpenAIChatCompletionsFirstOutputToken(object(e)) },
			IsInBandError:      wire.IsErrorEvent,
		}),
		ShapeRequestStage, NormalizeStreamStage,
		common.NewDispatchUpstreamStage(op, common.DispatchUpstreamOptions{UnsupportedUpstreamError: common.OpenAIUnsupportedUpstreamError(op)}),
	},
})
