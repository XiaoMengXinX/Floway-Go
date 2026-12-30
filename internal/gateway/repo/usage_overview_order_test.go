package repo

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestUsageOverviewRequestErrorOrder(t *testing.T) {
	const start, second = "2026-06-01T00", "2026-06-01T01"
	const limit = 9007199254740991
	q := UsageOverviewQuery{OverviewRange: OverviewRange{
		OverviewScope: OverviewScope{Start: start, End: "2026-06-01T02", IsAdmin: true},
		Bucket:        OverviewBucket{Origin: start, Hours: 1},
	}}
	store := New(overviewDatabase(t), Options{}).Usage
	for _, r := range []contracts.UsageRecord{
		{KeyID: "1", Model: "z", Hour: start, Requests: limit},
		{KeyID: "2", Model: "z", Hour: start, Requests: 1},
		{KeyID: "1", Model: "b", Hour: second, Requests: limit},
		{KeyID: "2", Model: "b", Hour: second, Requests: 2},
	} {
		if err := store.Set(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}

	// Facet "a" puts the bucket with overflowing model "z" before model "b".
	tiny := "0." + strings.Repeat("0", 399) + "1"
	for _, price := range []string{"1", "1" + strings.Repeat("0", 399)} {
		if err := store.Set(t.Context(), contracts.UsageRecord{
			KeyID: "3", Model: "a", Hour: start, Requests: 1,
			Metrics: []contracts.UsageMetricRecord{
				{Metric: "input_tokens", Quantity: "0", UnitPrice: &price},
				{Metric: "output_tokens", Quantity: tiny, UnitPrice: &tiny},
			},
		}); err != nil {
			t.Fatal(err)
		}
		_, err := store.QueryOverview(t.Context(), q)
		const want = "Usage overview requests exceeds the safe integer range: 9007199254740992"
		var overflow *jsonx.RangeError
		if !errors.As(err, &overflow) || err.Error() != want {
			t.Errorf("%d-digit price: got %v, want RangeError %q", len(price), err, want)
		}
	}
}

func TestUsageOverviewEquivalentGroupOrder(t *testing.T) {
	metric := []contracts.UsageMetricRecord{{Metric: "input_tokens", Quantity: "1"}}
	q := UsageOverviewQuery{OverviewRange: OverviewRange{
		OverviewScope: OverviewScope{Start: "2026-06-01T00", End: "2026-06-01T01", IsAdmin: true},
	}}
	for _, tc := range []struct {
		name        string
		low, high   string // Equal by locale, ascending by text.
		lowMetrics  []contracts.UsageMetricRecord
		highMetrics []contracts.UsageMetricRecord
		highFirst   bool
	}{
		{"metrics on later text", "e\u0301", "\u00e9", nil, metric, true},
		{"metrics on earlier text", "e\u0301", "\u00e9", metric, nil, false},
		{"soft hyphen", "ab", "a\u00adb", nil, metric, true},
		{"both with metrics", "e\u0301", "\u00e9", metric, metric, false},
		{"neither with metrics", "e\u0301", "\u00e9", nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := New(overviewDatabase(t), Options{}).Usage
			for _, r := range []contracts.UsageRecord{
				{Model: "z", Metrics: metric},
				{Model: tc.high, Metrics: tc.highMetrics},
				{Model: tc.low, Metrics: tc.lowMetrics},
				{Model: "A"},
			} {
				r.KeyID, r.Upstream, r.Hour, r.Requests = "k", &r.Model, q.Start, 1
				if err := store.Set(t.Context(), r); err != nil {
					t.Fatal(err)
				}
			}
			rows, err := store.QueryOverview(t.Context(), q)
			if err != nil || len(rows) != 1 {
				t.Fatalf("overview: %+v, %v", rows, err)
			}
			want := []string{"A", tc.low, tc.high, "z"}
			if tc.highFirst {
				want[1], want[2] = want[2], want[1]
			}
			for axis, prefix := range map[string]string{"model": "", "upstream": contracts.UsageUpstreamDimensionPrefix} {
				var got []string
				for _, r := range rows[0].Axes[axis] {
					got = append(got, strings.TrimPrefix(r.Group, prefix))
				}
				if !slices.Equal(got, want) {
					t.Errorf("%s order = %+q, want %+q", axis, got, want)
				}
			}
		})
	}
}
