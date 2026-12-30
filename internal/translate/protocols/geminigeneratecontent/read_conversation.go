package geminigeneratecontent

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type Turn struct {
	Role  ir.TurnKind
	Items *jsonx.Array
}

func iterableItems(value jsonx.Value) *jsonx.Array {
	switch v := value.(type) {
	case *jsonx.Array:
		return v
	case string:
		// String iteration yields whole code points, including lone surrogates.
		items := jsonx.NewArray()
		for v != "" {
			head, rest := jsonx.CutUTF16(v, 1)
			items.Append(head)
			v = rest
		}
		return items
	}
	return nil
}

// Fields consumed by for..of default to an empty list when nullish.
func iterable(value jsonx.Value, name string) (*jsonx.Array, error) {
	if items := iterableItems(value); items != nil || value == nil || value == jsonx.Undefined {
		return items, nil
	}
	if name != "" {
		return nil, jsonx.TypeErrorf("%s is not iterable", name)
	}
	description := "object"
	switch v := value.(type) {
	case bool:
		description = "boolean " + strconv.FormatBool(v)
	case jsonx.Number:
		if !v.IsRaw() {
			description = "number " + v.String()
		}
	}
	return nil, jsonx.TypeErrorf("%s is not iterable (cannot read property Symbol(Symbol.iterator))", description)
}

// A numeric length check can succeed even when the value has no array methods.
func sequenceLength(value jsonx.Value) (float64, error) {
	switch v := value.(type) {
	case *jsonx.Array:
		return float64(v.Len()), nil
	case string:
		return float64(jsonx.UTF16Len(v)), nil
	case *jsonx.Object:
		length := v.Field("length")
		if _, err := common.ToString(length); err != nil {
			return 0, err
		}
		return zodx.ToNumber(length), nil
	}
	return 0, nil
}

func partsOf(content jsonx.Value) *jsonx.Array {
	parts, _ := content.(*jsonx.Object).Array("parts")
	return parts
}

// Strings and arrays expose their indices to Object.keys and object spread.
func enumerableObject(value jsonx.Value) *jsonx.Object {
	switch v := value.(type) {
	case *jsonx.Object:
		return v
	case *jsonx.Array:
		o := jsonx.NewObject()
		for i, item := range v.All() {
			o.Define(strconv.Itoa(i), item)
		}
		return o
	case string:
		o := jsonx.NewObject()
		for i, unit := range jsonx.UTF16Units(v) {
			o.Set(strconv.Itoa(i), jsonx.FromUTF16([]uint16{unit}))
		}
		return o
	}
	return nil
}

func requestPart(value jsonx.Value) (*jsonx.Object, wire.PartKind, error) {
	part, err := common.ReadableObject(value, "text")
	if err != nil {
		return nil, "", err
	}
	if part == nil {
		part = enumerableObject(value)
	}
	// Undefined fields count towards the diagnostic's keys, but not the kind.
	defined := part
	for key, v := range part.All() {
		if v == jsonx.Undefined {
			if defined == part {
				defined = part.ShallowCopy()
			}
			defined.Delete(key)
		}
	}
	kind, err := wire.KindOfPart(defined)
	if err != nil && defined != part && !wire.HasPartData(defined) {
		err = fmt.Errorf("Gemini generateContent part has no recognized content. Keys present: %s.", strings.Join(part.Keys(), ", "))
	}
	return part, kind, err
}

func IsFunctionResponseContent(content *jsonx.Object) (bool, error) {
	if content.Field("parts") == nil {
		return false, jsonx.TypeErrorf("Cannot read properties of null (reading 'length')")
	}
	if obj, ok := content.Object("parts"); ok && obj.Field("length") == jsonx.Int(0) {
		return false, nil
	}
	parts, err := iterable(content.Field("parts"), "parts")
	if err != nil {
		return false, err
	}
	found := false
	for _, value := range parts.All() {
		_, kind, err := requestPart(value)
		if err != nil {
			return false, err
		}
		switch kind {
		case wire.PartFunctionResponse:
			found = true
		case wire.PartSignatureOnly:
		default:
			return false, nil
		}
	}
	return found, nil
}

func PartitionTurns(contents *jsonx.Array) ([]Turn, error) {
	var turns []Turn
	for _, v := range contents.All() {
		content, err := common.ReadableObject(v, "role")
		if err != nil {
			return nil, err
		}
		role := ir.ClientTurn
		if content.Field("role") == "model" {
			response, err := IsFunctionResponseContent(content)
			if err != nil {
				return nil, err
			}
			if !response {
				role = ir.AssistantTurn
			}
		}
		if len(turns) == 0 || turns[len(turns)-1].Role != role {
			turns = append(turns, Turn{role, jsonx.NewArray()})
		}
		turns[len(turns)-1].Items.Append(content)
	}
	return turns, nil
}

