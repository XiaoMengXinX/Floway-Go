package rerank

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/rerank"
	translate "github.com/XiaoMengXinX/Floway-Go/internal/translate/rerank"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	upstream "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var rerankRenderedSpace = pipeline.DefineSpace()

var (
	CohereV1RerankRoute = createRerankRoute(wire.CohereV1)
	CohereV2RerankRoute = createRerankRoute(wire.CohereV2)
	JinaV1RerankRoute   = createRerankRoute(wire.JinaV1)
	VoyageV1RerankRoute = createRerankRoute(wire.VoyageV1)
)

func prefix(source wire.Protocol) string { return "gateway:rerank:" + string(source) }

func createRerankRoute(source wire.Protocol) common.GatewayHTTPRoute {
	return common.DefineHTTPRoute(pipeline.MustCompose(pipeline.PipelineDef{
		Name:    prefix(source),
		Spaces:  []*pipeline.Space{common.GatewaySpace, core.UpstreamSpace, rerankRenderedSpace},
		Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse,
		Stages: []pipeline.Stage{
			CreateParseRerankHTTPStage(source), common.EncodeHTTPStage,
			common.NewEncodeProtocolResponseStage(common.EncodeProtocolResponseOptions[any]{
				Name: prefix(source) + ":encode-protocol-response", WrapNonJSON: RerankWrapNonJSONError(source),
			}),
			common.NewResolveCandidatesStage(common.ResolveCandidatesOptions{
				Kind: upstream.Rerank,
				Supports: func(c catalog.ModelCandidate) bool {
					endpoints, _ := c.Model.Object("endpoints")
					return endpoints.Has("rerank") && c.Model.Has("rerankTarget")
				},
				MissingModelError: func(id string) core.OperationResult {
					return RerankGatewayError(source, 404, "Model "+id+" is not available on any configured upstream.")
				},
				UnsupportedModelError: func(id string) core.OperationResult {
					return RerankGatewayError(source, 400, "Model "+id+" does not support rerank.")
				},
			}),
			CreateFilterRerankCandidatesStage(source), common.RunFailoverStage,
			CreateTranslateRerankStage(source, createRerankTarget(source)),
		},
	}), RenderRerankHostError(source))
}

func createRerankTarget(source wire.Protocol) *pipeline.Pipeline {
	return pipeline.MustCompose(pipeline.PipelineDef{
		Name:    prefix(source) + ":target",
		Spaces:  []*pipeline.Space{common.GatewaySpace, core.UpstreamSpace, core.Rerank.Space()},
		Request: common.GatewayTargetRequest, Response: common.GatewayCoreResponse,
		Stages: []pipeline.Stage{
			common.NewRecordMeteringStage(core.Rerank, common.RecordMeteringOptions{Operation: "rerank", Usage: common.MeteringUsageOptions{ExtractFromResult: extractUsage}}),
			common.NewDispatchUpstreamStage(core.Rerank, common.DispatchUpstreamOptions{UnsupportedUpstreamError: RerankUnsupportedUpstreamError(source)}),
		},
	})
}

func extractUsage(result any, ctx common.MeteringUsageContext) ([]common.UsageEntry, error) {
	response := result.(*translate.Response)
	measurement := shared.RequestOnlyUsageMeasurement()
	for _, metric := range []struct {
		key   string
		value *float64
	}{{"rerank_searches", response.SearchUnits}, {"input_tokens", response.TotalTokens}} {
		if metric.value == nil {
			continue
		}
		quantity, err := pricing.ParseDecimalString(jsonx.FormatFloat(*metric.value), metric.key)
		if err != nil {
			return nil, err
		}
		measurement.Quantities.Set(metric.key, quantity)
	}
	return []common.UsageEntry{{Identity: ctx.Identity, UsageMeasurement: measurement}}, nil
}

func parseRequest(source wire.Protocol, req pipeline.Record) (string, *translate.Request, error) {
	body := common.InboundHTTPBody.Get(req)

	if body.Kind != protocol.BodyJSON {
		return "", nil, errors.New("Rerank request body must be valid JSON")
	}
	return translate.ParseRequest(source, body.Value)
}

