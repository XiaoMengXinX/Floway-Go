package composition

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
)

// WithBudgetEffort applies target-specific thresholds to a numeric budget.
// An explicit effort wins; unconfigured callers retain the legacy mapping.
func WithBudgetEffort(h ir.Header, thresholds *jsonx.Object) ir.Header {
	if thresholds == nil || (h.Settings.Field("reasoning_effort") != nil && h.Settings.Field("reasoning_effort") != jsonx.Undefined) {
		return h
	}
	budget, ok := jsonx.ReadFinite(h.Settings.Field("reasoning_budget"))
	low, okLow := jsonx.ReadFinite(thresholds.Field("lowMax"))
	medium, okMedium := jsonx.ReadFinite(thresholds.Field("mediumMax"))
	high, okHigh := jsonx.ReadFinite(thresholds.Field("highMax"))
	if !ok || !okLow || !okMedium || !okHigh || low <= 0 || low >= medium || medium >= high {
		return h
	}
	effort := "xhigh"
	switch {
	case budget <= 0:
		effort = "none"
	case budget <= low:
		effort = "low"
	case budget <= medium:
		effort = "medium"
	case budget <= high:
		effort = "high"
	}
	h.Settings = h.Settings.ShallowCopy()
	h.Settings.Set("reasoning_effort", effort)
	return h
}
