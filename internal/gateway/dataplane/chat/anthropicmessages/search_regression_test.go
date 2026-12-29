package anthropicmessages

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"testing"
)

func TestSearchReplayOrderAndCitations(t *testing.T) {
	use := func(id string) *j.Object { return fields("type", "server_tool_use", "id", id, "name", "web_search") }
	result := func(id string) *j.Object {
		return fields("type", "web_search_tool_result", "tool_use_id", id, "content", j.NewArray())
	}
	citation := fields("type", "text", "citations", j.NewArray("a"))
	payload := func(blocks ...any) *j.Object {
		return fields("messages", j.NewArray(fields("role", "assistant", "content", j.NewArray(blocks...))))
	}
	in := payload(citation)
	out, state, msg, err := prepareSearch(in)
	if err != nil || msg != "" || state.mode != "inactive" || out != in {
		t.Fatal(state, msg, err)
	}
	out, _, msg, err = prepareSearch(payload(use("a"), use("b"), result("b"), result("a"), citation))
	if err != nil || msg != "" {
		t.Fatal(msg, err)
	}
	messages := array(out.Field("messages"))
	blocks := array(object(messages.At(1)).Field("content"))
	if object(blocks.At(0)).Field("tool_use_id") != "b" || object(blocks.At(1)).Field("tool_use_id") != "a" {
		t.Fatal(blocks)
	}
}
func TestSearchTypeErrors(t *testing.T) {
	domains := func(v any) *j.Object {
		return fields("tools", j.NewArray(fields("type", "web_search_20250305", "allowed_domains", v)))
	}
	for _, tc := range []struct {
		in   *j.Object
		want string
	}{
		{domains("foo"), "domains?.map is not a function"}, {domains(j.NewArray(j.Int(3))), "domain.trim is not a function"},
		{fields("tools", fields()), "(payload.tools ?? []).flatMap is not a function"}, {fields("tools", j.NewArray(nil)), "Cannot read properties of null (reading 'type')"},
		{fields("messages", j.NewArray(fields("role", "user"))), "Cannot read properties of undefined (reading 'flatMap')"},
		{fields("messages", j.NewArray(fields("role", "user", "content", j.NewArray(nil)))), "Cannot read properties of null (reading 'type')"},
		{fields("messages", j.NewArray(fields("role", "assistant", "content", j.NewArray(fields("type", "text", "citations", fields()))))), "block.citations.some is not a function"},
	} {
		_, _, _, err := prepareSearch(tc.in)
		if err == nil || err.Error() != tc.want {
			t.Errorf("want %s got %v", tc.want, err)
		}
	}
}
