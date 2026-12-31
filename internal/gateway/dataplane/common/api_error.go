package common

import (
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func errorBody(payload *jsonx.Object) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("error", payload))
}

func OpenAIInternalErrorPayload(value any) *jsonx.Object {
	d := shared.ToInternalDebugError(value)
	return errorBody(jsonx.NewObject(jsonx.M("type", d.Field("type")), jsonx.M("message", d.Field("message")), jsonx.M("provider_specific_fields", shared.InternalDebugErrorFields(d))))
}

func RenderOpenAIHostError(e HostError) pipeline.Record {
	if v := e.Gateway; v != nil {
		return JSONErrorHTTPResponse(v.Head.Status, protocol.OpenAIErrorBody(*v.GatewayError, "api_error", nil), v.Head.Headers)
	}
	if f := e.Failure; f != nil {
		body := protocol.OpenAIErrorBody(f.Message, "authentication_error", jsonx.NewObject(jsonx.M("code", f.Reason)))
		return JSONErrorHTTPResponse(f.Status, body, nil)
	}
	return JSONErrorHTTPResponse(PanicHTTPStatus(e.Error), OpenAIInternalErrorPayload(e.Error), nil)
}

func LocalAPIError(status int, message string, extra *jsonx.Object) core.OperationResult {
	return ProtocolError(status, protocol.OpenAIErrorBody(message, protocol.OpenAIInvalidRequestError, extra), nil)
}

func OpenAIUnsupportedUpstreamError(op core.ProtocolOp) func(string) core.OperationResult {
	return func(kind string) core.OperationResult {
		return LocalAPIError(400, fmt.Sprintf("Upstream kind '%s' does not support operation '%s'.", kind, op), jsonx.NewObject(jsonx.M("code", "model_not_supported")))
	}
}

func WrapNonJSONAPIError(text string, status int) *jsonx.Object {
	message := jsonx.Trim(text)
	if message == "" {
		message = fmt.Sprintf("Upstream returned HTTP %d", status)
	}
	return protocol.OpenAIErrorBody(message, "api_error", nil)
}

func dumpEvent(event *jsonx.Object) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("type", "event"), jsonx.M("event", event))
}

func EncodeOpenAISSEFailure(value any, dump *dump.DumpAccumulator) protocol.SSEFrame {
	payload := OpenAIInternalErrorPayload(value)
	if dump != nil {
		dump.Frame(dumpEvent(payload))
	}
	return protocol.NewSSEFrame(protocol.JSONText(payload))
}

func OperationErrorToOpenAIErrorEvent(e *core.OperationError) *jsonx.Object {
	res, err := RenderOperationErrorResponse(e, WrapNonJSONAPIError)
	if err != nil {
		panic(err)
	}
	if obj, ok := res.Body.Value.(*jsonx.Object); ok && jsonx.IsObject(obj.Field("error")) {
		return obj
	}
	return WrapNonJSONAPIError(BufferedBodyText(res.Body), res.Head.Status)
}

var openAIErrorHTTPStatus = map[string]int{
	"invalid_request_error": 400, "invalid_prompt": 400, "content_policy_violation": 400, "moderation_blocked": 400,
	"authentication_error": 401, "invalid_api_key": 401, "permission_error": 403, "not_found_error": 404, "conflict_error": 409,
	"unprocessable_entity_error": 422, "rate_limit_error": 429, "rate_limit_exceeded": 429, "insufficient_quota": 429,
	"server_error": 500, "internal_error": 500, "api_error": 500, "bad_gateway": 502, "overloaded_error": 503,
}

func OpenAIErrorHTTPStatus(payload *jsonx.Object) int {
	details, _ := payload.Object("provider_specific_fields")
	if code, ok := jsonx.ReadSafeInteger(details.Field("code")); ok && code >= 400 && code <= 599 {
		return int(code)
	}
	for _, v := range []jsonx.Value{payload.Field("code"), payload.Field("type"), details.Field("code"), details.Field("type")} {
		if key, ok := v.(string); ok {
			if status, found := openAIErrorHTTPStatus[key]; found {
				return status
			}
		}
	}
	return 502
}

func gatewayErrorStatus(status int) string {
	if name, ok := protocol.GoogleRPCStatusForHTTPStatus(status); ok {
		return name
	}
	return "INTERNAL"
}

func geminiStruct(value jsonx.Value) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("@type", "type.googleapis.com/google.protobuf.Struct"), jsonx.M("value", value))
}

func GeminiRPCErrorPayload(status int, message string, extension jsonx.Value) *jsonx.Object {
	code := protocol.GoogleRPCHTTPStatusCode(jsonx.Int(int64(status)))
	payload := jsonx.NewObject(jsonx.M("code", jsonx.Int(int64(code))), jsonx.M("message", message), jsonx.M("status", gatewayErrorStatus(code)))
	if extension != jsonx.Undefined {
		payload.Set("details", jsonx.NewArray(geminiStruct(extension)))
	}
	return errorBody(payload)
}

func InternalGeminiRPCErrorPayload(status int, debug *jsonx.Object) *jsonx.Object {
	message, _ := debug.String("message")
	body := GeminiRPCErrorPayload(status, message, jsonx.Undefined)
	details := jsonx.NewArray()
	fields := shared.InternalDebugErrorFields(debug)
	if stack, ok := fields.String("stack"); ok {
		entries := jsonx.NewArray()
		for _, s := range strings.Split(stack, "\n") {
			entries.Append(s)
		}
		details.Append(jsonx.NewObject(jsonx.M("@type", "type.googleapis.com/google.rpc.DebugInfo"), jsonx.M("stackEntries", entries)))
		fields.Delete("stack")
	}
	value := jsonx.NewObject(jsonx.M("type", debug.Field("type")))
	value.Assign(fields)
	details.Append(geminiStruct(value))
	payload, _ := body.Object("error")
	payload.Set("details", details)
	return body
}

func RenderGeminiHostError(panicStatus func(any) int) HostErrorRenderer {
	return func(e HostError) pipeline.Record {
		if v := e.Gateway; v != nil {
			body := GeminiRPCErrorPayload(v.Head.Status, *v.GatewayError, jsonx.Undefined)
			if v.Head.Status == 413 {
				payload, _ := body.Object("error")
				payload.Set("status", "INVALID_ARGUMENT")
			}
			return JSONErrorHTTPResponse(v.Head.Status, body, v.Head.Headers)
		}
		var body *jsonx.Object
		if f := e.Failure; f != nil {
			body = GeminiRPCErrorPayload(f.Status, f.Message, jsonx.Undefined)
		} else {
			body = InternalGeminiRPCErrorPayload(panicStatus(e.Error), shared.ToInternalDebugError(e.Error))
		}
		payload, _ := body.Object("error")
		code, _ := jsonx.ReadSafeInteger(payload.Field("code"))
		return JSONErrorHTTPResponse(int(code), body, nil)
	}
}
