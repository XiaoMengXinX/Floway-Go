package openaichatcompletions

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

type inputContext struct {
	callKinds map[any]string
	legacyIDs []any
}

func callKinds(messages *jsonx.Array) (map[any]string, error) {
	kinds := map[any]string{}
	for _, raw := range messages.All() {
		m, err := common.ReadableObject(raw, "role")
		if err != nil {
			return nil, err
		}
		if m.Field("role") != "assistant" {
			continue
		}
		calls := m.Field("tool_calls")
		if !present(calls) {
			continue
		}
		list, err := mapArray(calls, "(message.tool_calls ?? [])")
		if err != nil {
			return nil, err
		}
		for _, v := range list.All() {
			call, err := common.ReadableObject(v, "id")
			if err != nil {
				return nil, err
			}
			kinds[call.Field("id")] = callKind(call)
		}
	}
	return kinds, nil
}

func newInputContext(messages *jsonx.Array) (inputContext, error) {
	kinds, err := callKinds(messages)
	if err != nil {
		return inputContext{}, err
	}
	ctx := inputContext{kinds, make([]any, messages.Len())}
	calls, results := map[any]int{}, map[any]int{}
	// Calls and results advance independently through the same per-name IDs.
	ids := map[any][]string{}
	used := map[string]bool{}
	for i, raw := range messages.All() {
		m := object(raw)
		counts := calls
		var value any
		switch m.Field("role") {
		case "assistant":
			if !present(m.Field("function_call")) {
				continue
			}
			value = object(m.Field("function_call")).Field("name")
		case "function":
			counts = results
			value = m.Field("name")
		default:
			continue
		}
		if value == jsonx.Undefined {
			ctx.legacyIDs[i] = jsonx.Undefined
			continue
		}
		n := counts[value]
		counts[value]++
		if n == len(ids[value]) {
			name, err := common.ToString(value)
			if err != nil {
				return inputContext{}, err
			}
			base := fmt.Sprintf("legacy__%s__%d", name, n)
			id := base
			for suffix := 1; used[id] || kinds[id] != ""; suffix++ {
				id = fmt.Sprintf("%s_%d", base, suffix)
			}
			used[id] = true
			ids[value] = append(ids[value], id)
		}
		ctx.legacyIDs[i] = ids[value][n]
	}
	return ctx, nil
}

func textParts(text any, keepEmpty bool) *jsonx.Array {
	if !present(text) {
		text = ""
	}
	if !keepEmpty && !jsonx.IsTextNonEmpty(text) {
		return jsonx.NewArray()
	}
	return jsonx.NewArray(typed("text", text))
}

func audioMediaType(format any) (any, error) {
	name, err := common.ToString(format)
	if err != nil {
		return nil, err
	}
	// The format table inherits Object.prototype.
	switch name {
	case "__proto__":
		return jsonx.NewObject(), nil
	case "constructor":
		return common.NativeFunction("Object"), nil
	case "toString", "toLocaleString", "valueOf", "hasOwnProperty", "propertyIsEnumerable", "isPrototypeOf",
		"__defineGetter__", "__defineSetter__", "__lookupGetter__", "__lookupSetter__":
		return common.NativeFunction(name), nil
	}
	return "audio/" + name, nil
}

func userContentPart(part *jsonx.Object) (*jsonx.Object, error) {
	switch part.Field("type") {
	case "text":
		return typed("text", part.Field("text")), nil
	case "image_url":
		image, err := common.ReadableObject(part.Field("image_url"), "url")
		if err != nil {
			return nil, err
		}
		result := typed("image", jsonx.NewObject(jsonx.M("source_kind", "url"), jsonx.M("url", image.Field("url"))))
		copyFields(result, image, "detail")
		return result, nil
	case "input_audio":
		audio, err := common.ReadableObject(part.Field("input_audio"), "format")
		if err != nil {
			return nil, err
		}
		mime, err := audioMediaType(audio.Field("format"))
		if err != nil {
			return nil, err
		}
		return typed("audio", jsonx.NewObject(jsonx.M("source_kind", "base64"), jsonx.M("media_type", mime), jsonx.M("data", audio.Field("data")))), nil
	case "file":
		file, err := common.ReadableObject(part.Field("file"), "filename")
		if err != nil {
			return nil, err
		}
		var source *jsonx.Object
		switch {
		case file.Has("file_id"):
			source = jsonx.NewObject(jsonx.M("source_kind", "file"), jsonx.M("file_id", file.Field("file_id")))
		case file.Has("file_data"):
			source = jsonx.NewObject(jsonx.M("source_kind", "data"), jsonx.M("data", file.Field("file_data")))
		default:
			return nil, shared.NewInputError("A Chat Completions file part requires 'file_id' or 'file_data'.")
		}
		result := typed("file", source)
		copyFields(result, file, "filename")
		return result, nil
	default:
		return nil, inputError("Invalid '%s' content part. Only 'text', 'image_url', 'input_audio', and 'file' are supported.", part.Field("type"))
	}
}

