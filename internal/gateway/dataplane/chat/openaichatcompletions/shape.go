package openaichatcompletions

import (
	"slices"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func object(v any) *j.Object { o, _ := v.(*j.Object); return o }

func child(o *j.Object, k string) *j.Object { v, _ := o.Object(k); return v }

func array(o *j.Object, k string) *j.Array { v, _ := o.Array(k); return v }

func text(o *j.Object, k string) string { v, _ := o.String(k); return v }

func ShapeRequestPayload(payload, options *j.Object) *j.Object {
	out := payload.ShallowCopy()
	opts, _ := jsvalue.OwnProperties(payload.Field("stream_options"))
	opts = opts.ShallowCopy()
	opts.Set("include_usage", true)
	if options.Field("openaiChatCompletionsContinuousUsageStats") == true {
		opts.Set("continuous_usage_stats", true)
	}
	out.Set("stream_options", opts)
	if tools, ok := payload.Array("tools"); ok && tools.Len() == 0 && options.Field("emptyToolsToolChoiceNone") == true {
		out.Set("tool_choice", "none")
	}
	if options.Field("stripPromptCacheKey") == true && payload.Field("prompt_cache_key") != j.Undefined {
		out.Delete("prompt_cache_key")
	}
	return out
}

// applyJSONSchemaFallback preserves the schema contract in a system instruction
// before compatibility rewrites message roles.
func applyJSONSchemaFallback(payload, options *j.Object) (*j.Object, error) {
	format := child(payload, "response_format")
	if options.Field("openaiChatCompletionsJsonSchemaFallback") != "downgrade-json-object" || format.Field("type") != "json_schema" {
		return payload, nil
	}
	instruction := "Respond with a valid JSON object."
	if schema := child(child(format, "json_schema"), "schema"); schema != nil {
		encoded, err := j.Encode(schema)
		if err != nil {
			return nil, err
		}
		instruction = "Respond with a valid JSON object conforming to this JSON Schema:\n```json\n" + string(encoded) + "\n```"
	}
	msgs, err := jsMapArray(payload.Field("messages"), "payload.messages")
	if err != nil {
		return nil, err
	}
	messages := j.NewArray(j.NewObject(j.M("role", "system"), j.M("content", instruction)))
	messages.Append(msgs.Items()...)
	out := payload.ShallowCopy()
	out.Set("response_format", j.NewObject(j.M("type", "json_object")))
	out.Set("messages", messages)
	return out, nil
}
func applyDisableThinkingStyle(payload, options *j.Object) *j.Object {
	if payload.Field("reasoning_effort") != "none" {
		return payload
	}
	switch options.Field("openaiChatCompletionsDisableThinkingStyle") {
	case "deepseek-thinking-disabled":
		out := payload.ShallowCopyWithout("reasoning_effort")
		out.Set("thinking", j.NewObject(j.M("type", "disabled")))
		return out
	case "qwen-enable-thinking-false":
		return NormalizeVendorQwenOutbound(payload)
	}
	return payload
}
func applyMaxTokensParam(payload, options *j.Object) *j.Object {
	value := payload.Field("max_completion_tokens")
	if options.Field("openaiChatCompletionsMaxTokensParam") != "max_tokens" || value == j.Undefined {
		return payload
	}
	out := payload.ShallowCopyWithout("max_completion_tokens")
	if previous := payload.Field("max_tokens"); previous == nil || previous == j.Undefined {
		out.Set("max_tokens", value)
	}
	return out
}
func applyStrictFieldWhitelist(payload, options *j.Object) (*j.Object, error) {
	if options.Field("openaiChatCompletionsStrictFieldWhitelist") != "mistral" {
		return payload, nil
	}
	return narrowMistralFields(payload, false)
}

func ApplyRoleCompatibility(payload, options *j.Object) (*j.Object, error) {
	instruction := text(options, "instructionRole")
	inline := options.Field("inlineSystem") == "rewrite-all" && instruction != "user"
	if !inline && (instruction == "" || instruction == "preserve") {
		return payload, nil
	}
	if instruction == "user" {
		if _, err := protocol.ReadableObject(payload.Field("messages"), "0"); err != nil {
			return nil, err
		}
	}
	messages, err := jsMapArray(payload.Field("messages"), "payload.messages")
	if err != nil {
		return nil, err
	}
	prepend := instruction == "user" && (messages.Len() == 0 || object(messages.At(0)).Field("role") != "user")
	out := messages
	seenNonSystem := false
	for i, v := range messages.All() {
		m, err := protocol.ReadableObject(v, "role")
		if err != nil {
			return nil, err
		}
		role := text(m, "role")
		next := role
		if role == "system" || role == "developer" {
			switch instruction {
			case "user", "system", "developer":
				next = instruction
			}
		}
		if next != "system" {
			seenNonSystem = true
		} else if inline && seenNonSystem {
			next = "user"
		}
		if role != next {
			if out == messages {
				out = messages.ShallowCopy()
			}
			updated := m.ShallowCopy()
			updated.Set("role", next)
			out.Set(i, updated)
		}
	}
	if prepend {
		out = j.NewArray(append([]any{j.NewObject(j.M("role", "system"), j.M("content", ""))}, out.Items()...)...)
	}
	if out == messages {
		return payload, nil
	}
	updated := payload.ShallowCopy()
	updated.Set("messages", out)
	return updated, nil
}

func jsMapArray(value any, expression string) (*j.Array, error) {
	if value == nil || value == j.Undefined {
		return nil, j.TypeErrorf("Cannot read properties of %s (reading 'map')", protocol.StringOf(value))
	}
	a, ok := value.(*j.Array)
	if !ok {
		return nil, j.TypeErrorf("%s.map is not a function", expression)
	}
	return a, nil
}

func synthesizeReasoningFromItems(items *j.Array) (any, error) {
	var parts []any
	for _, v := range items.All() {
		item, err := protocol.ReadableObject(v, "summary")
		if err != nil {
			return nil, err
		}
		summary := item.Field("summary")
		if summary == nil || summary == j.Undefined {
			continue
		}
		entries, ok := summary.(*j.Array)
		if !ok {
			return nil, j.TypeErrorf("item.summary?.map is not a function")
		}
		for _, entry := range entries.All() {
			s, err := protocol.ReadableObject(entry, "text")
			if err != nil {
				return nil, err
			}
			parts = append(parts, s.Field("text"))
		}
	}
	if len(parts) == 0 {
		return nil, nil
	}
	return shared.JoinText(parts...)
}

func hasLength(value any) bool {
	switch v := value.(type) {
	case string:
		return v != ""
	case *j.Array:
		return v.Len() != 0
	case *j.Object:
		return jsvalue.Truthy(v.Field("length"))
	}
	return false
}

func rewriteDeepSeekOutboundMessage(m *j.Object) (*j.Object, error) {
	if m.Field("role") != "assistant" {
		return m, nil
	}
	out := m.ShallowCopyWithout("reasoning_text", "reasoning_opaque", "reasoning_items")
	reason := m.Field("reasoning_text")
	if !j.IsText(reason) {
		raw := m.Field("reasoning_items")
		items, ok := raw.(*j.Array)
		if !ok && hasLength(raw) {
			return nil, j.TypeErrorf("items.flatMap is not a function")
		}
		var err error
		reason, err = synthesizeReasoningFromItems(items)
		if err != nil {
			return nil, err
		}
	}
	if reason != nil {
		out.Set("reasoning_content", reason)
	}
	return out, nil
}

func NormalizeVendorDeepSeekOutbound(payload *j.Object) (*j.Object, error) {
	out := payload.ShallowCopy()
	if payload.Field("reasoning_effort") == "none" {
		out.Delete("reasoning_effort")
		out.Set("thinking", j.NewObject(j.M("type", "disabled")))
	}
	if child(payload, "response_format").Field("type") == "json_schema" {
		out.Set("response_format", j.NewObject(j.M("type", "json_object")))
	}
	rawMessages, err := jsMapArray(payload.Field("messages"), "next.messages")
	if err != nil {
		return nil, err
	}
	messages := rawMessages.ShallowCopy()
	for i, v := range messages.All() {
		m, err := protocol.ReadableObject(v, "role")
		if err != nil {
			return nil, err
		}
		if m == nil {
			continue
		}
		mapped, err := rewriteDeepSeekOutboundMessage(m)
		if err != nil {
			return nil, err
		}
		messages.Set(i, mapped)
	}
	out.Set("messages", messages)
	return out, nil
}

func RewriteDeepSeekInboundDeltas(chunk *j.Object) (*j.Object, error) {
	choices, err := jsMapArray(chunk.Field("choices"), "chunk.choices")
	if err != nil {
		return nil, err
	}
	out := choices
	for i, v := range choices.All() {
		if v == nil || v == j.Undefined {
			return nil, j.TypeErrorf("Cannot read properties of %s (reading 'delta')", protocol.StringOf(v))
		}
		choice := object(v)
		deltaValue := any(j.Undefined)
		if choice != nil {
			deltaValue = choice.Field("delta")
		}
		if deltaValue == nil || deltaValue == j.Undefined {
			return nil, j.TypeErrorf("Cannot read properties of %s (reading 'reasoning_content')", protocol.StringOf(deltaValue))
		}
		delta := object(deltaValue)
		if delta == nil {
			continue
		}
		reason, ok := delta.String("reasoning_content")
		if !ok {
			continue
		}
		delta = delta.ShallowCopyWithout("reasoning_content")
		if delta.Field("reasoning_text") == j.Undefined {
			delta.Set("reasoning_text", reason)
		}
		choice = choice.ShallowCopy()
		choice.Set("delta", delta)
		if out == choices {
			out = choices.ShallowCopy()
		}
		out.Set(i, choice)
	}
	if out == choices {
		return chunk, nil
	}
	result := chunk.ShallowCopy()
	result.Set("choices", out)
	return result, nil
}

func NormalizeVendorQwenOutbound(payload *j.Object) *j.Object {
	if payload.Field("reasoning_effort") != "none" {
		return payload
	}
	out := payload.ShallowCopy()
	out.Delete("reasoning_effort")
	out.Set("enable_thinking", false)
	return out
}

var (
	mistralRequestFields = []string{"model", "messages", "temperature", "top_p", "max_tokens", "stream", "stop", "random_seed", "response_format", "tools", "tool_choice",
		"presence_penalty", "frequency_penalty", "min_tokens", "repetition_penalty", "top_k", "logprobs", "top_logprobs", "prompt_logprobs", "top_prompt_logprobs", "n", "prediction",
		"parallel_tool_calls", "reasoning_effort", "prompt_mode", "guardrails", "prompt_cache_key", "service_tier", "safe_prompt"}
	mistralStreamOptionsFields = []string{"include_usage"}
	mistralMessageFieldsByRole = map[string][]string{
		"system": {"role", "content"}, "user": {"role", "content"},
		"assistant": {"role", "content", "tool_calls", "prefix"}, "tool": {"role", "content", "tool_call_id", "name"},
	}
	mistralToolCallFields     = []string{"id", "type", "function", "index"}
	mistralFunctionCallFields = []string{"name", "arguments"}
	mistralToolFields         = []string{"type", "function"}
	mistralFunctionFields     = []string{"name", "description", "parameters", "strict"}
)

func pickAllowed(source *j.Object, allowed []string) *j.Object {
	out := j.NewObject()
	for k, v := range source.All() {
		if slices.Contains(allowed, k) {
			out.Define(k, v)
		}
	}
	return out
}

func narrowChild(o *j.Object, fields []string) {
	if fn, ok := o.Object("function"); ok {
		o.Set("function", pickAllowed(fn, fields))
	}
}

func narrowMistralToolCall(v any) any {
	o := object(v)
	if o == nil {
		return v
	}
	out := pickAllowed(o, mistralToolCallFields)
	narrowChild(out, mistralFunctionCallFields)
	return out
}

func narrowMistralMessage(v any) (any, error) {
	m, err := protocol.ReadableObject(v, "role")
	if err != nil {
		return nil, err
	}
	role, err := protocol.ToString(m.Field("role"))
	if err != nil {
		return nil, err
	}
	fields, known := mistralMessageFieldsByRole[role]
	if !known {
		switch role {
		case "constructor", "__proto__", "toString", "valueOf", "hasOwnProperty", "isPrototypeOf", "propertyIsEnumerable", "toLocaleString", "__defineGetter__", "__defineSetter__", "__lookupGetter__", "__lookupSetter__":
			return nil, j.TypeErrorf("allowed.has is not a function")
		}
		return v, nil
	}
	out := pickAllowed(m, fields)
	if calls, ok := out.Array("tool_calls"); ok && m.Field("role") == "assistant" {
		mapped := j.NewArray()
		for _, call := range calls.All() {
			mapped.Append(narrowMistralToolCall(call))
		}
		out.Set("tool_calls", mapped)
	}
	return out, nil
}

func narrowMistralTool(v any) any {
	o := object(v)
	if o == nil {
		return v
	}
	out := pickAllowed(o, mistralToolFields)
	narrowChild(out, mistralFunctionFields)
	return out
}

func NormalizeVendorMistralOutbound(payload *j.Object) (*j.Object, error) {
	return narrowMistralFields(payload, true)
}

func narrowMistralFields(payload *j.Object, legacyTokenMapping bool) (*j.Object, error) {
	out := pickAllowed(payload, mistralRequestFields)
	if legacyTokenMapping && out.Field("max_tokens") == j.Undefined {
		out.Set("max_tokens", payload.Field("max_completion_tokens"))
	}
	messages, err := jsMapArray(payload.Field("messages"), "payload.messages")
	if err != nil {
		return nil, err
	}
	mapped := j.NewArray()
	for _, v := range messages.All() {
		m, err := narrowMistralMessage(v)
		if err != nil {
			return nil, err
		}
		mapped.Append(m)
	}
	out.Set("messages", mapped)
	if tools, ok := out.Array("tools"); ok {
		mapped := j.NewArray()
		for _, v := range tools.All() {
			mapped.Append(narrowMistralTool(v))
		}
		out.Set("tools", mapped)
	}
	if opts := pickAllowed(child(payload, "stream_options"), mistralStreamOptionsFields); opts.Len() != 0 {
		out.Set("stream_options", opts)
	}
	return out, nil
}
