package anthropicmessages

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	translation "github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const invalidRequest = "invalid_request_error"

var errorStatuses = map[string]int{
	invalidRequest: 400, "authentication_error": 401, "billing_error": 402, "permission_error": 403, "not_found_error": 404, "conflict_error": 409, "request_too_large": 413, "rate_limit_error": 429, "api_error": 500, "timeout_error": 504, "overloaded_error": 529,
}

func errorStatus(event *j.Object) int {
	if n := errorStatuses[str(child(event, "error"), "type")]; n != 0 {
		return n
	}
	return 502
}

func errorEvent(kind, message string, extra *j.Object) *j.Object {
	e := j.NewObject(j.M("type", kind), j.M("message", message))
	if extra != nil {
		e.Set("provider_specific_fields", extra)
	}
	return j.NewObject(j.M("type", "error"), j.M("error", e))
}

func errorBody(kind, message string, extra *j.Object) *j.Object {
	b := errorEvent(kind, message, extra)
	b.Set("request_id", wire.GenerateID(wire.RequestID))
	return b
}

func gatewayError(status int, kind, message string, extra *j.Object) core.OperationResult {
	return common.ProtocolError(status, errorBody(kind, message, extra), nil)
}

func inputError(e *translation.InputError) core.OperationResult {
	var extra *j.Object
	if e.Param != nil || e.Code != nil {
		extra = j.NewObject()
		if e.Param != nil {
			extra.Set("param", *e.Param)
		}
		if e.Code != nil {
			extra.Set("code", *e.Code)
		}
	}
	return gatewayError(400, invalidRequest, e.Message, extra)
}

func missingModel(id string) core.OperationResult {
	return gatewayError(404, "not_found_error", "Model "+id+" is not available on any configured upstream.", nil)
}

func unsupportedModel(path string) func(string) core.OperationResult {
	return func(id string) core.OperationResult {
		return routingUnavailable("Model " + id + " does not support the " + path + " endpoint.")
	}
}

func routingUnavailable(msg string) core.OperationResult {
	return gatewayError(400, invalidRequest, msg, nil)
}

func internalPayload(debug *j.Object) *j.Object {
	return errorEvent(str(debug, "type"), str(debug, "message"), shared.InternalDebugErrorFields(debug))
}

func wrapNonJSON(text string, status int) *j.Object {
	msg := j.Trim(text)
	if msg == "" {
		msg = fmt.Sprintf("Upstream returned HTTP %d.", status)
	}
	return errorBody("api_error", msg, nil)
}

func renderHostError(e common.HostError) p.Record {
	if v := e.Gateway; v != nil {
		return common.JSONErrorHTTPResponse(v.Head.Status, errorBody("api_error", *v.GatewayError, nil), v.Head.Headers)
	}
	if f := e.Failure; f != nil {
		return common.JSONErrorHTTPResponse(f.Status, errorBody("authentication_error", f.Message, nil), nil)
	}
	return common.JSONErrorHTTPResponse(common.PanicHTTPStatus(e.Error), internalPayload(shared.ToInternalDebugError(e.Error)), nil)
}

func operationErrorEvent(e *core.OperationError) *j.Object {
	r, err := common.RenderOperationErrorResponse(e, wrapNonJSON)
	if err != nil {
		panic(err)
	}
	body := object(r.Body.Value)
	detail := child(body, "error")
	if body.Field("type") == "error" && detail != nil {
		return body
	}
	msg, ok := detail.String("message")
	if !ok {
		msg = common.BufferedBodyText(r.Body)
	}
	return wrapNonJSON(msg, r.Head.Status)
}
