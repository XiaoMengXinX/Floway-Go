package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
)

func catalog(v any) *pricing.ModelPricing {
	if v == nil {
		return nil
	}
	c := &pricing.ModelPricing{}
	for _, x := range array(asObject(v), "entries").All() {
		o := asObject(x)
		c.Entries = append(c.Entries, pricing.Entry{Selector: obj(o, "selector"), Rates: obj(o, "rates")})
	}
	return c
}
func collectPricingIssues(_ context.Context, a []any) (any, error) {
	out := jsonx.NewArray()
	for _, i := range catalog(a[0]).Issues() {
		o := object("code", string(i.Code))
		switch i.Code {
		case pricing.EmptyRates, pricing.InvalidSelector, pricing.InvalidRate, pricing.RateMetrics:
			o.Set("entryIndex", num(i.EntryIndex))
			if i.Code == pricing.InvalidRate {
				o.Set("metric", i.Metric)
			}
			if i.Code == pricing.RateMetrics {
				o.Set("baseIndex", num(i.BaseIndex))
				o.Set("missingMetrics", i.MissingMetrics)
				o.Set("addedMetrics", i.AddedMetrics)
			}
		case pricing.BaseCount, pricing.DuplicateSelector, pricing.ThresholdOperatorConflict:
			if i.Code == pricing.DuplicateSelector {
				o.Set("selector", i.Selector)
				o.Set("selectorKey", i.SelectorKey)
			}
			if i.Code == pricing.ThresholdOperatorConflict {
				o.Set("axisId", i.AxisID)
				o.Set("value", jsonx.Int(i.Value))
			}
			idx := jsonx.NewArray()
			for _, j := range i.EntryIndexes {
				idx.Append(num(j))
			}
			o.Set("entryIndexes", idx)
		}
		o.Set("error", i.Err)
		out.Append(o)
	}
	return out, nil
}
func priceRequest(_ context.Context, a []any) (any, error) {
	c := asObject(a[1])
	opts := pricing.Context{ServiceTier: optional(c, "serviceTier")}
	if n, ok := jsonx.ReadFinite(c.Field("inputTokens")); ok {
		opts.InputTokens = &n
	}
	p, err := pricing.PriceRequest(catalog(a[0]), opts)
	return object("selector", p.Selector, "rates", p.Rates), err
}
