package shared

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func Metrics(body any) ([]s.MetricObservation, error) {
	data, err := ReadAccountUsage(body)
	if err != nil {
		return nil, err
	}
	var result []s.MetricObservation
	add := func(name, key string, label, value any) {
		result = append(result, s.MetricObservation{MetricIdentity: s.MetricIdentity{Name: name, Labels: j.NewObject(j.M(key, label))}, Value: value.(j.Number).Float64()})
	}
	included, _ := data.Object("included")
	if included.Field("kind") == "credits" {
		add("balance.usd", "source", "included", included.Field("balanceUsd"))
		add("allowance.usd", "source", "included", included.Field("allowanceUsd"))
	} else {
		for _, id := range []string{"session", "weekly"} {
			w, _ := included.Object(id)
			add("quota.remaining_percent", "window", id, w.Field("remainingPercent"))
		}
	}
	add("balance.usd", "source", "purchased", data.Field("purchasedBalanceUsd"))
	activity, _ := data.Object("activity")
	if cost := activity.Field("usageUsd"); cost != nil {
		add("activity.cost_usd", "range", activity.Field("range"), cost)
	}
	return result, nil
}

func resolveMetricDisplay(id s.MetricIdentity, opts s.MetricDisplayOptions) *s.MetricDisplay {
	const prefix = "monitoring.upstreams.series."
	source, _ := id.Labels.String("source")
	d := s.MetricDisplay{Unit: "usd", Form: "line", ToDisplayValue: func(x float64) float64 { return x }}
	switch {
	case id.Name == "quota.remaining_percent":
		window, ok := id.Labels.String("window")
		if !ok {
			return nil
		}
		used, label := "usage", "remaining"
		if window == "session" {
			used, label = "sessionUsage", "sessionRemaining"
		} else {
			d.WindowSeconds = new(604800.0)
		}
		if opts.QuotaDisplay == s.UsedQuota {
			label = used
		}
		d.Name = window
		d.LabelKey = new(prefix + label)
		d.AxisPriority = s.SubscriptionQuotaPriority
		d.Form = "area"
		d = s.QuotaPercentDisplay(opts, s.RemainingQuota, d)
	case id.Name == "activity.cost_usd":
		period, ok := id.Labels.String("range")
		if !ok {
			return nil
		}
		label := "past30DaysCost"
		if period == "24h" {
			label = "past24HoursCost"
		} else if period == "7d" {
			label = "past7DaysCost"
		}
		d.Name = "cost_" + period
		d.LabelKey = new(prefix + label)
		d.AxisPriority = s.ActivityCostPriority
		d.Form = "area"
	case id.Name == "balance.usd" && source == "included":
		d.Name = "included"
		d.LabelKey = new(prefix + "includedBalance")
		d.AxisPriority = s.IncludedBalancePriority
	case id.Name == "balance.usd" && source == "purchased":
		d.Name = "purchased"
		d.LabelKey = new(prefix + "purchasedBalance")
		d.AxisPriority = s.PurchasedBalancePriority
		d.EmptyValue = new(float64)
	case id.Name == "allowance.usd" && source == "included":
		d.Name = "included_allowance"
		d.LabelKey = new(prefix + "includedAllowance")
		d.AxisPriority = s.EntitlementPriority
	default:
		return nil
	}
	return &d
}

func ResolveMetricDisplays(samples []s.MetricSample, opts s.MetricDisplayOptions) ([]s.DisplayedMetricSeries, error) {
	return s.ResolveMetricDisplaySeries(samples, opts, resolveMetricDisplay)
}
