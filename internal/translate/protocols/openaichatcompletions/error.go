// Package openaichatcompletions translates between the OpenAI Chat Completions
// API and the IR.
package openaichatcompletions

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

// ErrorFromIR returns the content of the member "error" for a client.
func ErrorFromIR(payload *jsonx.Object) *jsonx.Object {
	represented := []string{"message", "type", "code", "param"}
	result := jsonx.NewObject()
	for _, key := range represented {
		result.Set(key, payload.Field(key))
	}
	if details := shared.ErrorDetails(payload, represented...); details != nil {
		result.Set("provider_specific_fields", details)
	}
	return result
}

// ReadErrorBody converts the body of an upstream's error response to an IR
// error. ok is false if it does not have a message.
func ReadErrorBody(body jsonx.Value) (payload *jsonx.Object, ok bool) {
	object, isObject := body.(*jsonx.Object)
	if !isObject {
		return nil, false
	}
	return shared.ExtractStandardError(shared.UnwrapErrorEnvelope(object), true)
}

// ErrorFromEvent converts an error in a stream to an IR error.
func ErrorFromEvent(event jsonx.Value) *jsonx.Object {
	if message, isText := event.(string); isText {
		return jsonx.NewObject(jsonx.M("message", message))
	}
	object, isObject := event.(*jsonx.Object)
	if !isObject {
		object = jsonx.NewObject()
	}
	return shared.ErrorFromStandardWire(shared.UnwrapErrorEnvelope(object))
}
