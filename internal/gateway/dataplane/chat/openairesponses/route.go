// Package openairesponses serves HTTP and WebSocket Responses requests.
package openairesponses

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	upstream "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func parseStage(name string, action core.ResponsesAction) *p.Step {
	provides := payloadSpec.With(c.ModelID.Required(), core.Action.Required())
	if action == core.ActionGenerate {
		provides = provides.With(c.Stream.Required())
	}
	consumes := p.Keys{c.InboundHTTPURL, c.InboundHTTPMethod, c.InboundHTTPBody}
	return p.MustStep(p.StepDef{Name: name + ":parse-http", Request: p.Edge{Needs: p.Spec{c.InboundHTTPURL.Required(), c.InboundHTTPMethod.Required(), c.InboundHTTPBody.Required()}, Consumes: consumes, Provides: provides}, ShortCircuit: c.InboundHTTPResponse,
		Execute: func(_ context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
			id, payload, failure := parseJSONBody(c.InboundHTTPBody.Get(req))
			if failure != nil {
				if d := p.ServicesOf[*c.GatewayServices](s).Dump; d != nil {
					d.Error("gateway")
				}
				return c.JSONErrorHTTPResponse(400, failure, nil), nil
			}
			req = req.Without(consumes...).With(c.ModelID.Of(id), core.ObjectPayload.Of(payload), core.Action.Of(action))
			if action == core.ActionGenerate {
				req = req.With(c.Stream.Of(payload.Field("stream") == true))
			}
			return s.Next(req).Wait()
		}})
}

var (
	parseHTTPStage    = parseStage(baseName, core.ActionGenerate)
	parseCompactStage = parseStage(compactName, core.ActionCompact)
	serializeStage    = chat.NewSerializeStreamItemsStage(op)
)
var completeStage = p.MustStep(p.StepDef{Name: baseName + ":complete-response-resource", Request: p.Edge{Needs: payloadSpec}, Response: responseEdge,
	Execute: func(ctx context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		services := p.ServicesOf[*c.GatewayServices](s)
		payload := core.ObjectPayload.Get(req)
		defaults, err := extractDefaults(ctx, payload, services.FileStore)
		if err != nil {
			return p.Record{}, err
		}
		sources := resourceSources{defaults, services.StartedAt.Unix(), httpSessionWritesState(services.Auth.ClientSettings.OpenAIResponsesRetentionSeconds.Value, payload.Field("store"))}
		return nextEvents(s, req, func(e *j.Object) (*j.Object, error) { return completeEvent(e, sources, c.RequestTime(services.Now)) })
	}})

