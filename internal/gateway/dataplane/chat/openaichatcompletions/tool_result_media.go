package openaichatcompletions

import j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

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
		if role != "tool" && role != "function" {
			flush()
			out.Append(raw)
			continue
		}
		parts, _ := msg.Array("content")
		if parts == nil {
			out.Append(raw)
			continue
		}
		kept := j.NewArray()
		moved := j.NewArray()
		for _, rawPart := range parts.All() {
			part, _ := rawPart.(*j.Object)
			switch part.Field("type") {
			case "image_url", "input_audio", "file":
				moved.Append(rawPart)
			default:
				kept.Append(rawPart)
			}
		}
		if moved.Len() == 0 {
			out.Append(raw)
			continue
		}
		changed = true
		copy := msg.ShallowCopy()
		copy.Set("content", kept)
		out.Append(copy)
		lifted.Append(moved.Items()...)
	}
	flush()
	if !changed {
		return payload
	}
	copy := payload.ShallowCopy()
	copy.Set("messages", out)
	return copy
}