func CreateParseRerankHTTPStage(source wire.Protocol) *pipeline.Step {
	return pipeline.MustStep(pipeline.StepDef{
		Name: prefix(source) + ":parse-http",
		Request: pipeline.Edge{
			Needs:    pipeline.Spec{common.InboundHTTPURL.Required(), common.InboundHTTPMethod.Required(), common.InboundHTTPBody.Required()},
			Consumes: pipeline.Keys{common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody},
			Provides: pipeline.Spec{common.ModelID.Required(), core.Payload.Required()},
		},
		ShortCircuit: common.InboundHTTPResponse,
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			id, payload, err := parseRequest(source, req)
			if err != nil {
				if d := pipeline.ServicesOf[*common.GatewayServices](scope).Dump; d != nil {
					d.Error("gateway")
				}
				return common.JSONErrorHTTPResponse(400, RerankProtocolErrorBody(source, err.Error(), nil), nil), nil
			}
			next := req.Without(common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody)
			return scope.Next(next.With(common.ModelID.Of(id), core.Payload.Of(payload))).Wait()
		},
	})
}

func CreateFilterRerankCandidatesStage(source wire.Protocol) *pipeline.Step {
	return pipeline.MustStep(pipeline.StepDef{
		Name:         prefix(source) + ":filter-candidates",
		Request:      pipeline.Edge{Needs: pipeline.Spec{common.Candidates.Required(), core.Payload.Required()}, Provides: pipeline.Spec{common.Candidates.Required()}},
		ShortCircuit: common.GatewayCoreResponse,
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			candidates := common.Candidates.Get(req)
			payload := core.Payload.Get(req).(*translate.Request)
			var viable []catalog.ModelCandidate
			var reasons []string
			for _, c := range candidates {
				target, err := upstream.RequireRerankTarget(c.Model)
				if err != nil {
					return pipeline.Record{}, err
				}
				reason := translate.Incompatibility(target.Protocol, payload)
				if reason == "" {
					viable = append(viable, c)
				} else if !slices.Contains(reasons, reason) {
					reasons = append(reasons, reason)
				}
			}
			if len(viable) > 0 {
				return scope.Next(req.With(common.Candidates.Of(viable))).Wait()
			}
			if d := pipeline.ServicesOf[*common.GatewayServices](scope).Dump; d != nil {
				d.Error("gateway")
			}
			id, _ := candidates[0].Model.String("id")
			msg := "Model " + id + " does not support this rerank request: " + strings.Join(reasons, "; ") + "."
			return pipeline.NewRecord(core.Response.Of(RerankGatewayError(source, 400, msg))), nil
		},
	})
}

func CreateTranslateRerankStage(source wire.Protocol, target *pipeline.Pipeline) *pipeline.BoundBranch {
	return pipeline.MustBranch(pipeline.BranchDef{
		Name: prefix(source) + ":translate-response", Request: common.GatewayTargetRequest,
		Edges: []pipeline.BranchEdge{{Name: "target", Response: pipeline.Edge{Needs: common.GatewayCoreResponse, Provides: common.GatewayCoreResponse}}},
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.BranchScope) (pipeline.Record, error) {
			dest, err := upstream.RequireRerankTarget(core.RequestModel.Get(req))
			if err != nil {
				return pipeline.Record{}, err
			}
			res, err := scope.To("target", req).Wait()
			if err != nil {
				return pipeline.Record{}, err
			}
			result := core.Response.Get(res)
			if !result.OK() {
				return res, nil
			}
			head := result.Value.Head
			canonical := result.Value.Body.(*translate.Response)
			body := canonical.Raw
			if dest.Protocol != source {
				body, err = translate.RenderResponse(source, dest.Protocol, canonical, core.Payload.Get(req).(*translate.Request))
				if err != nil {
					failure := &core.ContractError{Message: err.Error(), Status: head.Status, Headers: head.Headers, Cause: err}
					if mime, ok, err := head.Headers.Get("content-type"); err != nil {
						return pipeline.Record{}, err
					} else if ok {
						failure.ContentType = &mime
					}
					return pipeline.Record{}, failure
				}
			}
			return res.With(core.Response.Of(core.OperationOK(head, body))), nil
		},
	}).MustBind(pipeline.Targets{{Key: "target", Pipeline: target}})
}
