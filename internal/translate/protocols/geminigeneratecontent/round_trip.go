package geminigeneratecontent

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

type recognition struct{ roundtrip.MaterialFunc }

func SidecarPart(data string) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("thoughtSignature", data))
}

func visibleText(part *jsonx.Object) (roundtrip.ChannelText, bool) {
	text := part.Field("text")
	return roundtrip.ChannelText{Channel: "visible", Field: "text", Text: text}, text != jsonx.Undefined && part.Field("thought") != true
}

func replayParts(content jsonx.Value) (*jsonx.Array, error) {
	item, err := common.ReadableObject(content, "parts")
	if err != nil {
		return nil, err
	}
	parts, err := iterable(item.Field("parts"), "parts")
	if err != nil {
		return nil, err
	}
	for _, value := range parts.All() {
		if _, err := common.ReadableObject(value, "thought"); err != nil {
			return nil, err
		}
	}
	return parts, nil
}

func transcriptText(part *jsonx.Object) (jsonx.Value, bool, error) {
	value := part.Field("audioTranscription")
	if value == jsonx.Undefined {
		return jsonx.Undefined, false, nil
	}
	transcript, err := common.ReadableObject(value, "text")
	if err != nil {
		return nil, false, err
	}
	return transcript.Field("text"), true, nil
}

func turnMaterial(turn jsonx.Value, _ int) (jsonx.Value, error) {
	contents := jsonx.NewArray()
	for _, content := range turn.(*jsonx.Array).All() {
		parts, err := replayParts(content)
		if err != nil {
			return nil, err
		}
		groups, err := roundtrip.GroupWireTexts(parts, visibleText)
		if err != nil {
			return nil, err
		}
		item := jsonx.NewObject()
		for _, group := range groups {
			item.Set("text", group.Text)
		}
		blobs, calls := jsonx.NewArray(), jsonx.NewArray()
		for _, v := range parts.All() {
			part, _ := v.(*jsonx.Object)
			if value := part.Field("inlineData"); value != jsonx.Undefined {
				blob, err := common.ReadableObject(value, "mimeType")
				if err != nil {
					return nil, err
				}
				text, _, err := transcriptText(part)
				if err != nil {
					return nil, err
				}
				blobs.Append(jsonx.NewObject(
					jsonx.M("mimeType", blob.Field("mimeType")),
					jsonx.M("data", blob.Field("data")),
					jsonx.M("audioTranscription", text),
				))
			}
			if value := part.Field("functionCall"); value != jsonx.Undefined {
				call, err := common.ReadableObject(value, "id")
				if err != nil {
					return nil, err
				}
				if args := call.Field("args"); args != jsonx.Undefined {
					if _, err := shared.RequireJSONObject(args); err != nil {
						return nil, err
					}
				}
				calls.Append(jsonx.NewObject(
					jsonx.M("id", call.Field("id")),
					jsonx.M("name", call.Field("name")),
					jsonx.M("args", call.Field("args")),
				))
			}
		}
		item.Set("inlineData", blobs)
		item.Set("functionCall", calls)
		contents.Append(item)
	}
	return jsonx.NewObject(jsonx.M("contents", contents)), nil
}

func ComputeTurnDigest(turn *jsonx.Array) ([]byte, error) {
	return roundtrip.MaterialFunc(turnMaterial).ComputeTurnDigest(turn)
}

func (recognition) Inspect(turn jsonx.Value) ([]roundtrip.Carrier, error) {
	contents := turn.(*jsonx.Array)
	var carriers []roundtrip.Carrier
	for i, value := range contents.All() {
		content, err := common.ReadableObject(value, "parts")
		if err != nil {
			return nil, err
		}
		parts, ok := content.Array("parts")
		if !ok && nonNull(content, "parts") != jsonx.Undefined {
			return nil, jsonx.TypeErrorf("nativeParts?.flatMap is not a function")
		}
		for j, v := range parts.All() {
			part, err := common.ReadableObject(v, "thoughtSignature")
			if err != nil {
				return nil, err
			}
			data, ok := part.String("thoughtSignature")
			if !ok {
				continue
			}
			carriers = append(carriers, roundtrip.Carrier{Data: data, WithoutSidecar: func() (jsonx.Value, error) {
				stripped := part.ShallowCopy()
				stripped.Delete("thoughtSignature")
				if stripped.Len() == 0 && parts.Len() == 1 {
					return jsonx.NewArray(slices.Concat(contents.Items()[:i], contents.Items()[i+1:])...), nil
				}
				var kept *jsonx.Array
				if stripped.Len() == 0 {
					kept = jsonx.NewArray(slices.Concat(parts.Items()[:j], parts.Items()[j+1:])...)
				} else {
					kept = parts.ShallowCopy()
					kept.Set(j, stripped)
				}
				updated := content.ShallowCopy()
				updated.Set("parts", kept)
				result := contents.ShallowCopy()
				result.Set(i, updated)
				return result, nil
			}})
		}
	}
	return carriers, nil
}

func (recognition) CollectCandidates(turn jsonx.Value) ([]jsonx.Value, error) {
	var result []jsonx.Value
	for _, content := range turn.(*jsonx.Array).All() {
		parts, err := replayParts(content)
		if err != nil {
			return nil, err
		}
		groups, err := roundtrip.GroupWireTextValues(parts, visibleText)
		if err != nil {
			return nil, err
		}
		for _, group := range groups {
			result = append(result, group.Text)
		}
		for _, v := range parts.All() {
			part, _ := v.(*jsonx.Object)
			if value := part.Field("inlineData"); value != jsonx.Undefined {
				data, err := common.ReadableObject(value, "data")
				if err != nil {
					return nil, err
				}
				result = append(result, data.Field("data"))
			}
			text, present, err := transcriptText(part)
			if err != nil {
				return nil, err
			}
			if present {
				result = append(result, text)
			}
			call, _ := part.Object("functionCall")
			if args, ok := call.Object("args"); ok {
				result = append(result, args)
			}
		}
	}
	return result, nil
}

func TextPlacements(turn *jsonx.Array) roundtrip.TextPlacements {
	result := roundtrip.TextPlacements{}
	for _, content := range turn.All() {
		result.Add(roundtrip.GroupTexts(partsOf(content), visibleText))
	}
	return result
}
