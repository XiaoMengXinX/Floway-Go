package openaichatcompletions

import (
	"context"
	"crypto/rand"
	"encoding/hex"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols"
	translation "github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var openaiStreamUsageSpace = p.DefineSpace()
var includeUsage = p.NewKey[bool]("includeUsage")

func paramFields(param string) *j.Object { return j.NewObject(j.M("param", param), j.M("code", nil)) }

func InputError(message string, param *string) core.OperationResult {
	field := "messages"
	if param != nil {
		field = *param
	}
	return common.LocalAPIError(400, message, paramFields(field))
}

func MissingModelError(id string) core.OperationResult {
	return common.LocalAPIError(404, "Model "+id+" is not available on any configured upstream.", nil)
}

func UnsupportedModelError(id string) core.OperationResult {
	return common.LocalAPIError(400, "Model "+id+" does not support the /chat/completions endpoint.", nil)
}

func RoutingUnavailableError(message string) core.OperationResult {
	return common.LocalAPIError(400, message, j.NewObject(j.M("param", "input"), j.M("code", "responses_item_routing_unavailable")))
}

func badRequestResponse(scope *p.StepScope, message string, extra *j.Object) (p.Record, error) {
	if d := p.ServicesOf[*common.GatewayServices](scope).Dump; d != nil {
		d.Error("gateway")
	}
	return common.JSONErrorHTTPResponse(400, protocol.OpenAIErrorBody(message, protocol.OpenAIInvalidRequestError, extra), nil), nil
}

var ParseHTTPStage = p.MustStep(p.StepDef{
	Name: prefix + ":parse-http",
	Request: p.Edge{Needs: p.Spec{common.InboundHTTPURL.Required(), common.InboundHTTPMethod.Required(), common.InboundHTTPBody.Required()},
		Consumes: p.Keys{common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody},
		Provides: p.Spec{common.Stream.Required(), includeUsage.Required(), common.ModelID.Required(), core.Payload.Required()}},
	ShortCircuit: common.InboundHTTPResponse,
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		body := common.InboundHTTPBody.Get(req)
		o := object(body.Value)
		id := text(o, "model")
		switch {
		case body.Kind != common.BodyJSON:
			return badRequestResponse(scope, "OpenAI Chat Completions request body must be valid JSON.", nil)
		case o == nil:
			return badRequestResponse(scope, "OpenAI Chat Completions request body must be an object.", nil)
		case o.Field("prompt_cache_options") == nil:
			return badRequestResponse(scope, "Invalid 'prompt_cache_options': expected an object when present.", paramFields("prompt_cache_options"))
		case o.Field("user") == nil:
			return badRequestResponse(scope, "Invalid 'user': expected a string when present.", paramFields("user"))
		case id == "":
			return badRequestResponse(scope, "OpenAI Chat Completions request body must include a model string.", nil)
		}
		payload := o.ShallowCopyWithout("model")
		return scope.Next(req.Without(common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody).With(
			common.ModelID.Of(id), core.ObjectPayload.Of(payload), common.Stream.Of(payload.Field("stream") == true),
			includeUsage.Of(child(payload, "stream_options").Field("include_usage") == true))).Wait()
	},
})

var TargetPicker = chat.ChatTargetPicker([]core.ProtocolOp{op, core.AnthropicMessages, core.OpenAIResponses, core.GeminiGenerateContent})

var translators = map[core.ProtocolOp]composition.Translator{
	op:                         protocols.RouteOpenAIChatCompletionsViaOpenAIChatCompletions,
	core.AnthropicMessages:     protocols.RouteOpenAIChatCompletionsViaAnthropicMessages,
	core.OpenAIResponses:       protocols.RouteOpenAIChatCompletionsViaOpenAIResponses,
	core.GeminiGenerateContent: protocols.RouteOpenAIChatCompletionsViaGeminiGenerateContent,
}

