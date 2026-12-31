package openaichatcompletions

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var reasoningFields = []string{"reasoning", "reasoning_text", "reasoning_content"}

func reasoningDetails(turn *jsonx.Object) *jsonx.Array { return array(turn.Field("reasoning_details")) }

// CreateSidecarDetails wraps an encoded sidecar for the reasoning_details field.
func CreateSidecarDetails(data string) *jsonx.Array {
	return jsonx.NewArray(jsonx.NewObject(
		jsonx.M("type", "reasoning.encrypted"),
		jsonx.M("data", data),
		jsonx.M("format", "unknown"),
		jsonx.M("index", jsonx.Int(1)),
	))
}

type recognition struct{ roundtrip.MaterialFunc }

func (recognition) Inspect(value any) ([]roundtrip.Carrier, error) {
	turn := object(value)
	details := reasoningDetails(turn)
	var result []roundtrip.Carrier
	for i, raw := range details.All() {
		detail := object(raw)
		data, ok := detail.String("data")
		if !ok || detail.Field("type") != "reasoning.encrypted" {
			continue
		}
		result = append(result, roundtrip.Carrier{Data: data, WithoutSidecar: func() (any, error) {
			copy := turn.ShallowCopy()
			rest := jsonx.NewArray(slices.Concat(details.Items()[:i], details.Items()[i+1:])...)
			copy.Set("reasoning_details", rest)
			return copy, nil
		}})
	}
	if data, ok := turn.String("reasoning_opaque"); ok {
		result = append(result, roundtrip.Carrier{Data: data, WithoutSidecar: func() (any, error) {
			return turn.ShallowCopyWithout("reasoning_opaque"), nil
		}})
	}
	blocks, _ := turn.Array("thinking_blocks")
	for i, raw := range blocks.All() {
		block := object(raw)
		data, ok := block.String("data")
		if !ok || block.Field("type") != "redacted_thinking" {
			continue
		}
		result = append(result, roundtrip.Carrier{Data: data, WithoutSidecar: func() (any, error) {
			copy := turn.ShallowCopy()
			copy.Set("thinking_blocks", jsonx.NewArray(slices.Concat(blocks.Items()[:i], blocks.Items()[i+1:])...))
			return copy, nil
		}})
	}
	return result, nil
}

func textGroup(part *jsonx.Object) (roundtrip.ChannelText, bool) {
	channel, _ := part.String("type")
	key := "refusal"
	if channel == "text" {
		key = "text"
	}
	return roundtrip.ChannelText{Channel: channel, Field: key, Text: part.Field(key)}, true
}

func checkContentParts(parts *jsonx.Array) error {
	for _, raw := range parts.All() {
		if _, err := common.ReadableObject(raw, "type"); err != nil {
			return err
		}
	}
	return nil
}

// CollectTextPlacements indexes text and refusal parts in their respective channels.
func CollectTextPlacements(turn *jsonx.Object) roundtrip.TextPlacements {
	placements := roundtrip.TextPlacements{}
	placements.Add(roundtrip.GroupTexts(array(turn.Field("content")), textGroup))
	return placements
}

func candidateCalls(value any) (*jsonx.Array, error) {
	if !present(value) {
		return nil, nil
	}
	description := "object"
	switch v := value.(type) {
	case *jsonx.Array:
		return v, nil
	case string:
		return stringElements(v), nil
	case bool:
		description = "boolean " + common.StringOf(v)
	case jsonx.Number:
		if !v.IsRaw() {
			description = "number " + v.String()
		}
	}
	return nil, jsonx.TypeErrorf("%s is not iterable (cannot read property Symbol(Symbol.iterator))", description)
}

func replayToolCall(raw any) (call *jsonx.Object, kind, field string, err error) {
	call, err = common.ReadableObject(raw, "type")
	if err != nil {
		return nil, "", "", err
	}
	if call.Field("type") == "function" {
		return call, "function", "arguments", nil
	}
	return call, "custom", "input", nil
}

func (recognition) CollectCandidates(value any) ([]any, error) {
	turn := object(value)
	var texts []any
	add := func(v any) {
		if jsonx.IsText(v) {
			texts = append(texts, v)
		}
	}
	add(turn.Field("content"))
	parts := array(turn.Field("content"))
	if err := checkContentParts(parts); err != nil {
		return nil, err
	}
	groups, err := roundtrip.GroupWireTextValues(parts, textGroup)
	if err != nil {
		return nil, err
	}
	for _, group := range groups {
		add(group.Text)
	}
	add(turn.Field("refusal"))
	for _, key := range reasoningFields {
		add(turn.Field(key))
	}
	for _, raw := range reasoningDetails(turn).All() {
		if detail := object(raw); detail.Field("type") == "reasoning.summary" {
			add(detail.Field("summary"))
		}
	}
	add(object(turn.Field("function_call")).Field("arguments"))
	calls, err := candidateCalls(turn.Field("tool_calls"))
	if err != nil {
		return nil, err
	}
	for _, raw := range calls.All() {
		call, kind, field, err := replayToolCall(raw)
		if err != nil {
			return nil, err
		}
		fn, err := common.ReadableObject(call.Field(kind), field)
		if err != nil {
			return nil, err
		}
		add(fn.Field(field))
	}
	return texts, nil
}

