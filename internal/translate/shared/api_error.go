package shared

import (
	"slices"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const providerFields = "provider_specific_fields"

var standardErrorFields = []string{"message", "type", "code", "param"}

// ErrorEnvelope is an error body taken apart by [UnwrapErrorEnvelope].
type ErrorEnvelope struct {
	// Source is the object that describes the error.
	Source *jsonx.Object
	// Details holds what the body says beside it, in up to two objects.
	Details []*jsonx.Object
}

// UnwrapErrorEnvelope finds the error in a body, which is either its member
// "error" or the body itself. transportFields are members of the body that
// belong to the protocol and say nothing about the error.
func UnwrapErrorEnvelope(body *jsonx.Object, transportFields ...string) ErrorEnvelope {
	if source, ok := body.Object("error"); ok {
		return ErrorEnvelope{source, extensionNamespaces(body, append([]string{"error"}, transportFields...))}
	}
	if len(transportFields) == 0 {
		return ErrorEnvelope{Source: body}
	}
	source := body.ShallowCopy()
	for _, field := range transportFields {
		source.Delete(field)
	}
	return ErrorEnvelope{Source: source}
}

// extensionNamespaces returns the parts of an error object that are not
// represented otherwise: its provider_specific_fields, and its remaining
// members.
func extensionNamespaces(object *jsonx.Object, represented []string) []*jsonx.Object {
	var namespaces []*jsonx.Object
	rest := jsonx.NewObject()
	for key, value := range object.All() {
		if key != providerFields && !slices.Contains(represented, key) {
			rest.Set(key, value)
		}
	}
	if fields, ok := object.Object(providerFields); ok {
		namespaces = append(namespaces, fields)
	}
	if rest.Len() > 0 {
		namespaces = append(namespaces, rest)
	}
	return namespaces
}

// MergeErrorExtensions combines everything about an error that the represented
// members do not say into one object, or nil if there is nothing. Different
// values for one key are kept under numbered keys. The result may be an empty
// object if there are extensions that only repeat represented members.
func MergeErrorExtensions(object *jsonx.Object, represented []string, details []*jsonx.Object) *jsonx.Object {
	namespaces := append(extensionNamespaces(object, represented), details...)
	if len(namespaces) == 0 {
		return nil
	}
	merged := jsonx.NewObject()
	type extra struct {
		key    string
		values []jsonx.Value
	}
	var extras []*extra
	byKey := map[string]*extra{}
	dropped := false
	for _, namespace := range namespaces {
		for key, value := range namespace.All() {
			if slices.Contains(represented, key) && SameJSONValue(value, object.Field(key)) {
				dropped = true
				continue
			}
			first, exists := merged.Get(key)
			if !exists {
				merged.Set(key, value)
				byKey[key] = &extra{key: key}
				extras = append(extras, byKey[key])
				continue
			}
			same := func(other jsonx.Value) bool { return SameJSONValue(other, value) }
			if same(first) || slices.ContainsFunc(byKey[key].values, same) {
				dropped = true
				continue
			}
			byKey[key].values = append(byKey[key].values, value)
		}
	}
	if len(namespaces) == 1 && !dropped {
		return namespaces[0]
	}
	for _, extra := range extras {
		suffix := 1
		for _, value := range extra.values {
			for merged.Has(extra.key + "_" + strconv.Itoa(suffix)) {
				suffix++
			}
			merged.Set(extra.key+"_"+strconv.Itoa(suffix), value)
		}
	}
	return merged
}

// ErrorDetails is [MergeErrorExtensions] without envelope details.
func ErrorDetails(object *jsonx.Object, represented ...string) *jsonx.Object {
	return MergeErrorExtensions(object, represented, nil)
}

// ExtractStandardError converts an error object to an IR error, moving
// everything but a message, type, code and param of the usual types to
// provider_specific_fields. "msg" is accepted for "message". Without a message,
// ok is false if one is required, and the message is empty otherwise.
func ExtractStandardError(envelope ErrorEnvelope, requireMessage bool) (payload *jsonx.Object, ok bool) {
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
	payload = jsonx.NewObject(jsonx.M("message", message))
	if kind, ok := source.String("type"); ok {
		payload.Set("type", kind)
		represented = append(represented, "type")
	}
	for _, key := range []string{"code", "param"} {
		value, exists := source.Get(key)
		if _, isText := value.(string); exists && (isText || value == nil) {
			payload.Set(key, value)
			represented = append(represented, key)
		}
	}
	if details := MergeErrorExtensions(source, represented, envelope.Details); details != nil {
		payload.Set(providerFields, details)
	}
	return payload, true
}

// ErrorFromStandardWire converts an error object that is IR-shaped already, as
// in error events, and keeps its unknown members where they are unless there
// are envelope details to add.
func ErrorFromStandardWire(envelope ErrorEnvelope) *jsonx.Object {
	payload := envelope.Source
	if _, ok := payload.String("message"); !ok {
		message, ok := payload.String("msg")
		if !ok {
			extracted, _ := ExtractStandardError(envelope, false)
			return extracted
		}
		payload = payload.ShallowCopy()
		payload.Delete("msg")
		payload.Set("message", message)
	}
	if len(envelope.Details) == 0 {
		return payload
	}
	standard := jsonx.NewObject()
	for _, key := range standardErrorFields {
		standard.Set(key, payload.Field(key))
	}
	if details := MergeErrorExtensions(payload, standardErrorFields, envelope.Details); details != nil {
		standard.Set(providerFields, details)
	}
	return standard
}

// IsContextExceededError reports whether an error object says that the input is
// too long for the model.
func IsContextExceededError(value jsonx.Value) bool {
	object, _ := value.(*jsonx.Object)
	switch code, _ := object.String("code"); code {
	case "context_length_exceeded", "model_max_prompt_tokens_exceeded":
		return true
	}
	message, _ := object.String("message")
	return strings.Contains(message, "exceeds the context window of this model") ||
		strings.Contains(message, "maximum context length is") ||
		strings.Contains(message, "Request body is too large for model context window") ||
		strings.Contains(message, "input token count") && strings.Contains(message, "exceeds the maximum number of tokens allowed")
}
