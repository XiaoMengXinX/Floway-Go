package anthropicmessages

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func (source) WriteError(payload *jsonx.Object, _ int) composition.SourceError {
	contextExceeded := shared.IsContextExceededError(payload)
	response := composition.SourceError{Body: jsonx.NewObject(
		jsonx.M("type", "error"),
		jsonx.M("error", messagesError(payload, contextExceeded)),
	)}
	if contextExceeded {
		response.Status = 400
	}
	return response
}

func writeError(payload *jsonx.Object) *jsonx.Object {
	return messagesError(payload, shared.IsContextExceededError(payload))
}

var messagesErrorTypes = []string{
	"invalid_request_error", "authentication_error", "permission_error", "not_found_error",
	"rate_limit_error", "api_error", "overloaded_error",
}

func messagesError(payload *jsonx.Object, contextExceeded bool) *jsonx.Object {
	kind, _ := payload.String("type")
	message := payload.Field("message")
	if contextExceeded {
		kind, message = "invalid_request_error", wire.PromptTooLongMessage
	} else if !slices.Contains(messagesErrorTypes, kind) {
		kind = "api_error"
	}
	result := jsonx.NewObject(jsonx.M("type", kind), jsonx.M("message", message))
	represented := []string{"message"}
	if payload.Field("type") == kind {
		represented = append(represented, "type")
	}
	if details := shared.ErrorDetails(payload, represented...); details != nil {
		result.Set("provider_specific_fields", details)
	}
	return result
}
