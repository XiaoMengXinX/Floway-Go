package chatcommon

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/google/uuid"
)

func fieldObject(o *j.Object, key string) *j.Object { v, _ := o.Object(key); return v }
func patchField(o *j.Object, key string, v any) *j.Object {
	out := o.ShallowCopy()
	out.Set(key, v)
	return out
}
func nullishShape(v any) bool { return v == nil || v == j.Undefined }

// PrefixCacheBreak inserts a fresh marker without materializing spilled text.
func PrefixCacheBreak(payload, options *j.Object, api core.ProtocolOp) *j.Object {
	if options.Field("forceBreakPrefixCache") != true {
		return payload
	}
	marker := "[cache-bust:" + uuid.NewString() + "]"
	line := func(v any) any {
		if j.IsText(v) && j.IsTextNonEmpty(v) {
			return j.ConcatText(marker, "\n", v)
		}
		return marker
	}
	textBlock := j.NewObject(j.M("type", "text"), j.M("text", marker))
	prepend := func(a *j.Array, v any) *j.Array { out := j.NewArray(v); out.Append(a.Items()...); return out }
	switch api {
	case core.OpenAIChatCompletions:
		messages, _ := payload.Array("messages")
		var first *j.Object
		if messages.Len() != 0 {
			first, _ = messages.At(0).(*j.Object)
		}
		if role := first.Field("role"); role == "system" || role == "developer" {
			var content any
			if v := first.Field("content"); j.IsText(v) {
				content = line(v)
			} else if a, ok := v.(*j.Array); ok {
				content = prepend(a, textBlock)
			}
			if content != nil {
				out := messages.ShallowCopy()
				out.Set(0, patchField(first, "content", content))
				return patchField(payload, "messages", out)
			}
		}
		return patchField(payload, "messages", prepend(messages, j.NewObject(j.M("role", "system"), j.M("content", marker))))
	case core.OpenAIResponses:
		return patchField(payload, "instructions", line(payload.Field("instructions")))
	case core.AnthropicMessages:
		if a, ok := payload.Array("system"); ok {
			return patchField(payload, "system", prepend(a, textBlock))
		}
		return patchField(payload, "system", line(payload.Field("system")))
	case core.GeminiGenerateContent:
		sys := fieldObject(payload, "systemInstruction")
		parts, _ := sys.Array("parts")
		return patchField(payload, "systemInstruction", patchField(sys, "parts", prepend(parts, j.NewObject(j.M("text", marker)))))
	}
	return payload
}
func sameScalar(a, b any, nullEquivalent bool) bool {
	if nullEquivalent && nullishShape(a) && nullishShape(b) {
		return true
	}
	switch v := a.(type) {
	case string:
		return v == b
	case bool:
		return v == b
	case j.Number:
		return v == b
	case nil:
		return b == nil
	default:
		return a == j.Undefined && b == j.Undefined
	}
}
func mergeableChat(m *j.Object) bool {
	switch m.Field("role") {
	case "system", "developer", "user", "assistant":
	default:
		return false
	}
	for k, v := range m.All() {
		if k == "role" || k == "content" || k == "name" || nullishShape(v) {
			continue
		}
		if a, ok := v.(*j.Array); (k == "tool_calls" || k == "annotations") && ok && a.Len() == 0 {
			continue
		}
		return false
	}
	return true
}
func mergeTextContent(left, right any, block string) any {
	if j.IsText(left) && j.IsText(right) {
		if !j.IsTextNonEmpty(left) {
			return right
		}
		if !j.IsTextNonEmpty(right) {
			return left
		}
		return j.ConcatText(left, "\n\n", right)
	}
	out := j.NewArray()
	for _, v := range []any{left, right} {
		if a, ok := v.(*j.Array); ok {
			out.Append(a.Items()...)
		} else if j.IsText(v) && j.IsTextNonEmpty(v) {
			out.Append(j.NewObject(j.M("type", block), j.M("text", v)))
		}
	}
	return out
}
func mergeMessage(previous, current *j.Object, api core.ProtocolOp) *j.Object {
	if previous == nil || current == nil {
		return nil
	}
	left, right := previous.Field("content"), current.Field("content")
	sameRole := sameScalar(previous.Field("role"), current.Field("role"), false)
	switch api {
	case core.OpenAIChatCompletions:
		if !sameRole || !mergeableChat(previous) || !mergeableChat(current) || !sameScalar(previous.Field("name"), current.Field("name"), false) {
			return nil
		}
		var content any
		if nullishShape(left) {
			content = right
		} else if nullishShape(right) {
			content = left
		} else {
			content = mergeTextContent(left, right, "text")
		}
		return patchField(previous, "content", content)
	case core.OpenAIResponses:
		if !sameRole || previous.Field("type") != "message" || current.Field("type") != "message" || !sameScalar(previous.Field("phase"), current.Field("phase"), true) || !nullishShape(previous.Field("internal_chat_message_metadata_passthrough")) || !nullishShape(current.Field("internal_chat_message_metadata_passthrough")) {
			return nil
		}
		block := "input_text"
		if previous.Field("role") == "assistant" {
			block = "output_text"
		}
		out := previous.ShallowCopyWithout("id", "status")
		out.Set("content", mergeTextContent(left, right, block))
		return out
	case core.AnthropicMessages:
		if !sameRole || !nullishShape(previous.Field("output_config")) || !nullishShape(current.Field("output_config")) || !sameScalar(previous.Field("clear_at"), current.Field("clear_at"), true) {
			return nil
		}
		return patchField(previous, "content", mergeTextContent(left, right, "text"))
	case core.GeminiGenerateContent:
		role := func(m *j.Object) any {
			v := m.Field("role")
			if nullishShape(v) {
				return "user"
			}
			return v
		}
		if !sameScalar(role(previous), role(current), false) {
			return nil
		}
		l, _ := previous.Array("parts")
		r, _ := current.Array("parts")
		parts := j.NewArray(l.Items()...)
		parts.Append(r.Items()...)
		return patchField(previous, "parts", parts)
	}
	return nil
}