func toolResultContent(content any) (any, error) {
	if jsonx.IsText(content) {
		return content, nil
	}
	parts, err := mapArray(content, "content")
	if err != nil {
		return nil, err
	}
	result := jsonx.NewArray()
	for _, v := range parts.All() {
		part, err := common.ReadableObject(v, "text")
		if err != nil {
			return nil, err
		}
		switch part.Field("type") {
		case "image_url", "input_audio", "file":
			value, err := userContentPart(part)
			if err != nil {
				return nil, err
			}
			result.Append(value)
		default:
			result.Append(typed("text", part.Field("text")))
		}
	}
	return result, nil
}

func clientItem(m *jsonx.Object, ctx inputContext, index int) (*jsonx.Object, error) {
	role, content := m.Field("role"), m.Field("content")
	switch role {
	case "function", "tool":
		id := m.Field("tool_call_id")
		if role == "function" {
			id = ctx.legacyIDs[index]
			if !present(content) {
				content = ""
			}
		} else if !jsvalue.Truthy(id) {
			return nil, shared.NewInputError("Missing required field 'tool_call_id' on a 'tool' role message.")
		}
		output, err := toolResultContent(content)
		if err != nil {
			return nil, err
		}
		result := jsonx.NewObject(jsonx.M("type", "tool_result"), jsonx.M("call_id", id), jsonx.M("output", output))
		if kind, ok := ctx.callKinds[id]; role == "tool" && ok {
			result.Set("tool_kind", kind)
		}
		return result, nil
	case "system", "developer", "user":
		var parts *jsonx.Array
		if !present(content) || jsonx.IsText(content) {
			parts = textParts(content, role == "user")
		} else {
			expr := "(message.content ?? [])"
			if role == "user" {
				expr = "message.content"
			}
			list, err := mapArray(content, expr)
			if err != nil {
				return nil, err
			}
			parts = jsonx.NewArray()
			for _, v := range list.All() {
				part, err := common.ReadableObject(v, "type")
				if err != nil {
					return nil, err
				}
				if role != "user" && part.Field("type") != "text" {
					return nil, inputError("Invalid '%s' content part in system or developer message. Only 'text' content parts are supported in system messages on this model.", part.Field("type"))
				}
				converted, err := userContentPart(part)
				if err != nil {
					return nil, err
				}
				parts.Append(converted)
			}
		}
		return jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("role", role), jsonx.M("content", parts)), nil
	default:
		return nil, inputError("Invalid role '%s'.", role)
	}
}

func assistantItems(m *jsonx.Object, legacyID any) ([]*jsonx.Object, error) {
	content, refusal := m.Field("content"), m.Field("refusal")
	legacy := m.Field("function_call")
	calls := array(m.Field("tool_calls"))
	parts := jsonx.NewArray()
	if jsonx.IsText(content) {
		parts = textParts(content, true)
	} else if present(content) {
		list, err := mapArray(content, "(message.content ?? [])")
		if err != nil {
			return nil, err
		}
		for _, raw := range list.All() {
			p, err := common.ReadableObject(raw, "type")
			if err != nil {
				return nil, err
			}
			kind := "refusal"
			if p.Field("type") == "text" {
				kind = "text"
			}
			parts.Append(typed(kind, p.Field(kind)))
		}
	}
	if present(refusal) {
		parts.Append(typed("refusal", refusal))
	}
	if list, ok := content.(*jsonx.Array); (ok && list.Len() == 0) || (!present(content) && !present(refusal) && calls.Len() == 0 && !present(legacy)) {
		parts = textParts("", true)
	}
	var items []*jsonx.Object
	if parts.Len() > 0 {
		items = append(items, jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("content", parts)))
	}
	if present(legacy) {
		item := jsonx.NewObject(jsonx.M("type", "function_call"), jsonx.M("call_id", legacyID))
		copyFields(item, object(legacy), "name", "arguments")
		items = append(items, item)
	}
	for _, raw := range calls.All() {
		call := object(raw)
		kind := callKind(call)
		fn, err := common.ReadableObject(call.Field(kind), "name")
		if err != nil {
			return nil, err
		}
		itemType, key := "function_call", "arguments"
		if kind == "custom" {
			itemType, key = "custom_tool_call", "input"
		}
		item := jsonx.NewObject(jsonx.M("type", itemType), jsonx.M("call_id", call.Field("id")))
		copyFields(item, fn, "name", key)
		items = append(items, item)
	}
	return items, nil
}

func (t messageTurn) toIR(ctx inputContext) ([]ir.Turn, error) {
	turn := ir.Turn{Kind: t.kind}
	if t.kind == ir.AssistantTurn {
		items, err := assistantItems(t.messages[0], ctx.legacyIDs[t.start])
		if err != nil {
			return nil, err
		}
		turn.Items = items
	} else {
		for i, m := range t.messages {
			item, err := clientItem(m, ctx, t.start+i)
			if err != nil {
				return nil, err
			}
			turn.Items = append(turn.Items, item)
		}
	}
	return []ir.Turn{turn}, nil
}
