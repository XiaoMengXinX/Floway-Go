package monitoring_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/monitoring"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	h := testvec.Handlers{
		"shiftMonitoringHour": func(c *testvec.Case) {
			c.Check(monitoring.ShiftMonitoringHour(testvec.Arg[string](c, 0), testvec.Arg[j.Number](c, 1).Float64()))
		},
		"planMonitoringSlices":         planVector,
		"readMonitoringOverviewWindow": windowVector,
		"aggregate":                    aggregateVector, "coordinates": aggregateVector,
	}
	for _, name := range []string{"tokenUsage", "webSearchUsage", "tokenUsageOverview", "performanceOverview", "upstreamMetrics"} {
		h[name] = func(c *testvec.Case) {
			s := cptest.New(c)
			monitoring.Register(s.Mux, monitoring.Deps{Repo: s.Repo, Now: s.Now})
			s.Run(c)
		}
	}
	testvec.RunWith(t, testvec.Options{Markers: cptest.Markers}, h)
}

func windowVector(c *testvec.Case) {
	w, err := monitoring.ReadMonitoringOverviewWindow(testvec.Arg[*j.Object](c, 0))
	if err != nil {
		c.Check(j.NewObject(j.M("type", "error"), j.M("error", err.Error())), nil)
		return
	}
	o := j.NewObject(j.M("start", w.Start), j.M("end", w.End), j.M("bucket", w.Bucket))
	if w.TimeZone != nil {
		o.Set("timeZone", *w.TimeZone)
	}
	o.Set("timezoneOffsetMinutes", j.Float(w.TimezoneOffsetMinutes))
	c.Check(j.NewObject(j.M("type", "ok"), j.M("value", o)), nil)
}

func planVector(c *testvec.Case) {
	var previous *string
	if s, ok := c.Arg(3).(string); ok {
		previous = &s
	}
	var b repo.OverviewBucket
	if o, ok := c.Arg(4).(*j.Object); ok {
		b.Calendar, _ = o.String("calendar")
		b.Origin, _ = o.String("origin")
		hours, _ := o.Number("hours")
		offset, _ := o.Number("timezoneOffsetMinutes")
		b.Hours = int64(hours.Float64())
		b.TimezoneOffsetMinutes = offset.Float64()
	}
	p, err := monitoring.PlanMonitoringSlices(testvec.Arg[string](c, 0), testvec.Arg[string](c, 1), testvec.Arg[string](c, 2), previous, b)
	c.Check(j.NewObject(j.M("scanStart", p.ScanStart), j.M("windowEnd", p.WindowEnd), j.M("cursor", p.Cursor), j.M("reset", p.Reset), j.M("hourlyBuckets", j.NewArray(p.HourlyBuckets...))), err)
}

func aggregateVector(c *testvec.Case) {
	var owners *j.Object
	if len(c.Args()) > 1 {
		var keys []*repo.APIKey
		for _, entry := range testvec.Arg[*testvec.Map](c, 1).Entries {
			keys = append(keys, &repo.APIKey{ID: entry[0].(string), UserID: int64(entry[1].(j.Number).Float64())})
		}
		owners = monitoring.BuildKeyToUserMap(keys)
	}
	var usage []contracts.UsageRecord
	var search []contracts.WebSearchUsageRecord
	for _, item := range testvec.Arg[*j.Array](c, 0).All() {
		v := item.(*j.Object)
		key, _ := v.String("keyId")
		hour, _ := v.String("hour")
		n, _ := v.Number("requests")
		if backend, ok := v.String("backend"); ok {
			action, _ := v.String("action")
			search = append(search, contracts.WebSearchUsageRecord{KeyID: key, Hour: hour, Backend: contracts.WebSearchBackendName(backend), Action: action, Requests: int64(n.Float64())})
			continue
		}
		r := contracts.UsageRecord{KeyID: key, Hour: hour, Requests: int64(n.Float64())}
		r.Model, _ = v.String("model")
		if upstream, ok := v.String("upstream"); ok {
			r.Upstream = &upstream
		}
		r.PricingSelector, _ = v.Object("pricingSelector")
		metrics, _ := v.Array("metrics")
		for _, m := range metrics.All() {
			o := m.(*j.Object)
			var metric contracts.UsageMetricRecord
			metric.Metric, _ = o.String("metric")
			metric.Quantity, _ = o.String("quantity")
			if price, ok := o.String("unitPrice"); ok {
				metric.UnitPrice = &price
			}
			r.Metrics = append(r.Metrics, metric)
		}
		usage = append(usage, r)
	}
	switch c.Raw.Field("symbol") {
	case "aggregateUsageForDisplay":
		c.Check(monitoring.AggregateUsageForDisplay(usage))
	case "aggregateUsageByUserForDisplay":
		c.Check(monitoring.AggregateUsageByUserForDisplay(usage, owners))
	case "aggregateWebSearchUsageByKey":
		c.Check(monitoring.AggregateWebSearchUsageByKey(search), nil)
	case "aggregateWebSearchUsageByUser":
		c.Check(monitoring.AggregateWebSearchUsageByUser(search, owners), nil)
	default:
		c.Fatal(c.Raw.Field("symbol"))
	}
}

