package openairesponses

import (
	"fmt"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// PayloadError says why a request is invalid. Param and Code are empty if they
// do not apply.
type PayloadError struct {
	Message string
	Param   string
	Code    string
}

func (e *PayloadError) Error() string { return e.Message }

// CanonicalizePayload validates the body of a request and separates its model.
// The returned payload has no model, and its input is an array of items that
// have a type; items that came with one are not validated further. value is not
// modified. All errors are [*PayloadError].
func CanonicalizePayload(value jsonx.Value) (model string, payload *jsonx.Object, err error) {
	request, _ := value.(*jsonx.Object)
	if request == nil && !isJavaScriptObject(value) {
		return "", nil, &PayloadError{Message: "OpenAI Responses payload must be an object."}
	}
	model, _ = request.String("model")
	if model == "" {
		return "", nil, &PayloadError{
			Message: "Missing required parameter: 'model'.", Param: "model", Code: "missing_required_parameter",
		}
	}
	var items *jsonx.Array
	switch input := request.Field("input").(type) {
	case string, jsonx.LazyText:
		items = jsonx.NewArray(jsonx.NewObject(
			jsonx.M("type", "message"), jsonx.M("role", "user"), jsonx.M("content", input),
		))
	case *jsonx.Array:
		items = input
	default:
		return "", nil, &PayloadError{Message: "OpenAI Responses input must be a string or an array.", Param: "input"}
	}
	if selectsBySeparateNamespace(request.Field("tool_choice")) {
		return "", nil, &PayloadError{
			Message: "OpenAI Responses callable tool selectors, including allowed_tools entries, must use a qualified name, not a separate namespace field.",
			Param:   "tool_choice",
		}
	}
	canonical := jsonx.NewArray()
	for i, item := range items.All() {
		item, err := canonicalizeItem(item, fmt.Sprintf("input[%d]", i))
		if err != nil {
			return "", nil, err
		}
		canonical.Append(item)
	}
	payload = without(request, "model")
	payload.Set("input", canonical)
	return model, payload, nil
}

// isJavaScriptObject reports whether value is one of the values other than
// *jsonx.Object that JavaScript regards as objects. They have no model.
func isJavaScriptObject(value jsonx.Value) bool {
	_, isArray := value.(*jsonx.Array)
	return isArray || jsonx.IsRawNumber(value)
}

func selectsBySeparateNamespace(choice jsonx.Value) bool {
	if isSeparateNamespaceSelector(choice) {
		return true
	}
	object, _ := choice.(*jsonx.Object)
	if kind, _ := object.String("type"); kind != "allowed_tools" {
		return false
	}
	tools, _ := object.Array("tools")
	return slices.ContainsFunc(tools.Items(), isSeparateNamespaceSelector)
}

func isSeparateNamespaceSelector(value jsonx.Value) bool {
	selector, _ := value.(*jsonx.Object)
	kind, _ := selector.String("type")
	return (kind == "function" || kind == "custom") && selector.Has("namespace")
}

func canonicalizeItem(value jsonx.Value, path string) (jsonx.Value, error) {
	item, _ := value.(*jsonx.Object)
	kind := item.Field("type")
	switch {
	case kind == jsonx.Undefined && !isUntypedMessage(item):
		return nil, &PayloadError{
			Message: "Untyped OpenAI Responses input items require a valid role and content.", Param: path,
		}
	case kind == jsonx.Undefined:
		item = item.ShallowCopy()
		item.Set("type", "message")
	case kind == "web_search_call" && item.Has("results"):
		return nil, &PayloadError{
			Message: "OpenAI Responses input web_search_call items must not include results.", Param: path + ".results",
		}
	}
	return item, nil
}

func isUntypedMessage(item *jsonx.Object) bool {
	switch role, _ := item.String("role"); role {
	case "user", "assistant", "system", "developer":
	default:
		return false
	}
	if phase, _ := item.Get("phase"); phase != nil && phase != jsonx.Undefined {
		if _, ok := phase.(string); !ok {
			return false
		}
	}
	if _, ok := item.Text("content"); ok {
		return true
	}
	content, ok := item.Array("content")
	return ok && !slices.ContainsFunc(content.Items(), func(part jsonx.Value) bool { return !isUntypedMessagePart(part) })
}

func isUntypedMessagePart(value jsonx.Value) bool {
	part, _ := value.(*jsonx.Object)
	if breakpoint, _ := part.Get("prompt_cache_breakpoint"); breakpoint != nil && breakpoint != jsonx.Undefined {
		object, _ := breakpoint.(*jsonx.Object)
		if _, ok := object.String("mode"); !ok {
			return false
		}
	}
	switch kind, _ := part.String("type"); kind {
	case "input_text", "output_text":
		_, ok := part.Text("text")
		return ok
	case "input_image":
		_, hasURL := part.Text("image_url")
		_, hasFile := part.String("file_id")
		return hasURL || hasFile
	case "input_file":
		return true
	case "input_audio":
		return IsCodexAudioReference(part)
	}
	return false
}

// IsCodexAudioReference reports whether an input_audio part has the form that
// Codex uses: either an audio_url or a file_id, but not both, even if null.
func IsCodexAudioReference(part *jsonx.Object) bool {
	if part.Has("audio_url") {
		_, ok := part.Text("audio_url")
		return ok && !part.Has("file_id")
	}
	_, ok := part.String("file_id")
	return ok
}

// CompactPayload returns the part of a request that the compact endpoint
// accepts. The model has to be added.
func CompactPayload(payload *jsonx.Object) *jsonx.Object {
	compact := jsonx.NewObject()
	for _, key := range []string{
		"input", "instructions", "previous_response_id", "prompt_cache_key", "prompt_cache_options",
		"prompt_cache_retention", "service_tier",
	} {
		compact.Set(key, payload.Field(key))
	}
	return compact
}

// WebSocketBody returns the message that sends a request over a WebSocket, where
// responses are always streamed.
func WebSocketBody(payload *jsonx.Object, model string) *jsonx.Object {
	body := jsonx.NewObject(jsonx.M("type", "response.create"))
	for key, value := range payload.All() {
		switch key {
		case "stream", "stream_options", "background":
		default:
			body.Set(key, value)
		}
	}
	body.Set("model", model)
	return body
}
