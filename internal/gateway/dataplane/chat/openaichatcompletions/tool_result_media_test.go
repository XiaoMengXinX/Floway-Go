package openaichatcompletions

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestHoistToolResultMedia(t *testing.T) {
	image := fields("type", "image_url", "image_url", fields("url", "https://example.invalid/a"))
	audio := fields("type", "input_audio")
	file := fields("type", "file")
	other := fields("type", "custom")
	part := func(v any) *j.Object { return fields("type", "text", "text", v) }
	tool := func(id string, content any) *j.Object {
		return fields("role", "tool", "tool_call_id", id, "content", content)
	}
	user := func(parts ...j.Value) *j.Object { return fields("role", "user", "content", j.NewArray(parts...)) }
	function := fields("role", "function", "content", j.NewArray(image))
	assistant := fields("role", "assistant", "content", "done")
	input := fields("messages", j.NewArray(
		tool("a", j.NewArray(image)), function,
		tool("b", j.NewArray(part("hello"), audio, part("!"))), assistant,
		tool("c", j.NewArray(file)), tool("d", j.NewArray(part("ok"), other, image)),
	))
	want := fields("messages", j.NewArray(
		tool("a", "Image output is attached in the following user message."), function, tool("b", "hello!"),
		user(part("Image output from tool call a:"), image, part("Audio output from tool call b:"), audio), assistant,
		tool("c", "File output is attached in the following user message."), tool("d", "ok"),
		user(part("File output from tool call c:"), file, part("Attachments from tool call d:"), other, image),
	))
	if got := hoistToolResultMedia(input); !j.Equal(got, want) || j.Equal(input, got) {
		t.Fatalf("unexpected media result: %v", got)
	}
	missingID := fields("messages", j.NewArray(fields("role", "tool", "content", j.NewArray(image))))
	msgs, _ := hoistToolResultMedia(missingID).Array("messages")
	if !j.Equal(msgs.At(1), user(part("Image output from tool call undefined:"), image)) {
		t.Fatal(msgs)
	}
	for _, content := range []any{"ok", j.NewArray(part("only text")), j.NewArray(image, nil), j.NewArray(image, part(false))} {
		raw := fields("messages", j.NewArray(tool("a", content)))
		if hoistToolResultMedia(raw) != raw {
			t.Errorf("changed tool result %v", content)
		}
	}
}
