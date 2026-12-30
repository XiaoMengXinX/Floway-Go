package repo

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestUsageOverviewDecimalTermOrder(t *testing.T) {
	large := "1" + strings.Repeat("0", 399)
	small := "0." + strings.Repeat("0", 399) + "1"
	fraction := "." + strings.Repeat("0", 799) + "1"
	extremes := "1" + strings.Repeat("0", 798) + fraction
	high := contracts.UsageMetricRecord{Metric: "input_tokens", Quantity: large, UnitPrice: &large}
	low := contracts.UsageMetricRecord{Metric: "input_tokens", Quantity: small, UnitPrice: &small}
	one := contracts.UsageMetricRecord{Metric: "input_tokens", Quantity: "1", UnitPrice: new("1")}
	three := contracts.UsageMetricRecord{Metric: "input_tokens", Quantity: "3", UnitPrice: new("1")}
	q := UsageOverviewQuery{OverviewRange: OverviewRange{
		OverviewScope: OverviewScope{Start: "2026-05-31T00", End: "2026-06-15T00", IsAdmin: true},
		Bucket:        OverviewBucket{Origin: "2026-05-31T00", Hours: 24},
	}}
	for _, tc := range []struct {
		name     string
		records  [][]contracts.UsageMetricRecord
		wantCost string
	}{
		{"large first", [][]contracts.UsageMetricRecord{{high}, {low}, {one}}, "1" + strings.Repeat("0", 797) + "1" + fraction},
		{"large last", [][]contracts.UsageMetricRecord{{three}, {low}, {high}}, ""},
		{"repeated term", [][]contracts.UsageMetricRecord{{low}, {high}, {high}}, "2" + strings.Repeat("0", 798) + fraction},
		{"single record", [][]contracts.UsageMetricRecord{{high, {Metric: "output_tokens", Quantity: small, UnitPrice: &small}}}, extremes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := New(overviewDatabase(t), Options{}).Usage
			for i, metrics := range tc.records {
				err := store.Set(t.Context(), contracts.UsageRecord{
					KeyID: strconv.Itoa(i), Model: "m", Hour: "2026-06-01T03", Requests: 1,
					Metrics: metrics,
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			rows, err := store.QueryOverview(t.Context(), q)
			if tc.wantCost == "" {
				var limit *jsonx.RangeError
				if !errors.As(err, &limit) || err.Error() != "left decimal must have at most 1000 significant digits: "+jsonx.Quote(extremes) {
					t.Fatalf("expected RangeError for intermediate cost, got %v", err)
				}
				return
			}
			if err != nil || len(rows) != 1 {
				t.Fatalf("overview: %d buckets, %v", len(rows), err)
			}
			for _, axis := range []string{"none", "model", "userId", "upstream"} {
				groups := rows[0].Axes[axis]
				if len(groups) != 1 || groups[0].Cost == nil || *groups[0].Cost != tc.wantCost {
					t.Errorf("%s: unexpected totals %+v", axis, groups)
				}
			}
		})
	}
}

func TestUsageOverviewGroupCosts(t *testing.T) {
	db := overviewDatabase(t)
	execStoredRow(t, db, `INSERT INTO usage(key_id,model,hour,metric,quantity,unit_price) VALUES
	('k','z','2026-01-01T00','input_tokens','2','0.1'),
	('k','a','2026-01-01T00','input_tokens','3','0.2'),
	('k','z','2026-01-01T01','input_tokens','1','0.01')`)
	q := UsageOverviewQuery{OverviewRange: OverviewRange{OverviewScope: OverviewScope{Start: "2026-01-01T00", End: "2026-01-01T02", IsAdmin: true}}}
	rows, err := New(db, Options{}).Usage.QueryOverview(t.Context(), q)
	if err != nil || len(rows) != 1 {
		t.Fatalf("overview: %+v, %v", rows, err)
	}
	v := rows[0].DimensionValues
	if v.KeyIDs == nil || len(v.KeyIDs) != 0 || !slices.Equal(v.Models, []string{"a", "z"}) || !slices.Equal(v.UserIDs, []int64{0}) {
		t.Fatalf("dimensions: %+v", v)
	}
	for axis, costs := range map[string][]string{"none": {"0.81"}, "model": {"0.6", "0.21"}, "userId": {"0.81"}} {
		groups := rows[0].Axes[axis]
		if len(groups) != len(costs) {
			t.Fatalf("%s: %+v", axis, groups)
		}
		for i, want := range costs {
			if got := groups[i].Cost; got == nil || *got != want {
				t.Errorf("%s %s: cost = %v, want %s", axis, groups[i].Group, got, want)
			}
		}
	}
}

func TestUsageOverviewDecimalBoundaries(t *testing.T) {
	large := "1" + strings.Repeat("0", 399)
	small := "0." + strings.Repeat("0", 399) + "1"
	type term struct{ metric, quantity, price string }
	high := term{"input_tokens", large, large}
	low := term{"input_tokens", small, small}
	three := term{"input_tokens", "3", "1"}
	page := []term{{"input_tokens", "9", small}, high}
	for n := 20; n <= 82; n++ {
		page = append(page, term{"input_tokens", strconv.Itoa(n), "1"})
	}
	q := UsageOverviewQuery{OverviewRange: OverviewRange{
		OverviewScope: OverviewScope{Start: "2026-06-01T00", End: "2026-06-02T00", IsAdmin: true},
		Bucket:        OverviewBucket{Origin: "2026-06-01T00", Hours: 1},
	}}
	for _, tc := range []struct {
		name     string
		terms    []term
		requests int64
		overflow bool
	}{
		{"later metric", []term{high, three, {"input_cache_read_tokens", small, small}}, 1, false},
		{"earlier metric", []term{{"output_tokens", small, small}, high, three}, 1, true},
		{"full page", page[:64], 1, false},
		{"next page", page, 1, true},
		{"repeated term stays on first page", append(slices.Clone(page[:64]), high), 1, false},
		{"unpriced term occupies a slot", append(slices.Clone(page[:64]), term{"input_tokens", "2", ""}), 1, true},
		{"cost before request count", []term{high, low, three}, 9007199254740991, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := New(overviewDatabase(t), Options{}).Usage
			for i, v := range tc.terms {
				n := int64(1)
				if i == 0 {
					n = tc.requests
				}
				metric := contracts.UsageMetricRecord{Metric: v.metric, Quantity: v.quantity}
				if v.price != "" {
					metric.UnitPrice = &v.price
				}
				if err := store.Set(t.Context(), contracts.UsageRecord{
					KeyID: strconv.Itoa(i), Model: "m", Hour: "2026-06-01T03", Requests: n, Metrics: []contracts.UsageMetricRecord{metric},
				}); err != nil {
					t.Fatal(err)
				}
			}
			rows, err := store.QueryOverview(t.Context(), q)
			if tc.overflow {
				var limit *jsonx.RangeError
				if !errors.As(err, &limit) || !strings.HasPrefix(err.Error(), "left decimal must have at most 1000 significant digits: ") {
					t.Fatalf("expected decimal operand overflow, got %v", err)
				}
			} else if err != nil || len(rows) != 1 || rows[0].Axes["none"][0].Cost == nil {
				t.Fatalf("overview: %d buckets, %v", len(rows), err)
			}
		})
	}
	for _, tc := range []struct{ name, model, costHour, requestHour, prefix string }{
		{"earlier facet", "a", "2026-06-01T00", "2026-06-01T01", "Usage overview requests exceeds"},
		{"later facet", "z", "2026-06-01T00", "2026-06-01T01", "left decimal must have"},
		{"numeric bucket", "m", "2026-06-01T02", "2026-06-01T00", "left decimal must have"},
		{"monthly bucket", "m", "2026-06-01T08", "2026-06-01T00", "left decimal must have"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := q
			switch tc.name {
			case "monthly bucket":
				q.Bucket = OverviewBucket{Calendar: "month", TimezoneOffsetMinutes: 480}
				q.HourlyBuckets = []jsonx.Value{"2026-05", "2026-07"}
			case "numeric bucket":
				q.Bucket.Hours = 2
				q.HourlyBuckets = []jsonx.Value{jsonx.Int(2), jsonx.Int(3), jsonx.Int(0)}
			}
			store := New(overviewDatabase(t), Options{}).Usage
			for i, v := range []term{high, low, three} {
				if err := store.Set(t.Context(), contracts.UsageRecord{
					KeyID: strconv.Itoa(i), Model: "m", Hour: tc.costHour, Requests: 1,
					Metrics: []contracts.UsageMetricRecord{{Metric: v.metric, Quantity: v.quantity, UnitPrice: &v.price}},
				}); err != nil {
					t.Fatal(err)
				}
			}
			for i, n := range []int64{9007199254740991, 1} {
				if err := store.Set(t.Context(), contracts.UsageRecord{
					KeyID: strconv.Itoa(i), Model: tc.model, Hour: tc.requestHour, Requests: n,
				}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := store.QueryOverview(t.Context(), q); err == nil || !strings.HasPrefix(err.Error(), tc.prefix) {
				t.Fatalf("first error = %v, want prefix %q", err, tc.prefix)
			}
		})
	}
}
