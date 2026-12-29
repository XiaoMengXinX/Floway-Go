package jsonx

import (
	"strings"
	"testing"
)

func BenchmarkCopyAssistantMessages(b *testing.B) {
	messages := make([]*Object, 512)
	for i := range messages {
		messages[i] = NewObject(
			M("role", "assistant"),
			M("content", strings.Repeat("abcdefgh", 128)),
			M("reasoning_text", "why"),
			M("reasoning_opaque", "opaque"),
			M("reasoning_items", NewArray()),
		)
	}
	b.ReportAllocs()
	for b.Loop() {
		for _, m := range messages {
			out := m.ShallowCopyWithout("reasoning_text", "reasoning_opaque", "reasoning_items")
			out.Set("reasoning_content", m.Field("reasoning_text"))
		}
	}
}
