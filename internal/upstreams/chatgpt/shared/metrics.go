package shared

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const windowMetric = "quota.window.used_percent"
const creditMetric = "credits.balance"

func Metrics(o *j.Object, metricLimit *string) []s.MetricObservation {
	var out []s.MetricObservation
	limit, ok := o.String("active_limit")
	if !ok {
		limit = "codex"
	}
	if metricLimit != nil {
		limit = *metricLimit
	}
	for _, k := range []string{"primary", "secondary"} {
		used, ok := j.ReadFinite(o.Field(k + "_used_percent"))
		minutes, _ := j.ReadFinite(o.Field(k + "_window_minutes"))
		if ok && minutes > 0 {
			labels := j.NewObject(j.M("limit", limit), j.M("window_seconds", j.Float(minutes*60)))
			out = append(out, s.MetricObservation{MetricIdentity: s.MetricIdentity{Name: windowMetric, Labels: labels}, Value: used})
		}
	}
	if credits, ok := j.ReadFinite(o.Field("credits_balance")); ok {
		out = append(out, s.MetricObservation{MetricIdentity: s.MetricIdentity{Name: creditMetric, Labels: j.NewObject()}, Value: credits})
	}
	return out
}

func ResolveMetricDisplay(m s.MetricIdentity, options s.MetricDisplayOptions) *s.MetricDisplay {
	const prefix = "monitoring.upstreams.series."
	if m.Name == creditMetric && m.Labels.Len() == 0 {
		key, zero := prefix+"credits", 0.0
		return &s.MetricDisplay{Name: "credits_balance", LabelKey: &key, Unit: "credits", AxisPriority: s.PurchasedBalancePriority, EmptyValue: &zero, Form: "line", ToDisplayValue: func(v float64) float64 { return v }}
	}
	limit, ok := m.Labels.String("limit")
	seconds, _ := j.ReadFinite(m.Labels.Field("window_seconds"))
	if m.Name != windowMetric || !ok || seconds <= 0 {
		return nil
	}
	label := "remaining"
	named := "namedRemaining"
	if options.QuotaDisplay == s.UsedQuota {
		label = "usage"
		named = "namedUsage"
	}
	d := s.MetricDisplay{AxisPriority: s.SubscriptionQuotaPriority, WindowSeconds: &seconds, Form: "area"}
	if limit != "codex" {
		d.Name = limit
		d.LabelValues = j.NewObject(j.M("name", limit))
		label = named
	}
	key := prefix + label
	d.LabelKey = &key
	d = s.QuotaPercentDisplay(options, s.UsedQuota, d)
	return &d
}

func ResolveMetricDisplays(samples []s.MetricSample, options s.MetricDisplayOptions) ([]s.DisplayedMetricSeries, error) {
	return s.ResolveMetricDisplaySeries(samples, options, ResolveMetricDisplay)
}
