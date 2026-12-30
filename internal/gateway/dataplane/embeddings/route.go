package embeddings

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	upstream "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var ParseOpenAIEmbeddingsHTTPStage = pipeline.MustStep(pipeline.StepDef{
	Name: "gateway:openai-embeddings:parse-http",
	Request: pipeline.Edge{
		Needs:    pipeline.Spec{common.InboundHTTPURL.Required(), common.InboundHTTPMethod.Required(), common.InboundHTTPBody.Required()},
		Consumes: pipeline.Keys{common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody},
		Provides: pipeline.Spec{common.ModelID.Required(), core.Payload.Required()},
	},
	ShortCircuit: common.InboundHTTPResponse,
	Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
		body := common.InboundHTTPBody.Get(req)
		o, _ := body.Value.(*jsonx.Object)
		id, _ := o.String("model")
		var message string
		switch {
		case body.Kind != common.BodyJSON:
			message = "OpenAI Embeddings request body must be valid JSON."
		case o == nil:
			message = "OpenAI Embeddings request body must be an object."
		case id == "":
			message = "OpenAI Embeddings request body must include a model string."
		}
		if message != "" {
			if d := pipeline.ServicesOf[*common.GatewayServices](scope).Dump; d != nil {
				d.Error("gateway")
			}
			return common.JSONErrorHTTPResponse(400, protocol.OpenAIErrorBody(message, protocol.OpenAIInvalidRequestError, nil), nil), nil
		}
		payload := o.ShallowCopy()
		payload.Delete("model")
		next := req.Without(common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody)
		return scope.Next(next.With(common.ModelID.Of(id), core.Payload.Of(payload))).Wait()
	},
})

func tokenUsageFromOpenAIEmbeddingsBody(body *jsonx.Object) *jsonx.Object {
	usage, _ := body.Object("usage")
	input, ok := jsonx.ReadFinite(usage.Field("prompt_tokens"))
	if !ok {
		return nil
	}
	return shared.TokenUsage(jsonx.NewObject(jsonx.M("input", jsonx.Float(input))))
}

var encodeOpenAIEmbeddingsResponseStage = common.NewEncodeProtocolResponseStage(common.EncodeProtocolResponseOptions[any]{
	Name: "gateway:openai-embeddings:encode-protocol-response", WrapNonJSON: common.WrapNonJSONAPIError,
})

var OpenAIEmbeddingsRoute = common.DefineHTTPRoute(pipeline.MustCompose(pipeline.PipelineDef{
	Name:    "gateway:openai-embeddings",
	Spaces:  []*pipeline.Space{common.GatewaySpace, core.UpstreamSpace, core.OpenAIEmbeddings.Space()},
	Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse,
	Stages: []pipeline.Stage{
		ParseOpenAIEmbeddingsHTTPStage, common.EncodeHTTPStage, encodeOpenAIEmbeddingsResponseStage,
		common.NewResolveCandidatesStage(common.ResolveCandidatesOptions{
			Kind: upstream.Embedding,
			Supports: func(c catalog.ModelCandidate) bool {
				endpoints, _ := c.Model.Object("endpoints")
				return endpoints.Has("openaiEmbeddings")
			},
			MissingModelError: func(id string) core.OperationResult {
				return common.LocalAPIError(404, "Model "+id+" is not available on any configured upstream.", nil)
			},
			UnsupportedModelError: func(id string) core.OperationResult {
				return common.LocalAPIError(400, "Model "+id+" does not support the /embeddings endpoint.", nil)
			},
		}),
		common.RunFailoverStage,
		common.NewRetainAttemptStage(core.OpenAIEmbeddings), common.NewRecordMeteringStage(core.OpenAIEmbeddings, common.RecordMeteringOptions{
			Operation: "embeddings",
			Usage: common.MeteringUsageOptions{ExtractFromResult: func(result any, ctx common.MeteringUsageContext) ([]common.UsageEntry, error) {
				entry, err := common.UsageEntryFromTokenUsage(ctx.Identity, tokenUsageFromOpenAIEmbeddingsBody(result.(*jsonx.Object)))
				return []common.UsageEntry{entry}, err
			}},
		}),
		common.NewDispatchUpstreamStage(core.OpenAIEmbeddings, common.DispatchUpstreamOptions{UnsupportedUpstreamError: common.OpenAIUnsupportedUpstreamError(core.OpenAIEmbeddings)}),
	},
}), common.RenderOpenAIHostError)
