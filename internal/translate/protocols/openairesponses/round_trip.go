package openairesponses

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

type recognition struct{ roundtrip.MaterialFunc }

func IsEncryptedReasoning(item *jsonx.Object) bool {
	_, ok := item.String("encrypted_content")
	return kind(item) == "reasoning" && ok
}

func CreateSidecarItem(id, data string) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("type", "reasoning"), jsonx.M("id", id), jsonx.M("summary", jsonx.NewArray()), jsonx.M("encrypted_content", data))
}

func hasZeroLength(value any) bool {
	switch v := value.(type) {
	case *jsonx.Array:
		return v.Len() == 0
	case string:
		return v == ""
	case *jsonx.Object:
		return v.Field("length") == jsonx.Int(0)
	}
	return false
}

func (recognition) Inspect(turn any) ([]roundtrip.Carrier, error) {
	a := turn.(*jsonx.Array)
	var carriers []roundtrip.Carrier
	for i, v := range a.All() {
		item, err := common.ReadableObject(v, "type")
		if err != nil {
			return nil, err
		}
		if !IsEncryptedReasoning(item) {
			continue
		}
		data, _ := item.String("encrypted_content")
		carriers = append(carriers, roundtrip.Carrier{Data: data, WithoutSidecar: func() (any, error) {
			summary := item.Field("summary")
			if _, err := common.ReadableObject(summary, "length"); err != nil {
				return nil, err
			}
			out := jsonx.NewArray()
			out.Append(a.Items()[:i]...)
			content := item.Field("content")
			if !hasZeroLength(summary) || present(content) && !hasZeroLength(content) {
				copy := item.ShallowCopy()
				copy.Delete("encrypted_content")
				out.Append(copy)
			}
			out.Append(a.Items()[i+1:]...)
			return out, nil
		}})
	}
	return carriers, nil
}

func replayParts(value any, property string) (*jsonx.Array, error) {
	parts, ok := value.(*jsonx.Array)
	if !ok {
		text, ok := value.(string)
		if !ok {
			return nil, jsonx.TypeErrorf("parts is not iterable")
		}
		parts = stringElements(text)
	}
	for _, v := range parts.All() {
		if _, err := common.ReadableObject(v, property); err != nil {
			return nil, err
		}
	}
	return parts, nil
}

func reasoningPartsOf(item *jsonx.Object, key string) (*jsonx.Array, error) {
	value := item.Field(key)
	if key == "content" && !present(value) {
		return nil, nil
	}
	return replayParts(value, "text")
}

func messageText(part *jsonx.Object) (roundtrip.ChannelText, bool) {
	channel := kind(part)
	field := "text"
	switch channel {
	case "refusal":
		field = "refusal"
	case "output_text", "input_text":
	default:
		return roundtrip.ChannelText{}, false
	}
	return roundtrip.ChannelText{Channel: channel, Field: field, Text: part.Field(field)}, true
}

func reasoningText(part *jsonx.Object) (roundtrip.ChannelText, bool) {
	return roundtrip.ChannelText{Channel: "text", Field: "text", Text: part.Field("text")}, true
}

func textGroups(turn *jsonx.Array) ([]roundtrip.TextGroup, error) {
	var groups []roundtrip.TextGroup
	for _, v := range turn.All() {
		item, err := common.ReadableObject(v, "type")
		if err != nil {
			return nil, err
		}
		switch kind(item) {
		case "message":
			if parts, ok := item.Array("content"); ok {
				if _, err := replayParts(parts, "type"); err != nil {
					return nil, err
				}
				group, err := roundtrip.GroupWireTexts(parts, messageText)
				if err != nil {
					return nil, err
				}
				groups = append(groups, group...)
			}
		case "reasoning":
			for _, k := range []string{"summary", "content"} {
				if k == "content" && !item.Has(k) {
					continue
				}
				parts, err := replayParts(item.Field(k), "text")
				if err != nil {
					return nil, err
				}
				group, err := roundtrip.GroupWireTexts(parts, reasoningText)
				if err != nil {
					return nil, err
				}
				groups = append(groups, group...)
			}
		}
	}
	return groups, nil
}

func CollectTextPlacements(turn *jsonx.Array) (roundtrip.TextPlacements, error) {
	groups, err := textGroups(turn)
	if err != nil {
		return nil, err
	}
	placements := roundtrip.TextPlacements{}
	placements.Add(groups)
	return placements, nil
}

