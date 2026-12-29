package chatcommon

import (
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func nonEmptyString(v any) bool { s, _ := v.(string); return s != "" }
func hasText(o *j.Object, keys ...string) bool {
	for _, k := range keys {
		if nonEmptyString(o.Field(k)) {
			return true
		}
	}
	return false
}

// Metering predicates have a bool-only signature. The pipeline catches thrown errors.
func tokenObject(v any, property string) *j.Object {
	o, err := protocol.ReadableObject(v, property)
	if err != nil {
		panic(err)
	}
	return o
}

func some(a *j.Array, property string, predicate func(*j.Object) bool) bool {
	for _, v := range a.All() {
		o := tokenObject(v, property)
		if predicate(o) {
			return true
		}
	}
	return false
}

var anthropicOutputBlockTypes = map[string]bool{
	"thinking": true, "redacted_thinking": true, "web_search_tool_result": true, "web_fetch_tool_result": true, "advisor_tool_result": true,
	"code_execution_tool_result": true, "bash_code_execution_tool_result": true, "text_editor_code_execution_tool_result": true,
	"tool_search_tool_result": true, "mcp_tool_result": true,
}

func hasAnthropicDeltaOutput(d *j.Object) bool {
	switch text(d, "type") {
	case "text_delta":
		return nonEmptyString(d.Field("text"))
	case "thinking_delta":
		return nonEmptyString(d.Field("thinking"))
	case "input_json_delta":
		return nonEmptyString(d.Field("partial_json"))
	case "citations_delta":
		return d.Field("citation") != j.Undefined
	}
	return false
}

func IsAnthropicMessagesFirstOutputToken(event *j.Object) bool {
	switch text(event, "type") {
	case "content_block_start":
		b := tokenObject(event.Field("content_block"), "type")
		switch kind := text(b, "type"); kind {
		case "text":
			return nonEmptyString(b.Field("text"))
		case "tool_use", "server_tool_use", "mcp_tool_use":
			return nonEmptyString(b.Field("name"))
		default:
			return anthropicOutputBlockTypes[kind]
		}
	case "content_block_delta":
		return hasAnthropicDeltaOutput(tokenObject(event.Field("delta"), "type"))
	}
	return false
}

func hasGeminiGenerateContentPartOutput(part *j.Object) bool {
	return nonEmptyString(part.Field("text")) || (part.Field("functionCall") != j.Undefined && nonEmptyString(tokenObject(part.Field("functionCall"), "name").Field("name"))) || part.Field("inlineData") != j.Undefined || part.Field("executableCode") != j.Undefined
}

func IsGeminiGenerateContentFirstOutputToken(event *j.Object) bool {
	return some(array(event, "candidates"), "content", func(c *j.Object) bool {
		return some(array(object(c, "content"), "parts"), "text", hasGeminiGenerateContentPartOutput)
	})
}

func hasResponsesText(part *j.Object) bool { return hasText(part, "text", "refusal") }

var responsesOutputItemTypes = map[string]bool{
	"message": true, "reasoning": true, "function_call": true, "custom_tool_call": true, "mcp_call": true, "mcp_approval_request": true,
	"web_search_call": true, "file_search_call": true, "computer_call": true, "tool_search_call": true, "program": true, "agent_message": true,
	"multi_agent_call": true, "code_interpreter_call": true, "local_shell_call": true, "shell_call": true, "apply_patch_call": true, "image_generation_call": true,
	"tool_search_output": true, "program_output": true, "multi_agent_call_output": true, "shell_call_output": true,
	"function_call_output": false, "custom_tool_call_output": false, "computer_call_output": false, "local_shell_call_output": false,
	"apply_patch_call_output": false, "additional_tools": false, "mcp_approval_response": false, "mcp_list_tools": false, "compaction": false,
	"compaction_summary": false, "context_compaction": false,
}

func isResponsesOutputItem(item *j.Object, added bool) bool {
	if item == nil {
		return false
	}
	if yes, ok := responsesOutputItemTypes[text(item, "type")]; ok {
		return yes
	}
	return added
}

func IsOpenAIResponsesFirstOutputToken(event *j.Object) bool {
	kind := text(event, "type")
	switch kind {
	case "response.output_item.added", "response.output_item.done":
		return isResponsesOutputItem(object(event, "item"), kind == "response.output_item.added")
	case "response.shell_call_output_content.delta":
		return hasText(tokenObject(event.Field("delta"), "stdout"), "stdout", "stderr")
	case "response.shell_call_output_content.done":
		return true
	case "response.completed", "response.incomplete", "response.failed":
		raw := tokenObject(event.Field("response"), "output").Field("output")
		output, ok := raw.(*j.Array)
		if !ok {
			tokenObject(raw, "some")
			panic(j.TypeErrorf("event.response.output.some is not a function"))
		}
		for _, v := range output.All() {
			if item, _ := v.(*j.Object); isResponsesOutputItem(item, false) {
				return true
			}
		}
		return false
	case "response.content_part.added", "response.content_part.done", "response.reasoning_summary_part.added", "response.reasoning_summary_part.done":
		return hasResponsesText(object(event, "part"))
	case "response.output_text.done", "response.reasoning.done", "response.reasoning_text.done", "response.reasoning_summary_text.done":
		return nonEmptyString(event.Field("text"))
	case "response.refusal.done":
		return nonEmptyString(event.Field("refusal"))
	case "response.function_call_arguments.done", "response.mcp_call_arguments.done":
		return nonEmptyString(event.Field("arguments"))
	case "response.custom_tool_call_input.done":
		return nonEmptyString(event.Field("input"))
	case "response.code_interpreter_call_code.done":
		return nonEmptyString(event.Field("code"))
	case "response.shell_call_command.added", "response.shell_call_command.done":
		return nonEmptyString(event.Field("command"))
	case "response.apply_patch_call_operation_diff.done":
		return nonEmptyString(event.Field("diff"))
	}
	return strings.HasPrefix(kind, "response.") && strings.HasSuffix(kind, ".delta") && nonEmptyString(event.Field("delta"))
}

func hasToolCallOutput(call *j.Object) bool {
	return hasText(object(call, "function"), "name", "arguments") || hasText(object(call, "custom"), "name", "input")
}

func hasReasoningDetailsOutput(details *j.Array) bool {
	return some(details, "type", func(d *j.Object) bool {
		switch text(d, "type") {
		case "reasoning.text":
			return nonEmptyString(d.Field("text"))
		case "reasoning.summary":
			return nonEmptyString(d.Field("summary"))
		}
		return false
	})
}

func hasReasoningItemsOutput(items *j.Array) bool {
	return some(items, "type", func(i *j.Object) bool {
		return text(i, "type") == "reasoning" && some(array(i, "summary"), "text", func(part *j.Object) bool { return nonEmptyString(part.Field("text")) })
	})
}

func IsOpenAIChatCompletionsFirstOutputToken(event *j.Object) bool {
	return some(array(event, "choices"), "delta", func(c *j.Object) bool {
		d := object(c, "delta")
		return hasText(d, "content", "refusal", "reasoning", "reasoning_content", "reasoning_text") ||
			hasText(object(d, "audio"), "data", "transcript") || hasText(object(d, "function_call"), "name", "arguments") ||
			some(array(d, "tool_calls"), "function", hasToolCallOutput) || hasReasoningDetailsOutput(array(d, "reasoning_details")) || hasReasoningItemsOutput(array(d, "reasoning_items"))
	})
}
