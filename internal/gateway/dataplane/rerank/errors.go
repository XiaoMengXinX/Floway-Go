package rerank

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/rerank"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func RerankProtocolErrorBody(source wire.Protocol, message string, extra *jsonx.Object) *jsonx.Object {
	var field string
	switch source {
	case wire.CohereV1, wire.CohereV2:
		field = "message"
	case wire.JinaV1, wire.VoyageV1:
		field = "detail"
	default:
		panic(fmt.Errorf("Unhandled rerank protocol: %s", source))
	}
	body := jsonx.NewObject(jsonx.M(field, message))
	if extra != nil {
		body.Set("provider_specific_fields", extra)
	}
	return body
}

func RerankGatewayError(source wire.Protocol, status int, message string) core.OperationResult {
	return common.ProtocolError(status, RerankProtocolErrorBody(source, message, nil), nil)
}

func RerankUnsupportedUpstreamError(source wire.Protocol) func(string) core.OperationResult {
	return func(kind string) core.OperationResult {
		return RerankGatewayError(source, 400, fmt.Sprintf("Upstream kind '%s' does not support operation 'rerank'.", kind))
	}
}

func RerankWrapNonJSONError(source wire.Protocol) func(string, int) *jsonx.Object {
	return func(text string, status int) *jsonx.Object {
		if jsonx.Trim(text) == "" {
			text = fmt.Sprintf("Upstream returned HTTP %d", status)
		}
		return RerankProtocolErrorBody(source, text, nil)
	}
}

func rerankInternalErrorBody(source wire.Protocol, value any) *jsonx.Object {
	debug := shared.ToInternalDebugError(value)
	message, _ := debug.String("message")
	debug.Delete("message")
	return RerankProtocolErrorBody(source, message, debug)
}

func RenderRerankHostError(source wire.Protocol) common.HostErrorRenderer {
	return func(e common.HostError) pipeline.Record {
		if v := e.Gateway; v != nil {
			return common.JSONErrorHTTPResponse(v.Head.Status, RerankProtocolErrorBody(source, *v.GatewayError, nil), v.Head.Headers)
		}
		if f := e.Failure; f != nil {
			return common.JSONErrorHTTPResponse(f.Status, RerankProtocolErrorBody(source, f.Message, nil), nil)
		}
		return common.JSONErrorHTTPResponse(common.PanicHTTPStatus(e.Error), rerankInternalErrorBody(source, e.Error), nil)
	}
}
