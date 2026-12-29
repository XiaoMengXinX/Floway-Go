package common

import (
	"context"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func stageName(value any, defaultName string) string {
	if value == nil {
		return defaultName
	}
	return value.(string)
}

type ResolveCandidatesOptions struct {
	Name                                     any // Optional string. nil selects the default stage name.
	Kind                                     shared.ModelKind
	Supports                                 func(catalog.ModelCandidate) bool
	MissingModelError, UnsupportedModelError func(string) core.OperationResult
}

func NewResolveCandidatesStage(options ResolveCandidatesOptions) *pipeline.Step {
	name := stageName(options.Name, "gateway:resolve-candidates")
	return pipeline.MustStep(pipeline.StepDef{
		Name:         name,
		Request:      pipeline.Edge{Needs: pipeline.Spec{ModelID.Required()}, Consumes: pipeline.Keys{ModelID}, Provides: pipeline.Spec{Candidates.Required()}},
		ShortCircuit: GatewayCoreResponse,
		Execute: func(ctx context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			model := ModelID.Get(req)
			s := pipeline.ServicesOf[*GatewayServices](scope)
			if s.Dump != nil {
				s.Dump.RequestedModel(model)
			}
			auth := s.Auth
			result, err := catalog.NewReader(s.GatewayRepo).EnumerateModelCandidates(ctx, catalog.CandidateInput{
				Subject:            catalog.Subject{ID: auth.User.ID, IsAdmin: auth.User.IsAdmin},
				UpstreamIDs:        auth.UpstreamIDs,
				RandomizeUpstreams: auth.ClientSettings.RandomizeUpstreams.Value,
				Model:              model,
				Kind:               options.Kind,
			})
			if err != nil {
				return pipeline.Record{}, err
			}
			viable := result.Candidates
			if options.Supports != nil {
				viable = slices.DeleteFunc(viable, func(c catalog.ModelCandidate) bool { return !options.Supports(c) })
			}
			if len(viable) == 0 {
				if s.Dump != nil {
					s.Dump.Error("gateway")
				}
				render := options.MissingModelError
				if result.SawModel {
					render = options.UnsupportedModelError
				}
				return pipeline.NewRecord(core.Response.Of(render(model))), nil
			}
			return scope.Next(req.Without(ModelID).With(Candidates.Of(viable))).Wait()
		},
	})
}
