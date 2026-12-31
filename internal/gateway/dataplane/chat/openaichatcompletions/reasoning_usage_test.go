package openaichatcompletions

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"testing"
)

func TestReasoningAccountingCanonicalChatUsage(t *testing.T) {
	for _, tc := range []struct {
		mode, payload         string
		wantTotal, wantOutput int64
		fail                  bool
	}{
		{"auto", `{"prompt_tokens":10,"completion_tokens":5,"total_tokens":22,"reasoning_tokens":7}`, 22, 12, false},
		{"exclusive", `{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"reasoning_tokens":7}`, 22, 12, false},
		{"inclusive", `{"prompt_tokens":10,"completion_tokens":8,"total_tokens":25,"reasoning_tokens":7}`, 25, 8, false},
		{"inclusive", `{"prompt_tokens":10,"completion_tokens":5,"total_tokens":22,"reasoning_tokens":7}`, 0, 0, true},
		{"auto", `{"prompt_tokens":10,"completion_tokens":5,"reasoning_tokens":7}`, 0, 0, true},
		{"auto", `{"prompt_tokens":6,"completion_tokens":5,"total_tokens":22,"prompt_cache_hit_tokens":4,"reasoning_tokens":7}`, 22, 12, false},
	} {
		usage := atomicObject(t, tc.payload)
		out, err := NormalizeUsageObject(usage, usage.Has("prompt_cache_hit_tokens"), "test/model", tc.mode)
		if tc.fail {
			if err == nil {
				t.Fatal("invalid reasoning usage accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if out.Field("completion_tokens") != j.Int(tc.wantOutput) || out.Field("total_tokens") != j.Int(tc.wantTotal) {
			t.Fatal("canonical counts mismatch")
		}
		bill, err := billableUsageFromUsage(out, j.Undefined)
		if err != nil || bill.Field("output") != j.Int(tc.wantOutput) {
			t.Fatal("meter mismatch", err)
		}
	}
}
