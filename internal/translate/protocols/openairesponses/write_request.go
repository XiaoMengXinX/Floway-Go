package openairesponses

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func PayloadFromSegments(header ir.Header, turns []ir.Turn) (*jsonx.Object, error) {
	input := jsonx.NewArray()
	instructions := jsonx.Undefined
	for _, segment := range composition.SegmentTurns(turns) {
		if segment.Restored != nil {
			input.Append(segment.Restored.Turn.(*jsonx.Array).Items()...)
			continue
		}
		c, err := ConversationFromIR(segment.Turns, segment.Leading)
		if err != nil {
			return nil, err
		}
		items, _ := c.Array("input")
		input.Append(items.Items()...)
		if v, ok := c.Get("instructions"); ok {
			instructions = v
		}
	}
	payload, err := HeaderFromIR(header)
	if err != nil {
		return nil, err
	}
	payload.Set("input", input)
	payload.Set("instructions", instructions)
	return payload, nil
}

func ConversationFromIR(turns []ir.Turn, leading bool) (*jsonx.Object, error) {
	c := jsonx.NewObject()
	input := jsonx.NewArray()
	for _, t := range turns {
		if t.Kind == ir.AssistantTurn {
			leading = false
			for _, item := range t.Items {
				v, err := writeAssistantItem(item)
				if err != nil {
					return nil, err
				}
				input.Append(v)
			}
			continue
		}
		for _, item := range t.Items {
			if leading && kind(item) == "instruction" {
				parts, _ := item.Array("content")
				texts := make([]any, parts.Len())
				for i, v := range parts.All() {
					texts[i] = v.(*jsonx.Object).Field("text")
				}
				text, err := shared.JoinText(texts...)
				if err != nil {
					return nil, err
				}
				c.Set("instructions", text)
			} else {
				v, err := writeClientItem(item)
				if err != nil {
					return nil, err
				}
				input.Append(v)
			}
			leading = false
		}
	}
	c.Set("input", input)
	return c, nil
}

func writeClientItem(item *jsonx.Object) (*jsonx.Object, error) {
	if kind(item) == "tool_result" {
		custom := item.Field("tool_kind") == "custom"
		t := "function_call_output"
		if custom {
			t = "custom_tool_call_output"
		}
		output := item.Field("output")
		if output == jsonx.Undefined {
			return nil, jsonx.TypeErrorf("output is not iterable")
		}
		if parts, ok := output.(*jsonx.Array); ok {
			var err error
			output, err = writeParts(parts)
			if err != nil {
				return nil, err
			}
		}
		out := jsonx.NewObject(jsonx.M("type", t), jsonx.M("call_id", item.Field("call_id")), jsonx.M("output", output))
		if !custom || item.Field("is_error") != jsonx.Undefined {
			status := "completed"
			if item.Field("is_error") == true {
				status = "incomplete"
			}
			out.Set("status", status)
		}
		return out, nil
	}
	role, _ := item.String("role")
	if kind(item) == "instruction" {
		role = "system"
	}
	parts, _ := item.Array("content")
	var single *jsonx.Object
	if parts.Len() == 1 {
		single, _ = parts.At(0).(*jsonx.Object)
	}
	var content any
	switch {
	case role == "user" && parts.Len() == 0:
		content = ""
	case kind(single) == "text":
		content = single.Field("text")
	default:
		converted, err := writeParts(parts)
		if err != nil {
			return nil, err
		}
		content = converted
	}
	return jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("role", role), jsonx.M("content", content)), nil
}

func writeParts(parts *jsonx.Array) (*jsonx.Array, error) {
	out := jsonx.NewArray()
	for _, v := range parts.All() {
		part, err := common.ReadableObject(v, "type")
		if err != nil {
			return nil, err
		}
		var converted *jsonx.Object
		switch kind(part) {
		case "text":
			converted = inputText(part.Field("text"))
		case "audio":
			converted, err = inputContent("audio", part.Field("audio"), nil)
		case "image":
			converted, err = inputContent("image", part.Field("image"), part.Field("detail"))
		case "file":
			converted, err = fileContent(part.Field("file"), part.Field("filename"))
		case "document":
			document, _ := part.Object("document")
			if err := documentContent(out, document); err != nil {
				return nil, err
			}
			continue
		default:
			continue
		}
		if err != nil {
			return nil, err
		}
		out.Append(converted)
	}
	return out, nil
}

func inputText(text any) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("type", "input_text"), jsonx.M("text", text))
}

