package common

import (
	"math"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// InputTokenSplit divides an input token count by how it is billed.
type InputTokenSplit struct {
	Input                 float64
	CacheRead, CacheWrite int64
}

// OutputTokenSplit divides an output token count.
type OutputTokenSplit struct {
	Output    float64
	Reasoning int64
}

// SplitInclusiveInputTokens splits a total that includes cached tokens. Pass
// jsonx.Undefined for cache counts that are not known; null is an error.
func SplitInclusiveInputTokens(input, cacheRead, cacheWrite jsonx.Value) (InputTokenSplit, error) {
	total, err := optionalTokenCount(input, "input tokens")
	if err != nil {
		return InputTokenSplit{}, err
	}
	read, err := optionalTokenCount(cacheRead, "cache-read tokens")
	if err != nil {
		return InputTokenSplit{}, err
	}
	write, err := optionalTokenCount(cacheWrite, "cache-write tokens")
	if err != nil {
		return InputTokenSplit{}, err
	}
	if input == jsonx.Undefined {
		return InputTokenSplit{Input: math.NaN(), CacheRead: read, CacheWrite: write}, nil
	}
	if total-read-write < 0 {
		return InputTokenSplit{}, jsonx.RangeErrorf("cache token counts exceed inclusive input tokens: %d - %d - %d", total, read, write)
	}
	return InputTokenSplit{Input: input.(jsonx.Number).Float64() - float64(read) - float64(write), CacheRead: read, CacheWrite: write}, nil
}

// SplitInclusiveOutputTokens splits a total that includes reasoning tokens. Pass
// jsonx.Undefined if their number is not known; null is an error.
func SplitInclusiveOutputTokens(output, reasoning jsonx.Value) (OutputTokenSplit, error) {
	total, err := optionalTokenCount(output, "output tokens")
	if err != nil {
		return OutputTokenSplit{}, err
	}
	thought, err := optionalTokenCount(reasoning, "reasoning tokens")
	if err != nil {
		return OutputTokenSplit{}, err
	}
	if output == jsonx.Undefined {
		return OutputTokenSplit{Output: math.NaN(), Reasoning: thought}, nil
	}
	if total < thought {
		return OutputTokenSplit{}, jsonx.RangeErrorf("reasoning tokens exceed inclusive output tokens: %d - %d", total, thought)
	}
	return OutputTokenSplit{Output: output.(jsonx.Number).Float64() - float64(thought), Reasoning: thought}, nil
}

func optionalTokenCount(value jsonx.Value, label string) (int64, error) {
	if value == jsonx.Undefined {
		return 0, nil
	}
	return jsonx.RequireNonNegativeSafeInteger(value, label)
}