func callIDs(contents *jsonx.Array) ([]jsonx.Value, error) {
	var ids []jsonx.Value
	for _, content := range contents.All() {
		for _, v := range partsOf(content).All() {
			part, err := common.ReadableObject(v, "functionCall")
			if err != nil {
				return nil, err
			}
			if value := part.Field("functionCall"); value != jsonx.Undefined {
				call, err := common.ReadableObject(value, "id")
				if err != nil {
					return nil, err
				}
				id := call.Field("id")
				if id == "" {
					id = jsonx.Undefined
				}
				ids = append(ids, id)
			}
		}
	}
	return ids, nil
}

func textPart(text jsonx.Value) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("type", "text"), jsonx.M("text", text))
}

func systemParts(content *jsonx.Object) (*jsonx.Array, error) {
	parts, ok := content.Array("parts")
	if !ok && nonNull(content, "parts") != jsonx.Undefined {
		return nil, jsonx.TypeErrorf("content?.parts?.map is not a function")
	}
	var texts []jsonx.Value
	for _, value := range parts.All() {
		part, err := common.ReadableObject(value, "text")
		if err != nil {
			return nil, err
		}
		if text, ok := part.Text("text"); ok {
			texts = append(texts, text)
		}
	}
	if len(texts) == 0 {
		return nil, nil
	}
	return jsonx.NewArray(textPart(jsonx.ConcatText(texts...))), nil
}

func systemToIR(content *jsonx.Object) (*jsonx.Object, error) {
	parts, err := systemParts(content)
	if parts == nil {
		return nil, err
	}
	return jsonx.NewObject(jsonx.M("type", "instruction"), jsonx.M("content", parts)), nil
}

func turnToIR(turn Turn, start int) ([]ir.Turn, error) {
	result := ir.Turn{Kind: turn.Role}
	for i, value := range turn.Items.All() {
		content := value.(*jsonx.Object)
		var items []*jsonx.Object
		var err error
		if turn.Role == ir.AssistantTurn {
			items, err = assistantItems(content, start+i)
		} else {
			role := content.Field("role")
			if role != jsonx.Undefined && role != nil && role != "user" {
				valid := false
				if role == "model" || role == "function" {
					valid, err = IsFunctionResponseContent(content)
					if err != nil {
						return nil, err
					}
				}
				if !valid {
					name, err := common.ToString(role)
					if err != nil {
						return nil, err
					}
					return nil, shared.NewInputError("\"" + name + "\" is not a supported content role.")
				}
			}
			items, err = userParts(content)
		}
		if err != nil {
			return nil, err
		}
		result.Items = append(result.Items, items...)
	}
	return []ir.Turn{result}, nil
}

func inlineMIMEType(data *jsonx.Object, expression string) (string, error) {
	if mime, ok := data.String("mimeType"); ok {
		return mime, nil
	}
	if _, err := common.ReadableObject(data.Field("mimeType"), "toLowerCase"); err != nil {
		return "", err
	}
	return "", jsonx.TypeErrorf("%s.toLowerCase is not a function", expression)
}

func inlinePart(part *jsonx.Object, response bool) (*jsonx.Object, error) {
	value := part.Field("inlineData")
	hasData := jsvalue.Truthy(value)
	if !response && !hasData {
		return nil, shared.NewInputError("Expected inline data.")
	}
	data, err := common.ReadableObject(value, "mimeType")
	if err != nil {
		return nil, err
	}
	kind := "file"
	if hasData {
		mime, err := inlineMIMEType(data, "value")
		if err != nil {
			return nil, err
		}
		switch mime {
		case "image/jpeg", "image/png", "image/gif", "image/webp":
			kind = "image"
		default:
			if strings.HasPrefix(shared.LowerCase(mime), "audio/") {
				kind = "audio"
			}
		}
	}
	media := jsonx.NewObject(jsonx.M("source_kind", "base64"))
	media.Set("media_type", data.Field("mimeType"))
	media.Set("data", data.Field("data"))
	return jsonx.NewObject(jsonx.M("type", kind), jsonx.M(kind, media)), nil
}

func jsonMember(o *jsonx.Object, key string) jsonx.Value {
	if v := o.Field(key); v != jsonx.Undefined {
		return common.JSONText(v)
	}
	return jsonx.Undefined
}

