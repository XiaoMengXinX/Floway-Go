package anthropicmessages

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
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

func TestSearchReplayLazyUserContent(t *testing.T) {
	text := j.NewText(j.BlobChunk(j.BlobRef{FileKey: "user", TextByteLength: 5 << 20}))
	in := fields("messages", j.NewArray(fields("role", "user", "content", text)))
	out, state, msg, err := prepareSearch(in)
	if err != nil || msg != "" || state.mode != "inactive" || out != in {
		t.Fatalf("lazy replay: %v %s %v", state, msg, err)
	}
}

func TestSearchTypeErrors(t *testing.T) {
	for _, tc := range []struct {
		in   *j.Object
		want string
	}{
		{fields("tools", fields()), "(payload.tools ?? []).flatMap is not a function"}, {fields("tools", j.NewArray(nil)), "Cannot read properties of null (reading 'type')"},
		{fields("messages", j.NewArray(fields("role", "user", "content", j.Int(1)))), "content.flatMap is not a function"},
		{fields("messages", j.NewArray(fields("role", "user"))), "Cannot read properties of undefined (reading 'flatMap')"},
		{fields("messages", j.NewArray(fields("role", "user", "content", j.NewArray(nil)))), "Cannot read properties of null (reading 'type')"},
		{fields("messages", j.NewArray(fields("role", "assistant", "content", j.NewArray(fields("type", "text", "citations", fields()))))), "block.citations.map is not a function"},
	} {
		_, _, _, err := prepareSearch(tc.in)
		if err == nil || err.Error() != tc.want {
			t.Errorf("want %s got %v", tc.want, err)
		}
	}
}

func TestSearchDomainListValidation(t *testing.T) {
	const prefix = "tools.1.web_search_20250305"
	const empty = ": Empty list of domains is ambiguous. Provide at least one domain or null."
	for _, tc := range []struct {
		allowed, blocked, max any
		want                  string
	}{
		{j.NewArray(), nil, nil, prefix + ".allowed_domains" + empty},
		{nil, j.NewArray(), j.Int(-1), prefix + ".blocked_domains" + empty},
		{j.NewArray(), j.NewArray("a.com"), nil, prefix + ": Specify only one of allowed_domains and blocked_domains."},
		{nil, j.NewArray(""), nil, prefix + ".blocked_domains: Expected a list of domains with optional paths."},
		{nil, nil, nil, ""},
	} {
		tool := fields("type", "web_search_20250305", "name", "web_search", "allowed_domains", tc.allowed, "blocked_domains", tc.blocked, "max_uses", tc.max)
		_, _, msg, err := prepareSearch(fields("tools", j.NewArray(fields("name", "other"), tool), "messages", j.NewArray()))
		if err != nil || msg != tc.want {
			t.Fatalf("got %q, %v, want %q", msg, err, tc.want)
		}
		if msg != "" {
			failure := core.OperationErrorOf(invalidSearch(msg))
			if failure.Head.Status != 400 || !j.Equal(failure.Protocol, fields("type", "error", "error", fields("type", "invalid_request_error", "message", tc.want))) {
				t.Fatal(failure)
			}
		}
	}
}
