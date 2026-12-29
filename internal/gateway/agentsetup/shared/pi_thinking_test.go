package shared_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestPiBudgetPresence(t *testing.T) {
	t.Parallel()
	r := j.NewObject()
	r.Define("budget_tokens", j.Undefined)
	levels, ok := shared.PiThinkingLevelMap(r)
	if !ok || levels.Field("off") != "off" {
		t.Fatal("off must be available")
	}
	for _, key := range shared.PiThinkingLevels[1:] {
		if levels.Field(key) != nil {
			t.Errorf("unexpected %s", key)
		}
	}
	r.Set("can_disable", true)
	r.Set("effort", j.NewObject(j.M("supported", j.NewArray("low"))))
	levels, ok = shared.PiThinkingLevelMap(r)
	if !ok || levels.Field("off") != "none" {
		t.Fatal("expected none for undefined budget")
	}
	r.Set("budget_tokens", nil)
	levels, ok = shared.PiThinkingLevelMap(r)
	if !ok || levels.Field("off") != "off" {
		t.Fatal("expected off for null budget")
	}
}
