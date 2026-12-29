package openairesponses

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func UsageToIR(usage *jsonx.Object) (*jsonx.Object, error) {
	in, _ := usage.Object("input_tokens_details")
	out, _ := usage.Object("output_tokens_details")
	creation := in.Field("cache_creation_input_tokens")
	if !present(creation) {
		creation = in.Field("cache_write_tokens")
	}
	result := jsonx.NewObject()
	for _, f := range []struct {
		name  string
		value any
	}{
		{"input_tokens_inclusive", usage.Field("input_tokens")},
		{"output_tokens_inclusive", usage.Field("output_tokens")},
		{"total_tokens", usage.Field("total_tokens")},
		{"cached_input_tokens", in.Field("cached_tokens")},
		{"cache_creation_input_tokens", creation},
		{"reasoning_tokens", out.Field("reasoning_tokens")},
		{"input_audio_tokens", in.Field("audio_tokens")},
		{"input_text_tokens", in.Field("text_tokens")},
		{"input_image_tokens", in.Field("image_tokens")},
		{"output_audio_tokens", out.Field("audio_tokens")},
		{"output_text_tokens", out.Field("text_tokens")},
	} {
		if !present(f.value) {
			continue
		}
		n, err := jsonx.RequireNonNegativeSafeInteger(f.value, f.name)
		if err != nil {
			return nil, err
		}
		result.Set(f.name, jsonx.Int(n))
	}
	if input, ok := result.Get("input_tokens_inclusive"); ok {
		if _, err := common.SplitInclusiveInputTokens(input, result.Field("cached_input_tokens"), result.Field("cache_creation_input_tokens")); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func UsageFromIR(usage *jsonx.Object) (*jsonx.Object, error) {
	result := jsonx.NewObject(jsonx.M("input_tokens", jsonx.Int(0)), jsonx.M("output_tokens", jsonx.Int(0)))
	details, reasoning := jsonx.NewObject(), jsonx.NewObject()
	for _, f := range []struct {
		key   string
		dst   *jsonx.Object
		field string
	}{
		{"input_tokens_inclusive", result, "input_tokens"},
		{"output_tokens_inclusive", result, "output_tokens"},
		{"reasoning_tokens", reasoning, "reasoning_tokens"},
		{"cached_input_tokens", details, "cached_tokens"},
		{"cache_creation_input_tokens", details, "cache_write_tokens"},
		{"total_tokens", result, "total_tokens"},
	} {
		v := usage.Field(f.key)
		if v == jsonx.Undefined {
			continue
		}
		n, err := jsonx.RequireNonNegativeSafeInteger(v, f.key)
		if err != nil {
			return nil, err
		}
		f.dst.Set(f.field, jsonx.Int(n))
	}
	if !result.Has("total_tokens") {
		input, _ := result.Number("input_tokens")
		output, _ := result.Number("output_tokens")
		result.Set("total_tokens", jsonx.Float(input.Float64()+output.Float64()))
	}
	if details.Len() > 0 {
		result.Set("input_tokens_details", details)
	}
	if reasoning.Len() > 0 {
		result.Set("output_tokens_details", reasoning)
	}
	return result, nil
}
