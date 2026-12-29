package common

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

// OpenAIErrorPayloadMessage describes the error reported by a stream chunk. ok
// is false if the chunk reports none.
func OpenAIErrorPayloadMessage(value jsonx.Value) (message string, ok bool) {
	chunk, _ := value.(*jsonx.Object)
	if text, _ := chunk.String("error"); text != "" {
		return text, true
	}
	detail, ok := chunk.Object("error")
	if !ok {
		return "", false
	}
	message, ok = detail.String("message")
	if !ok {
		message = JSONText(detail)
	}
	if errorType, _ := detail.String("type"); errorType != "" {
		message = errorType + ": " + message
	}
	return message, true
}

// IsOpenAIUsageOnlyEventShape reports whether a chunk carries usage and no
// output: its choices are absent or mere placeholders.
func IsOpenAIUsageOnlyEventShape(event jsonx.Value) bool {
	chunk, _ := event.(*jsonx.Object)
	if usage, _ := chunk.Get("usage"); usage == nil || usage == jsonx.Undefined {
		return false
	}
	choices, ok := chunk.Array("choices")
	if !ok {
		return false
	}
	for _, choice := range choices.All() {
		if !isPlaceholderChoice(choice) {
			return false
		}
	}
	return true
}

func isPlaceholderChoice(value jsonx.Value) bool {
	choice, ok := value.(*jsonx.Object)
	if !ok {
		// Arrays and raw numbers are JavaScript objects without these fields.
		_, isArray := value.(*jsonx.Array)
		return isArray || jsonx.IsRawNumber(value)
	}
	if text, _ := choice.String("text"); text != "" {
		return false
	}
	if reason, _ := choice.Get("finish_reason"); reason != nil && reason != jsonx.Undefined && reason != "" {
		return false
	}
	deltaValue := choice.Field("delta")
	if deltaValue == jsonx.Undefined {
		return true
	}
	switch delta := deltaValue.(type) {
	case nil:
		return true
	case *jsonx.Object:
		return delta.Len() == 0
	case *jsonx.Array:
		return delta.Len() == 0
	}
	return false
}
