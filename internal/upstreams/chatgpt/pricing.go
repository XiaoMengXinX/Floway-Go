package chatgpt

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
)

func rate(input, read, write, output, tier string, long bool) pricing.Entry {
	published := j.NewObject(j.M("input_tokens", input), j.M("input_cache_read_tokens", read))
	if write != "" {
		published.Set("input_cache_write_tokens", write)
	}
	published.Set("output_tokens", output)
	var selector *j.Object
	if long || tier != "" {
		selector = j.NewObject()
	}
	if long {
		selector.Set("inputTokens", j.NewObject(j.M("operator", "gt"), j.M("value", j.Int(272000))))
	}
	if tier != "" {
		selector.Set("serviceTier", tier)
	}
	return tokenRate(published, selector)
}

func tokenRate(published, selector *j.Object) pricing.Entry {
	entry, err := pricing.TokenEntry(published, selector)
	if err != nil {
		panic(err)
	}
	return entry
}

func prices(entries ...pricing.Entry) *j.Object {
	model, err := pricing.New(entries...)
	if err != nil {
		panic(err)
	}
	list := j.NewArray()
	for _, entry := range model.Entries {
		item := j.NewObject()
		if entry.Selector != nil {
			item.Set("selector", entry.Selector)
		}
		item.Set("rates", entry.Rates)
		list.Append(item)
	}
	return j.NewObject(j.M("entries", list))
}

var ImagePricing = prices(tokenRate(j.NewObject(j.M("input_tokens", "5"), j.M("input_cache_read_tokens", "1.25"), j.M("input_image_tokens", "8"), j.M("output_image_tokens", "30")), nil))

func PricingForModelID(id string) *j.Object { return modelPricing[id] }

var gpt54Pricing = prices(
	rate("2.5", "0.25", "", "15", "", false),
	rate("1.25", "0.13", "", "7.5", "flex", false),
	rate("5", "0.5", "", "30", "priority", false),
	rate("5", "0.5", "", "22.5", "", true),
)
var modelPricing = map[string]*j.Object{
	"gpt-6.3-astra": prices(
		rate("8", "0.4", "10", "40", "", false),
		rate("16", "0.8", "20", "60", "", true),
		rate("16", "0.8", "20", "80", "priority", false),
		rate("32", "1.6", "40", "120", "priority", true),
	),
	"gpt-6.2-astra": prices(
		rate("8", "0.4", "10", "40", "", false),
		rate("16", "0.8", "20", "60", "", true),
		rate("16", "0.8", "20", "80", "priority", false),
		rate("32", "1.6", "40", "120", "priority", true),
		rate("24", "1.2", "30", "120", "ultrafast", false),
		rate("48", "2.4", "60", "180", "ultrafast", true),
	),
	"gpt-6.2-sol": prices(
		rate("2", "0.1", "2.5", "10", "", false),
		rate("4", "0.2", "5", "15", "", true),
		rate("4", "0.2", "5", "20", "priority", false),
		rate("8", "0.4", "10", "30", "priority", true),
		rate("6", "0.3", "7.5", "30", "ultrafast", false),
		rate("12", "0.6", "15", "45", "ultrafast", true),
	),
	"gpt-6.1-sol": prices(
		rate("2", "0.1", "2.5", "10", "", false),
		rate("4", "0.2", "5", "15", "", true),
		rate("4", "0.2", "5", "20", "priority", false),
		rate("8", "0.4", "10", "30", "priority", true),
		rate("1", "0.05", "1.25", "5", "flex", false),
		rate("2", "0.1", "2.5", "7.5", "flex", true),
	),
	"gpt-6.1-terra": prices(
		rate("1", "0.05", "1.25", "5", "", false),
		rate("2", "0.1", "2.5", "7.5", "", true),
		rate("2", "0.1", "2.5", "10", "priority", false),
		rate("4", "0.2", "5", "15", "priority", true),
		rate("0.5", "0.025", "0.625", "2.5", "flex", false),
		rate("1", "0.05", "1.25", "3.75", "flex", true),
	),
	"gpt-daybreak-blue-latest": prices(
		rate("4", "0.4", "5", "20", "", false),
		rate("8", "0.8", "10", "30", "", true),
	),
	"gpt-daybreak-red-latest": prices(
		rate("12.5", "1.25", "15.625", "75", "", false),
	),
	"gpt-6-astra": prices(
		rate("10", "1", "12.5", "50", "", false),
		rate("20", "2", "25", "75", "", true),
		rate("20", "2", "25", "100", "priority", false),
		rate("40", "4", "50", "150", "priority", true),
		rate("5", "0.5", "6.25", "25", "flex", false),
		rate("10", "1", "12.5", "37.5", "flex", true),
	),
	"gpt-6-sol": prices(
		rate("2", "0.2", "2.5", "10", "", false),
		rate("4", "0.4", "5", "15", "", true),
		rate("4", "0.4", "5", "20", "priority", false),
		rate("8", "0.8", "10", "30", "priority", true),
		rate("1", "0.1", "1.25", "5", "flex", false),
		rate("2", "0.2", "2.5", "7.5", "flex", true),
	),
	"gpt-6-luna": prices(
		rate("0.1", "0.01", "0.125", "0.5", "", false),
		rate("0.2", "0.02", "0.25", "0.75", "", true),
		rate("0.2", "0.02", "0.25", "1", "priority", false),
		rate("0.4", "0.04", "0.5", "1.5", "priority", true),
		rate("0.05", "0.005", "0.0625", "0.25", "flex", false),
		rate("0.1", "0.01", "0.125", "0.375", "flex", true),
	),
	"gpt-5.6-sol": prices(
		rate("4", "0.4", "5", "20", "", false),
		rate("8", "0.8", "10", "30", "", true),
		rate("8", "0.8", "10", "40", "priority", false),
		rate("16", "1.6", "20", "60", "priority", true),
		rate("2", "0.2", "2.5", "10", "flex", false),
		rate("4", "0.4", "5", "15", "flex", true),
	),
	"gpt-5.6-terra": prices(
		rate("2", "0.2", "2.5", "12", "", false),
		rate("4", "0.4", "5", "18", "", true),
		rate("4", "0.4", "5", "24", "priority", false),
		rate("8", "0.8", "10", "36", "priority", true),
		rate("1", "0.1", "1.25", "6", "flex", false),
		rate("2", "0.2", "2.5", "9", "flex", true),
	),
	"gpt-5.6-luna": prices(
		rate("0.2", "0.02", "0.25", "1.2", "", false),
		rate("0.4", "0.04", "0.5", "1.8", "", true),
		rate("0.4", "0.04", "0.5", "2.4", "priority", false),
		rate("0.8", "0.08", "1", "3.6", "priority", true),
		rate("0.1", "0.01", "0.125", "0.6", "flex", false),
		rate("0.2", "0.02", "0.25", "0.9", "flex", true),
	),
	"gpt-5.3-codex": prices(
		rate("1.75", "0.175", "", "14", "", false),
		rate("3.5", "0.35", "", "28", "priority", false),
	),
	"gpt-5.5": prices(
		rate("5", "0.5", "", "30", "", false),
		rate("2.5", "0.25", "", "15", "flex", false),
		rate("12.5", "1.25", "", "75", "priority", false),
	),
	"gpt-5.4": gpt54Pricing,
	"gpt-5.4-mini": prices(
		rate("0.75", "0.075", "", "4.5", "", false),
		rate("0.375", "0.0375", "", "2.25", "flex", false),
		rate("1.5", "0.15", "", "9", "priority", false),
	),
	"codex-auto-review": gpt54Pricing,
}
