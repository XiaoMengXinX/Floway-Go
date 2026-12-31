// Package anthropicmessages serves Messages and CountTokens over the chat targets.
package anthropicmessages

import (
	"context"
	"errors"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	routes "github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols"
	translation "github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	up "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const (
	generate = core.AnthropicMessages
	count    = core.AnthropicMessagesCountTokens
)

var (
	generateOps    = []core.ProtocolOp{generate, core.OpenAIResponses, core.OpenAIChatCompletions, core.GeminiGenerateContent}
	countOps       = []core.ProtocolOp{generate, core.OpenAIResponses, core.GeminiGenerateContent}
	generatePicker = chat.ChatTargetPicker(generateOps)
	// Target handles native Messages requests from any chat route.
	Target = target(generate)
	// CountTokensTarget handles native token counting requests.
	CountTokensTarget = target(count)
)

func target(op core.ProtocolOp) *p.Pipeline {
	meter := common.RecordMeteringOptions{Operation: "chat"}
	if op == generate {
		meter.IsFirstOutputToken = func(v any) bool { return chat.IsAnthropicMessagesFirstOutputToken(object(v)) }
		meter.IsInBandError = func(v any) bool { return object(v).Field("type") == "error" }
		meter.Usage = usageOptions
	}
	stages := []p.Stage{common.NewRetainAttemptStage(op), common.NewRecordMeteringStage(op, meter), cacheStage, shapeStage}
	if op == generate {
		stages = append(stages, chat.NewEnforceStreamCompletenessStage(op, chat.EnforceStreamCompletenessOptions[*j.Object]{MissingTerminalMessage: wire.MissingTerminalMessage, CreateTracker: newTracker}))
	}
	stages = append(stages, common.NewDispatchUpstreamStage(op, common.DispatchUpstreamOptions{UnsupportedUpstreamError: func(kind string) core.OperationResult {
		return routingUnavailable(fmt.Sprintf("Upstream kind '%s' does not support operation '%s'.", kind, op))
	}}))
	return p.MustCompose(p.PipelineDef{
		Name:    "gateway:" + op.Slug() + ":target",
		Spaces:  []*p.Space{common.GatewaySpace, core.UpstreamSpace, op.Space()},
		Request: chat.ChatAnthropicTargetRequest, Response: common.GatewayCoreResponse,
		Stages: stages,
	})
}

// NewRoute connects POST /v1/messages to the registered chat targets.
func NewRoute(targets map[core.ProtocolOp]*p.Pipeline) common.GatewayHTTPRoute {
	return newRoute(generate, targets, localSearch)
}

// NewCountTokensRoute connects POST /v1/messages/count_tokens to the counting targets.
func NewCountTokensRoute(targets map[core.ProtocolOp]*p.Pipeline) common.GatewayHTTPRoute {
	return newRoute(count, targets, localSearch)
}

var countEncodeStage = common.NewEncodeProtocolResponseStage(common.EncodeProtocolResponseOptions[*j.Object]{Name: "gateway:anthropic-messages-count-tokens:encode-protocol-response", WrapNonJSON: wrapNonJSON})

func newRoute(op core.ProtocolOp, targets map[core.ProtocolOp]*p.Pipeline, search searchProvider) common.GatewayHTTPRoute {
	picker, ops, path := generatePicker, generateOps, "/messages"
	stages := []p.Stage{parseStage(op), common.EncodeHTTPStage}
	if op == count {
		ops, path = countOps, "/messages/count_tokens"
		stages = append(stages, countEncodeStage)
	} else {
		stages = append(stages, encodeStage,
			common.NewInboundEarlyStreamStage(op, common.EarlyStreamOptions[*j.Object]{ToErrorEvent: operationErrorEvent}),
			collectStage, common.NewStampResponseIDStage(op, common.StampResponseIDOptions[*j.Object]{GenerateID: func() string { return wire.GenerateID(wire.MessageID) }, StampEvent: stampEvent}),
			chat.NewSerializeStreamItemsStage(op))
	}
	stages = append(stages, common.NewResolveCandidatesStage(common.ResolveCandidatesOptions{
		Kind: up.Generation, Supports: func(c catalog.ModelCandidate) bool {
			if op == count {
				return up.SupportsTextOutput(c.Model) && chat.PickTokenCountTarget(c.Upstream.Kind, c.Model, generate) != ""
			}
			return up.SupportsTextOutput(c.Model) && picker.CanServe(child(c.Model, "endpoints"))
		},
		MissingModelError: missingModel, UnsupportedModelError: unsupportedModel(path),
	}), chat.NewUnwrapAffinityStage(op, chat.UnwrapAffinityOptions{
		Unwrap: func(o *j.Object, s *p.StageScope) (chat.AffinityUnwrapResult, error) {
			codec, err := chat.AffinityCodecFor(p.ServicesOf[*common.GatewayServices](s).Auth)
			if err != nil {
				return chat.AffinityUnwrapResult{}, err
			}
			return unwrapAffinity(o, codec)
		}, RoutingUnavailableError: routingUnavailable,
	}), common.ApplyTranslationDumpStage, common.RunFailoverStage, chat.NewProjectAffinityIngressStage(op, chat.ProjectAffinityIngressOptions{Project: projectAffinity}))
	if op == generate {
		stages = append(stages, affinityStage, probeStage)
	}
	stages = append(stages, searchStage(op, picker, search), billingStage, routeTarget(op, picker, ops, targets))
	return common.DefineHTTPRoute(p.MustCompose(p.PipelineDef{
		Name:    "gateway:" + op.Slug(),
		Spaces:  []*p.Space{common.GatewaySpace, core.UpstreamSpace, op.Space()},
		Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse,
		Stages: stages,
	}), renderHostError)
}

var translators = map[core.ProtocolOp]composition.Translator{
	core.OpenAIResponses:       routes.RouteAnthropicMessagesViaOpenAIResponses,
	core.OpenAIChatCompletions: routes.RouteAnthropicMessagesViaOpenAIChatCompletions,
	core.GeminiGenerateContent: routes.RouteAnthropicMessagesViaGeminiGenerateContent,
}

func routeTarget(op core.ProtocolOp, picker chat.TargetPicker, ops []core.ProtocolOp, targets map[core.ProtocolOp]*p.Pipeline) *p.BoundBranch {
	edges := []p.BranchEdge{{Name: "self"}}
	bound := p.Targets{{Key: "self", Pipeline: targets[op]}}
	for _, api := range ops[1:] {
		key := string(api)
		fields := p.Spec{core.Payload.Required()}
		if api == core.OpenAIResponses && op != count {
			fields = fields.With(core.Action.Required())
		}
		edges = append(edges, p.BranchEdge{Name: key, Request: p.Edge{Provides: fields}, Response: common.TranslatedResponseEdge()})
		targetOp := api
		if op == count {
			targetOp = chat.TokenCountOperation(api)
		}
		bound = append(bound, p.BranchTarget{Key: key, Pipeline: targets[targetOp]})
	}
	return p.MustBranch(p.BranchDef{Name: "gateway:" + op.Slug() + ":route-target", Request: p.Spec{core.RequestModel.Required(), core.Payload.Required()}, Edges: edges,
		ShortCircuit: common.GatewayCoreResponse,
		Execute: func(ctx context.Context, req p.Record, s *p.BranchScope) (p.Record, error) {
			model := core.RequestModel.Get(req)
			var api core.ProtocolOp
			if op == count {
				api = chat.PickTokenCountTarget(core.Upstream.Get(req).Kind, model, generate)
			} else {
				var err error
				api, err = picker.Pick(child(model, "endpoints"))
				if err != nil {
					return p.Record{}, err
				}
			}
			if api == generate {
				return s.To("self", req).Wait()
			}
			payload := with(core.ObjectPayload.Get(req), "stream", true)
			call := func(o *j.Object) (p.Record, error) {
				r := req.With(core.ObjectPayload.Of(o))
				if api == core.OpenAIResponses && op != count {
					r = r.With(core.Action.Of(core.ActionGenerate))
				}
				return s.To(string(api), r).Wait()
			}
			if op == count {
				return translateCount(ctx, s, api, model, payload, call)
			}
			return chat.ExecutePairwiseTranslation(chat.PairwiseTranslationOptions{
				SourceAPI: generate, TargetAPI: api, Model: model, Payload: payload, Scope: &s.StageScope,
				Translate: translators[api], RenderInputError: inputError, CallTarget: call,
			})
		}}).MustBind(bound)
}

func translateCount(ctx context.Context, s *p.BranchScope, api core.ProtocolOp, model, payload *j.Object, call func(*j.Object) (p.Record, error)) (p.Record, error) {
	services := p.ServicesOf[*common.GatewayServices](s)
	factory, err := chat.SidecarCodecFactoryFor(services.Auth)
	if err != nil {
		return p.Record{}, err
	}
	trip, err := translators[api](ctx, payload, composition.Options{SidecarCodec: factory.CodecFor(chat.TranslatedAssistantTurn), FileStore: services.FileStore, FallbackModel: str(model, "id")})
	if input, ok := errors.AsType[*translation.InputError](err); ok {
		return p.NewRecord(core.Response.Of(inputError(input))), nil
	}
	if err != nil {
		return p.Record{}, err
	}
	res, err := call(chat.ProjectTokenCountPayload(api, trip.Target))
	if err != nil {
		return p.Record{}, err
	}
	shaped, err := chat.ReshapeTranslatedCountTokens(res, chat.TranslatedCountTokensOptions{TargetAPI: api, TranslateError: trip.Error,
		InvalidResponseError: func(msg string) *j.Object { return errorBody("api_error", msg, nil) },
		EncodeCount:          func(n int64) any { return j.NewObject(j.M("input_tokens", j.Int(n))) }})
	if err != nil {
		return p.Record{}, err
	}
	return res.With(core.Response.Of(core.Response.Get(shaped)), common.UpstreamTranslation.Of(common.UpstreamTranslation.Get(shaped))), nil
}
