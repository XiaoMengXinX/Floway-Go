package anthropicmessages

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

type recognition struct{}

func sidecarBlock(handle string) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("type", "redacted_thinking"), jsonx.M("data", handle))
}

func (recognition) Inspect(turn jsonx.Value) ([]roundtrip.Carrier, error) {
	messages := turn.(*jsonx.Array)
	var carriers []roundtrip.Carrier
	for i, value := range messages.All() {
		message, err := common.ReadableObject(value, "content")
		if err != nil {
			return nil, err
		}
		blocks, _ := message.Array("content")
		for j, item := range blocks.All() {
			block, err := common.ReadableObject(item, "type")
			if err != nil {
				return nil, err
			}
			handle, ok := block.String("data")
			if !ok || block.Field("type") != "redacted_thinking" {
				continue
			}
			carriers = append(carriers, roundtrip.Carrier{
				Data: handle,
				WithoutSidecar: func() (jsonx.Value, error) {
					content := slices.Concat(blocks.Items()[:j], blocks.Items()[j+1:])
					visible := message.ShallowCopy()
					visible.Set("content", jsonx.NewArray(content...))
					result := messages.ShallowCopy()
					result.Set(i, visible)
					return result, nil
				},
			})
		}
	}
	return carriers, nil
}

func textGroup(part *jsonx.Object) (roundtrip.ChannelText, bool) {
	kind, _ := part.String("type")
	return roundtrip.ChannelText{Channel: kind, Field: kind, Text: part.Field(kind)}, kind == "text" || kind == "thinking"
}

func checkBlocks(blocks *jsonx.Array) error {
	for _, value := range blocks.All() {
		if _, err := common.ReadableObject(value, "type"); err != nil {
			return err
		}
	}
	return nil
}

func textPlacements(turn jsonx.Value) (roundtrip.TextPlacements, error) {
	placements := roundtrip.TextPlacements{}
	for _, value := range turn.(*jsonx.Array).All() {
		message, err := common.ReadableObject(value, "content")
		if err != nil {
			return nil, err
		}
		if blocks, ok := message.Array("content"); ok {
			if err := checkBlocks(blocks); err != nil {
				return nil, err
			}
			groups, err := roundtrip.GroupWireTexts(blocks, textGroup)
			if err != nil {
				return nil, err
			}
			placements.Add(groups)
		}
	}
	return placements, nil
}

func appendCitations(values []jsonx.Value, block *jsonx.Object, digest bool) ([]jsonx.Value, error) {
	value := present(block, "citations")
	if value == jsonx.Undefined {
		return values, nil
	}
	citations, ok := value.(*jsonx.Array)
	if !ok {
		if digest {
			return nil, jsonx.TypeErrorf("block.citations?.map is not a function")
		}
		text, ok := value.(string)
		if !ok {
			return nil, citationIterationError(value)
		}
		citations = stringItems(text)
	}
	for _, value := range citations.All() {
		citation, err := common.ReadableObject(value, "cited_text")
		if err != nil {
			return nil, err
		}
		values = append(values, citation.Field("cited_text"))
	}
	return values, nil
}

func citationIterationError(value jsonx.Value) error {
	kind := "object"
	switch v := value.(type) {
	case jsonx.Number:
		if !v.IsRaw() {
			kind = "number " + v.String()
		}
	case bool:
		kind = "boolean " + common.StringOf(v)
	}
	return jsonx.TypeErrorf("%s is not iterable (cannot read property Symbol(Symbol.iterator))", kind)
}

func (recognition) CollectCandidates(turn jsonx.Value) ([]jsonx.Value, error) {
	var candidates []jsonx.Value
	for _, value := range turn.(*jsonx.Array).All() {
		message, err := common.ReadableObject(value, "content")
		if err != nil {
			return nil, err
		}
		if content := message.Field("content"); jsonx.IsText(content) {
			candidates = append(candidates, content)
			continue
		}
		blocks, ok := message.Array("content")
		if !ok {
			return nil, jsonx.TypeErrorf("parts is not iterable")
		}
		if err := checkBlocks(blocks); err != nil {
			return nil, err
		}
		groups, err := roundtrip.GroupWireTextValues(blocks, textGroup)
		if err != nil {
			return nil, err
		}
		for _, group := range groups {
			candidates = append(candidates, group.Text)
		}
		for _, item := range blocks.All() {
			block, _ := item.(*jsonx.Object)
			switch block.Field("type") {
			case "text":
				candidates, err = appendCitations(candidates, block, false)
				if err != nil {
					return nil, err
				}
			case "tool_use":
				if input, ok := block.Object("input"); ok {
					candidates = append(candidates, input)
				}
			}
		}
	}
	return candidates, nil
}

func computeDigest(turn jsonx.Value) ([]byte, error) {
	return roundtrip.MaterialFunc(turnMaterial).ComputeTurnDigest(turn)
}

func (recognition) VerifyTurnDigest(turn jsonx.Value, digest []byte, version int) (bool, error) {
	return roundtrip.MaterialFunc(turnMaterial).VerifyTurnDigest(turn, digest, version)
}

// All sidecar versions use the same material for Anthropic Messages.
func turnMaterial(turn jsonx.Value, _ int) (jsonx.Value, error) {
	materials := jsonx.NewArray()
	for _, value := range turn.(*jsonx.Array).All() {
		message, err := common.ReadableObject(value, "content")
		if err != nil {
			return nil, err
		}
		groups, err := messageMaterial(message)
		if err != nil {
			return nil, err
		}
		materials.Append(groups)
	}
	return materials, nil
}

func messageMaterial(message *jsonx.Object) (*jsonx.Array, error) {
	if text, ok := message.String("content"); ok {
		part := textBlock(text)
		part.Set("citations", jsonx.NewArray())
		return roundtrip.GroupMaterials([]*jsonx.Object{part}, nil), nil
	}
	blocks, ok := message.Array("content")
	if !ok {
		return nil, jsonx.TypeErrorf("parts is not iterable")
	}
	if err := checkBlocks(blocks); err != nil {
		return nil, err
	}
	groups, err := roundtrip.GroupWireTexts(blocks, textGroup)
	if err != nil {
		return nil, err
	}
	var materials []*jsonx.Object
	var cited []jsonx.Value
	for _, item := range blocks.All() {
		block, _ := item.(*jsonx.Object)
		kind := block.Field("type")
		switch kind {
		case "thinking":
			continue
		case "text":
			cited, err = appendCitations(cited, block, true)
			if err != nil {
				return nil, err
			}
		case "tool_use":
			input, err := shared.RequireJSONObject(block.Field("input"))
			if err != nil {
				return nil, err
			}
			materials = append(materials, jsonx.NewObject(
				jsonx.M("type", kind), jsonx.M("id", block.Field("id")),
				jsonx.M("name", block.Field("name")), jsonx.M("input", input),
			))
		default:
			materials = append(materials, jsonx.NewObject(jsonx.M("type", kind)))
		}
	}
	for _, group := range groups {
		part := jsonx.NewObject(jsonx.M("type", group.Channel), jsonx.M(group.Channel, group.Text))
		if group.Channel == "text" {
			part.Set("citations", jsonx.NewArray(cited...))
		}
		materials = append(materials, part)
	}
	return roundtrip.GroupMaterials(materials, nil), nil
}
