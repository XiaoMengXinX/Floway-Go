package decision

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
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
	translate "github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	upstream "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var decisionRenderedSpace = pipeline.DefineSpace()

var (
	TypesafeSystemOneRoute = createDecisionRoute(wire.TypesafeSystemOne)
	OpenAIDecisionsRoute   = createDecisionRoute(wire.OpenAIDecisions)
	GeminiDecisionsRoute   = createDecisionRoute(wire.GeminiDecisions)
)

func prefix(source wire.Protocol) string { return "gateway:decision:" + string(source) }

func createDecisionRoute(source wire.Protocol) common.GatewayHTTPRoute {
	return common.DefineRoutedHTTP(pipeline.PipelineDef{
		Name:    prefix(source),
		Spaces:  []*pipeline.Space{common.GatewaySpace, core.UpstreamSpace, decisionRenderedSpace},
		Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse,
		Stages: []pipeline.Stage{
			CreateParseDecisionHTTPStage(source), common.EncodeHTTPStage,
			common.NewEncodeProtocolResponseStage(common.EncodeProtocolResponseOptions[any]{
				Name: prefix(source) + ":encode-protocol-response", WrapNonJSON: DecisionWrapNonJSONError(source),
			}),
			resolveDecisionCandidates(source), CreateFilterDecisionCandidatesStage(source), common.RunFailoverStage,
			CreateTranslateDecisionStage(source, createDecisionTarget(source)),
		},
	}, RenderDecisionHostError(source))
}

func createDecisionTarget(source wire.Protocol) *pipeline.Pipeline {
	return pipeline.MustCompose(pipeline.PipelineDef{
		Name:    prefix(source) + ":target",
		Spaces:  []*pipeline.Space{common.GatewaySpace, core.UpstreamSpace, core.Decision.Space()},
		Request: common.GatewayTargetRequest, Response: common.GatewayCoreResponse,
		Stages: []pipeline.Stage{
			common.NewRetainAttemptStage(core.Decision), common.NewRecordMeteringStage(core.Decision, common.RecordMeteringOptions{Operation: "decision", Usage: common.MeteringUsageOptions{ExtractFromResult: extractUsage}}),
			common.NewDispatchUpstreamStage(core.Decision, common.DispatchUpstreamOptions{UnsupportedUpstreamError: DecisionUnsupportedUpstreamError(source)}),
		},
	})
}

func decisionTokenUsage(usage translate.Usage) (*jsonx.Object, error) {
	if usage.InputTokens == nil {
		return nil, nil
	}
	count := func(n *float64) jsonx.Value {
		if n == nil {
			return jsonx.Undefined
		}
		return jsonx.Float(*n)
	}
	split, err := protocol.SplitInclusiveInputTokens(count(usage.InputTokens), count(usage.CachedTokens), count(usage.CacheWriteTokens))
	if err != nil {
		return nil, err
	}
	return shared.TokenUsage(jsonx.NewObject(jsonx.M("input", jsonx.Float(split.Input)), jsonx.M("input_cache_read", jsonx.Int(split.CacheRead)), jsonx.M("input_cache_write", jsonx.Int(split.CacheWrite)))), nil
}

func extractUsage(result any, ctx common.MeteringUsageContext) ([]common.UsageEntry, error) {
	usage, err := decisionTokenUsage(result.(*translate.Response).Usage)
	if err != nil {
		return nil, err
	}
	entry, err := common.UsageEntryFromTokenUsage(ctx.Identity, usage)
	return []common.UsageEntry{entry}, err
}

func parseRequest(ctx context.Context, source wire.Protocol, req pipeline.Record, store jsonx.BlobStore) (string, *translate.Request, error) {
	body := common.InboundHTTPBody.Get(req)
	mime, _, err := core.InboundHTTPHeaders.Get(req).Get("content-type")
	if err != nil {
		return "", nil, err
	}
	if source == wire.TypesafeSystemOne && protocol.IsMultipartFormDataMediaType(mime) {
		if body.Kind != common.BodyMultipart {
			return "", nil, errors.New("System One multipart/form-data request body is malformed")
		}
		return translate.ParseSystemOneMultipartRequestWithStore(ctx, body.Parts, store)
	}
	if body.Kind != common.BodyJSON {
		return "", nil, errors.New("Decision request body must be valid JSON")
	}
	return translate.ParseRequest(source, body.Value)
}

