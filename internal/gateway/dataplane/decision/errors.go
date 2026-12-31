package decision

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func DecisionErrorBody(source wire.Protocol, status int, message string, extra *jsonx.Object) *jsonx.Object {
	if source == wire.GeminiDecisions {
		var details jsonx.Value = jsonx.Undefined
		if extra != nil {
			details = extra.ShallowCopy()
		}
		return common.GeminiRPCErrorPayload(status, message, details)
	}
	return protocol.OpenAIErrorBody(message, protocol.OpenAIInvalidRequestError, extra)
}

func DecisionGatewayError(source wire.Protocol, status int, message string, extra *jsonx.Object) core.OperationResult {
	return common.ProtocolError(status, DecisionErrorBody(source, status, message, extra), nil)
}

func DecisionUnsupportedUpstreamError(source wire.Protocol) func(string) core.OperationResult {
	return func(kind string) core.OperationResult {
		return DecisionGatewayError(source, 400, fmt.Sprintf("Upstream kind '%s' does not support operation 'decision'.", kind), jsonx.NewObject(jsonx.M("code", "model_not_supported")))
	}
}

func DecisionWrapNonJSONError(source wire.Protocol) func(string, int) *jsonx.Object {
	if source != wire.GeminiDecisions {
		return common.WrapNonJSONAPIError
	}
	return func(text string, status int) *jsonx.Object {
		message := jsonx.Trim(text)
		if message == "" {
			message = fmt.Sprintf("Upstream returned HTTP %d", status)
		}
		return common.GeminiRPCErrorPayload(status, message, jsonx.Undefined)
	}
}

func renderSystemOneHostError(e common.HostError) pipeline.Record {
	if e.Failure != nil || e.Gateway != nil {
		return common.RenderOpenAIHostError(e)
	}
	return common.JSONErrorHTTPResponse(common.PanicHTTPStatus(e.Error), jsonx.NewObject(jsonx.M("error", shared.ToInternalDebugError(e.Error))), nil)
}

func RenderDecisionHostError(source wire.Protocol) common.HostErrorRenderer {
	switch source {
	case wire.TypesafeSystemOne:
		return renderSystemOneHostError
	case wire.OpenAIDecisions:
		return common.RenderOpenAIHostError
	case wire.GeminiDecisions:
		return common.RenderGeminiHostError(common.PanicHTTPStatus)
	default:
		panic(fmt.Errorf("Unhandled decision protocol: %s", source))
	}
}