func toolResult(response *jsonx.Object) (*jsonx.Object, error) {
	output := jsonMember(response, "response")
	if response.Field("parts") == nil {
		return nil, jsonx.TypeErrorf("Cannot read properties of null (reading 'map')")
	}
	if parts, ok := response.Array("parts"); ok {
		arr := jsonx.NewArray(textPart(output))
		for _, v := range parts.All() {
			attachment, err := common.ReadableObject(v, "inlineData")
			if err != nil {
				return nil, err
			}
			part, err := inlinePart(attachment, true)
			if err != nil {
				return nil, err
			}
			arr.Append(part)
		}
		output = arr
	} else if response.Field("parts") != jsonx.Undefined {
		return nil, jsonx.TypeErrorf("response.parts.map is not a function or its return value is not iterable")
	}
	return jsonx.NewObject(
		jsonx.M("type", "tool_result"),
		jsonx.M("name", response.Field("name")),
		jsonx.M("call_id", response.Field("id")),
		jsonx.M("output", output),
	), nil
}

func userParts(content *jsonx.Object) ([]*jsonx.Object, error) {
	var items []*jsonx.Object
	parts, ok := content.Array("parts")
	if !ok {
		length, err := sequenceLength(content.Field("parts"))
		if err != nil {
			return nil, err
		}
		if length != 0 && !math.IsNaN(length) {
			return nil, jsonx.TypeErrorf("(content.parts ?? []).forEach is not a function")
		}
	}
	message := jsonx.NewArray()
	flush := func() {
		if message.Len() > 0 || parts.Len() == 0 {
			items = append(items, jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("role", "user"), jsonx.M("content", message)))
			message = jsonx.NewArray()
		}
	}
	for _, v := range parts.All() {
		part, kind, err := requestPart(v)
		if err != nil {
			return nil, err
		}
		switch kind {
		case wire.PartSignatureOnly:
		case wire.PartText:
			if text, ok := part.Text("text"); ok {
				message.Append(textPart(text))
			}
		case wire.PartInlineData:
			media, err := inlinePart(part, false)
			if err != nil {
				return nil, err
			}
			message.Append(media)
		case wire.PartFunctionResponse:
			flush()
			response, err := common.ReadableObject(part.Field("functionResponse"), "name")
			if err != nil {
				return nil, err
			}
			item, err := toolResult(response)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		default:
			return nil, shared.NewInputError(fmt.Sprintf("%q parts are not supported in user content.", kind))
		}
	}
	flush()
	return items, nil
}

func assistantItems(content *jsonx.Object, index int) ([]*jsonx.Object, error) {
	var items []*jsonx.Object
	parts := partsOf(content)
	message := jsonx.NewArray()
	if parts.Len() == 0 {
		message.Append(textPart(""))
	}
	flush := func() {
		if message.Len() > 0 {
			items = append(items, jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("content", message)))
			message = jsonx.NewArray()
		}
	}
	// Classify the whole model content before converting any of its parts.
	type modelPart struct {
		part *jsonx.Object
		kind wire.PartKind
	}
	classified := make([]modelPart, 0, parts.Len())
	for _, v := range parts.All() {
		part, kind, err := requestPart(v)
		if err != nil {
			return nil, err
		}
		if kind != wire.PartSignatureOnly {
			classified = append(classified, modelPart{part, kind})
		}
	}
	for pos, entry := range classified {
		part, kind := entry.part, entry.kind
		switch kind {
		case wire.PartText:
			if text, ok := part.Text("text"); ok {
				if part.Field("thought") != true {
					message.Append(textPart(text))
				} else if jsonx.IsTextNonEmpty(text) {
					flush()
					items = append(items, jsonx.NewObject(
						jsonx.M("type", "reasoning"),
						jsonx.M("id", fmt.Sprintf("gemini_reasoning_%d_%d", index, pos)),
						jsonx.M("summary", jsonx.NewArray(text)),
					))
				}
			}
		case wire.PartFunctionCall:
			flush()
			call, err := common.ReadableObject(part.Field("functionCall"), "id")
			if err != nil {
				return nil, err
			}
			items = append(items, jsonx.NewObject(
				jsonx.M("type", "function_call"),
				jsonx.M("call_id", call.Field("id")),
				jsonx.M("name", call.Field("name")),
				jsonx.M("arguments", jsonMember(call, "args")),
			))
		default:
			return nil, shared.NewInputError(fmt.Sprintf("%q parts are not supported in model content.", kind))
		}
	}
	flush()
	return items, nil
}
