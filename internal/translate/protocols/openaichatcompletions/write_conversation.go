package openaichatcompletions

import (
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func audioFormat(mime any) (string, error) {
	text, _ := mime.(string)
	essence, _, _ := strings.Cut(text, ";")
	switch shared.LowerCase(jsonx.Trim(essence)) {
	case "audio/wav":
		return "wav", nil
	case "audio/mp3", "audio/mpeg":
		return "mp3", nil
	default:
		return "", inputError("Cannot translate audio MIME type '%s' to OpenAI Chat Completions.", mime)
	}
}

func audioPart(media *jsonx.Object) (*jsonx.Object, error) {
	data, mime := media.Field("data"), media.Field("media_type")
	switch source := media.Field("source_kind"); source {
	case "file":
		return nil, shared.NewInputError("Cannot translate file_id-only audio content to OpenAI Chat Completions.")
	case "url", "data":
		value := media.Field(source.(string))
		if !shared.IsDataURL(value) {
			if source == "url" {
				return nil, shared.NewInputError("Cannot translate a remote audio URL to OpenAI Chat Completions.")
			}
			return nil, shared.NewInputError("Cannot translate untyped audio data to OpenAI Chat Completions.")
		}
		parsed, err := shared.ParseDataURL(value)
		if err != nil {
			return nil, err
		}
		if parsed.MediaType == "" {
			return nil, shared.NewInputError("Cannot translate an untyped audio data URL to OpenAI Chat Completions.")
		}
		data, mime = parsed.Data, parsed.MediaType
	default:
		if !present(mime) {
			return nil, shared.NewInputError("Cannot translate untyped audio to OpenAI Chat Completions.")
		}
	}
	format, err := audioFormat(mime)
	if err != nil {
		return nil, err
	}
	return typed("input_audio", jsonx.NewObject(jsonx.M("data", data), jsonx.M("format", format))), nil
}

func dataURL(media *jsonx.Object) (any, error) {
	mime := media.Field("media_type")
	if !present(mime) {
		mime = "application/octet-stream"
	}
	return shared.ToBase64DataURL(mime, media.Field("data"))
}

func imageURLPart(value, detail any) (*jsonx.Object, error) {
	media, err := common.ReadableObject(value, "source_kind")
	if err != nil {
		return nil, err
	}
	var url any
	switch media.Field("source_kind") {
	case "url":
		url = media.Field("url")
	case "file":
		return nil, shared.NewInputError("Cannot translate file_id-only image content to OpenAI Chat Completions.")
	case "data":
		url = media.Field("data")
		if !shared.IsDataURL(url) {
			url, err = shared.ToBase64DataURL("application/octet-stream", url)
		}
	case "base64":
		url, err = dataURL(media)
	}
	if err != nil {
		return nil, err
	}
	image := jsonx.NewObject(jsonx.M("url", url))
	if present(detail) {
		image.Set("detail", detail)
	}
	return typed("image_url", image), nil
}

func filePart(value, name any) (*jsonx.Object, error) {
	media, err := common.ReadableObject(value, "source_kind")
	if err != nil {
		return nil, err
	}
	file := jsonx.NewObject()
	switch media.Field("source_kind") {
	case "url":
		return nil, shared.NewInputError("Cannot translate a file URL to OpenAI Chat Completions.")
	case "file":
		file.Set("file_id", media.Field("file_id"))
	case "data":
		file.Set("file_data", media.Field("data"))
	case "base64":
		data := media.Field("data")
		if media.Field("media_type") != jsonx.Undefined {
			data, err = dataURL(media)
			if err != nil {
				return nil, err
			}
		}
		file.Set("file_data", data)
	}
	if present(name) {
		file.Set("filename", name)
	}
	return typed("file", file), nil
}

func documentParts(out *jsonx.Array, doc *jsonx.Object) error {
	source, err := common.ReadableObject(doc.Field("source"), "source_kind")
	if err != nil {
		return err
	}
	content := jsonx.NewArray()
	switch source.Field("source_kind") {
	case "text":
		content.Append(typed("text", source.Field("text")))
	case "media":
		file, err := filePart(source.Field("media"), nil)
		if err != nil {
			return err
		}
		content.Append(file)
	case "content":
		for _, v := range array(source.Field("content")).All() {
			part := object(v)
			if part.Field("type") == "text" {
				content.Append(typed("text", part.Field("text")))
				continue
			}
			media, err := shared.DocumentImage(part)
			if err != nil {
				return err
			}
			image, err := imageURLPart(media, part.Field("detail"))
			if err != nil {
				return err
			}
			content.Append(image)
		}
	}
	opening, err := shared.DocumentOpening(doc)
	if err != nil {
		return err
	}
	out.Append(typed("text", opening))
	out.Append(content.Items()...)
	out.Append(typed("text", shared.DocumentCloseTag))
	return nil
}

func appendPart(out *jsonx.Array, part *jsonx.Object) error {
	var value *jsonx.Object
	var err error
	switch part.Field("type") {
	case "text":
		value = typed("text", part.Field("text"))
	case "file":
		value, err = filePart(part.Field("file"), part.Field("filename"))
	case "image":
		value, err = imageURLPart(part.Field("image"), part.Field("detail"))
	case "document":
		return documentParts(out, object(part.Field("document")))
	case "audio":
		value, err = audioPart(object(part.Field("audio")))
	}
	if err != nil {
		return err
	}
	out.Append(value)
	return nil
}

func userContent(parts *jsonx.Array) (any, error) {
	texts := make([]any, 0, parts.Len())
	var out *jsonx.Array
	for _, v := range parts.All() {
		part, err := common.ReadableObject(v, "type")
		if err != nil {
			return nil, err
		}
		if out == nil {
			if part.Field("type") == "text" {
				texts = append(texts, part.Field("text"))
				continue
			}
			out = jsonx.NewArray()
			for _, text := range texts {
				out.Append(typed("text", text))
			}
		}
		if err := appendPart(out, part); err != nil {
			return nil, err
		}
	}
	if out != nil {
		return out, nil
	}
	return shared.JoinText(texts...)
}

func writeToolResult(callID, output any, lifted *jsonx.Array) (any, error) {
	if jsonx.IsText(output) {
		return output, nil
	}
	var texts []any
	var noun string
	attachments := jsonx.NewArray()
	for _, v := range array(output).All() {
		part := object(v)
		kind, _ := part.String("type")
		if kind == "text" {
			texts = append(texts, part.Field("text"))
			continue
		}
		label := map[string]string{"audio": "Audio output", "image": "Image output", "file": "File output", "document": "Document output"}[kind]
		if noun == "" {
			noun = label
		} else if noun != label {
			noun = "Attachments"
		}
		if err := appendPart(attachments, part); err != nil {
			return nil, err
		}
	}
	content, err := shared.JoinText(texts...)
	if err != nil {
		return nil, err
	}
	if attachments.Len() > 0 {
		id, err := common.ToString(callID)
		if err != nil {
			return nil, err
		}
		lifted.Append(typed("text", noun+" from tool call "+id+":"))
		lifted.Append(attachments.Items()...)
		if !jsonx.IsTextNonEmpty(content) {
			content = noun + " is attached in the following user message."
		}
	}
	return content, nil
}

func assistantMessage(items []*jsonx.Object) (*jsonx.Object, error) {
	var texts, refusals, reasoning []any
	calls := jsonx.NewArray()
	message := false
	for _, item := range items {
		switch item.Field("type") {
		case "message":
			message = true
			for _, v := range array(item.Field("content")).All() {
				p := object(v)
				switch p.Field("type") {
				case "text":
					texts = append(texts, p.Field("text"))
				case "refusal":
					refusals = append(refusals, p.Field("refusal"))
				}
			}
		case "reasoning":
			for _, field := range []string{"summary", "content"} {
				reasoning = append(reasoning, array(item.Field(field)).Items()...)
			}
		case "function_call", "custom_tool_call":
			kind, field := "function", "arguments"
			if item.Field("type") == "custom_tool_call" {
				kind, field = "custom", "input"
			}
			value := item.Field(field)
			if kind == "function" && !present(value) {
				value = "{}"
			}
			calls.Append(jsonx.NewObject(
				jsonx.M("id", item.Field("call_id")),
				jsonx.M("type", kind),
				jsonx.M(kind, jsonx.NewObject(jsonx.M("name", item.Field("name")), jsonx.M(field, value))),
			))
		}
	}
	hasExtra := calls.Len() > 0 || len(reasoning) > 0
	if !message && !hasExtra {
		return nil, nil
	}
	var content any = ""
	if hasExtra {
		content = nil
	}
	result := jsonx.NewObject(jsonx.M("role", "assistant"), jsonx.M("content", content))
	for _, field := range []struct {
		name  string
		parts []any
	}{
		{"content", texts}, {"refusal", refusals}, {"reasoning_text", reasoning},
	} {
		if len(field.parts) == 0 {
			continue
		}
		text, err := shared.JoinText(field.parts...)
		if err != nil {
			return nil, err
		}
		result.Set(field.name, text)
	}
	if calls.Len() > 0 {
		result.Set("tool_calls", calls)
	}
	return result, nil
}

func clientMessages(messages *jsonx.Array, items []*jsonx.Object, legacy map[*jsonx.Object]string, inline bool) error {
	lifted := jsonx.NewArray()
	var other []any
	for _, item := range items {
		if item.Field("type") == "tool_result" {
			id := item.Field("call_id")
			var content any
			var err error
			_, isLegacy := legacy[item]
			if inline && !isLegacy && !jsonx.IsText(item.Field("output")) {
				content, err = userContent(array(item.Field("output")))
			} else {
				content, err = writeToolResult(id, item.Field("output"), lifted)
			}
			if err != nil {
				return err
			}
			if name, ok := legacy[item]; ok {
				messages.Append(jsonx.NewObject(jsonx.M("role", "function"), jsonx.M("name", name), jsonx.M("content", content)))
			} else {
				messages.Append(jsonx.NewObject(jsonx.M("role", "tool"), jsonx.M("tool_call_id", id), jsonx.M("content", content)))
			}
			continue
		}
		role := item.Field("role")
		if item.Field("type") == "instruction" {
			role = "system"
		}
		parts := array(item.Field("content"))
		var content any
		if role == "user" {
			value, err := userContent(parts)
			if err != nil {
				return err
			}
			content = value
		} else if parts.Len() <= 1 {
			content = ""
			if parts.Len() == 1 {
				content = object(parts.At(0)).Field("text")
			}
		} else {
			list := jsonx.NewArray()
			for _, v := range parts.All() {
				list.Append(typed("text", object(v).Field("text")))
			}
			content = list
		}
		other = append(other, jsonx.NewObject(jsonx.M("role", role), jsonx.M("content", content)))
	}
	if lifted.Len() > 0 {
		messages.Append(jsonx.NewObject(jsonx.M("role", "user"), jsonx.M("content", lifted)))
	}
	messages.Append(other...)
	return nil
}

// ConversationFromIR writes consecutive IR turns. Legacy result names are keyed by item identity.
func ConversationFromIR(turns []ir.Turn, legacy map[*jsonx.Object]string) (*jsonx.Array, error) {
	return conversationFromIR(turns, legacy, false)
}
func conversationFromIR(turns []ir.Turn, legacy map[*jsonx.Object]string, inline bool) (*jsonx.Array, error) {
	messages := jsonx.NewArray()
	for _, turn := range turns {
		if turn.Kind == ir.AssistantTurn {
			msg, err := assistantMessage(turn.Items)
			if err != nil {
				return nil, err
			}
			if msg != nil {
				messages.Append(msg)
			}
		} else if err := clientMessages(messages, turn.Items, legacy, inline); err != nil {
			return nil, err
		}
	}
	return messages, nil
}
