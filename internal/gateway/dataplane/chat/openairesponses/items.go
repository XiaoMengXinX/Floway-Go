package openairesponses

import (
	"crypto/rand"
	"encoding/hex"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const (
	reasoningHeader = "x-reasoning-included"
	reasoningValue  = "true"
)

var TargetPicker = chat.ChatTargetPicker([]core.ProtocolOp{core.OpenAIResponses, core.AnthropicMessages, core.OpenAIChatCompletions, core.GeminiGenerateContent})

func randomKey(prefix string) string {
	var buf [16]byte
	rand.Read(buf[:])
	return prefix + hex.EncodeToString(buf[:])
}
func CreateResponseID() string     { return randomKey("resp_") }
func createStorageKey() string     { return randomKey("stored_") }
func itemID(item *j.Object) string { return str(item, "id") }
func itemIDValue(v any) string {
	id, err := jsProperty(v, "id")
	if err != nil {
		return ""
	}
	s, _ := id.(string)
	return s
}

// jsProperty reads a property like JavaScript does: null and missing values
// fail, while other non-object values have no such property.
func jsProperty(v any, key string) (any, error) {
	switch value := v.(type) {
	case *j.Object:
		if value == nil {
			return nil, j.TypeErrorf("Cannot read properties of null (reading '%s')", key)
		}
		return value.Field(key), nil
	case nil:
		return nil, j.TypeErrorf("Cannot read properties of null (reading '%s')", key)
	case *j.Array:
		if key == "length" {
			return j.Int(int64(value.Len())), nil
		}
	case string:
		if key == "length" {
			return j.Int(int64(j.UTF16Len(value))), nil
		}
	case j.Number:
		if value.IsRaw() && key == "rawJSON" {
			return value.String(), nil
		}
	}
	if v == j.Undefined {
		return nil, j.TypeErrorf("Cannot read properties of undefined (reading '%s')", key)
	}
	return j.Undefined, nil
}

func str(o *j.Object, key string) string          { s, _ := o.String(key); return s }
func obj(o *j.Object, key string) *j.Object       { v, _ := o.Object(key); return v }
func arr(o *j.Object, key string) *j.Array        { v, _ := o.Array(key); return v }
func nullish(v any) bool                          { return v == nil || v == j.Undefined }
func with(o *j.Object, k string, v any) *j.Object { c := o.ShallowCopy(); c.Set(k, v); return c }
func without(o *j.Object, keys ...string) *j.Object {
	c := o.ShallowCopy()
	for _, k := range keys {
		c.Delete(k)
	}
	return c
}
func mapObjects(a *j.Array, transform func(*j.Object) *j.Object) *j.Array {
	out := a
	for i, v := range a.All() {
		o, ok := v.(*j.Object)
		if !ok {
			continue
		}
		n := transform(o)
		if n != o {
			if out == a {
				out = a.ShallowCopy()
			}
			out.Set(i, n)
		}
	}
	return out
}
func mapInput(payload *j.Object, f func(*j.Object) *j.Object) *j.Object {
	a := arr(payload, "input")
	if out := mapObjects(a, f); out != a {
		return with(payload, "input", out)
	}
	return payload
}
func checkItemTypes(a *j.Array) error {
	for _, v := range a.All() {
		if nullish(v) {
			_, err := jsProperty(v, "type")
			return err
		}
	}
	return nil
}
func normalizeAssistantContentBlocks(a *j.Array) *j.Array {
	return mapObjects(a, func(b *j.Object) *j.Object {
		if b.Field("type") == "input_text" {
			return with(b, "type", "output_text")
		}
		return b
	})
}
func normalizeAssistantItem(o *j.Object) *j.Object {
	if o.Field("type") == "message" && o.Field("role") == "assistant" {
		a := arr(o, "content")
		if b := normalizeAssistantContentBlocks(a); a != b {
			return with(o, "content", b)
		}
	}
	return o
}
func normalizeAssistantInputText(input *j.Array) (*j.Array, error) {
	for _, v := range input.All() {
		typ, err := jsProperty(v, "type")
		if err != nil {
			return nil, err
		}
		if typ == "message" && hObj(v).Field("role") == "assistant" {
			if err := checkItemTypes(arr(hObj(v), "content")); err != nil {
				return nil, err
			}
		}
	}
	return mapObjects(input, normalizeAssistantItem), nil
}
func lifecycle(t string) bool {
	switch t {
	case "response.queued", "response.created", "response.in_progress", "response.completed", "response.incomplete", "response.failed":
		return true
	}
	return false
}
