package ollama

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
)

type priceRow struct {
	ids                  []string
	input, cache, output string
}

var standardPricing = []priceRow{
	{[]string{"deepseek-v4.1-flash", "deepseek-v4.1-flash:cloud"}, "0.3", "0.006", "1.2"},
	{[]string{"clef", "clef:cloud", "clef:27b", "clef:27b-cloud"}, "0.24", "", ""},
	{[]string{"kimi-k3.1-pro", "kimi-k3.1-pro:cloud"}, "2", "0.2", "10"},
	{[]string{"mimo-v2.6-flash", "mimo-v2.6-flash:cloud"}, "0.14", "0.0028", "0.28"},
	{[]string{"mimo-v2.6-pro", "mimo-v2.6-pro:cloud"}, "0.435", "0.0036", "0.87"},
	{[]string{"minimax-m3.1-flash", "minimax-m3.1-flash:cloud"}, "0.15", "0.015", "0.6"},
	{[]string{"muse-spark-open", "muse-spark-open:cloud"}, "1.25", "0.15", "4.25"},
	{[]string{"deepseek-v4-pro", "deepseek-v4-pro:0813", "deepseek-v4-pro:cloud", "deepseek-v4-pro:0813-cloud"}, "1.32", "0.044", "3.96"},
	{[]string{"gemma4", "gemma4:31b", "gemma4:cloud", "gemma4:31b-cloud"}, "0.14", "0.05", "0.4"},
	{[]string{"glm-5.2", "glm-5.2:cloud"}, "1.4", "0.26", "4.4"},
	{[]string{"glm-5.3", "glm-5.3:cloud"}, "1.4", "0.26", "4.4"},
	{[]string{"glm-5.3-flash", "glm-5.3-flash:cloud"}, "0.15", "0.03", "0.5"},
	{[]string{"gpt-oss:120b", "gpt-oss:120b-cloud"}, "0.15", "0.014", "0.6"},
	{[]string{"gpt-oss:20b", "gpt-oss:20b-cloud"}, "0.07", "0.035", "0.3"},
	{[]string{"kimi-k3", "kimi-k3:cloud"}, "3", "0.3", "15"},
	{[]string{"kimi-k2.7-code", "kimi-k2.7-code:cloud"}, "0.95", "0.19", "4"},
	{[]string{"kimi-k2.6", "kimi-k2.6:cloud"}, "0.95", "0.16", "4"},
	{[]string{"minimax-m3", "minimax-m3:cloud"}, "0.6", "0.12", "2.4"},
	{[]string{"minimax-m2.7", "minimax-m2.7:cloud"}, "0.3", "0.06", "1.2"},
	{[]string{"mistral-large-4", "mistral-large-4:cloud"}, "0.7", "0.07", "2.1"},
	{[]string{"mistral-large-3", "mistral-large-3:675b", "mistral-large-3:675b-cloud"}, "0.5", "", "1.5"},
	{[]string{"nemotron-3-nano:30b", "nemotron-3-nano:30b-cloud"}, "0.06", "", "0.24"},
	{[]string{"nemotron-3-super", "nemotron-3-super:cloud"}, "0.015", "0.015", "0.6"},
	{[]string{"nemotron-3-ultra", "nemotron-3-ultra:cloud"}, "0.1", "0.1", "3"},
}

var notionalPricing = []priceRow{
	{[]string{"qwen3-coder:480b"}, "0.3", "", "1"},
	{[]string{"qwen3-coder-next"}, "0.3", "", "1.5"},
	{[]string{"qwen3.5:397b"}, "0.6", "", "3.6"},
	{[]string{"deepseek-v3.1:671b"}, "0.56", "0.07", "1.68"},
	{[]string{"deepseek-v3.2"}, "0.28", "0.028", "0.42"},
	{[]string{"deepseek-v4-flash", "deepseek-v4-flash:0731"}, "0.14", "0.0028", "0.28"},
	{[]string{"glm-4.7"}, "0.6", "0.11", "2.2"},
	{[]string{"glm-5"}, "1", "0.2", "3.2"},
	{[]string{"glm-5.1"}, "1.4", "0.26", "4.4"},
	{[]string{"kimi-k2.5"}, "0.55", "0.1", "2.9"},
	{[]string{"minimax-m2", "minimax-m2.1", "minimax-m2.5"}, "0.3", "0.03", "1.2"},
	{[]string{"devstral-2:123b"}, "0.4", "0.04", "2"},
	{[]string{"ministral-3:3b"}, "0.1", "0.01", "0.1"},
	{[]string{"ministral-3:8b"}, "0.15", "0.015", "0.15"},
	{[]string{"ministral-3:14b"}, "0.2", "0.02", "0.2"},
	{[]string{"rnj-1:8b"}, "0.15", "", "0.15"},
	{[]string{"gemini-3-flash-preview"}, "0.5", "0.05", "3"},
}

var pricingByModel = func() map[string]*j.Object {
	table := map[string]*j.Object{}
	for _, rows := range [][]priceRow{standardPricing, notionalPricing} {
		for _, row := range rows {
			rates := j.NewObject(j.M("input_tokens", row.input))
			if row.cache != "" {
				rates.Set("input_cache_read_tokens", row.cache)
			}
			if row.output != "" {
				rates.Set("output_tokens", row.output)
			}
			price, err := pricing.TokenBase(rates)
			if err != nil {
				panic(err)
			}
			entry := j.NewObject(j.M("rates", price.Entries[0].Rates))
			data := j.NewObject(j.M("entries", j.NewArray(entry)))
			for _, id := range row.ids {
				table[id] = data
			}
		}
	}
	return table
}()

func PricingForModelID(id string) *j.Object { return pricingByModel[id] }
