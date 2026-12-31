package chatcommon

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

// TokenCountOperation maps a chat wire protocol to its scalar count operation.
func TokenCountOperation(api core.ProtocolOp) core.ProtocolOp {
	switch api {
	case core.OpenAIResponses:
		return core.OpenAIResponsesInputTokens
	case core.AnthropicMessages:
		return core.AnthropicMessagesCountTokens
	case core.GeminiGenerateContent:
		return core.GeminiGenerateContentCountTokens
	}
	return ""
}

// PickTokenCountTarget prefers the native operation, then a usable configured
// fallback. Unknown upstream kinds can still be resolved by lazy plugin loading.
func PickTokenCountTarget(kind string, model *j.Object, source core.ProtocolOp) core.ProtocolOp {
	endpoints, _ := model.Object("endpoints")
	reg, known := core.Registry.Find(kind)
	isAvailable := func(api core.ProtocolOp) bool {
		count := TokenCountOperation(api)
		return count != "" && endpoints.Has(string(api)) && (!known || reg.Pipelines[count] != nil)
	}
	if isAvailable(source) {
		return source
	}
	options, _ := model.Object("options")
	preference, _ := options.String(string(source) + "TargetProtocol")
	if isAvailable(core.ProtocolOp(preference)) {
		return core.ProtocolOp(preference)
	}
	// Count routes use their source protocol's configured priority, omitting
	// Chat Completions because it has no scalar token-count operation.
	order := []core.ProtocolOp{core.OpenAIResponses, core.AnthropicMessages, core.GeminiGenerateContent}
	if source == core.GeminiGenerateContent {
		order = []core.ProtocolOp{core.AnthropicMessages, core.OpenAIResponses}
	}
	for _, api := range order {
		if api != source && isAvailable(api) {
			return api
		}
	}
	return ""
}

// ProjectTokenCountPayload removes generation-only fields before translating
// a count request's wire shape. Present nulls are preserved.
func ProjectTokenCountPayload(api core.ProtocolOp, payload *j.Object) *j.Object {
	var keys []string
	switch api {
	case core.OpenAIResponses:
		keys = []string{"input", "conversation", "instructions", "parallel_tool_calls", "personality", "previous_response_id", "reasoning", "text", "tool_choice", "tools", "truncation"}
	case core.AnthropicMessages:
		keys = []string{"messages", "cache_control", "compaction", "context_management", "mcp_servers", "output_config", "output_format", "speed", "system", "thinking", "tool_choice", "tools"}
	default:
		return payload
	}
	result := j.NewObject()
	for _, key := range keys {
		if v := payload.Field(key); v != j.Undefined {
			result.Set(key, v)
		}
	}
	return result
}
