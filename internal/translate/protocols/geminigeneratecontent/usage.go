package geminigeneratecontent

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func ServiceTierToIR(tier jsonx.Value) jsonx.Value {
	if tier == "standard" {
		return "default"
	}
	return tier
}

func ServiceTierFromIR(tier jsonx.Value) jsonx.Value {
	if tier == nil {
		return jsonx.Undefined
	}
	if name, ok := tier.(string); ok && common.IsFastServiceTier(name) {
		return "priority"
	}
	if tier == "default" {
		return "standard"
	}
	return tier
}

type modality struct{ kind, field string }

var inputModalities = []modality{{"AUDIO", "input_audio_tokens"}, {"IMAGE", "input_image_tokens"}, {"TEXT", "input_text_tokens"}}
var outputModalities = []modality{{"AUDIO", "output_audio_tokens"}, {"TEXT", "output_text_tokens"}}

func collectModalityCounts(details *jsonx.Array, mapping []modality, result *jsonx.Object) error {
	for _, value := range details.All() {
		detail, err := common.ReadableObject(value, "modality")
		if err != nil {
			return err
		}
		count, _ := detail.Get("tokenCount")
		if count == nil {
			continue
		}
		for _, entry := range mapping {
			if detail.Field("modality") != entry.kind {
				continue
			}
			n, err := jsonx.RequireNonNegativeSafeInteger(count, entry.field)
			if err != nil {
				return err
			}
			old, _ := result.Number(entry.field)
			result.Set(entry.field, jsonx.Float(old.Float64()+float64(n)))
		}
	}
	return nil
}

func UsageToIR(usage *jsonx.Object) (*jsonx.Object, error) {
	out := jsonx.NewObject()
	for _, field := range []struct{ key, label string }{
		{"promptTokenCount", "input_tokens_inclusive"}, {"toolUsePromptTokenCount", "input_tokens_inclusive"},
		{"cachedContentTokenCount", "cached_input_tokens"}, {"totalTokenCount", "total_tokens"},
		{"candidatesTokenCount", "output_tokens_inclusive"}, {"thoughtsTokenCount", "reasoning_tokens"},
	} {
		v, _ := usage.Get(field.key)
		if v == nil {
			continue
		}
		n, err := jsonx.RequireNonNegativeSafeInteger(v, field.label)
		if err != nil {
			return nil, err
		}
		key := field.label
		if key == "reasoning_tokens" {
			key = "output_tokens_inclusive"
		}
		old, _ := out.Number(key)
		out.Set(key, jsonx.Float(old.Float64()+float64(n)))
		if field.label == "reasoning_tokens" {
			out.Set(field.label, jsonx.Int(n))
		}
	}
	for _, detail := range []struct {
		key     string
		mapping []modality
	}{
		{"promptTokensDetails", inputModalities}, {"toolUsePromptTokensDetails", inputModalities}, {"candidatesTokensDetails", outputModalities},
	} {
		a, err := iterable(usage.Field(detail.key), "details")
		if err != nil {
			return nil, err
		}
		if err := collectModalityCounts(a, detail.mapping, out); err != nil {
			return nil, err
		}
	}
	if input, ok := out.Get("input_tokens_inclusive"); ok {
		if _, err := common.SplitInclusiveInputTokens(input, out.Field("cached_input_tokens"), jsonx.Undefined); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func UsageFromIR(usage *jsonx.Object) (*jsonx.Object, error) {
	counts := jsonx.NewObject()
	for _, key := range []string{"input_tokens_inclusive", "output_tokens_inclusive", "reasoning_tokens", "cached_input_tokens"} {
		if v, ok := usage.Get(key); ok {
			n, err := jsonx.RequireNonNegativeSafeInteger(v, key)
			if err != nil {
				return nil, err
			}
			counts.Set(key, jsonx.Int(n))
		}
	}
	in, _ := counts.Number("input_tokens_inclusive")
	output, _ := counts.Number("output_tokens_inclusive")
	split, err := common.SplitInclusiveOutputTokens(output, counts.Field("reasoning_tokens"))
	if err != nil {
		return nil, err
	}
	result := jsonx.NewObject(
		jsonx.M("promptTokenCount", in),
		jsonx.M("candidatesTokenCount", jsonx.Float(split.Output)),
		jsonx.M("totalTokenCount", jsonx.Float(in.Float64()+output.Float64())),
		jsonx.M("cachedContentTokenCount", counts.Field("cached_input_tokens")),
		jsonx.M("thoughtsTokenCount", counts.Field("reasoning_tokens")),
	)
	for _, group := range []struct {
		key     string
		mapping []modality
	}{{"promptTokensDetails", inputModalities}, {"candidatesTokensDetails", outputModalities}} {
		details := jsonx.NewArray()
		for _, entry := range group.mapping {
			if v, ok := usage.Get(entry.field); ok {
				n, err := jsonx.RequireNonNegativeSafeInteger(v, entry.field)
				if err != nil {
					return nil, err
				}
				details.Append(jsonx.NewObject(jsonx.M("modality", entry.kind), jsonx.M("tokenCount", jsonx.Int(n))))
			}
		}
		if details.Len() > 0 {
			result.Set(group.key, details)
		}
	}
	if total, ok := usage.Get("total_tokens"); ok {
		n, err := jsonx.RequireNonNegativeSafeInteger(total, "total_tokens")
		if err != nil {
			return nil, err
		}
		result.Set("totalTokenCount", jsonx.Int(n))
	}
	return result, nil
}
