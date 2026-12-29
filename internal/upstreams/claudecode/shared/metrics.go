package shared

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const metricName = "quota.utilization"

func fractionToPercent(n float64) (float64, error) {
	text, err := pricing.MultiplyDecimalStrings(j.FormatFloat(n), "100")
	if err != nil {
		return 0, err
	}
	return pricing.DecimalStringToFloat(text)
}

func observation(quota string, value float64) s.MetricObservation {
	return s.MetricObservation{MetricIdentity: s.MetricIdentity{Name: metricName, Labels: j.NewObject(j.M("quota", quota))}, Value: value}
}

func QuotaMetrics(snapshot *j.Object) ([]s.MetricObservation, error) {
	var out []s.MetricObservation
	for _, w := range []struct{ key, label string }{{"fiveHour", "five_hour"}, {"sevenDay", "seven_day"}, {"overage", "extra_usage"}} {
		window, _ := snapshot.Object(w.key)
		if n, ok := window.Number("utilization"); ok {
			value, err := fractionToPercent(n.Float64())
			if err != nil {
				return nil, err
			}
			out = append(out, observation(w.label, value))
		}
	}
	return out, nil
}

func ProbeMetrics(body *j.Object) []s.MetricObservation {
	var out []s.MetricObservation
	for name, raw := range body.All() {
		o, _ := raw.(*j.Object)
		if n, ok := o.Number("utilization"); ok && !n.IsRaw() {
			out = append(out, observation(name, n.Float64()))
		}
	}
	return out
}

func resolveDisplay(id s.MetricIdentity, options s.MetricDisplayOptions) *s.MetricDisplay {
	name, ok := id.Labels.String("quota")
	if !ok || id.Labels.Len() != 1 || id.Name != metricName {
		return nil
	}
	const prefix = "monitoring.upstreams.series."
	if name == "extra_usage" {
		key := prefix + "extraUsage"
		return &s.MetricDisplay{Name: name, LabelKey: &key, Unit: "percent", AxisPriority: s.ExtraUsagePriority, EmptyValue: new(float64), Form: "area", ToDisplayValue: func(v float64) float64 { return v }}
	}
	window := 604800.0
	if name == "five_hour" {
		window = 18000
	}
	label := "usage"
	if options.QuotaDisplay != s.UsedQuota {
		label = "remaining"
	}
	var values *j.Object
	if name == "seven_day_sonnet" || name == "seven_day_opus" {
		model := "Sonnet"
		if name == "seven_day_opus" {
			model = "Opus"
		}
		values = j.NewObject(j.M("name", model))
		if label == "usage" {
			label = "namedUsage"
		} else {
			label = "namedRemaining"
		}
	}
	key := prefix + label
	d := s.QuotaPercentDisplay(options, s.UsedQuota, s.MetricDisplay{Name: name, LabelKey: &key, LabelValues: values, AxisPriority: s.SubscriptionQuotaPriority, WindowSeconds: &window, Form: "area"})
	return &d
}

func ResolveUpstreamMetricDisplays(samples []s.MetricSample, options s.MetricDisplayOptions) ([]s.DisplayedMetricSeries, error) {
	return s.ResolveMetricDisplaySeries(samples, options, resolveDisplay)
}