func (recognition) CollectCandidates(turn any) ([]any, error) {
	var result []any
	for _, v := range turn.(*jsonx.Array).All() {
		item, err := common.ReadableObject(v, "type")
		if err != nil {
			return nil, err
		}
		switch k := kind(item); k {
		case "message":
			if content, ok := item.Text("content"); ok {
				result = append(result, content)
				continue
			}
			parts, err := replayParts(item.Field("content"), "type")
			if err != nil {
				return nil, err
			}
			groups, err := roundtrip.GroupWireTextValues(parts, messageText)
			if err != nil {
				return nil, err
			}
			for _, group := range groups {
				result = append(result, group.Text)
			}
		case "reasoning":
			for _, key := range []string{"summary", "content"} {
				parts, err := reasoningPartsOf(item, key)
				if err != nil {
					return nil, err
				}
				groups, err := roundtrip.GroupWireTextValues(parts, reasoningText)
				if err != nil {
					return nil, err
				}
				for _, group := range groups {
					result = append(result, group.Text)
				}
			}
		case "function_call", "custom_tool_call":
			result = append(result, item.Field(callField(k)))
		case "image_generation_call":
			if text, ok := item.Text("result"); ok {
				result = append(result, text)
			}
		}
	}
	return result, nil
}

func messageMaterials(content any) (*jsonx.Array, error) {
	var materials []*jsonx.Object
	if jsonx.IsText(content) {
		materials = append(materials, jsonx.NewObject(jsonx.M("type", "output_text"), jsonx.M("text", content)))
	} else {
		parts, err := replayParts(content, "type")
		if err != nil {
			return nil, err
		}
		groups, err := roundtrip.GroupWireTexts(parts, messageText)
		if err != nil {
			return nil, err
		}
		for _, g := range groups {
			materials = append(materials, jsonx.NewObject(jsonx.M("type", g.Channel), jsonx.M(g.Fields[0].Field, g.Text)))
		}
		for _, v := range parts.All() {
			p, _ := v.(*jsonx.Object)
			if _, ok := messageText(p); !ok {
				materials = append(materials, pick(p, "type"))
			}
		}
	}
	return roundtrip.GroupMaterials(materials, nil), nil
}

func concatenateText(parts *jsonx.Array) (string, error) {
	groups, err := roundtrip.GroupWireTexts(parts, reasoningText)
	if err != nil || len(groups) == 0 {
		return "", err
	}
	return groups[0].Text, nil
}

func replayItemMaterial(item *jsonx.Object, includeStatus bool) (*jsonx.Object, error) {
	material := pick(item, "type")
	if includeStatus {
		material.Set("status", item.Field("status"))
	}
	switch k := kind(item); k {
	case "reasoning":
		for _, name := range []string{"summary", "content"} {
			parts, err := reasoningPartsOf(item, name)
			if err != nil {
				return nil, err
			}
			text, err := concatenateText(parts)
			if err != nil {
				return nil, err
			}
			material.Set(name, text)
		}
	case "message":
		content, err := messageMaterials(item.Field("content"))
		if err != nil {
			return nil, err
		}
		material.Set("content", content)
	case "function_call", "custom_tool_call":
		copyFields(material, item, "call_id", "name", "namespace", callField(k))
	case "image_generation_call":
		material.Set("result", item.Field("result"))
	}
	return material, nil
}

func callBucket(item *jsonx.Object) any {
	if isCall(kind(item)) {
		return "tool_call"
	}
	return item.Field("type")
}

func digestMaterial(turn any, version int) (any, error) {
	a := turn.(*jsonx.Array)
	items := make([]*jsonx.Object, a.Len())
	for i, v := range a.All() {
		item, err := common.ReadableObject(v, "type")
		if err != nil {
			return nil, err
		}
		items[i], err = replayItemMaterial(item, version < 4)
		if err != nil {
			return nil, err
		}
	}
	if version >= 3 {
		return roundtrip.GroupMaterials(items, callBucket), nil
	}
	return roundtrip.GroupMaterials(items, nil), nil
}

var turnDigest = roundtrip.MaterialFunc(digestMaterial)

func ComputeTurnDigest(turn *jsonx.Array) ([]byte, error) { return turnDigest.ComputeTurnDigest(turn) }

func ToInputAssistantTurn(turn, state *jsonx.Array) (*jsonx.Array, *jsonx.Array, error) {
	items, states := jsonx.NewArray(), jsonx.NewArray()
	for i, v := range turn.All() {
		input, err := common.ReadableObject(v, "type")
		if err != nil {
			return nil, nil, err
		}
		item, err := wire.ToInputItem(input)
		if err != nil {
			return nil, nil, err
		}
		if item == nil {
			continue
		}
		items.Append(item)
		s := jsonx.Undefined
		if i < state.Len() {
			s = state.At(i)
		}
		if item != v {
			s = copyObject(s)
		}
		states.Append(s)
	}
	return items, states, nil
}
