package anthropicmessages

import (
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// FallbackMaxTokens is the max_tokens of a request if neither the client nor the
// model's output limit gives one.
const FallbackMaxTokens = 32768

// WebSearchErrorCodes are the known error codes of a failed web search.
var WebSearchErrorCodes = []string{
	"too_many_requests", "invalid_tool_input", "max_uses_exceeded", "query_too_long", "request_too_large", "unavailable",
}

// PromptTooLongMessage reports an exceeded context window. Claude Code compacts
// the conversation if an error contains its first words, whatever the type and
// status are, so they must not change.
const PromptTooLongMessage = "prompt is too long: your prompt is too long. " +
	"Please reduce the number of messages or use a model with a larger context window."

// PromptTooLongBody returns the body of an error response with
// [PromptTooLongMessage].
func PromptTooLongBody() []byte {
	return []byte(`{"type":"error","error":{"type":"invalid_request_error","message":` + jsonx.Quote(PromptTooLongMessage) + `}}`)
}

// ParseBetaHeader returns the feature names in an anthropic-beta header.
func ParseBetaHeader(value string) []string {
	var names []string
	for name := range strings.SplitSeq(value, ",") {
		if name = jsonx.Trim(name); name != "" {
			names = append(names, name)
		}
	}
	return names
}
