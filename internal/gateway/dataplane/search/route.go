package search

import (
	"context"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	upstream "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func resolvePassthroughCandidates(ctx context.Context, config contracts.PassthroughSearch, s *common.GatewayServices) ([]catalog.ModelCandidate, error) {
	auth := s.Auth
	if !config.Enabled || auth.UpstreamIDs != nil && !slices.Contains(auth.UpstreamIDs, config.UpstreamID) {
		return nil, nil
	}
	result, err := catalog.NewReader(s.GatewayRepo).EnumerateModelCandidates(ctx, catalog.CandidateInput{
		Subject:     catalog.Subject{ID: auth.User.ID, IsAdmin: auth.User.IsAdmin},
		UpstreamIDs: []string{config.UpstreamID}, Model: config.Model, Kind: upstream.Generation,
	})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(result.Candidates, func(c catalog.ModelCandidate) bool { return c.Upstream.ID != config.UpstreamID }), nil
}

var gatewayAlphaSearchCoreRequest = pipeline.Spec{core.InboundHTTPHeaders.Required(), core.Payload.Required()}
var alphaSearchPassthroughResponse = common.GatewayCoreResponse.With(core.DialStartedAt.Optional())

var PrepareAlphaSearchPassthroughStage = pipeline.MustStep(pipeline.StepDef{
	Name:         "gateway:alpha-search:prepare-passthrough",
	Request:      pipeline.Edge{Needs: gatewayAlphaSearchCoreRequest, Provides: gatewayAlphaSearchCoreRequest.With(common.Candidates.Required())},
	ShortCircuit: common.GatewayCoreResponse,
	Execute: func(ctx context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
		services := pipeline.ServicesOf[*common.GatewayServices](scope)
		config, err := services.LocalWebSearch.LoadConfig(ctx)
		if err != nil {
			return pipeline.Record{}, err
		}
		candidates, err := resolvePassthroughCandidates(ctx, config.PassthroughOpenAISearch, services)
		if err != nil {
			return pipeline.Record{}, err
		}
		if len(candidates) == 0 {
			if d := services.Dump; d != nil {
				d.Error("gateway")
			}
			return pipeline.NewRecord(core.Response.Of(common.LocalAPIError(404, "Search model not found.", nil))), nil
		}
		headers := core.InboundHTTPHeaders.Get(req).Filter(func(h pipeline.Header) bool { return strings.EqualFold(h.Name, "x-codex-turn-metadata") })
		payload := core.ObjectPayload.Get(req).ShallowCopy()
		payload.Delete("model")
		return scope.Next(req.With(core.InboundHTTPHeaders.Of(headers), core.Payload.Of(payload), common.Candidates.Of(candidates))).Wait()
	},
})

var passthroughDef = pipeline.PipelineDef{
	Name:    "gateway:alpha-search:passthrough",
	Spaces:  []*pipeline.Space{common.GatewaySpace, core.UpstreamSpace, core.AlphaSearch.Space()},
	Request: gatewayAlphaSearchCoreRequest, Response: alphaSearchPassthroughResponse,
	Stages: []pipeline.Stage{PrepareAlphaSearchPassthroughStage, common.RunFailoverStage,
		common.NewRetainAttemptStage(core.AlphaSearch), common.NewDispatchUpstreamStage(core.AlphaSearch, common.DispatchUpstreamOptions{UnsupportedUpstreamError: common.OpenAIUnsupportedUpstreamError(core.AlphaSearch)})},
}

var AlphaSearchSubRequestPipeline = pipeline.MustCompose(passthroughDef)

func alphaSearchLocalBranch(execute *pipeline.Terminal) *pipeline.Pipeline {
	return pipeline.MustCompose(pipeline.PipelineDef{
		Name: "gateway:alpha-search:local", Spaces: []*pipeline.Space{common.GatewaySpace, core.UpstreamSpace, core.AlphaSearch.Space()},
		Request: pipeline.Spec{core.Payload.Required()}, Response: common.GatewayCoreResponse,
		Stages: []pipeline.Stage{execute},
	})
}

var RouteAlphaSearchStage = pipeline.MustBranch(pipeline.BranchDef{
	Name: "gateway:alpha-search:route-search", Request: gatewayAlphaSearchCoreRequest,
	Edges: []pipeline.BranchEdge{
		{Name: "passthrough", Response: pipeline.Edge{Needs: alphaSearchPassthroughResponse, Consumes: pipeline.Keys{core.DialStartedAt}}},
		{Name: "local", Request: pipeline.Edge{Consumes: pipeline.Keys{core.InboundHTTPHeaders}}},
	},
	Execute: func(ctx context.Context, req pipeline.Record, scope *pipeline.BranchScope) (pipeline.Record, error) {
		config, err := pipeline.ServicesOf[*common.GatewayServices](scope).LocalWebSearch.LoadConfig(ctx)
		if err != nil {
			return pipeline.Record{}, err
		}
		if !config.PassthroughOpenAISearch.Enabled {
			return scope.To("local", req.Without(core.InboundHTTPHeaders)).Wait()
		}
		res, err := scope.To("passthrough", req).Wait()
		return res.Without(core.DialStartedAt), err
	},
})

func newRoute(execute *pipeline.Terminal) common.GatewayHTTPRoute {
	build := func(a common.RoutePluginAnchors) *pipeline.Pipeline {
		next := passthroughDef
		next.Stages = a.Routing(next.Stages)
		return a.ComposeHTTP(pipeline.PipelineDef{
			Name: "gateway:alpha-search", Spaces: []*pipeline.Space{common.GatewaySpace, core.UpstreamSpace, core.AlphaSearch.Space()},
			Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse,
			Stages: a.HTTP([]pipeline.Stage{ParseAlphaSearchHTTPStage, common.EncodeHTTPStage,
				common.NewEncodeProtocolResponseStage(common.EncodeProtocolResponseOptions[any]{
					Name: "gateway:alpha-search:encode-protocol-response", WrapNonJSON: common.WrapNonJSONAPIError,
					EncodeScalar: func(v any) (protocol.BufferedHTTPBody, error) { return v.(protocol.BufferedHTTPBody), nil },
				}),
				RouteAlphaSearchStage.MustBind(pipeline.Targets{{Key: "passthrough", Pipeline: pipeline.MustCompose(next)}, {Key: "local", Pipeline: alphaSearchLocalBranch(execute)}}),
			}),
		})
	}
	route := common.DefineHTTPRoute(build(common.RoutePluginAnchors{}), common.RenderOpenAIHostError)
	route.WithStages = build
	return route
}

var AlphaSearchRoute = newRoute(ExecuteLocalAlphaSearchStage)
