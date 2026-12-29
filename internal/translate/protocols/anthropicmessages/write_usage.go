package anthropicmessages

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func writeUsage(usage *jsonx.Object) (*jsonx.Object, error) {
	var input, output, cached, created int64
	for _, field := range []struct {
		name  string
		count *int64
	}{
		{"input_tokens_inclusive", &input},
		{"output_tokens_inclusive", &output},
		{"cached_input_tokens", &cached},
		{"cache_creation_input_tokens", &created},
	} {
		if value, ok := usage.Get(field.name); ok {
			count, err := jsonx.RequireNonNegativeSafeInteger(value, field.name)
			if err != nil {
				return nil, err
			}
			*field.count = count
		}
	}
	split, err := common.SplitInclusiveInputTokens(jsonx.Int(input), jsonx.Int(cached), jsonx.Int(created))
	if err != nil {
		return nil, err
	}
	result := wire.NewUsage(jsonx.Float(split.Input), jsonx.Int(output))
	if usage.Has("cached_input_tokens") {
		result.Set("cache_read_input_tokens", jsonx.Int(cached))
	}
	if usage.Has("cache_creation_input_tokens") {
		result.Set("cache_creation_input_tokens", jsonx.Int(created))
	}
	if value, ok := usage.Get("reasoning_tokens"); ok {
		count, err := jsonx.RequireNonNegativeSafeInteger(value, "reasoning_tokens")
		if err != nil {
			return nil, err
		}
		result.Set("output_tokens_details", jsonx.NewObject(jsonx.M("thinking_tokens", jsonx.Int(count))))
	}
	return result, nil
}
