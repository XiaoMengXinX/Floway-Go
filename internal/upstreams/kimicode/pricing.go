package kimicode

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func rates(input, read, write, hour, output string) *j.Object {
	r := j.NewObject(j.M("input_tokens", input), j.M("input_cache_read_tokens", read))
	if write != "" {
		r.Set("input_cache_write_tokens", write)
		r.Set("input_cache_write_1h_tokens", hour)
	}
	r.Set("output_tokens", output)
	return r
}

func fastPricing(base, fast *j.Object) *j.Object {
	list := j.NewArray()
	for _, tier := range []string{"", common.FastServiceTier, "fast"} {
		var selector *j.Object
		published := base
		if tier != "" {
			selector = j.NewObject(j.M("serviceTier", tier))
			published = fast
		}
		e, err := pricing.TokenEntry(published, selector)
		if err != nil {
			panic(err)
		}
		entry := j.NewObject()
		if e.Selector != nil {
			entry.Set("selector", e.Selector)
		}
		entry.Set("rates", e.Rates)
		list.Append(entry)
	}
	return j.NewObject(j.M("entries", list))
}

var modelPricing = map[string]*j.Object{
	"kimi-k3.1-pro":     fastPricing(rates("2", "0.2", "2", "4", "10"), rates("4", "0.2", "4", "8", "20")),
	"kimi-k3":           fastPricing(rates("3", "0.3", "3", "6", "15"), rates("6", "0.6", "6", "12", "30")),
	"kimi-k2.7-code":    fastPricing(rates("0.95", "0.19", "", "", "4"), rates("1.9", "0.38", "", "", "8")),
	"kimi-k2.8-preview": fastPricing(rates("0.95", "0.25", "", "", "4"), rates("1.9", "0.5", "", "", "8")),
}

func PricingForPublicModelID(id string) *j.Object { return modelPricing[id] }
