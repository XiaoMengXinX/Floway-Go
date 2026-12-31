package chatcommon

import (
	"fmt"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"math"
)

// FoldReasoningUsage normalizes output counts after cache-input normalization.
func FoldReasoningUsage(usage *j.Object, inputKey, outputKey, detailKey, accounting, identity string) (*j.Object, error) {
	input, iok := j.ReadFinite(usage.Field(inputKey))
	output, ook := j.ReadFinite(usage.Field(outputKey))
	details, _ := usage.Object(detailKey)
	reasoning, rok := j.ReadFinite(details.Field("reasoning_tokens"))
	if !iok || !ook || !rok || reasoning <= 0 {
		return usage, nil
	}
	total, hasTotal := j.ReadFinite(usage.Field("total_tokens"))
	fold := accounting == "exclusive"
	if accounting != "inclusive" && accounting != "exclusive" {
		fold = hasTotal && total != input+output && total == input+output+reasoning
	}
	if !fold {
		if reasoning <= output {
			return usage, nil
		}
		totals := "absent"
		if hasTotal {
			totals = j.FormatFloat(total)
		}
		figures := fmt.Sprintf("%s: input=%s output=%s reasoning=%s total=%s", identity, j.FormatFloat(input), j.FormatFloat(output), j.FormatFloat(reasoning), totals)
		if accounting == "inclusive" {
			return nil, j.RangeErrorf("usageReasoningTokensAccounting is set to inclusive, but reasoning_tokens exceeds the output total; if reasoning_tokens is reported outside output, set usageReasoningTokensAccounting to exclusive for %s", figures)
		}
		return nil, j.RangeErrorf("reasoning_tokens exceeds the output total and total_tokens does not say reasoning_tokens are reported outside it; if they are, set usageReasoningTokensAccounting to exclusive for %s", figures)
	}
	folded := output + reasoning
	if math.IsInf(folded, 0) || math.IsNaN(folded) {
		return nil, j.RangeErrorf("reasoning token fold exceeds a finite output total for %s", identity)
	}
	out := usage.ShallowCopy()
	out.Set(outputKey, j.Float(folded))
	if hasTotal && total == input+output {
		nextTotal := input + folded
		if math.IsInf(nextTotal, 0) || math.IsNaN(nextTotal) {
			return nil, j.RangeErrorf("reasoning token fold exceeds a finite total for %s", identity)
		}
		out.Set("total_tokens", j.Float(nextTotal))
	}
	return out, nil
}
