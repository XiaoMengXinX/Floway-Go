package shared

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func Metrics(body any) ([]s.MetricObservation, error) {
	data, err := ReadUsage(body)
	if err != nil {
		return nil, err
	}
	windows, _ := data.Array("windows")
	result := make([]s.MetricObservation, 0, windows.Len())
	for _, v := range windows.All() {
		w := v.(*j.Object)
		used, _ := w.Number("usedRatio")
		result = append(result, s.MetricObservation{MetricIdentity: s.MetricIdentity{Name: "quota.used_percent", Labels: j.NewObject(j.M("window", w.Field("id")))}, Value: used.Float64() * 100})
	}
	return result, nil
}

var windowDisplays = map[string]struct{ used, remaining string }{
	"five_hour": {"usage", "remaining"}, "weekly": {"usage", "remaining"}, "monthly": {"monthlyUsage", "monthlyRemaining"},
}

func ResolveMetricDisplay(id s.MetricIdentity, opts s.MetricDisplayOptions) *s.MetricDisplay {
	key, _ := id.Labels.String("window")
	labels, ok := windowDisplays[key]
	if id.Name != "quota.used_percent" || !ok {
		return nil
	}
	label := labels.remaining
	if opts.QuotaDisplay == s.UsedQuota {
		label = labels.used
	}
	d := s.QuotaPercentDisplay(opts, s.UsedQuota, s.MetricDisplay{Name: key, LabelKey: new("monitoring.upstreams.series." + label), AxisPriority: s.SubscriptionQuotaPriority, WindowSeconds: WindowSeconds[key], Form: "area"})
	return &d
}

func ResolveMetricDisplays(samples []s.MetricSample, opts s.MetricDisplayOptions) ([]s.DisplayedMetricSeries, error) {
	return s.ResolveMetricDisplaySeries(samples, opts, ResolveMetricDisplay)
}
