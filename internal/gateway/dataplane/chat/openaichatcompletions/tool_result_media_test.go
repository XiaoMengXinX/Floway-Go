package openaichatcompletions

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"testing"
)

func TestHoistToolResultMedia(t *testing.T) {
	input, err := j.Parse(`{"messages":[{"role":"tool","tool_call_id":"a","content":[{"type":"text","text":"hi"},{"type":"image_url","image_url":{"url":"https://example.invalid/a"}}]},{"role":"tool","tool_call_id":"b","content":"ok"},{"role":"assistant","content":"done"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	got := hoistToolResultMedia(input.(*j.Object))
	want, err := j.Parse(`{"messages":[{"role":"tool","tool_call_id":"a","content":[{"type":"text","text":"hi"}]},{"role":"tool","tool_call_id":"b","content":"ok"},{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/a"}}]},{"role":"assistant","content":"done"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if !j.Equal(got, want) || j.Equal(input, got) {
		t.Fatalf("unexpected media result: %v", got)
	}
}
