package common

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

// OpenAIInvalidRequestError is the usual type of an OpenAI error body.
const OpenAIInvalidRequestError = "invalid_request_error"

// IsOpenAIErrorBody reports whether value has the form {"error": {"message": string}}.
func IsOpenAIErrorBody(value jsonx.Value) bool {
	body, _ := value.(*jsonx.Object)
	detail, _ := body.Object("error")
	_, ok := detail.String("message")
	return ok
}

// DecodeOpenAIError returns the value of a JSON body that is an OpenAI error.
func DecodeOpenAIError(body BufferedHTTPBody) (*jsonx.Object, bool) {
	if body.Kind != BodyJSON || !IsOpenAIErrorBody(body.Value) {
		return nil, false
	}
	return body.Value.(*jsonx.Object), true
}

// OpenAIErrorBody builds an OpenAI error body. Of extra, which may be nil, it
// takes the members "param" and "code".
func OpenAIErrorBody(message, errorType string, extra *jsonx.Object) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("error", jsonx.NewObject(
		jsonx.M("message", message),
		jsonx.M("type", errorType),
		jsonx.M("param", extra.Field("param")),
		jsonx.M("code", extra.Field("code")),
	)))
}

var googleRPCStatuses = map[int]string{
	400: "INVALID_ARGUMENT",
	401: "UNAUTHENTICATED",
	403: "PERMISSION_DENIED",
	404: "NOT_FOUND",
	408: "DEADLINE_EXCEEDED",
	409: "ABORTED",
	429: "RESOURCE_EXHAUSTED",
	500: "INTERNAL",
	501: "UNIMPLEMENTED",
	502: "UNAVAILABLE",
	503: "UNAVAILABLE",
	504: "DEADLINE_EXCEEDED",
}

// GoogleRPCStatusForHTTPStatus returns the google.rpc.Code name for an HTTP
// error status that has one.
func GoogleRPCStatusForHTTPStatus(status int) (name string, ok bool) {
	name, ok = googleRPCStatuses[status]
	return name, ok
}

// GoogleRPCHTTPStatusCode returns the code of a Google error if it is an HTTP
// error status, and 500 otherwise.
func GoogleRPCHTTPStatusCode(code jsonx.Value) int {
	status, ok := jsonx.ReadSafeInteger(code)
	if !ok || status < 400 || status > 599 {
		return 500
	}
	return int(status)
}