func reasoningTextMaterial(turn *jsonx.Object) *jsonx.Array {
	result := jsonx.NewArray()
	for _, key := range reasoningFields {
		if v, ok := turn.Get(key); ok {
			result.Append(jsonx.NewObject(jsonx.M("field", key), jsonx.M("value", v)))
		}
	}
	return result
}

func reasoningDetailsMaterial(turn *jsonx.Object) *jsonx.Array {
	result := jsonx.NewArray()
	for _, v := range reasoningDetails(turn).All() {
		detail := object(v)
		item := jsonx.NewObject()
		if kind, ok := detail.String("type"); ok {
			item.Set("type", kind)
			if summary, ok := detail.String("summary"); ok && kind == "reasoning.summary" {
				item.Set("summary", summary)
			}
		}
		result.Append(item)
	}
	return result
}

func contentMaterial(content any) (any, error) {
	if !present(content) || jsonx.IsText(content) {
		return content, nil
	}
	parts, ok := content.(*jsonx.Array)
	if !ok {
		return nil, jsonx.TypeErrorf("parts is not iterable")
	}
	if err := checkContentParts(parts); err != nil {
		return nil, err
	}
	result := jsonx.NewArray()
	groups, err := roundtrip.GroupWireTexts(parts, textGroup)
	if err != nil {
		return nil, err
	}
	for _, kind := range []string{"text", "refusal"} {
		for _, group := range groups {
			if group.Channel == kind {
				result.Append(typed(kind, group.Text))
			}
		}
	}
	return result, nil
}

func toolCallMaterial(raw any) (*jsonx.Object, error) {
	call, kind, field, err := replayToolCall(raw)
	if err != nil {
		return nil, err
	}
	fn, err := common.ReadableObject(call.Field(kind), "name")
	if err != nil {
		return nil, err
	}
	material := jsonx.NewObject(jsonx.M("type", kind), jsonx.M("id", call.Field("id")))
	copyFields(material, fn, "name", field)
	return material, nil
}

func hasToolCalls(value any) bool {
	switch v := value.(type) {
	case *jsonx.Array:
		return v.Len() > 0
	case string:
		return v != ""
	case *jsonx.Object:
		return zodx.ToNumber(v.Field("length")) > 0
	}
	return false
}

// ComputeTurnDigest hashes the assistant message before the carrier is appended.
func ComputeTurnDigest(turn *jsonx.Object) ([]byte, error) {
	return roundtrip.MaterialFunc(digestMaterial).ComputeTurnDigest(turn)
}

func digestMaterial(value any, version int) (any, error) {
	turn := object(value)
	result := jsonx.NewObject()
	if content := turn.Field("content"); version == 1 || present(content) {
		material, err := contentMaterial(content)
		if err != nil {
			return nil, err
		}
		result.Set("content", material)
	}
	if v := turn.Field("refusal"); version == 1 || present(v) {
		result.Set("refusal", v)
	}
	if fn := turn.Field("function_call"); present(fn) {
		call := jsonx.NewObject()
		copyFields(call, object(fn), "name", "arguments")
		result.Set("function_call", call)
	} else if version == 1 {
		result.Set("function_call", fn)
	}
	if value := turn.Field("tool_calls"); value != jsonx.Undefined && (version == 1 || hasToolCalls(value)) {
		calls, err := mapArray(value, "turn.tool_calls")
		if err != nil {
			return nil, err
		}
		tools := jsonx.NewArray()
		for _, v := range calls.All() {
			call, err := toolCallMaterial(v)
			if err != nil {
				return nil, err
			}
			tools.Append(call)
		}
		result.Set("tool_calls", tools)
	}
	result.Set("reasoningText", reasoningTextMaterial(turn))
	result.Set("reasoningDetails", reasoningDetailsMaterial(turn))
	return result, nil
}

// ToInputAssistantTurn reduces audio to its replay ID and copies the field state.
func ToInputAssistantTurn(turn, state *jsonx.Object) (*jsonx.Object, *jsonx.Object) {
	return wire.ToInputMessage(turn), state.ShallowCopy()
}
