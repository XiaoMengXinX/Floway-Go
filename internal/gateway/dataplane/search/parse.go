package search

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaialphasearch"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func optional(key string, schema zodx.Schema) zodx.Field {
	return zodx.F(key, zodx.ExactOptional(schema))
}

var domainListSchema = zodx.Array(zodx.String())
var nonNegativeSafeJSONIntegerSchema = zodx.Custom(func(value jsonx.Value) bool {
	n, ok := jsonx.ReadSafeInteger(value)
	return ok && n >= 0
}, "Expected a non-negative safe integer")

var searchSettingsSchema = zodx.LooseObject(
	optional("filters", zodx.LooseObject(optional("allowed_domains", domainListSchema), optional("blocked_domains", domainListSchema))),
	optional("user_location", zodx.LooseObject(
		optional("type", zodx.Literal("approximate")),
		optional("city", zodx.String()), optional("region", zodx.String()),
		optional("country", zodx.String()), optional("timezone", zodx.String()),
	)),
	optional("search_context_size", zodx.Enum(openaialphasearch.ContextSizes...)),
	optional("image_settings", zodx.LooseObject(optional("max_results", nonNegativeSafeJSONIntegerSchema), optional("caption", zodx.Boolean()))),
	optional("allowed_callers", zodx.Array(zodx.Enum("direct", "shell", "code_interpreter"))),
	optional("external_web_access", zodx.Union(zodx.Boolean(), zodx.Enum("cached", "indexed", "live"))),
)

var alphaSearchRequestSchema = zodx.LooseObject(
	optional("id", zodx.String()), optional("commands", zodx.LooseObject()), optional("settings", searchSettingsSchema),
)

var ParseAlphaSearchHTTPStage = pipeline.MustStep(pipeline.StepDef{
	Name: "gateway:alpha-search:parse-http",
	Request: pipeline.Edge{
		Needs:    pipeline.Spec{common.InboundHTTPURL.Required(), common.InboundHTTPMethod.Required(), common.InboundHTTPBody.Required()},
		Consumes: pipeline.Keys{common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody},
		Provides: pipeline.Spec{core.Payload.Required()},
	},
	ShortCircuit: common.InboundHTTPResponse,
	Execute: func(ctx context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
		body := common.InboundHTTPBody.Get(req)
		message := "Malformed JSON in request body"
		if body.Kind == protocol.BodyJSON {
			payload, err := zodx.Parse(ctx, alphaSearchRequestSchema, body.Value)
			if err == nil {
				next := req.Without(common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody)
				return scope.Next(next.With(core.Payload.Of(payload))).Wait()
			}
			message = "Invalid input"
			if e, ok := err.(*zodx.Error); ok && len(e.Issues) > 0 {
				message = e.FirstMessage()
			}
		}
		if d := pipeline.ServicesOf[*common.GatewayServices](scope).Dump; d != nil {
			d.Error("gateway")
		}
		return common.JSONErrorHTTPResponse(400, protocol.OpenAIErrorBody(message, protocol.OpenAIInvalidRequestError, nil), nil), nil
	},
})