var RouteTargetStage = p.MustBranch(p.BranchDef{
	Name: prefix + ":route-target", Request: p.Spec{core.RequestModel.Required(), core.Payload.Required()}, ShortCircuit: common.GatewayCoreResponse,
	Edges: []p.BranchEdge{
		{Name: "self", Request: p.Edge{Provides: p.Spec{core.Payload.Required()}}, Response: common.TranslatedResponseEdge()},
		{Name: string(core.AnthropicMessages), Request: p.Edge{Provides: p.Spec{core.Payload.Required(), core.AnthropicBeta.Required()}}, Response: common.TranslatedResponseEdge()},
		{Name: string(core.OpenAIResponses), Request: p.Edge{Provides: p.Spec{core.Payload.Required(), core.Action.Required()}}, Response: common.TranslatedResponseEdge()},
		{Name: string(core.GeminiGenerateContent), Request: p.Edge{Provides: p.Spec{core.Payload.Required()}}, Response: common.TranslatedResponseEdge()},
	},
	Execute: func(_ context.Context, req p.Record, scope *p.BranchScope) (p.Record, error) {
		model := core.RequestModel.Get(req)
		target, err := TargetPicker.Pick(model)
		if err != nil {
			return p.Record{}, err
		}
		auth := p.ServicesOf[*common.GatewayServices](scope).Auth
		normalize := auth != nil && auth.ClientSettings != nil && auth.ClientSettings.OpenAIChatCompletionsNormalizeSameProtocolReasoning.Value
		if target == op && !normalize {
			return scope.To("self", req).Wait()
		}
		payload := core.ObjectPayload.Get(req).ShallowCopy()
		payload.Set("stream", true)
		return chat.ExecutePairwiseTranslation(chat.PairwiseTranslationOptions{
			SourceAPI: op, TargetAPI: target, Model: model, Payload: payload, Scope: &scope.StageScope, Translate: translators[target],
			RenderInputError: func(e *translation.InputError) core.OperationResult { return InputError(e.Message, e.Param) },
			CallTarget: func(body *j.Object) (p.Record, error) {
				next := req.With(core.ObjectPayload.Of(body))
				switch target {
				case core.AnthropicMessages:
					next = next.With(core.AnthropicBeta.Of([]string{}))
				case core.OpenAIResponses:
					next = next.With(core.Action.Of(core.ActionGenerate))
				}
				if target == op {
					return scope.To("self", next).Wait()
				}
				return scope.To(string(target), next).Wait()
			},
		})
	},
})

func NewRoute(targets map[core.ProtocolOp]*p.Pipeline) common.GatewayHTTPRoute {
	branch := bindChatTarget(targets)
	return common.DefineRoutedHTTP(p.PipelineDef{
		Name: prefix, Spaces: []*p.Space{common.GatewaySpace, core.UpstreamSpace, op.Space(), openaiStreamUsageSpace},
		Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse,
		Stages: []p.Stage{
			ParseHTTPStage, common.EncodeHTTPStage, EncodeResponseStage,
			common.NewInboundEarlyStreamStage(op, common.EarlyStreamOptions[*j.Object]{ToErrorEvent: common.OperationErrorToOpenAIErrorEvent}),
			CollectStreamStage,
			common.NewStampResponseIDStage(op, common.StampResponseIDOptions[*j.Object]{
				GenerateID: func() string {
					var id [16]byte
					rand.Read(id[:])
					return "chatcmpl-" + hex.EncodeToString(id[:])
				},
				StampEvent: func(event *j.Object, id string) *j.Object {
					if wire.IsErrorEvent(event) {
						return event
					}
					out := event.ShallowCopy()
					out.Set("id", id)
					return out
				},
			}),
			resolveChatCandidates(),
			chat.NewUnwrapAffinityStage(op, chat.UnwrapAffinityOptions{
				Unwrap: func(payload *j.Object, scope *p.StageScope) (chat.AffinityUnwrapResult, error) {
					codec, err := chat.AffinityCodecFor(p.ServicesOf[*common.GatewayServices](scope).Auth)
					if err != nil {
						return chat.AffinityUnwrapResult{}, err
					}
					return UnwrapAffinity(payload, codec)
				}, RoutingUnavailableError: RoutingUnavailableError,
			}),
			common.ApplyTranslationDumpStage, common.RunFailoverStage,
			chat.NewProjectAffinityIngressStage(op, chat.ProjectAffinityIngressOptions{Project: ProjectAffinityIngress}),
			StampAffinityEgressStage, branch,
		},
	}, common.RenderOpenAIHostError)
}

func bindChatTarget(targets map[core.ProtocolOp]*p.Pipeline) *p.BoundBranch {
	return RouteTargetStage.MustBind(p.Targets{
		{Key: "self", Pipeline: targets[op]},
		{Key: string(core.AnthropicMessages), Pipeline: targets[core.AnthropicMessages]},
		{Key: string(core.OpenAIResponses), Pipeline: targets[core.OpenAIResponses]},
		{Key: string(core.GeminiGenerateContent), Pipeline: targets[core.GeminiGenerateContent]},
	})
}

func resolveChatCandidates() *p.Step {
	return common.NewResolveCandidatesStage(common.ResolveCandidatesOptions{
		Kind: shared.Generation,
		Supports: func(c catalog.ModelCandidate) bool {
			return shared.SupportsTextOutput(c.Model) && TargetPicker.CanServe(c.Model)
		},
		MissingModelError: MissingModelError, UnsupportedModelError: UnsupportedModelError,
	})
}

func NewSubRequest(targets map[core.ProtocolOp]*p.Pipeline) *p.Pipeline {
	return p.MustCompose(p.PipelineDef{
		Name: prefix + ":sub-request", Spaces: []*p.Space{common.GatewaySpace, core.UpstreamSpace, op.Space()},
		Request: common.GatewayCoreRequest, Response: common.GatewayCoreResponse,
		Stages: []p.Stage{resolveChatCandidates(), common.ApplyTranslationDumpStage, common.RunFailoverStage, bindChatTarget(targets)},
	})
}