func routeTarget(targets map[core.ProtocolOp]*p.Pipeline) *p.BoundBranch {
	translators := map[core.ProtocolOp]composition.Translator{
		core.AnthropicMessages:     protocols.RouteOpenAIResponsesViaAnthropicMessages,
		core.GeminiGenerateContent: protocols.RouteOpenAIResponsesViaGeminiGenerateContent,
		core.OpenAIChatCompletions: protocols.RouteOpenAIResponsesViaOpenAIChatCompletions,
	}
	edges := []p.BranchEdge{{Name: "self"}}
	bound := p.Targets{{Key: "self", Pipeline: Target}}
	for _, api := range []core.ProtocolOp{core.AnthropicMessages, core.GeminiGenerateContent, core.OpenAIChatCompletions} {
		edge := p.BranchEdge{Name: string(api), Request: p.Edge{Provides: payloadSpec}, Response: c.TranslatedResponseEdge()}
		if api == core.AnthropicMessages {
			edge.Request.Provides = payloadSpec.With(core.AnthropicBeta.Required())
		}
		edges = append(edges, edge)
		bound = append(bound, p.BranchTarget{Key: string(api), Pipeline: targets[api]})
	}
	return p.MustBranch(p.BranchDef{Name: baseName + ":route-target", Request: modelPayload, ShortCircuit: c.GatewayCoreResponse, Edges: edges,
		Execute: func(_ context.Context, req p.Record, s *p.BranchScope) (p.Record, error) {
			model := core.RequestModel.Get(req)
			target, err := TargetPicker.Pick(obj(model, "endpoints"))
			if err != nil {
				return p.Record{}, err
			}
			if target == op {
				return s.To("self", req).Wait()
			}
			return chat.ExecutePairwiseTranslation(chat.PairwiseTranslationOptions{SourceAPI: op, TargetAPI: target, Model: model, Payload: with(core.ObjectPayload.Get(req), "stream", true), Scope: &s.StageScope, Translate: translators[target],
				RenderInputError: func(e *shared.InputError) core.OperationResult {
					d := j.NewObject(j.M("message", e.Message))
					if e.Param != nil {
						d.Set("param", *e.Param)
					}
					if e.Code != nil {
						d.Set("code", *e.Code)
					}
					return InputError(d)
				},
				CallTarget: func(payload *j.Object) (p.Record, error) {
					r := req.With(core.ObjectPayload.Of(payload))
					if target == core.AnthropicMessages {
						r = r.With(core.AnthropicBeta.Of([]string{}))
					}
					return s.To(string(target), r).Wait()
				}})
		}}).MustBind(bound)
}
func routingStages(prefix string) []p.Stage {
	name := func(s string) string {
		if prefix == "" {
			return ""
		}
		return prefix + ":" + s
	}
	return []p.Stage{
		c.NewResolveCandidatesStage(c.ResolveCandidatesOptions{Name: name("resolve-candidates"), Kind: upstream.Generation, Supports: func(x catalog.ModelCandidate) bool {
			return upstream.SupportsTextOutput(x.Model) && TargetPicker.CanServe(obj(x.Model, "endpoints"))
		}, MissingModelError: missingModelError, UnsupportedModelError: unsupportedModelError}),
		chat.NewUnwrapAffinityStage(op, chat.UnwrapAffinityOptions{Name: new(name("unwrap-affinity")), Unwrap: unwrapAffinity, RoutingUnavailableError: routingUnavailableError}),
		c.ApplyTranslationDumpStage, c.RunFailoverStage,
		chat.NewProjectAffinityIngressStage(op, chat.ProjectAffinityIngressOptions{Name: new(name("project-affinity-ingress")), Project: projectAffinity}), stampStage,
	}
}
func dispatchTail(targets map[core.ProtocolOp]*p.Pipeline) *p.Pipeline {
	return p.MustCompose(p.PipelineDef{Name: baseName + ":dispatch", Spaces: spaces, Request: chat.ChatOpenAIResponsesTargetRequest, Response: compactSlots(), Stages: []p.Stage{compactStage, RunHostedToolsStage, remapStage, collaborationStage, routeTarget(targets)}})
}
func NewRoute(targets map[core.ProtocolOp]*p.Pipeline) c.GatewayHTTPRoute {
	stages := []p.Stage{parseHTTPStage, c.EncodeHTTPStage, encodeStage, c.NewInboundEarlyStreamStage(op, c.EarlyStreamOptions[*j.Object]{ToErrorEvent: operationErrorEvent}), collectStage, completeStage, manageSessionStage, serializeStage}
	stages = append(stages, routingStages("")...)
	return httpRoute(baseName, append(stages, dispatchTail(targets)))
}
func NewCompactRoute(targets map[core.ProtocolOp]*p.Pipeline) c.GatewayHTTPRoute {
	stages := []p.Stage{parseCompactStage, c.EncodeHTTPStage, encodeCompactStage, collectCompactStage, manageSessionStage}
	stages = append(stages, routingStages(compactName)...)
	return httpRoute(compactName, append(stages, dispatchTail(targets)))
}
func httpRoute(name string, stages []p.Stage) c.GatewayHTTPRoute {
	return c.DefineHTTPRoute(p.MustCompose(p.PipelineDef{Name: name, Spaces: spaces, Request: c.InboundHTTPRequest, Response: c.InboundHTTPResponse, Stages: stages}), c.RenderOpenAIHostError)
}
func NewTurnPipeline(targets map[core.ProtocolOp]*p.Pipeline) *p.Pipeline {
	stages := append([]p.Stage{serializeStage}, routingStages(wsName)...)
	return p.MustCompose(p.PipelineDef{Name: wsName + ":turn", Spaces: spaces, Request: c.GatewayCoreRequest.With(core.Action.Required()), Response: c.GatewayCoreResponse, Stages: append(stages, warmupStage, dispatchTail(targets))})
}
