package models

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	setup "github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const (
	piDefaultContextWindow = 128000
	piDefaultMaxTokens     = 16384
)

func IsPiUserAgent(ua string) bool {
	return strings.HasPrefix(ua, "pi/") || strings.HasPrefix(ua, "pi (")
}

func object(o *jsonx.Object, k string) *jsonx.Object { v, _ := o.Object(k); return v }
func array(o *jsonx.Object, k string) *jsonx.Array   { v, _ := o.Array(k); return v }
func text(o *jsonx.Object, k string) string          { v, _ := o.String(k); return v }
func number(o *jsonx.Object, k string, fallback float64) float64 {
	if n, ok := o.Number(k); ok {
		return n.Float64()
	}
	return fallback
}

func ratePerMillion(value jsonx.Value) (jsonx.Number, error) {
	if value == jsonx.Undefined {
		return jsonx.Int(0), nil
	}
	rate, err := pricing.MultiplyDecimalStrings(value.(string), "1000000")
	if err != nil {
		return jsonx.Number{}, err
	}
	f, err := pricing.DecimalStringToFloat(rate)
	return jsonx.Float(f), err
}

func piCostRates(rates *jsonx.Object) (*jsonx.Object, error) {
	out := jsonx.NewObject()
	for _, metric := range [][2]string{
		{"input", "input_tokens"}, {"output", "output_tokens"},
		{"cacheRead", "input_cache_read_tokens"}, {"cacheWrite", "input_cache_write_tokens"},
	} {
		rate, err := ratePerMillion(rates.Field(metric[1]))
		if err != nil {
			return nil, err
		}
		out.Set(metric[0], rate)
	}
	return out, nil
}

func baseCost(model contracts.PublicModel) (*jsonx.Object, error) {
	prices := object(model, "pricing")
	if prices == nil {
		return piCostRates(nil)
	}
	for _, v := range array(prices, "entries").All() {
		entry := v.(*jsonx.Object)
		if object(entry, "selector").Len() == 0 {
			return piCostRates(object(entry, "rates"))
		}
	}
	return nil, jsonx.TypeErrorf("Cannot read properties of undefined (reading 'rates')")
}

func piCost(model contracts.PublicModel) (*jsonx.Object, error) {
	var tiers []*jsonx.Object
	for _, v := range array(object(model, "pricing"), "entries").All() {
		entry := v.(*jsonx.Object)
		selector := object(entry, "selector")
		input, ok := selector.Object("inputTokens")
		if selector.Len() != 1 || !ok {
			continue
		}
		tier, err := piCostRates(object(entry, "rates"))
		if err != nil {
			return nil, err
		}
		threshold := number(input, "value", 0)
		if input.Field("operator") == "gte" {
			threshold--
		}
		tier.Set("inputTokensAbove", jsonx.Float(threshold))
		tiers = append(tiers, tier)
	}
	cost, err := baseCost(model)
	if err != nil {
		return nil, err
	}
	if len(tiers) > 0 {
		slices.SortStableFunc(tiers, func(a, b *jsonx.Object) int {
			return cmp.Compare(number(a, "inputTokensAbove", 0), number(b, "inputTokensAbove", 0))
		})
		ordered := jsonx.NewArray()
		for _, tier := range tiers {
			ordered.Append(tier)
		}
		cost.Set("tiers", ordered)
	}
	return cost, nil
}

func wireAPI(reasoning *jsonx.Object) string {
	if reasoning.Has("budget_tokens") || reasoning.Field("adaptive") == true {
		return "anthropic-messages"
	}
	return "openai-responses"
}

func modelInput(generation *jsonx.Object) *jsonx.Array {
	declared := array(object(generation, "modalities"), "input")
	if declared == nil {
		return jsonx.NewArray("text")
	}
	input := jsonx.NewArray()
	for _, v := range declared.All() {
		if v != "audio" {
			input.Append(v)
		}
	}
	return input
}

func piReasoning(id string, r *jsonx.Object, maxTokens float64) (*jsonx.Object, error) {
	levels, ok := setup.PiThinkingLevelMap(r)
	if !ok {
		return nil, errors.New(setup.PiThinkingUnsupported(id))
	}
	hasEfforts := array(object(r, "effort"), "supported").Len() > 0
	adaptive := r.Field("adaptive") == true
	budget := object(r, "budget_tokens")
	out := jsonx.NewObject(jsonx.M("reasoning", hasEfforts || adaptive || budget != nil), jsonx.M("thinkingLevelMap", levels))
	if budget != nil {
		floor := max(1024, number(budget, "min", 1024))
		ceiling := min(number(budget, "max", maxTokens), maxTokens-1024)
		if ceiling < floor {
			return nil, errors.New("Pi cannot fit the declared reasoning budget and answer tokens for model " + id)
		}
		budgets := jsonx.NewObject()
		for i, level := range []string{"minimal", "low", "medium", "high"} {
			tokens := []float64{1024, 2048, 8192, 16384}[i]
			budgets.Set(level, jsonx.Float(min(ceiling, max(floor, tokens))))
		}
		out.Set("thinkingBudgets", budgets)
		if hasEfforts && !adaptive {
			overrides := jsonx.NewObject()
			for level, effort := range levels.All() {
				if level != "off" && effort != nil {
					overrides.Set(level, effort)
				}
			}
			out.Set("effortOverrides", overrides)
		}
	}
	if adaptive {
		if !hasEfforts {
			out.Set("payloadRemovals", jsonx.NewArray(jsonx.NewArray("output_config", "effort")))
		}
		out.Set("compat", jsonx.NewObject(jsonx.M("forceAdaptiveThinking", true)))
	}
	return out, nil
}

func ToPiCatalog(models *jsonx.Array, baseURL, provider string) (*jsonx.Object, error) {
	result := jsonx.NewArray()
	for _, item := range models.All() {
		m := item.(contracts.PublicModel)
		if !shared.SupportsTextChat(m) {
			continue
		}
		generation := object(m, "generation")
		input := modelInput(generation)
		if input.Len() == 0 {
			continue
		}
		id := text(m, "id")
		name := cmp.Or(text(m, "display_name"), id)
		reasoning := object(generation, "reasoning")
		api := wireAPI(reasoning)
		endpoint := baseURL
		if api == "anthropic-messages" {
			endpoint = strings.TrimSuffix(endpoint, "/v1")
		}
		limits := object(m, "limits")
		tokens := number(limits, "max_output_tokens", piDefaultMaxTokens)
		thinking, err := piReasoning(id, reasoning, tokens)
		if err != nil {
			return nil, err
		}
		cost, err := piCost(m)
		if err != nil {
			return nil, err
		}
		out := jsonx.NewObject(jsonx.M("id", id), jsonx.M("name", name), jsonx.M("provider", provider),
			jsonx.M("api", api), jsonx.M("baseUrl", endpoint))
		out.Assign(thinking)
		out.Set("input", input)
		out.Set("contextWindow", jsonx.Float(number(limits, "max_context_window_tokens", piDefaultContextWindow)))
		out.Set("maxTokens", jsonx.Float(tokens))
		out.Set("cost", cost)
		result.Append(out)
	}
	return jsonx.NewObject(jsonx.M("models", result)), nil
}
