package composition

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"testing"
)

func TestWithBudgetEffort(t *testing.T) {
	thresholds := jsonx.NewObject(jsonx.M("lowMax", jsonx.Int(2)), jsonx.M("mediumMax", jsonx.Int(4)), jsonx.M("highMax", jsonx.Int(8)))
	for _, tc := range []struct {
		budget int64
		want   string
	}{{0, "none"}, {2, "low"}, {4, "medium"}, {8, "high"}, {9, "xhigh"}} {
		h := ir.Header{Settings: jsonx.NewObject(jsonx.M("reasoning_budget", jsonx.Int(tc.budget)))}
		got := WithBudgetEffort(h, thresholds)
		if got.Settings.Field("reasoning_effort") != tc.want || h.Settings.Has("reasoning_effort") {
			t.Fatalf("budget %d: %v", tc.budget, got.Settings)
		}
		h.Settings.Set("reasoning_effort", "high")
		if WithBudgetEffort(h, thresholds).Settings.Field("reasoning_effort") != "high" {
			t.Fatal("explicit effort lost")
		}
	}
}
