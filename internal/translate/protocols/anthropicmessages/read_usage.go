package anthropicmessages

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// inputCounts are the latest input token counts of a stream. They exclude each
// other and may arrive in different events, whereas the IR needs their sum.
type inputCounts struct{ input, cacheRead, cacheWrite *int64 }

// readUsage converts usage, which may be nil, to IR usage fields.
func readUsage(usage *jsonx.Object, counts *inputCounts) (*jsonx.Object, error) {
	updated := false
	for _, field := range []struct {
		name  string
		count **int64
	}{{"input_tokens", &counts.input}, {"cache_read_input_tokens", &counts.cacheRead}} {
		value := present(usage, field.name)
		if value == jsonx.Undefined {
			continue
		}
		count, err := jsonx.RequireNonNegativeSafeInteger(value, field.name)
		if err != nil {
			return nil, err
		}
		*field.count = &count
		updated = true
	}
	creation := jsonx.NewObject(
		jsonx.M("cache_creation_input_tokens", present(usage, "cache_creation_input_tokens")),
		jsonx.M("cache_creation", present(usage, "cache_creation")),
	)
	if creation.Len() > 0 {
		split, err := wire.SplitCacheCreationTokens(creation)
		if err != nil {
			return nil, err
		}
		total := split.FiveMinutes + split.OneHour
		counts.cacheWrite = &total
		updated = true
	}

	fields := jsonx.NewObject()
	if updated && counts.input != nil {
		read, write := optionalCount(counts.cacheRead), optionalCount(counts.cacheWrite)
		total := float64(*counts.input)
		for _, count := range []*int64{counts.cacheRead, counts.cacheWrite} {
			if count != nil {
				total += float64(*count)
			}
		}
		inclusive, err := jsonx.RequireNonNegativeSafeInteger(jsonx.Float(total), "input_tokens_inclusive")
		if err != nil {
			return nil, err
		}
		if _, err := common.SplitInclusiveInputTokens(jsonx.Int(inclusive), read, write); err != nil {
			return nil, err
		}
		fields.Set("input_tokens_inclusive", jsonx.Int(inclusive))
	}
	details, _ := usage.Object("output_tokens_details")
	for _, field := range []struct {
		name  string
		value jsonx.Value
	}{
		{"output_tokens_inclusive", present(usage, "output_tokens")},
		{"cached_input_tokens", present(usage, "cache_read_input_tokens")},
		{"cache_creation_input_tokens", jsonx.Undefined},
		{"reasoning_tokens", present(details, "thinking_tokens")},
	} {
		if field.name == "cache_creation_input_tokens" && creation.Len() > 0 {
			field.value = optionalCount(counts.cacheWrite)
		}
		if field.value == jsonx.Undefined {
			continue
		}
		count, err := jsonx.RequireNonNegativeSafeInteger(field.value, field.name)
		if err != nil {
			return nil, err
		}
		fields.Set(field.name, jsonx.Int(count))
	}
	return fields, nil
}

func optionalCount(count *int64) jsonx.Value {
	if count == nil {
		return jsonx.Undefined
	}
	return jsonx.Int(*count)
}
