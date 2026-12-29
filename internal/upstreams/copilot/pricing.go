package copilot

import (
	"regexp"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
)

type priceRule struct {
	exact   string
	pattern *regexp.Regexp
	value   *j.Object
}

func rate(input, read, write, output, tier string, limit int64, inclusive, images bool) pricing.Entry {
	rates := j.NewObject(j.M("input_tokens", input))
	if read != "" {
		rates.Set("input_cache_read_tokens", read)
	}
	if write != "" {
		rates.Set("input_cache_write_tokens", write)
	}
	if output != "" {
		rates.Set("output_tokens", output)
	}
	if images {
		rates.Set("input_image_tokens", "8")
		rates.Set("output_image_tokens", "30")
	}
	var selector *j.Object
	if tier != "" || limit != 0 {
		selector = j.NewObject()
	}
	if limit != 0 {
		op := "gt"
		if inclusive {
			op = "gte"
		}
		selector.Set("inputTokens", j.NewObject(j.M("operator", op), j.M("value", j.Int(limit))))
	}
	if tier != "" {
		selector.Set("serviceTier", tier)
	}
	e, err := pricing.TokenEntry(rates, selector)
	if err != nil {
		panic(err)
	}
	return e
}

func rule(match string, entries ...pricing.Entry) priceRule {
	model, err := pricing.New(entries...)
	if err != nil {
		panic(err)
	}
	list := j.NewArray()
	for _, e := range model.Entries {
		o := j.NewObject()
		if e.Selector != nil {
			o.Set("selector", e.Selector)
		}
		o.Set("rates", e.Rates)
		list.Append(o)
	}
	r := priceRule{exact: match, value: j.NewObject(j.M("entries", list))}
	if match[0] == '/' {
		r.pattern = regexp.MustCompile(match[1 : len(match)-1])
	}
	return r
}

