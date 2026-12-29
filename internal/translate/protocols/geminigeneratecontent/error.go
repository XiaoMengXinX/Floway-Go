// Package geminigeneratecontent translates between the Gemini generateContent
// API and the IR.
package geminigeneratecontent

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

// ErrorFromIR returns the client error, inferring the status for stream
// errors that carry no HTTP status.
func ErrorFromIR(payload *jsonx.Object, httpStatus ...int) *jsonx.Object {
	var code int
	contextExceeded := shared.IsContextExceededError(payload)
	if len(httpStatus) == 0 || contextExceeded {
		code = statusOfError(payload, contextExceeded)
	} else {
		code = httpStatus[0]
	}
	status, ok := common.GoogleRPCStatusForHTTPStatus(code)
	if !ok {
		status = "UNKNOWN"
	}
	result := jsonx.NewObject(
		jsonx.M("code", jsonx.Int(int64(code))),
		jsonx.M("status", status),
		jsonx.M("message", payload.Field("message")))
	if details := shared.ErrorDetails(payload, "message"); details != nil {
		result.Set("details", jsonx.NewArray(jsonx.NewObject(
			jsonx.M("@type", "type.googleapis.com/google.protobuf.Struct"), jsonx.M("value", details))))
	}
	return result
}

func statusOfError(payload *jsonx.Object, contextExceeded bool) int {
	code, _ := payload.String("code")
	kind, _ := payload.String("type")
	switch {
	case code == "rate_limit_exceeded" || kind == "rate_limit_error":
		return 429
	case code == "invalid_prompt" || code == "content_policy_violation" || code == "moderation_blocked" ||
		kind == "invalid_request_error" || contextExceeded:
		return 400
	}
	switch kind {
	case "authentication_error":
		return 401
	case "permission_error":
		return 403
	case "not_found_error":
		return 404
	case "overloaded_error":
		return 503
	}
	return 500
}

// ReadErrorBody converts the body of an upstream's error response to an IR
// error. ok is false if it does not have a message.
func ReadErrorBody(body jsonx.Value) (payload *jsonx.Object, ok bool) {
	if array, isArray := body.(*jsonx.Array); isArray && array.Len() == 1 {
		body = array.At(0)
	}
	object, isObject := body.(*jsonx.Object)
	if !isObject {
		return nil, false
	}
	return errorToIR(shared.UnwrapErrorEnvelope(object), true)
}

// ErrorFromEvent converts an error event of a stream to an IR error.
func ErrorFromEvent(event jsonx.Value) *jsonx.Object {
	object, isObject := event.(*jsonx.Object)
	if !isObject {
		object = jsonx.NewObject()
	}
	payload, _ := errorToIR(shared.UnwrapErrorEnvelope(object), false)
	return payload
}

// errorToIR infers the type from the RPC status. Status and numeric code remain
// among the extensions.
func errorToIR(envelope shared.ErrorEnvelope, requireMessage bool) (payload *jsonx.Object, ok bool) {
	source := envelope.Source
	var represented []string
	message := ""
	for _, key := range []string{"message", "msg"} {
		if text, ok := source.String(key); ok {
			message = text
			represented = append(represented, key)
			break
		}
	}
	if represented == nil && requireMessage {
		return nil, false
	}

	status, _ := source.String("status")
	kind := typeOfStatus(status)
	code, hasCode := jsonx.ReadSafeInteger(source.Field("code"))
	if kind == "" && hasCode {
		status, _ = common.GoogleRPCStatusForHTTPStatus(int(code))
		kind = typeOfStatus(status)
	}
	if kind == "" && !hasCode {
		return shared.ExtractStandardError(envelope, requireMessage)
	}

	payload = jsonx.NewObject(jsonx.M("message", message))
	if explicit, ok := source.String("type"); ok {
		payload.Set("type", explicit)
		represented = append(represented, "type")
	} else if kind != "" {
		payload.Set("type", kind)
	}
	if param, exists := source.Get("param"); exists {
		if _, isText := param.(string); isText || param == nil {
			payload.Set("param", param)
			represented = append(represented, "param")
		}
	}
	if extensions := shared.MergeErrorExtensions(source, represented, envelope.Details); extensions != nil {
		payload.Set("provider_specific_fields", extensions)
	}
	return payload, true
}

// typeOfStatus returns the IR error type for an RPC status, or "" if unknown.
func typeOfStatus(status string) string {
	switch status {
	case "INVALID_ARGUMENT", "FAILED_PRECONDITION", "OUT_OF_RANGE":
		return "invalid_request_error"
	case "UNAUTHENTICATED":
		return "authentication_error"
	case "PERMISSION_DENIED":
		return "permission_error"
	case "NOT_FOUND":
		return "not_found_error"
	case "ALREADY_EXISTS", "ABORTED":
		return "conflict_error"
	case "RESOURCE_EXHAUSTED":
		return "rate_limit_error"
	case "UNAVAILABLE":
		return "overloaded_error"
	case "INTERNAL", "DEADLINE_EXCEEDED", "UNKNOWN", "DATA_LOSS", "UNIMPLEMENTED", "CANCELLED":
		return "api_error"
	}
	return ""
}