func TestOwnerOrder(t *testing.T) {
	t.Parallel()
	owners := monitoring.BuildKeyToUserMap([]*repo.APIKey{{ID: "b", UserID: 1}, {ID: "1", UserID: 2}, {ID: "b", UserID: 3}})
	if diff := testvec.Diff(j.NewArray("b", "1"), owners.Keys()); diff != "" {
		t.Error(diff)
	}
	if owners.Field("b") != j.Int(3) {
		t.Error("expected the latest owner")
	}
}

func TestFractionalCalendarOffset(t *testing.T) {
	t.Parallel()
	b := repo.OverviewBucket{Calendar: "month", TimezoneOffsetMinutes: 0.5}
	plan, err := monitoring.PlanMonitoringSlices("2026-05-31T00", "2026-06-01T02", "2026-06-01T00", nil, b)
	if err != nil {
		t.Fatal(err)
	}
	if diff := testvec.Diff(j.NewArray("2026-05"), plan.HourlyBuckets); diff != "" {
		t.Error(diff)
	}
}

func TestUsageRecordsRemainIndependent(t *testing.T) {
	t.Parallel()
	price := "0.5"
	records := []contracts.UsageRecord{
		{KeyID: "key", Hour: "h", Requests: 1, Metrics: []contracts.UsageMetricRecord{{Metric: "input_tokens", Quantity: "5", UnitPrice: &price}}},
		{KeyID: "key", Hour: "h", Requests: 2, Metrics: []contracts.UsageMetricRecord{{Metric: "input_tokens", Quantity: "1"}}},
	}
	rows, err := monitoring.AggregateUsageForDisplay(records)
	if err != nil {
		t.Fatal(err)
	}
	row := rows.At(0).(*j.Object)
	metrics, _ := row.Array("metrics")
	if row.Field("cost") != "2.5" || metrics.At(0).(*j.Object).Field("quantity") != "6" {
		t.Fatal("unexpected totals")
	}
	metrics.At(0).(*j.Object).Set("quantity", "8")
	if records[0].Metrics[0].Quantity != "5" || records[0].Requests != 1 || price != "0.5" {
		t.Fatal("aggregate changed input")
	}
}

func TestTimeZoneNames(t *testing.T) {
	t.Parallel()
	for input, want := range map[string]string{"utc": "UTC", "america/new_york": "America/New_York", "-0800": "-08:00", "−08": "-08:00", "+09": "+09:00"} {
		q := j.NewObject(j.M("start", "2026-01-01T00"), j.M("end", "2026-01-01T01"), j.M("timezone", input))
		w, err := monitoring.ReadMonitoringOverviewWindow(q)
		if err != nil || w.TimeZone == nil || *w.TimeZone != want {
			t.Errorf("zone %q: got %v, %v, want %s", input, w.TimeZone, err, want)
		}
	}
}