var modelPricing = []priceRule{
	rule("claude-opus-4-5", rate("5", "0.5", "6.25", "25", "", 0, false, false)),
	rule("/^claude-opus-4-[67]$/", rate("5", "0.5", "6.25", "25", "", 0, false, false),
		rate("30", "3", "37.5", "150", "fast", 0, false, false)),
	rule("claude-opus-4-8", rate("5", "0.5", "6.25", "25", "", 0, false, false),
		rate("10", "1", "12.5", "50", "fast", 0, false, false)),
	rule("claude-opus-5", rate("5", "0.5", "6.25", "25", "", 0, false, false),
		rate("10", "1", "12.5", "50", "fast", 0, false, false)),
	rule("claude-opus-5-5", rate("4", "0.2", "5", "20", "", 0, false, false)),
	rule("claude-opus-5-6", rate("4", "0.2", "5", "20", "", 0, false, false)),
	rule("claude-sonnet-5-6", rate("2", "0.1", "2.5", "10", "", 0, false, false)),
	rule("claude-sonnet-5-5", rate("2", "0.1", "2.5", "10", "", 0, false, false)),
	rule("claude-sonnet-5", rate("2", "0.2", "2.5", "10", "", 0, false, false)),
	rule("/^claude-sonnet-4(-[56])?$/", rate("3", "0.3", "3.75", "15", "", 0, false, false)),
	rule("claude-haiku-5-5", rate("0.1", "0.01", "0.125", "0.5", "", 0, false, false),
		rate("0.5", "0.05", "0.625", "2.5", "", 100000, false, false)),
	rule("claude-haiku-4-5", rate("1", "0.1", "1.25", "5", "", 0, false, false)),
	rule("claude-fable-5-2", rate("8", "0.2", "10", "40", "", 0, false, false)),
	rule("claude-fable-5-1", rate("10", "0.25", "12.5", "50", "", 0, false, false)),
	rule("gpt-6.3-astra", rate("8", "0.4", "10", "40", "", 0, false, false),
		rate("16", "0.8", "20", "60", "", 272000, false, false),
		rate("16", "0.8", "20", "80", "priority", 0, false, false),
		rate("32", "1.6", "40", "120", "priority", 272000, false, false)),
	rule("gpt-6.2-astra", rate("8", "0.4", "10", "40", "", 0, false, false),
		rate("16", "0.8", "20", "60", "", 272000, false, false),
		rate("16", "0.8", "20", "80", "priority", 0, false, false),
		rate("32", "1.6", "40", "120", "priority", 272000, false, false)),
	rule("gpt-6.2-sol", rate("2", "0.1", "2.5", "10", "", 0, false, false),
		rate("4", "0.2", "5", "15", "", 272000, false, false),
		rate("4", "0.2", "5", "20", "priority", 0, false, false),
		rate("8", "0.4", "10", "30", "priority", 272000, false, false)),
	rule("gpt-6.1-sol", rate("2", "0.1", "2.5", "10", "", 0, false, false),
		rate("4", "0.2", "5", "15", "", 272000, false, false),
		rate("4", "0.2", "5", "20", "priority", 0, false, false),
		rate("8", "0.4", "10", "30", "priority", 272000, false, false)),
	rule("gpt-6.1-terra", rate("1", "0.05", "1.25", "5", "", 0, false, false),
		rate("2", "0.1", "2.5", "7.5", "", 272000, false, false)),
	rule("gpt-6-astra", rate("10", "1", "12.5", "50", "", 0, false, false),
		rate("20", "2", "25", "75", "", 272000, false, false)),
	rule("gpt-6-sol", rate("2", "0.2", "2.5", "10", "", 0, false, false),
		rate("4", "0.4", "5", "15", "", 272000, false, false),
		rate("4", "0.4", "5", "20", "priority", 0, false, false),
		rate("8", "0.8", "10", "30", "priority", 272000, false, false)),
	rule("gpt-6-luna", rate("0.1", "0.01", "0.125", "0.5", "", 0, false, false),
		rate("0.2", "0.02", "0.25", "0.75", "", 272000, false, false),
		rate("0.2", "0.02", "0.25", "1", "priority", 0, false, false),
		rate("0.4", "0.04", "0.5", "1.5", "priority", 272000, false, false)),
	rule("gpt-6-luna-decisions", rate("0.1", "0.01", "0.125", "", "", 0, false, false),
		rate("0.2", "0.02", "0.25", "", "", 272000, false, false)),
	rule("gpt-5.6-sol", rate("4", "0.4", "5", "20", "", 0, false, false),
		rate("8", "0.8", "10", "30", "", 272000, false, false),
		rate("8", "0.8", "10", "40", "priority", 0, false, false),
		rate("16", "1.6", "20", "60", "priority", 272000, false, false)),
	rule("gpt-5.6-terra", rate("2", "0.2", "2.5", "12", "", 0, false, false),
		rate("4", "0.4", "5", "18", "", 272000, false, false)),
	rule("gpt-5.6-luna", rate("0.2", "0.02", "0.25", "1.2", "", 0, false, false),
		rate("0.4", "0.04", "0.5", "1.8", "", 272000, false, false)),
	rule("gpt-5.5", rate("5", "0.5", "", "30", "", 0, false, false),
		rate("10", "1", "", "45", "", 272000, false, false)),
	rule("gpt-5.4", rate("2.5", "0.25", "", "15", "", 0, false, false),
		rate("5", "0.5", "", "22.5", "", 272000, false, false)),
	rule("gpt-5.4-mini", rate("0.75", "0.075", "", "4.5", "", 0, false, false)),
	rule("gpt-5.4-nano", rate("0.2", "0.02", "", "1.25", "", 0, false, false)),
	rule("/^gpt-5[.][23](-codex)?$/", rate("1.75", "0.175", "", "14", "", 0, false, false)),
	rule("gpt-5.1-codex-mini", rate("0.25", "0.025", "", "2", "", 0, false, false)),
	rule("/^gpt-5[.]1/", rate("1.25", "0.125", "", "10", "", 0, false, false)),
	rule("gpt-5-mini", rate("0.25", "0.025", "", "2", "", 0, false, false)),
	rule("/^gpt-4[.]1/", rate("2", "0.5", "", "8", "", 0, false, false)),
	rule("gpt-41-copilot", rate("2", "0.5", "", "8", "", 0, false, false)),
	rule("/^gpt-4o(-[0-9]{4}-[0-9]{2}-[0-9]{2})?$/", rate("2.5", "1.25", "", "10", "", 0, false, false)),
	rule("gpt-4-o-preview", rate("2.5", "1.25", "", "10", "", 0, false, false)),
	rule("/^gpt-4o-mini/", rate("0.15", "0.075", "", "0.6", "", 0, false, false)),
	rule("/^gpt-4(-0613)?$/", rate("30", "", "", "60", "", 0, false, false)),
	rule("gpt-4-0125-preview", rate("10", "", "", "30", "", 0, false, false)),
	rule("gpt-3.5-turbo", rate("0.5", "", "", "1.5", "", 0, false, false)),
	rule("gpt-3.5-turbo-0613", rate("1.5", "", "", "2", "", 0, false, false)),
	rule("gemini-2.5-pro", rate("1.25", "0.125", "", "10", "", 0, false, false)),
	rule("gemini-3-flash-preview", rate("0.5", "0.05", "", "3", "", 0, false, false)),
	rule("gemini-3.1-pro-preview", rate("2", "0.2", "", "12", "", 0, false, false),
		rate("4", "0.4", "", "18", "", 200000, false, false)),
	rule("gemini-3.5-flash", rate("1.5", "0.15", "", "9", "", 0, false, false)),
	rule("/^gemini-3\\.[678]-flash$/", rate("0.75", "0.075", "", "3.75", "", 0, false, false)),
	rule("gemini-4-argon", rate("4", "0.2", "", "20", "", 0, false, false)),
	rule("gemini-4-carbon", rate("4", "0.2", "", "20", "", 0, false, false)),
	rule("gemini-4-hydrogen", rate("1.5", "0.075", "", "7.5", "", 0, false, false)),
	rule("gemini-4-neon", rate("3", "0.15", "", "15", "", 0, false, false)),
	rule("gemini-helium", rate("1.5", "0.075", "", "7.5", "", 0, false, false)),
	rule("grok-4.5", rate("2", "0.3", "", "6", "", 0, false, false),
		rate("4", "0.6", "", "12", "", 200000, true, false)),
	rule("grok-4.6", rate("2", "0.5", "", "6", "", 0, false, false),
		rate("4", "1", "", "12", "", 200000, true, false)),
	rule("grok-4.7", rate("2", "0.5", "", "6", "", 0, false, false),
		rate("4", "1", "", "12", "", 200000, true, false)),
	rule("/^grok-code-fast/", rate("0.2", "", "", "1.5", "", 0, false, false)),
	rule("goldeneye", rate("1.25", "0.125", "", "10", "", 0, false, false)),
	rule("raptor-mini", rate("0.25", "0.025", "", "2", "", 0, false, false)),
	rule("minimax-m2.5", rate("0.3", "", "", "1.2", "", 0, false, false)),
	rule("mai-code-1.1-flash", rate("0.2", "0.02", "0.25", "1.2", "", 0, false, false)),
	rule("/^mai-code-1-flash/", rate("0.75", "0.075", "", "4.5", "", 0, false, false)),
	rule("mai-code-2", rate("0.5", "0.025", "", "2.5", "", 0, false, false)),
	rule("mai-code-2-flash", rate("0.05", "0.005", "", "0.25", "", 0, false, false)),
	rule("microsoft-decision-1", rate("0.042", "", "", "", "", 0, false, false)),
	rule("microsoft-decision-1-1", rate("0.042", "", "", "", "", 0, false, false)),
	rule("gpt-image-2.5-flare", rate("5", "1.25", "", "", "", 0, false, true)),
	rule("/^text-embedding-3-small/", rate("0.02", "", "", "0", "", 0, false, false)),
	rule("text-embedding-ada-002", rate("0.1", "", "", "0", "", 0, false, false)),
}

func PricingForPublicModelID(id string) *j.Object {
	for _, r := range modelPricing {
		if r.pattern == nil && r.exact == id || r.pattern != nil && r.pattern.MatchString(id) {
			return r.value
		}
	}
	return nil
}
