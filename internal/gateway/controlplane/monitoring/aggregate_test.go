package monitoring_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/monitoring"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestUsageByUserFirstCostLimit(t *testing.T) {
	large := "1" + strings.Repeat("0", 399)
	small := "0." + strings.Repeat("0", 399) + "1"
	records := []contracts.UsageRecord{{
		KeyID: "k", Model: "m", Hour: "2026-06-01T03", Requests: 1,
		Metrics: []contracts.UsageMetricRecord{
			{Metric: "input_tokens", Quantity: large, UnitPrice: &large},
			{Metric: "output_tokens", Quantity: small, UnitPrice: &small},
		},
	}}
	_, err := monitoring.AggregateUsageByUserForDisplay(records, monitoring.BuildKeyToUserMap(nil))
	cost := "1" + strings.Repeat("0", 798) + "." + strings.Repeat("0", 799) + "1"
	var limit *jsonx.RangeError
	if !errors.As(err, &limit) || err.Error() != "right decimal must have at most 1000 significant digits: "+jsonx.Quote(cost) {
		t.Fatalf("expected RangeError for first record cost, got %v", err)
	}
}
