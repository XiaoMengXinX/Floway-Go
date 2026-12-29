package anthropicmessages

import (
	"math"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
)

// contentBlock is a content block that is being received.
type contentBlock struct {
	kind   string
	fields *jsonx.Object
	// cleared names the members of fields that a delta without their value has
	// removed. They hold null there to keep their position, as a JavaScript
	// property with the value undefined does.
	cleared map[string]bool
	// For text blocks, whose members have a fixed order, these are kept apart.
	citations *jsonx.Array
	extras    *jsonx.Object

	// text is the value of the member that grows with deltas, or the JSON of a
	// tool call's input.
	text        common.TextAccumulator
	growing     bool
	parsedInput string // the part of text that the input member reflects
}

var (
	knownTextKeys = []string{"type", "text", "citations"}
	// knownBlockKeys are the members of other blocks that need no tracking as
	// extensions. Types that are not listed have only "type".
	knownBlockKeys = map[string][]string{
		"tool_use":               {"type", "id", "name", "input"},
		"server_tool_use":        {"type", "id", "name", "input"},
		"thinking":               {"type", "thinking", "signature"},
		"redacted_thinking":      {"type", "data"},
		"compaction":             {"type", "content", "encrypted_content"},
		"web_search_tool_result": {"type", "tool_use_id", "content"},
		"fallback":               {"type", "from", "to", "trigger"},
	}
	defaultBlockKeys = []string{"type"}

	// objectPrototypeMembers are block types with which the reference finds a
	// method instead of a list of keys, and fails.
	objectPrototypeMembers = []string{
		"constructor", "__defineGetter__", "__defineSetter__", "hasOwnProperty", "__lookupGetter__", "__lookupSetter__",
		"isPrototypeOf", "propertyIsEnumerable", "toString", "valueOf", "__proto__", "toLocaleString",
	}
)

func newContentBlock(start jsonx.Value) (*contentBlock, error) {
	source, err := common.ReadableObject(start, "type")
	if err != nil {
		return nil, err
	}
	source, _ = jsvalue.OwnProperties(start)
	kind, _ := source.String("type")
	if slices.Contains(objectPrototypeMembers, kind) {
		return nil, jsonx.TypeErrorf("knownKeys.has is not a function")
	}
	block := &contentBlock{kind: kind, fields: jsonx.NewObject(), cleared: map[string]bool{}, extras: jsonx.NewObject()}
	if kind == "text" {
		common.CaptureExtras(source, knownTextKeys, block.extras)
		block.fields.Set("type", kind)
		block.fields.Set("text", source.Field("text"))
		citations, err := textCitations(source.Field("citations"))
		if err != nil {
			return nil, err
		}
		block.citations = citations
		return block, nil
	}
	known, ok := knownBlockKeys[kind]
	if !ok {
		known = defaultBlockKeys
	}
	common.CaptureExtras(source, known, block.extras)
	block.fields.Assign(source)
	// The reference keeps its own state in members with these names. A block that
	// has them itself gets them back as extras, which places them last.
	block.fields.Delete("extras")
	if block.isToolUse() {
		block.fields.Delete("inputJson")
		block.fields.Delete("parsedInputJson")
	}
	block.fields.Assign(block.extras)
	return block, nil
}

func textCitations(value jsonx.Value) (*jsonx.Array, error) {
	if value == nil || value == jsonx.Undefined {
		return jsonx.NewArray(), nil
	}
	switch value := value.(type) {
	case *jsonx.Array:
		return value.ShallowCopy(), nil
	case string:
		citations := jsonx.NewArray()
		for value != "" {
			var character string
			character, value = jsonx.CutUTF16(value, 1)
			citations.Append(character)
		}
		return citations, nil
	}
	return nil, jsonx.TypeErrorf("value is not iterable")
}

func (b *contentBlock) isToolUse() bool { return b.kind == "tool_use" || b.kind == "server_tool_use" }

func (b *contentBlock) applyDelta(value jsonx.Value) error {
	delta, err := common.ReadableObject(value, "type")
	if err != nil {
		return err
	}
	kind, _ := delta.String("type")
	switch {
	case kind == "text_delta" && b.kind == "text":
		return b.grow("text", delta.Field("text"))
	case kind == "citations_delta" && b.kind == "text":
		b.citations.Append(delta.Field("citation"))
	case kind == "input_json_delta" && b.isToolUse():
		text, err := deltaText(delta.Field("partial_json"))
		if err != nil {
			return err
		}
		b.text.Append(text)
	case kind == "thinking_delta" && b.kind == "thinking":
		return b.grow("thinking", delta.Field("thinking"))
	case kind == "signature_delta" && b.kind == "thinking":
		b.replace("signature", delta.Field("signature"))
	case kind == "compaction_delta" && b.kind == "compaction":
		b.replace("content", delta.Field("content"))
		if content := delta.Field("encrypted_content"); content != jsonx.Undefined {
			b.fields.Set("encrypted_content", content)
		}
	}
	return nil
}

// replace sets the member key, or clears it if value is Undefined.
func (b *contentBlock) replace(key string, value jsonx.Value) {
	b.cleared[key] = value == jsonx.Undefined
	if b.cleared[key] {
		value = nil
	}
	b.fields.Set(key, value)
}

func numericOperand(v jsonx.Value) (float64, bool) {
	switch x := v.(type) {
	case jsonx.Number:
		return x.Float64(), !x.IsRaw()
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case nil:
		return 0, true
	}
	return math.NaN(), v == jsonx.Undefined
}

// Once addition produces a string, all later deltas concatenate.
func (b *contentBlock) grow(key string, delta jsonx.Value) error {
	if !b.growing && present(delta) {
		left, lok := numericOperand(b.fields.Field(key))
		right, rok := numericOperand(delta)
		if lok && rok {
			b.fields.Set(key, jsonx.Float(left+right))
			return nil
		}
	}
	text, err := deltaText(delta)
	if err != nil {
		return err
	}
	if !b.growing {
		initial, err := common.ToString(b.fields.Field(key))
		if err != nil {
			return err
		}
		b.growing = true
		b.text.Append(initial)
	}
	b.text.Append(text)
	b.fields.Set(key, b.text.String())
	return nil
}

func deltaText(value jsonx.Value) (string, error) {
	if !present(value) {
		return "", nil
	}
	return common.ToString(value)
}

// parseInput sets the input of a tool call to the JSON received so far, which
// may be cut off. Without any, the block keeps the input it started with.
func (b *contentBlock) parseInput() error {
	text := b.text.String()
	if !b.isToolUse() || text == b.parsedInput {
		return nil
	}
	input, err := jsonx.ParsePartial(text)
	if err != nil {
		return err
	}
	b.fields.Set("input", input)
	b.parsedInput = text
	return nil
}

func (b *contentBlock) snapshot() *jsonx.Object {
	block := b.fields.ShallowCopy()
	for key, cleared := range b.cleared {
		if cleared {
			block.Delete(key)
		}
	}
	if b.kind == "text" {
		block.Set("citations", nil)
		if b.citations.Len() > 0 {
			block.Set("citations", b.citations)
		}
		block.Assign(b.extras)
	}
	return block
}
