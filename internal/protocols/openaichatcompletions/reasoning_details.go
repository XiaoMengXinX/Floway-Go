package openaichatcompletions

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// accumulateReasoningDetails appends incoming to current, modifying current
// when it is a list. A detail that continues the last one is merged with it.
// Values that are not lists replace what was there.
func accumulateReasoningDetails(current, incoming jsonx.Value) jsonx.Value {
	return accumulateReasoningBlocks(current, incoming, false)
}

func accumulateReasoningBlocks(current, incoming jsonx.Value, thinking bool) jsonx.Value {
	fragments, ok := incoming.(*jsonx.Array)
	if !ok {
		return incoming
	}
	details, _ := current.(*jsonx.Array)
	if details == nil {
		details = jsonx.NewArray()
	}
	for _, fragment := range fragments.All() {
		if last := details.Len() - 1; last >= 0 {
			if merged, ok := mergeReasoningBlock(details.At(last), fragment, thinking); ok {
				details.Set(last, merged)
				continue
			}
		}
		details.Append(fragment)
	}
	return details
}

// reasoningDetailKeys identify a detail. Fragments may leave them out.
var reasoningDetailKeys = []string{"id", "index", "format"}

func mergeReasoningBlock(previous, next jsonx.Value, thinking bool) (*jsonx.Object, bool) {
	left, ok := previous.(*jsonx.Object)
	right, okRight := next.(*jsonx.Object)
	kind, _ := left.String("type")
	if nextKind, _ := right.String("type"); !ok || !okRight || kind != nextKind {
		return nil, false
	}
	keys := reasoningDetailKeys
	var textKey string
	if thinking {
		if kind != "thinking" {
			return nil, false
		}
		textKey = "thinking"
		keys = []string{"index"}
	} else {
		switch kind {
		case "reasoning.text":
			textKey = "text"
		case "reasoning.summary":
			textKey = "summary"
		default:
			return nil, false
		}
	}
	for _, key := range keys {
		a, _ := left.Get(key)
		b, _ := right.Get(key)
		if hasDetailValue(a) && hasDetailValue(b) && !sameReasoningDetailKey(key, a, b) {
			return nil, false
		}
	}
	leftText, okLeft := optionalText(left, textKey)
	rightText, okRight := optionalText(right, textKey)
	if !okLeft || !okRight {
		return nil, false
	}

	merged := left.ShallowCopy()
	merged.Assign(right)
	if leftText != nil {
		text := *leftText
		if rightText != nil {
			text = jsonx.Concat(text, *rightText)
		}
		merged.Set(textKey, text)
	}
	for _, key := range keys {
		if value, _ := left.Get(key); hasDetailValue(value) && !hasDetailValue(merged.Field(key)) {
			merged.Set(key, value)
		}
	}
	if signature, _ := left.String("signature"); (kind == "reasoning.text" || thinking) && signature != "" {
		merged.Set("signature", signature)
	}
	return merged, true
}

func hasDetailValue(value jsonx.Value) bool { return value != nil && value != jsonx.Undefined }

// optionalText returns a member that is a text, or nil if it is null or missing.
// ok is false if it is something else.
func optionalText(detail *jsonx.Object, key string) (text *string, ok bool) {
	value := detail.Field(key)
	if !hasDetailValue(value) {
		return nil, true
	}
	s, valid := value.(string)
	return &s, valid
}

func sameReasoningDetailKey(key string, a, b jsonx.Value) bool {
	left, isNumber := a.(jsonx.Number)
	right, areNumbers := b.(jsonx.Number)
	if key != "index" || !isNumber || !areNumbers {
		// The reference compares raw numbers by identity.
		return a == b && !jsonx.IsRawNumber(a)
	}
	leftInteger, okLeft := left.SafeInteger()
	rightInteger, okRight := right.SafeInteger()
	if okLeft && okRight {
		return leftInteger == rightInteger
	}
	return left.String() == right.String()
}
