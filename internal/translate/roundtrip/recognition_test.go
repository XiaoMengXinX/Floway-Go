package roundtrip_test

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

// recognition implements roundtrip.Recognition for the turns in the vectors:
// one text and a list of parts, of which some hold a sidecar.
type recognition struct {
	roundtrip.MaterialFunc
	parts        func(turn jsonx.Value) *jsonx.Array
	withParts    func(turn jsonx.Value, parts *jsonx.Array) jsonx.Value
	carrierType  string // the "type" of a part with a sidecar; "" for any
	carrierField string
	text         func(turn jsonx.Value) jsonx.Value
}

func (r *recognition) Inspect(turn jsonx.Value) ([]roundtrip.Carrier, error) {
	var carriers []roundtrip.Carrier
	parts := r.parts(turn)
	for i, value := range parts.All() {
		part := value.(*jsonx.Object)
		data, ok := part.String(r.carrierField)
		if kind, _ := part.String("type"); !ok || kind != r.carrierType {
			continue
		}
		carriers = append(carriers, roundtrip.Carrier{Data: data, WithoutSidecar: func() (jsonx.Value, error) {
			rest := jsonx.NewArray()
			for j, part := range parts.All() {
				if j != i {
					rest.Append(part)
				}
			}
			return r.withParts(turn, rest), nil
		}})
	}
	return carriers, nil
}

func (r *recognition) CollectCandidates(turn jsonx.Value) ([]jsonx.Value, error) {
	return []jsonx.Value{r.text(turn)}, nil
}

func first(value jsonx.Value) *jsonx.Object { return value.(*jsonx.Array).At(0).(*jsonx.Object) }

func with(object *jsonx.Object, key string, value jsonx.Value) *jsonx.Object {
	object = object.ShallowCopy()
	object.Set(key, value)
	return object
}

// partText returns the text of the only part that has one.
func partText(parts jsonx.Value) jsonx.Value {
	for _, part := range array(parts).All() {
		if text, ok := part.(*jsonx.Object).Text("text"); ok {
			return text
		}
	}
	return jsonx.Undefined
}

// pick copies the given members in order.
func pick(object *jsonx.Object, keys ...string) *jsonx.Object {
	picked := jsonx.NewObject()
	for _, key := range keys {
		if value, ok := object.Get(key); ok {
			picked.Set(key, value)
		}
	}
	return picked
}

func responsesText(turn jsonx.Value) jsonx.Value {
	for _, item := range array(turn).All() {
		if parts, ok := item.(*jsonx.Object).Array("content"); ok {
			return partText(parts)
		}
	}
	return jsonx.Undefined
}

var recognitions = map[string]roundtrip.Recognition{
	"openaiChatCompletions": &recognition{
		parts: func(turn jsonx.Value) *jsonx.Array {
			return array(turn.(*jsonx.Object).Field("reasoning_details"))
		},
		withParts: func(turn jsonx.Value, parts *jsonx.Array) jsonx.Value {
			return with(turn.(*jsonx.Object), "reasoning_details", parts)
		},
		carrierType: "reasoning.encrypted", carrierField: "data",
		text: func(turn jsonx.Value) jsonx.Value { return turn.(*jsonx.Object).Field("content") },
		MaterialFunc: func(turn jsonx.Value, _ int) (jsonx.Value, error) {
			details := jsonx.NewArray()
			for _, detail := range array(turn.(*jsonx.Object).Field("reasoning_details")).All() {
				details.Append(pick(detail.(*jsonx.Object), "type", "summary"))
			}
			material := pick(turn.(*jsonx.Object), "content")
			material.Set("reasoningText", jsonx.NewArray())
			material.Set("reasoningDetails", details)
			return material, nil
		},
	},
	"openaiResponses": &recognition{
		parts:       func(turn jsonx.Value) *jsonx.Array { return array(turn) },
		withParts:   func(_ jsonx.Value, items *jsonx.Array) jsonx.Value { return items },
		carrierType: "reasoning", carrierField: "encrypted_content",
		text: responsesText,
		MaterialFunc: func(turn jsonx.Value, _ int) (jsonx.Value, error) {
			var materials []*jsonx.Object
			for _, item := range array(turn).All() {
				material := pick(item.(*jsonx.Object), "type")
				if material.Field("type") == jsonx.Value("reasoning") {
					material.Set("summary", "")
					material.Set("content", "")
				} else {
					text := jsonx.NewObject(jsonx.M("type", "output_text"), jsonx.M("text", responsesText(turn)))
					material.Set("content", roundtrip.GroupMaterials([]*jsonx.Object{text}, nil))
				}
				materials = append(materials, material)
			}
			return roundtrip.GroupMaterials(materials, nil), nil
		},
	},
	"anthropicMessages": &recognition{
		parts: func(turn jsonx.Value) *jsonx.Array { return array(first(turn).Field("content")) },
		withParts: func(turn jsonx.Value, parts *jsonx.Array) jsonx.Value {
			return jsonx.NewArray(with(first(turn), "content", parts))
		},
		carrierType: "redacted_thinking", carrierField: "data",
		text: func(turn jsonx.Value) jsonx.Value { return partText(first(turn).Field("content")) },
		MaterialFunc: func(turn jsonx.Value, _ int) (jsonx.Value, error) {
			var materials []*jsonx.Object
			for _, block := range array(first(turn).Field("content")).All() {
				material := pick(block.(*jsonx.Object), "type", "text")
				if material.Has("text") {
					material.Set("citations", jsonx.NewArray())
				}
				materials = append(materials, material)
			}
			return jsonx.NewArray(roundtrip.GroupMaterials(materials, nil)), nil
		},
	},
	"geminiGenerateContent": &recognition{
		parts: func(turn jsonx.Value) *jsonx.Array { return array(first(turn).Field("parts")) },
		withParts: func(turn jsonx.Value, parts *jsonx.Array) jsonx.Value {
			return jsonx.NewArray(with(first(turn), "parts", parts))
		},
		carrierField: "thoughtSignature",
		text:         func(turn jsonx.Value) jsonx.Value { return partText(first(turn).Field("parts")) },
		MaterialFunc: func(turn jsonx.Value, _ int) (jsonx.Value, error) {
			content := jsonx.NewObject(
				jsonx.M("text", partText(first(turn).Field("parts"))),
				jsonx.M("inlineData", jsonx.NewArray()), jsonx.M("functionCall", jsonx.NewArray()),
			)
			return jsonx.NewObject(jsonx.M("contents", jsonx.NewArray(content))), nil
		},
	},
}
