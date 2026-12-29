package claudecode

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
)

func rates(input, read, write, hour, output string) *j.Object {
	return j.NewObject(j.M("input_tokens", input), j.M("input_cache_read_tokens", read), j.M("input_cache_write_tokens", write), j.M("input_cache_write_1h_tokens", hour), j.M("output_tokens", output))
}

func priceEntry(rates, selector *j.Object) *j.Object {
	e, err := pricing.TokenEntry(rates, selector)
	if err != nil {
		panic(err)
	}
	entry := j.NewObject()
	if e.Selector != nil {
		entry.Set("selector", e.Selector)
	}
	entry.Set("rates", e.Rates)
	return entry
}

func basePricing(base *j.Object) *j.Object {
	return j.NewObject(j.M("entries", j.NewArray(priceEntry(base, nil))))
}

func twoPrices(base, other, selector *j.Object) *j.Object {
	return j.NewObject(j.M("entries", j.NewArray(priceEntry(base, nil), priceEntry(other, selector))))
}

func fastPricing(base, fast *j.Object) *j.Object {
	return twoPrices(base, fast, j.NewObject(j.M("serviceTier", "fast")))
}

var (
	opusRates         = rates("5", "0.5", "6.25", "10", "25")
	opusPricing       = basePricing(opusRates)
	opusFast2xPricing = fastPricing(opusRates, rates("10", "1", "12.5", "20", "50"))
	opusFast6xPricing = fastPricing(opusRates, rates("30", "3", "37.5", "60", "150"))
	opus56Pricing     = basePricing(rates("4", "0.2", "5", "8", "20"))
	opus55Pricing     = fastPricing(rates("4", "0.2", "5", "8", "20"), rates("8", "0.4", "10", "16", "40"))
	sonnet56Pricing   = basePricing(rates("2", "0.1", "2.5", "4", "10"))
	sonnet55Pricing   = basePricing(rates("2", "0.1", "2.5", "4", "10"))
	sonnet5Pricing    = basePricing(rates("2", "0.2", "2.5", "4", "10"))
	sonnetPricing     = basePricing(rates("3", "0.3", "3.75", "6", "15"))
	haiku55Pricing    = twoPrices(rates("0.1", "0.01", "0.125", "0.2", "0.5"), rates("0.5", "0.05", "0.625", "1", "2.5"),
		j.NewObject(j.M("inputTokens", j.NewObject(j.M("operator", "gt"), j.M("value", j.Int(100000))))))
	fable52Pricing = fastPricing(rates("8", "0.2", "10", "16", "40"), rates("16", "0.4", "20", "32", "80"))
	fable51Pricing = basePricing(rates("10", "0.25", "12.5", "20", "50"))
	fable5Pricing  = basePricing(rates("10", "1", "12.5", "20", "50"))
	modelPricing   = map[string]*j.Object{
		"claude-opus-5-6": opus56Pricing, "claude-opus-5-5": opus55Pricing, "claude-opus-5": opusFast2xPricing, "claude-opus-4-8": opusFast2xPricing,
		"claude-opus-4-7": opusFast6xPricing, "claude-opus-4-6": opusFast6xPricing, "claude-opus-4-5": opusPricing,
		"claude-opus-4-1":   basePricing(rates("15", "1.5", "18.75", "30", "75")),
		"claude-sonnet-5-6": sonnet56Pricing, "claude-sonnet-5-5": sonnet55Pricing, "claude-sonnet-5": sonnet5Pricing,
		"claude-sonnet-4-6": sonnetPricing, "claude-sonnet-4-5": sonnetPricing,
		"claude-haiku-5-5": haiku55Pricing, "claude-haiku-4-5": basePricing(rates("1", "0.1", "1.25", "2", "5")),
		"claude-fable-5-2": fable52Pricing, "claude-mythos-5-2": fable52Pricing, "claude-fable-5-1": fable51Pricing, "claude-mythos-5-1": fable51Pricing,
		"claude-fable-5": fable5Pricing, "claude-mythos-5": fable5Pricing,
	}
)

// PrototypeMethod identifies an inherited lookup on the JavaScript pricing table.
type PrototypeMethod string

var objectPrototype = j.NewObject()

func PricingForPublicModelID(id string) any {
	if price := modelPricing[id]; price != nil {
		return price
	}
	switch id {
	case "__proto__":
		return objectPrototype
	case "constructor", "toString", "toLocaleString", "hasOwnProperty", "propertyIsEnumerable", "isPrototypeOf", "valueOf", "__defineGetter__", "__defineSetter__", "__lookupGetter__", "__lookupSetter__":
		return PrototypeMethod(id)
	}
	return nil
}
