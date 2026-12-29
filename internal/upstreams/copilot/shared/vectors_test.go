package shared

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	v "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
)

func display(d *s.MetricDisplay) any {
	if d == nil {
		return nil
	}
	o := v.Display(d).(*j.Object)
	if d.LabelValues != nil {
		o.Set("labelValues", d.LabelValues)
	}
	p := j.NewArray()
	for _, x := range []float64{0, 270, 300} {
		p.Append(j.NewArray(j.Float(x), j.Float(d.ToDisplayValue(x))))
	}
	o.Set("toDisplayValue", p)
	return o
}

func displays(c *tv.Case) {
	var samples []s.MetricSample
	for _, x := range tv.Arg[*j.Array](c, 0).All() {
		o := x.(*j.Object)
		samples = append(samples, s.MetricSample{MetricIdentity: v.Identity(o), Timestamp: v.Float(o, "timestamp"), Value: v.Float(o, "value")})
	}
	groups, err := ResolveMetricDisplays(samples, v.DisplayOptions(v.Arg(c, 1)))
	id := func(m s.MetricIdentity) *j.Object { return j.NewObject(j.M("name", m.Name), j.M("labels", m.Labels)) }
	out := j.NewArray()
	for _, g := range groups {
		a := j.NewArray()
		for _, m := range g.Samples {
			o := id(m.MetricIdentity)
			o.Set("timestamp", j.Float(m.Timestamp))
			o.Set("value", j.Float(m.Value))
			a.Append(o)
		}
		out.Append(j.NewObject(j.M("identity", id(g.Identity)), j.M("samples", a), j.M("display", display(&g.Display))))
	}
	c.Check(tv.AnyOrder(out), err)
}

func TestVectors(t *testing.T) {
	num := func(c *tv.Case) float64 { return tv.Arg[j.Number](c, 0).Float64() }
	tv.RunWith(t, v.Options("testdata/vectors"), tv.Handlers{
		"isCopilotCreditQuota":                 func(c *tv.Case) { c.Check(IsCreditQuota(tv.Arg[string](c, 0)), nil) },
		"copilotCreditsToUsd":                  func(c *tv.Case) { c.Check(CreditsToUSD(num(c)), nil) },
		"resolveCopilotQuotaUnlimited":         func(c *tv.Case) { c.Check(ResolveQuotaUnlimited(num(c), tv.Arg[bool](c, 1))) },
		"assertCanonicalCopilotQuotaUnlimited": func(c *tv.Case) { c.Check(true, AssertCanonicalQuotaUnlimited(num(c), tv.Arg[bool](c, 1))) },
		"copilotMetrics":                       v.Metrics(func(x any) ([]s.MetricObservation, error) { return Metrics(x.(*j.Object)) }),
		"resolveUpstreamMetricDisplay": func(c *tv.Case) {
			c.Check(tv.AnyOrder(display(ResolveMetricDisplay(v.Identity(v.Arg(c, 0)), v.DisplayOptions(v.Arg(c, 1))))), nil)
		},
		"resolveUpstreamMetricDisplays": displays,
	})
}
