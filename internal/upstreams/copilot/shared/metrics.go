package shared

import (
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const unlimitedSentinel = -1

func IsCreditQuota(id string) bool   { return id == "premium_interactions" }
func CreditsToUSD(x float64) float64 { return x / 100 }
func ResolveQuotaUnlimited(entitlement float64, unlimited bool) (bool, error) {
	if unlimited || entitlement == unlimitedSentinel {
		return true, nil
	}
	if entitlement < 0 {
		return false, j.TypeErrorf("Invalid Copilot quota entitlement")
	}
	return false, nil
}

func AssertCanonicalQuotaUnlimited(entitlement float64, unlimited bool) error {
	u, err := ResolveQuotaUnlimited(entitlement, unlimited)
	if err != nil {
		return err
	}
	if u != unlimited {
		return j.TypeErrorf("Copilot quota unlimited flag is not canonical")
	}
	return nil
}

func metric(name, id string) s.MetricIdentity {
	return s.MetricIdentity{Name: "quota." + name, Labels: j.NewObject(j.M("quota", id))}
}

func Metrics(snapshot *j.Object) ([]s.MetricObservation, error) {
	quotas, _ := snapshot.Object("quotas")
	var out []s.MetricObservation
	for id, v := range quotas.All() {
		q := v.(*j.Object)
		e, _ := q.Number("entitlement")
		u, _ := q.Bool("unlimited")
		if err := AssertCanonicalQuotaUnlimited(e.Float64(), u); err != nil {
			return nil, err
		}
		if u || e.Float64() == 0 {
			continue
		}
		r, _ := q.Number("quota_remaining")
		out = append(out, s.MetricObservation{MetricIdentity: metric("remaining", id), Value: r.Float64()}, s.MetricObservation{MetricIdentity: metric("entitlement", id), Value: e.Float64()})
	}
	return out, nil
}

func ResolveMetricDisplay(identity s.MetricIdentity, _ s.MetricDisplayOptions) *s.MetricDisplay {
	id, ok := identity.Labels.String("quota")
	if !ok {
		return nil
	}
	suffix := map[string]string{"quota.remaining": "remaining", "quota.used": "usage", "quota.entitlement": "allowance"}[identity.Name]
	if suffix == "" {
		return nil
	}
	d := &s.MetricDisplay{Name: strings.TrimPrefix(identity.Name, "quota.") + "_" + id, Unit: "count", AxisPriority: s.RemainingQuotaPriority, Form: "area", ToDisplayValue: func(x float64) float64 { return x }}
	key := id
	switch id {
	case "premium_interactions":
		key = "premiumInteractions"
		d.Unit = "usd"
		d.ToDisplayValue = CreditsToUSD
	case "chat", "completions":
	default:
		key = "other"
		d.LabelValues = j.NewObject(j.M("name", id))
	}
	if identity.Name == "quota.entitlement" {
		d.AxisPriority = s.EntitlementPriority
		d.Form = "line"
	}
	label := "upstreamVendors.copilot.monitoringSeries." + key + "." + suffix
	d.LabelKey = &label
	return d
}

func ResolveMetricDisplays(samples []s.MetricSample, opts s.MetricDisplayOptions) ([]s.DisplayedMetricSeries, error) {
	groups, err := s.ResolveMetricDisplaySeries(samples, opts, ResolveMetricDisplay)
	if err != nil {
		return nil, err
	}
	index := map[string]int{}
	for i, g := range groups {
		key, _ := s.MetricIdentityKey(g.Identity)
		index[key] = i
	}
	paired := make([]bool, len(groups))
	var out []s.DisplayedMetricSeries
	for i, g := range groups {
		id, ok := g.Identity.Labels.String("quota")
		if !ok || g.Identity.Name != "quota.remaining" {
			continue
		}
		key, _ := s.MetricIdentityKey(metric("entitlement", id))
		k, ok := index[key]
		if !ok {
			return nil, j.TypeErrorf("Copilot quota %s has remaining observations without an entitlement series", id)
		}
		e := groups[k]
		if opts.QuotaDisplay != s.RemainingQuota {
			values := map[float64]float64{}
			for _, m := range e.Samples {
				values[m.Timestamp] = m.Value
			}
			g.Identity = metric("used", id)
			g.Display = *ResolveMetricDisplay(g.Identity, opts)
			for n, m := range g.Samples {
				v, ok := values[m.Timestamp]
				if !ok {
					return nil, j.TypeErrorf("Copilot quota %s has no entitlement observation at %s", id, j.FormatFloat(m.Timestamp))
				}
				g.Samples[n] = s.MetricSample{MetricIdentity: g.Identity, Timestamp: m.Timestamp, Value: v - m.Value}
			}
		}
		paired[i], paired[k] = true, true
		out = append(out, g, e)
	}
	for i, g := range groups {
		if !paired[i] {
			out = append(out, g)
		}
	}
	return out, nil
}
