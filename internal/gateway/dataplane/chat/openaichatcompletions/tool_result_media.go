package openaichatcompletions

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// hoistToolResultMedia moves media from contiguous tool results into a user
// message after the entire run. Tool identifiers and text stay with their result.
func hoistToolResultMedia(payload *j.Object) *j.Object {
	messages, _ := payload.Array("messages")
	if messages == nil {
		return payload
	}
	out := j.NewArray()
	lifted := j.NewArray()
	changed := false
	flush := func() {
		if lifted.Len() != 0 {
			out.Append(j.NewObject(j.M("role", "user"), j.M("content", lifted)))
			lifted = j.NewArray()
		}
	}
	for _, raw := range messages.All() {
		msg, _ := raw.(*j.Object)
		role := msg.Field("role")
		if role != "tool" {
			if role != "function" {
				flush()
			}
			out.Append(raw)
			continue
		}
		content, label, media := splitToolResult(msg)
		if media == nil {
			out.Append(raw)
			continue
		}
		changed = true
		copy := msg.ShallowCopy()
		copy.Set("content", content)
		out.Append(copy)
		lifted.Append(j.NewObject(j.M("type", "text"), j.M("text", label+" from tool call "+common.StringOf(msg.Field("tool_call_id"))+":")))
		lifted.Append(media.Items()...)
	}
	flush()
	if !changed {
		return payload
	}
	copy := payload.ShallowCopy()
	copy.Set("messages", out)
	return copy
}

func splitToolResult(msg *j.Object) (j.Value, string, *j.Array) {
	parts, ok := msg.Array("content")
	if !ok {
		return nil, "", nil
	}
	var texts []j.Value
	var label string
	media := j.NewArray()
	for _, raw := range parts.All() {
		part, ok := raw.(*j.Object)
		if !ok {
			return nil, "", nil
		}
		kind := text(part, "type")
		if kind == "text" {
			value := part.Field("text")
			if !j.IsText(value) {
				return nil, "", nil
			}
			texts = append(texts, value)
			continue
		}
		noun := "Attachments"
		switch kind {
		case "image_url":
			noun = "Image output"
		case "input_audio":
			noun = "Audio output"
		case "file":
			noun = "File output"
		}
		if label == "" {
			label = noun
		} else if label != noun {
			label = "Attachments"
		}
		media.Append(part)
	}
	if media.Len() == 0 {
		return nil, "", nil
	}
	content := j.ConcatText(texts...)
	if !j.IsTextNonEmpty(content) {
		content = label + " is attached in the following user message."
	}
	return content, label, media
}
