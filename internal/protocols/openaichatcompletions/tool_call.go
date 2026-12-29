package openaichatcompletions

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// toolCall is a tool call that is being received.
type toolCall struct {
	id, kind, name jsonx.Value
	arguments      common.TextAccumulator // or the input of a custom tool
	extras         *jsonx.Object
	// prototype is the value assigned to extras.__proto__ by a fragment.
	prototype jsonx.Value
	// signature is the first thought signature. Gemini relays may leave it out
	// or change it in later fragments.
	signature string
}

func (c *choice) acceptToolCalls(value jsonx.Value) error {
	if value == nil || value == jsonx.Undefined {
		return nil
	}
	fragments, ok := elements(value)
	if !ok {
		return jsonx.TypeErrorf("value is not iterable")
	}
	for _, value := range fragments {
		fragment, index, err := indexed(value, "Chat Completions tool call index")
		if err != nil {
			return err
		}
		call := c.toolCalls[index]
		if call == nil {
			call = &toolCall{id: "", kind: "function", name: "", extras: jsonx.NewObject()}
		}
		if err := call.accept(fragment); err != nil {
			return err
		}
		c.toolCalls[index] = call
	}
	return nil
}

func (t *toolCall) accept(fragment *jsonx.Object) error {
	if id, ok := fragment.Get("id"); ok && id != jsonx.Undefined {
		t.id = id
	}
	if kind, ok := fragment.Get("type"); ok && kind != jsonx.Undefined {
		t.kind = kind
	}
	function, _ := fragment.Object("function")
	if err := t.acceptPayload(function, "arguments"); err != nil {
		return err
	}
	custom, _ := fragment.Object("custom")
	if err := t.acceptPayload(custom, "input"); err != nil {
		return err
	}

	previousProviderFields, _ := t.extra("provider_specific_fields")
	for key, value := range fragment.All() {
		if slices.Contains(knownToolCallKeys, key) {
			continue
		}
		t.setExtra(key, value)
	}
	providerFields, _ := t.extra("provider_specific_fields")
	if previous, ok := previousProviderFields.(*jsonx.Object); ok {
		if current, ok := providerFields.(*jsonx.Object); ok && previous != current {
			merged := previous.ShallowCopy()
			merged.Assign(current)
			t.extras.Set("provider_specific_fields", merged)
		}
	}
	if t.signature == "" {
		if extra, ok := t.extra("extra_content"); ok {
			if object, ok := extra.(*jsonx.Object); ok {
				google, _ := object.Object("google")
				if signature, ok := google.String("thought_signature"); ok && signature != "" {
					t.signature = signature
				}
			}
		}
	}
	return nil
}

// extra reads a property of extras, including one inherited from the
// prototype that a fragment assigned through __proto__.
func (t *toolCall) extra(key string) (jsonx.Value, bool) {
	if value, ok := t.extras.Get(key); ok {
		return value, true
	}
	if prototype, ok := t.prototype.(*jsonx.Object); ok {
		return prototype.Get(key)
	}
	return nil, false
}

// setExtra assigns a property of extras like JavaScript assignment: __proto__
// changes the prototype when it is an object or null, and is ignored otherwise.
func (t *toolCall) setExtra(key string, value jsonx.Value) {
	if key != "__proto__" {
		t.extras.Set(key, value)
		return
	}
	switch value {
	case nil:
		t.prototype = nil
	default:
		if isPrototypeValue(value) {
			t.prototype = value
		}
	}
}

func isPrototypeValue(value jsonx.Value) bool {
	switch value := value.(type) {
	case *jsonx.Object:
		return value != nil
	case *jsonx.Array:
		return value != nil
	case jsonx.Number:
		return value.IsRaw()
	case jsonx.LazyText, []byte:
		return true
	}
	return false
}

func (t *toolCall) acceptPayload(payload *jsonx.Object, textKey string) error {
	if name, ok := payload.Get("name"); ok && name != jsonx.Undefined && name != "" {
		t.name = name
	}
	return appendMember(&t.arguments, payload, textKey)
}

func (t *toolCall) result() *jsonx.Object {
	if t.signature != "" {
		if value, ok := t.extra("extra_content"); ok {
			if extra, ok := value.(*jsonx.Object); ok {
				google, _ := extra.Object("google")
				google = google.ShallowCopy()
				google.Set("thought_signature", t.signature)
				updated := extra.ShallowCopy()
				updated.Set("google", google)
				t.extras.Set("extra_content", updated)
			}
		}
	}
	result := t.extras.ShallowCopy()
	kind, textKey := "function", "arguments"
	if t.kind == "custom" {
		kind, textKey = "custom", "input"
	}
	result.Set("id", t.id)
	result.Set("type", kind)
	result.Set(kind, jsonx.NewObject(jsonx.M("name", t.name), jsonx.M(textKey, t.arguments.String())))
	return result
}