func inputContent(kind string, value, detail any) (*jsonx.Object, error) {
	media, err := common.ReadableObject(value, "source_kind")
	if err != nil {
		return nil, err
	}
	part := jsonx.NewObject(jsonx.M("type", "input_"+kind))
	switch source := media.Field("source_kind"); source {
	case "url":
		part.Set(kind+"_url", media.Field("url"))
	case "file":
		part.Set("file_id", media.Field("file_id"))
	case "data", "base64":
		data := media.Field("data")
		if source == "base64" || !shared.IsDataURL(data) {
			mime := media.Field("media_type")
			if source == "data" || !present(mime) {
				mime = "application/octet-stream"
			}
			data, err = shared.ToBase64DataURL(mime, data)
			if err != nil {
				return nil, err
			}
		}
		part.Set(kind+"_url", data)
	}
	if present(detail) {
		part.Set("detail", detail)
	}
	return part, nil
}

func fileContent(value, filename any) (*jsonx.Object, error) {
	media, err := common.ReadableObject(value, "source_kind")
	if err != nil {
		return nil, err
	}
	file := jsonx.NewObject(jsonx.M("type", "input_file"))
	switch source := media.Field("source_kind"); source {
	case "url":
		file.Set("file_url", media.Field("url"))
	case "file":
		file.Set("file_id", media.Field("file_id"))
	case "data", "base64":
		data := media.Field("data")
		if mime := media.Field("media_type"); mime != jsonx.Undefined && source == "base64" {
			data, err = shared.ToBase64DataURL(mime, data)
			if err != nil {
				return nil, err
			}
		}
		file.Set("file_data", data)
	}
	if present(filename) {
		file.Set("filename", filename)
	}
	return file, nil
}

func withDocumentCache(part *jsonx.Object, cache any) *jsonx.Object {
	if present(cache) {
		cache = jsonx.NewObject(jsonx.M("mode", "explicit"))
	}
	part.Set("prompt_cache_breakpoint", cache)
	return part
}

func documentContent(out *jsonx.Array, document *jsonx.Object) error {
	source, err := common.ReadableObject(document.Field("source"), "source_kind")
	if err != nil {
		return err
	}
	cache := document.Field("cache_control")
	var file *jsonx.Object
	var content []*jsonx.Object
	switch source.Field("source_kind") {
	case "media":
		file, err = fileContent(source.Field("media"), nil)
		if err != nil {
			return err
		}
		if !present(document.Field("title")) && !present(document.Field("context")) {
			out.Append(withDocumentCache(file, cache))
			return nil
		}
	case "text":
		content = append(content, inputText(source.Field("text")))
	case "content":
		parts, _ := source.Array("content")
		for _, v := range parts.All() {
			part := v.(*jsonx.Object)
			var converted *jsonx.Object
			if kind(part) == "image" {
				media, err := shared.DocumentImage(part)
				if err != nil {
					return err
				}
				converted, err = inputContent("image", media, part.Field("detail"))
				if err != nil {
					return err
				}
			} else {
				converted = inputText(part.Field("text"))
			}
			content = append(content, withDocumentCache(converted, part.Field("cache_control")))
		}
	}
	opening, err := shared.DocumentOpening(document)
	if err != nil {
		return err
	}
	out.Append(inputText(opening))
	switch source.Field("source_kind") {
	case "media":
		out.Append(file)
	case "text":
		out.Append(content[0])
	case "content":
		for _, part := range content {
			out.Append(part)
		}
	}
	out.Append(withDocumentCache(inputText(shared.DocumentCloseTag), cache))
	return nil
}

func reasoningParts(texts *jsonx.Array, partType string) *jsonx.Array {
	parts := jsonx.NewArray()
	for _, text := range texts.All() {
		parts.Append(jsonx.NewObject(jsonx.M("type", partType), jsonx.M("text", text)))
	}
	return parts
}

func writeAssistantItem(item *jsonx.Object) (*jsonx.Object, error) {
	parts, _ := item.Array("content")
	switch kind(item) {
	case "message":
		out := jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("role", "assistant"), jsonx.M("content", ""))
		content := jsonx.NewArray()
		nonempty := false
		for _, v := range parts.All() {
			part, err := common.ReadableObject(v, "type")
			if err != nil {
				return nil, err
			}
			if kind(part) == "refusal" {
				content.Append(pick(part, "type", "refusal"))
				nonempty = true
			} else {
				text := part.Field("text")
				content.Append(jsonx.NewObject(jsonx.M("type", "output_text"), jsonx.M("text", text)))
				if !nonempty {
					nonempty, err = shared.IsTextNonEmpty(text)
					if err != nil {
						return nil, err
					}
				}
			}
		}
		if nonempty {
			out.Set("content", content)
		}
		return out, nil
	case "reasoning":
		out := pick(item, "type", "id")
		summary, _ := item.Array("summary")
		out.Set("summary", reasoningParts(summary, "summary_text"))
		if parts != nil {
			out.Set("content", reasoningParts(parts, "reasoning_text"))
		}
		return out, nil
	default:
		out := pick(item, "type", "call_id", "name")
		key := callField(kind(item))
		value := item.Field(key)
		if key == "arguments" && !present(value) {
			value = "{}"
		}
		out.Set(key, value)
		out.Set("status", "completed")
		return out, nil
	}
}
