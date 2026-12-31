package openairesponses

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"testing"
)

func TestReasoningAccountingCanonicalResponsesEvent(t *testing.T) {
	for _, mode := range []string{"auto", "exclusive", "inclusive"} {
		total := int64(22)
		if mode == "exclusive" {
			total = 15
		}
		u, err := j.Parse(`{"input_tokens":10,"output_tokens":5,"output_tokens_details":{"reasoning_tokens":7}}`)
		if err != nil {
			t.Fatal(err)
		}
		usage := u.(*j.Object)
		usage.Set("total_tokens", j.Int(total))
		event := j.NewObject(j.M("type", "response.completed"), j.M("response", j.NewObject(j.M("usage", usage))))
		out, err := rewriteUsage(event, false, "test/model", mode)
		if mode == "inclusive" {
			if err == nil {
				t.Fatal("invalid inclusive usage accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		n := obj(obj(out, "response"), "usage")
		if n.Field("output_tokens") != j.Int(12) || n.Field("total_tokens") != j.Int(22) {
			t.Fatal("canonical count mismatch")
		}
		bill, err := billableEvent(out)
		if err != nil || bill.Field("output") != j.Int(12) {
			t.Fatal("meter mismatch", err)
		}
		if usage.Field("output_tokens") != j.Int(5) {
			t.Fatal("original mutated")
		}
	}
}
