package openairesponses

import (
	"context"
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/lowering"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	up "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const countName = baseName + "-input-tokens"
const countOp = core.OpenAIResponsesInputTokens

func countTarget(kind string, model *j.Object) core.ProtocolOp {
	return chat.PickTokenCountTarget(kind, model, op)
}

var countParseStage = p.MustStep(p.StepDef{
	Name: countName + ":parse-http",
	Request: p.Edge{
		Needs:    p.Spec{c.InboundHTTPURL.Required(), c.InboundHTTPMethod.Required(), c.InboundHTTPBody.Required()},
		Consumes: p.Keys{c.InboundHTTPURL, c.InboundHTTPMethod, c.InboundHTTPBody},
		Provides: payloadSpec.With(c.ModelID.Required()),
	},
	ShortCircuit: c.InboundHTTPResponse,
	Execute: func(_ context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		body := c.InboundHTTPBody.Get(req)
		if payload, ok := body.Value.(*j.Object); ok && body.Kind == c.BodyJSON && nullish(payload.Field("input")) {
			body.Value = with(payload, "input", j.NewArray())
		}
		model, payload, problem := parseJSONBody(body)
		if problem != nil {
			if d := p.ServicesOf[*c.GatewayServices](s).Dump; d != nil {
				d.Error("gateway")
			}
			return c.JSONErrorHTTPResponse(400, problem, nil), nil
		}
		return s.Next(req.Without(c.InboundHTTPURL, c.InboundHTTPMethod, c.InboundHTTPBody).With(c.ModelID.Of(model), core.ObjectPayload.Of(payload))).Wait()
	},
})

var countHydrateStage = p.MustStep(p.StepDef{
	Name: countName + ":hydrate-session", Request: p.Edge{Needs: payloadSpec, Provides: payloadSpec},
	ShortCircuit: c.GatewayCoreResponse,
	Execute: func(ctx context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		service := p.ServicesOf[*c.GatewayServices](s)
		// Counting may read retained state, but never stages items or refreshes it.
		store, err := createStore(ctx, service, nil, false)
		if err != nil {
			return p.Record{}, err
		}
		payload := core.ObjectPayload.Get(req)
		original := arr(payload, "input")
		expanded, failure, err := expandPrevious(ctx, payload, store)
		if err != nil {
			return p.Record{}, err
		}
		if failure == nil {
			if err := store.loadInputItems(ctx, arr(expanded, "input"), original); err != nil {
				return p.Record{}, err
			}
			expanded, failure = hydrate(expanded, store)
		}
		if failure != nil {
			if service.Dump != nil {
				service.Dump.Error("gateway")
			}
			return p.NewRecord(core.Response.Of(failure.operationError())), nil
		}
		return nextPayload(s, req, expanded)
	},
})

var countPrepareStage = p.MustStep(p.StepDef{
	Name: countName + ":prepare", Request: p.Edge{Needs: core.UpstreamRequest, Provides: payloadSpec},
	ShortCircuit: c.GatewayCoreResponse,
	Execute: func(ctx context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		model := core.RequestModel.Get(req)
		kind := core.Upstream.Get(req).Kind
		api := countTarget(kind, model)
		payload := expandShimItems(core.ObjectPayload.Get(req))
		service := p.ServicesOf[*c.GatewayServices](s)
		prepared, problem, err := prepareHostedToolsRequestForTarget(ctx, req.With(core.ObjectPayload.Of(payload)), service, api)
		if err != nil {
			return p.Record{}, err
		}
		if problem != nil {
			return p.NewRecord(core.Response.Of(InputError(problem))), nil
		}
		if prepared != nil {
			payload = prepared.payload
		}
		payload, err = remapPersistent(payload, kind, model)
		if err != nil {
			return p.Record{}, err
		}
		collab, err := rewriteCollaborationForTarget(payload, model, api)
		if err != nil {
			return p.Record{}, err
		}
		if collab != nil {
			if collab.failure != nil {
				return p.NewRecord(core.Response.Of(*collab.failure)), nil
			}
			payload = collab.payload
		}
		return nextPayload(s, req, payload)
	},
})

var countShapeStage = p.MustStep(p.StepDef{
	Name: countName + ":shape-request", Request: p.Edge{Needs: modelPayload.With(c.Candidate.Required()), Provides: payloadSpec},
	ShortCircuit: c.GatewayCoreResponse,
	Execute: func(ctx context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		payload := core.ObjectPayload.Get(req)
		opts := obj(core.RequestModel.Get(req), "options")
		var err error
		if opts.Field("openaiResponsesCustomTools") == "shim" {
			value, e := j.UnspillFields(ctx, payload, p.ServicesOf[*c.GatewayServices](s).FileStore, func(o *j.Object, k string) bool {
				return k == "input" && o.Field("type") == "custom_tool_call" && j.IsLazyText(o.Field(k))
			})
			if e != nil {
				return p.Record{}, e
			}
			plan, e := lowering.LowerResponsesCustomTools(value.(*j.Object))
			if e, ok := errors.AsType[*lowering.RequestError](e); ok {
				return p.NewRecord(core.Response.Of(InputError(j.NewObject(j.M("message", e.Message), j.M("param", e.Param))))), nil
			}
			if e != nil {
				return p.Record{}, e
			}
			if plan != nil {
				payload = plan.Payload
			}
		}
		if input := arr(payload, "input"); input != nil {
			var normalized *j.Array
			normalized, err = normalizeAssistantInputText(input)
			if err != nil {
				return p.Record{}, err
			}
			if normalized != input {
				payload = with(payload, "input", normalized)
			}
		}
		payload = stripPromptCacheKey(emptyToolsChoice(payload, opts), opts)
		payload = chat.PrefixCacheBreak(payload, opts, op)
		payload = roleCompatibility(nullUnresolvedNamespace(payload, opts), opts)
		payload = chat.MergeConsecutiveMessages(payload, opts, op)
		if rules := c.Candidate.Get(req).Rules; rules != nil {
			payload, err = chat.ApplyRulesToOpenAIResponses(payload, without(rules, "serviceTier"))
			if err != nil {
				return p.Record{}, err
			}
		}
		payload = normalizeQwen(chat.ApplyMinMaxTokens(payload, opts, op), opts)
		return nextPayload(s, req, without(payload, "store", "stream"))
	},
})

var InputTokensTarget = p.MustCompose(p.PipelineDef{
	Name: countName + ":target", Spaces: []*p.Space{c.GatewaySpace, core.UpstreamSpace, countOp.Space()},
	Request: chat.ChatTargetRequest, Response: c.GatewayCoreResponse,
	Stages: []p.Stage{agentMessageStage, standaloneToolStage, c.NewRetainAttemptStage(countOp),
		c.NewRecordMeteringStage(countOp, c.RecordMeteringOptions{Operation: "chat"}), countShapeStage,
		c.NewDispatchUpstreamStage(countOp, c.DispatchUpstreamOptions{UnsupportedUpstreamError: c.OpenAIUnsupportedUpstreamError(countOp)})},
})

func routeCountTarget(targets map[core.ProtocolOp]*p.Pipeline) *p.BoundBranch {
	a, g := core.AnthropicMessages, core.GeminiGenerateContent
	return p.MustBranch(p.BranchDef{
		Name: countName + ":route-target", Request: core.UpstreamRequest, ShortCircuit: c.GatewayCoreResponse,
		Edges: []p.BranchEdge{
			{Name: "self"},
			{Name: string(a), Request: p.Edge{Provides: payloadSpec.With(core.AnthropicBeta.Required())}, Response: c.TranslatedResponseEdge()},
			{Name: string(g), Request: p.Edge{Provides: payloadSpec}, Response: c.TranslatedResponseEdge()},
		},
		Execute: func(ctx context.Context, req p.Record, s *p.BranchScope) (p.Record, error) {
			model := core.RequestModel.Get(req)
			target := countTarget(core.Upstream.Get(req).Kind, model)
			if target == op {
				return s.To("self", req).Wait()
			}
			services := p.ServicesOf[*c.GatewayServices](s)
			factory, err := chat.SidecarCodecFactoryFor(services.Auth)
			if err != nil {
				return p.Record{}, err
			}
			translate := protocols.RouteOpenAIResponsesViaGeminiGenerateContent
			if target == a {
				translate = protocols.RouteOpenAIResponsesViaAnthropicMessages
			}
			payload := with(core.ObjectPayload.Get(req), "stream", true)
			trip, err := translate(ctx, payload, composition.Options{SidecarCodec: factory.CodecFor(chat.TranslatedAssistantTurn), FileStore: services.FileStore, FallbackModel: str(model, "id")})
			if input, ok := errors.AsType[*shared.InputError](err); ok {
				details := j.NewObject(j.M("message", input.Message))
				if input.Param != nil {
					details.Set("param", *input.Param)
				}
				if input.Code != nil {
					details.Set("code", *input.Code)
				}
				return p.NewRecord(core.Response.Of(InputError(details))), nil
			}
			if err != nil {
				return p.Record{}, err
			}
			r := req.With(core.ObjectPayload.Of(trip.Target))
			if target == a {
				r = r.With(core.ObjectPayload.Of(chat.ProjectTokenCountPayload(a, trip.Target)), core.AnthropicBeta.Of([]string{}))
			}
			reply, err := s.To(string(target), r).Wait()
			if err != nil {
				return p.Record{}, err
			}
			shaped, err := chat.ReshapeTranslatedCountTokens(reply, chat.TranslatedCountTokensOptions{
				TargetAPI: target, TranslateError: trip.Error,
				InvalidResponseError: func(msg string) *j.Object {
					return inputErrorBody(j.NewObject(j.M("message", msg), j.M("param", nil), j.M("errorType", "server_error")))
				},
				EncodeCount: func(n int64) any {
					return j.NewObject(j.M("object", "response.input_tokens"), j.M("input_tokens", j.Int(n)))
				},
			})
			if err != nil {
				return p.Record{}, err
			}
			return reply.With(core.Response.Of(core.Response.Get(shaped)), c.UpstreamTranslation.Of(c.UpstreamTranslation.Get(shaped))), nil
		},
	}).MustBind(p.Targets{{Key: "self", Pipeline: InputTokensTarget}, {Key: string(a), Pipeline: targets[core.AnthropicMessagesCountTokens]}, {Key: string(g), Pipeline: targets[core.GeminiGenerateContentCountTokens]}})
}

func NewInputTokensRoute(targets map[core.ProtocolOp]*p.Pipeline) c.GatewayHTTPRoute {
	return c.DefineHTTPRoute(p.MustCompose(p.PipelineDef{
		Name: countName, Spaces: []*p.Space{c.GatewaySpace, core.UpstreamSpace, countOp.Space()},
		Request: c.InboundHTTPRequest, Response: c.InboundHTTPResponse,
		Stages: []p.Stage{
			countParseStage, c.EncodeHTTPStage,
			c.NewEncodeProtocolResponseStage(c.EncodeProtocolResponseOptions[*j.Object]{Name: countName + ":encode-protocol-response", WrapNonJSON: wrapNonJSON}),
			countHydrateStage,
			c.NewResolveCandidatesStage(c.ResolveCandidatesOptions{
				Kind: up.Generation,
				Supports: func(x catalog.ModelCandidate) bool {
					return up.SupportsTextOutput(x.Model) && countTarget(x.Upstream.Kind, x.Model) != ""
				},
				MissingModelError: missingModelError,
				UnsupportedModelError: func(id string) core.OperationResult {
					return c.LocalAPIError(400, "Model "+id+" does not support the /responses/input_tokens endpoint.", nil)
				},
			}),
			chat.NewUnwrapAffinityStage(countOp, chat.UnwrapAffinityOptions{Unwrap: unwrapAffinity, RoutingUnavailableError: routingUnavailableError}),
			c.ApplyTranslationDumpStage, c.RunFailoverStage,
			chat.NewProjectAffinityIngressStage(countOp, chat.ProjectAffinityIngressOptions{Project: projectAffinity}),
			countPrepareStage, routeCountTarget(targets),
		},
	}), c.RenderOpenAIHostError)
}