func CreateParseDecisionHTTPStage(source wire.Protocol) *pipeline.Step {
	return pipeline.MustStep(pipeline.StepDef{
		Name: prefix(source) + ":parse-http",
		Request: pipeline.Edge{
			Needs:    common.InboundHTTPRequest,
			Consumes: pipeline.Keys{common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody},
			Provides: pipeline.Spec{common.ModelID.Required(), core.Payload.Required()},
		},
		ShortCircuit: common.InboundHTTPResponse,
		Execute: func(ctx context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			services := pipeline.ServicesOf[*common.GatewayServices](scope)
			id, payload, err := parseRequest(ctx, source, req, services.FileStore)
			if err != nil {
				if errors.As(err, new(*jsonx.LazyTextBlobError)) {
					return pipeline.Record{}, err
				}
				if d := services.Dump; d != nil {
					d.Error("gateway")
				}
				return common.JSONErrorHTTPResponse(400, DecisionErrorBody(source, 400, err.Error(), nil), nil), nil
			}
			next := req.Without(common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody)
			return scope.Next(next.With(common.ModelID.Of(id), core.Payload.Of(payload))).Wait()
		},
	})
}

func CreateFilterDecisionCandidatesStage(source wire.Protocol) *pipeline.Step {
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
				target, err := upstream.RequireDecisionTarget(c.Model)
				if err != nil {
					return pipeline.Record{}, err
				}
				reason, err := translate.Incompatibility(target.Protocol, payload)
				if err != nil {
					return pipeline.Record{}, err
				}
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
			msg := "Model " + id + " does not support this decision request: " + strings.Join(reasons, "; ") + "."
			return pipeline.NewRecord(core.Response.Of(DecisionGatewayError(source, 400, msg, nil))), nil
		},
	})
}

func CreateTranslateDecisionStage(source wire.Protocol, target *pipeline.Pipeline) *pipeline.BoundBranch {
	return pipeline.MustBranch(pipeline.BranchDef{
		Name: prefix(source) + ":translate-response", Request: common.GatewayTargetRequest,
		Edges: []pipeline.BranchEdge{{Name: "target", Response: pipeline.Edge{Needs: common.GatewayCoreResponse, Provides: common.GatewayCoreResponse}}},
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.BranchScope) (pipeline.Record, error) {
			dest, err := upstream.RequireDecisionTarget(core.RequestModel.Get(req))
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
				if block := canonical.Blocked; block != nil {
					reason := block.Reason
					if block.Message != nil {
						reason += ": " + *block.Message
					}
					failure := DecisionGatewayError(source, 400, "The upstream blocked the prompt under its input policy ("+reason+").", nil)
					return res.With(core.Response.Of(failure)), nil
				}
				body, err = translate.RenderResponse(source, canonical)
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

func resolveDecisionCandidates(source wire.Protocol) *pipeline.Step {
	return common.NewResolveCandidatesStage(common.ResolveCandidatesOptions{
		Kind: upstream.Decision,
		Supports: func(c catalog.ModelCandidate) bool {
			endpoints, _ := c.Model.Object("endpoints")
			return endpoints.Has("decision") && c.Model.Has("decisionTarget")
		},
		MissingModelError: func(id string) core.OperationResult {
			return DecisionGatewayError(source, 404, "Model "+id+" is not available on any configured upstream.", nil)
		},
		UnsupportedModelError: func(id string) core.OperationResult {
			return DecisionGatewayError(source, 400, "Model "+id+" does not support decision.", nil)
		},
	})
}

func NewSubRequest() *pipeline.Pipeline {
	const source = wire.OpenAIDecisions
	return pipeline.MustCompose(pipeline.PipelineDef{
		Name:    "gateway:decision:sub-request",
		Spaces:  []*pipeline.Space{common.GatewaySpace, core.UpstreamSpace, core.Decision.Space()},
		Request: common.GatewayCoreRequest, Response: common.GatewayCoreResponse,
		Stages: []pipeline.Stage{resolveDecisionCandidates(source), CreateFilterDecisionCandidatesStage(source), common.RunFailoverStage, createDecisionTarget(source)},
	})
}
