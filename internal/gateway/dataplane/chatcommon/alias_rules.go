package chatcommon

import (
	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
)

func object(o *j.Object, k string) *j.Object   { v, _ := o.Object(k); return v }
func text(o *j.Object, k string) string        { v, _ := o.String(k); return v }
func array(o *j.Object, k string) *j.Array     { v, _ := o.Array(k); return v }
func hasReasoning(r contracts.AliasRules) bool { return r.Field("reasoning") != j.Undefined }

func reasoningObject(r contracts.AliasRules) (*j.Object, error) {
	value := r.Field("reasoning")
	if value == nil {
		return nil, j.TypeErrorf("Cannot read properties of null (reading 'effort')")
	}
	if reasoning, ok := value.(*j.Object); ok {
		if reasoning == nil {
			return nil, j.TypeErrorf("Cannot read properties of null (reading 'effort')")
		}
		return reasoning, nil
	}
	return nil, nil
}

// Only clone a path once an override applies.
func overlay(body *j.Object, fields ...j.Member) *j.Object {
	next := body
	for _, f := range fields {
		if f.Value == j.Undefined {
			continue
		}
		if next == body {
			next = body.ShallowCopy()
		}
		next.Set(f.Key, f.Value)
	}
	return next
}

func ApplyRulesToOpenAIChatCompletions(body *j.Object, r contracts.AliasRules) (*j.Object, error) {
	reasoning, err := reasoningObject(r)
	if err != nil {
		return nil, err
	}
	return overlay(body, j.M("reasoning_effort", reasoning.Field("effort")), j.M("verbosity", r.Field("verbosity")), j.M("service_tier", r.Field("serviceTier"))), nil
}

func ApplyRulesToOpenAIResponses(body *j.Object, r contracts.AliasRules) (*j.Object, error) {
	reasoning, err := reasoningObject(r)
	if err != nil {
		return nil, err
	}
	prev, _ := jsvalue.OwnProperties(body.Field("reasoning"))
	next := overlay(prev, j.M("effort", reasoning.Field("effort")), j.M("summary", reasoning.Field("summary")))
	var reasoningOverride, textOverride any = j.Undefined, j.Undefined
	if next != prev {
		reasoningOverride = next
	}
	if v := r.Field("verbosity"); v != j.Undefined {
		props, _ := jsvalue.OwnProperties(body.Field("text"))
		textOverride = overlay(props, j.M("verbosity", v))
	}
	return overlay(body, j.M("reasoning", reasoningOverride), j.M("text", textOverride), j.M("service_tier", r.Field("serviceTier"))), nil
}

func mapSummaryToAnthropicMessagesDisplay(summary any) any {
	switch summary {
	case "concise", "detailed":
		return "summarized"
	case "auto":
		return j.Undefined
	default:
		return summary
	}
}

func effortLevel(raw any) (string, string, error) {
	if raw == nil {
		return "", "", j.TypeErrorf("Cannot read properties of null (reading 'toLowerCase')")
	}
	effort, ok := raw.(string)
	if !ok {
		return "", "", j.TypeErrorf("effort.toLowerCase is not a function")
	}
	return effort, cases.Lower(language.Und).String(effort), nil
}

func spreadConfig(value any) *j.Object {
	props, _ := jsvalue.OwnProperties(value)
	return props.ShallowCopy()
}

func ApplyRulesToAnthropicMessages(body *j.Object, r contracts.AliasRules) (*j.Object, error) {
	next := body
	if hasReasoning(r) {
		reasoning, err := reasoningObject(r)
		if err != nil {
			return nil, err
		}
		if raw := reasoning.Field("effort"); raw != j.Undefined {
			effort, level, err := effortLevel(raw)
			if err != nil {
				return nil, err
			}
			next = body.ShallowCopy()
			cfg := spreadConfig(body.Field("output_config"))
			if level == "none" {
				cfg.Delete("effort")
				next.Delete("output_config")
				next.Set("thinking", j.NewObject(j.M("type", "disabled")))
			} else {
				cfg.Set("effort", effort)
			}
			if cfg.Len() > 0 {
				next.Set("output_config", cfg)
			}
		}
		prior := object(next, "thinking")
		kind := text(prior, "type")
		display := mapSummaryToAnthropicMessagesDisplay(reasoning.Field("summary"))
		budget := reasoning.Field("budget_tokens")
		var thinking *j.Object
		switch {
		case reasoning.Field("adaptive") == true:
			if kind == "enabled" {
				prior = j.NewObject(j.M("display", prior.Field("display")))
			}
			thinking = overlay(prior, j.M("type", "adaptive"), j.M("display", display))
		case budget != j.Undefined:
			thinking = overlay(prior, j.M("type", "enabled"), j.M("budget_tokens", budget), j.M("display", display))
		case display != j.Undefined && (kind == "enabled" || kind == "adaptive"):
			thinking = overlay(prior, j.M("display", display))
		}
		if thinking != nil {
			if next == body {
				next = body.ShallowCopy()
			}
			next.Set("thinking", thinking)
		}
	}
	if tier := r.Field("serviceTier"); tier != j.Undefined {
		if next == body {
			next = body.ShallowCopy()
		}
		if text, ok := tier.(string); ok && protocol.IsFastServiceTier(text) {
			next.Delete("service_tier")
			next.Set("speed", "fast")
		} else {
			next.Delete("speed")
			next.Set("service_tier", tier)
		}
	}
	return next, nil
}

var geminiGenerateContentThinkingLevels = map[string]string{"minimal": "MINIMAL", "low": "LOW", "medium": "MEDIUM", "high": "HIGH", "xhigh": "XHIGH"}

func ApplyRulesToGeminiGenerateContent(body *j.Object, r contracts.AliasRules) (*j.Object, error) {
	tier := r.Field("serviceTier")
	hasTier := tier != j.Undefined
	if !hasReasoning(r) && !hasTier {
		return body, nil
	}
	next := body.ShallowCopy()
	if hasReasoning(r) {
		reasoning, err := reasoningObject(r)
		if err != nil {
			return nil, err
		}
		config := spreadConfig(body.Field("generationConfig"))
		thinking := spreadConfig(config.Field("thinkingConfig"))
		if raw := reasoning.Field("effort"); raw != j.Undefined {
			effort, level, err := effortLevel(raw)
			if err != nil {
				return nil, err
			}
			thinking.Delete("thinkingBudget")

			if level == "none" {
				thinking.Delete("thinkingLevel")
				thinking.Set("thinkingBudget", j.Int(0))
			} else {
				if mapped, ok := geminiGenerateContentThinkingLevels[level]; ok {
					effort = mapped
				}
				thinking.Set("thinkingLevel", effort)
			}
		}
		if budget := reasoning.Field("budget_tokens"); budget != j.Undefined {
			thinking.Delete("thinkingLevel")
			thinking.Set("thinkingBudget", budget)
		}
		config.Set("thinkingConfig", thinking)
		next.Set("generationConfig", config)
	}
	if hasTier {
		if text, ok := tier.(string); ok && protocol.IsFastServiceTier(text) {
			tier = protocol.FastServiceTier
		}
		next.Set("serviceTier", tier)
	}
	return next, nil
}
