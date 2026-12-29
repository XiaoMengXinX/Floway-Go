package openaichatcompletions

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// UsageToIR validates token counts and the inclusive input total.
func UsageToIR(usage *jsonx.Object) (*jsonx.Object, error) {
	input := object(usage.Field("prompt_tokens_details"))
	output := object(usage.Field("completion_tokens_details"))
	creation := input.Field("cache_creation_input_tokens")
	if !present(creation) {
		creation = input.Field("cache_write_tokens")
	}
	result := jsonx.NewObject()
	for _, field := range []jsonx.Member{
		jsonx.M("input_tokens_inclusive", usage.Field("prompt_tokens")),
		jsonx.M("output_tokens_inclusive", usage.Field("completion_tokens")),
		jsonx.M("total_tokens", usage.Field("total_tokens")),
		jsonx.M("cached_input_tokens", input.Field("cached_tokens")),
		jsonx.M("cache_creation_input_tokens", creation),
		jsonx.M("reasoning_tokens", output.Field("reasoning_tokens")),
		jsonx.M("input_audio_tokens", input.Field("audio_tokens")),
		jsonx.M("input_text_tokens", input.Field("text_tokens")),
		jsonx.M("input_image_tokens", input.Field("image_tokens")),
		jsonx.M("output_audio_tokens", output.Field("audio_tokens")),
		jsonx.M("output_text_tokens", output.Field("text_tokens")),
	} {
		if !present(field.Value) {
			continue
		}
		n, err := jsonx.RequireNonNegativeSafeInteger(field.Value, field.Key)
		if err != nil {
			return nil, err
		}
		result.Set(field.Key, jsonx.Int(n))
	}
	if result.Has("input_tokens_inclusive") {
		_, err := common.SplitInclusiveInputTokens(result.Field("input_tokens_inclusive"), result.Field("cached_input_tokens"), result.Field("cache_creation_input_tokens"))
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

// UsageFromIR forms a snapshot of the accumulated IR usage.
func UsageFromIR(usage *jsonx.Object) (*jsonx.Object, error) {
	input, output := jsonx.NewObject(), jsonx.NewObject()
	result := jsonx.NewObject(jsonx.M("prompt_tokens", jsonx.Int(0)), jsonx.M("completion_tokens", jsonx.Int(0)))
	for _, field := range []struct {
		key  string
		dst  *jsonx.Object
		wire string
	}{
		{"input_tokens_inclusive", result, "prompt_tokens"},
		{"output_tokens_inclusive", result, "completion_tokens"},
		{"cached_input_tokens", input, "cached_tokens"},
		{"cache_creation_input_tokens", input, "cache_creation_input_tokens"},
		{"reasoning_tokens", output, "reasoning_tokens"},
		{"input_audio_tokens", input, "audio_tokens"},
		{"output_audio_tokens", output, "audio_tokens"},
		{"input_image_tokens", input, "image_tokens"},
		{"input_text_tokens", input, "text_tokens"},
		{"output_text_tokens", output, "text_tokens"},
		{"total_tokens", result, "total_tokens"},
	} {
		v := usage.Field(field.key)
		if v == jsonx.Undefined {
			continue
		}
		n, err := jsonx.RequireNonNegativeSafeInteger(v, field.key)
		if err != nil {
			return nil, err
		}
		field.dst.Set(field.wire, jsonx.Int(n))
	}
	if !result.Has("total_tokens") {
		prompt, _ := result.Number("prompt_tokens")
		completion, _ := result.Number("completion_tokens")
		result.Set("total_tokens", jsonx.Float(prompt.Float64()+completion.Float64()))
	}
	if input.Len() > 0 {
		result.Set("prompt_tokens_details", input)
	}
	if output.Len() > 0 {
		result.Set("completion_tokens_details", output)
	}
	return result, nil
}