// MergeConsecutiveMessages preserves protocol boundaries and metadata.
func MergeConsecutiveMessages(payload, options *j.Object, api core.ProtocolOp) *j.Object {
	if options.Field("mergeConsecutiveSameRole") != true {
		return payload
	}
	key := "messages"
	switch api {
	case core.OpenAIResponses:
		key = "input"
	case core.GeminiGenerateContent:
		key = "contents"
	}
	items, _ := payload.Array(key)
	if items.Len() < 2 {
		return payload
	}
	merged := j.NewArray(items.At(0))
	changed := false
	for i := 1; i < items.Len(); i++ {
		previous, _ := merged.At(merged.Len() - 1).(*j.Object)
		current, _ := items.At(i).(*j.Object)
		if out := mergeMessage(previous, current, api); out != nil {
			merged.Set(merged.Len()-1, out)
			changed = true
		} else {
			merged.Append(items.At(i))
		}
	}
	if !changed {
		return payload
	}
	return patchField(payload, key, merged)
}

// ApplyMinMaxTokens only raises an explicitly provided finite limit.
func ApplyMinMaxTokens(payload, options *j.Object, api core.ProtocolOp) *j.Object {
	floor, ok := j.ReadFinite(options.Field("minMaxTokens"))
	if !ok || floor <= 0 {
		return payload
	}
	clamp := func(o *j.Object, key string) *j.Object {
		if n, ok := j.ReadFinite(o.Field(key)); ok && n < floor {
			return patchField(o, key, j.Float(floor))
		}
		return o
	}
	switch api {
	case core.OpenAIChatCompletions:
		return clamp(clamp(payload, "max_completion_tokens"), "max_tokens")
	case core.OpenAIResponses:
		return clamp(payload, "max_output_tokens")
	case core.AnthropicMessages:
		return clamp(payload, "max_tokens")
	case core.GeminiGenerateContent:
		cfg := fieldObject(payload, "generationConfig")
		if out := clamp(cfg, "maxOutputTokens"); out != cfg {
			return patchField(payload, "generationConfig", out)
		}
	}
	return payload
}
