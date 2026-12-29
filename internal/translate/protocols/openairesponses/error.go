package openairesponses

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func pick(o *jsonx.Object, names ...string) *jsonx.Object {
	out := jsonx.NewObject()
	copyFields(out, o, names...)
	return out
}

func copyFields(dst, src *jsonx.Object, names ...string) {
	for _, k := range names {
		dst.Set(k, src.Field(k))
	}
}

func present(v any) bool { return v != nil && v != jsonx.Undefined }

func kind(o *jsonx.Object) string { s, _ := o.String("type"); return s }

// ErrorEventOf constructs the client's error event or HTTP error body.
func ErrorEventOf(payload *jsonx.Object) *jsonx.Object {
	result := jsonx.NewObject(jsonx.M("type", "error"))
	fields := []string{"message", "code", "param"}
	copyFields(result, payload, fields...)
	if d := shared.ErrorDetails(payload, fields...); d != nil {
		result.Set("provider_specific_fields", d)
	}
	return result
}

func unwrap(o *jsonx.Object) shared.ErrorEnvelope {
	if kind(o) == "error" {
		return shared.UnwrapErrorEnvelope(o, "type", "sequence_number")
	}
	return shared.UnwrapErrorEnvelope(o)
}

func ReadErrorBody(body any) (*jsonx.Object, bool) {
	o, ok := body.(*jsonx.Object)
	if !ok {
		return nil, false
	}
	return shared.ExtractStandardError(unwrap(o), true)
}

func ErrorFromEvent(event any) *jsonx.Object {
	o, _ := event.(*jsonx.Object)
	return shared.ErrorFromStandardWire(unwrap(o))
}

func ErrorFromFailed(failure any) *jsonx.Object {
	o, _ := failure.(*jsonx.Object)
	return shared.ErrorFromStandardWire(shared.UnwrapErrorEnvelope(o))
}
