package completions

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicompletions"
)

func TokenUsageFromOpenAICompletionsUsage(usage, tier jsonx.Value, exclusive bool, identity string) (*jsonx.Object, error) {
	o, _ := usage.(*jsonx.Object)
	input, ok := jsonx.ReadFinite(o.Field("prompt_tokens"))
	output, hasOutput := jsonx.ReadFinite(o.Field("completion_tokens"))
	if !ok || !hasOutput {
		return nil, nil
	}
	read, write := shared.OpenAICacheTokensFromUsage(o)
	totals := shared.TokenTotals{InputTokens: input, OutputTokens: output, CacheRead: read, CacheWrite: write}
	if n, ok := jsonx.ReadFinite(o.Field("total_tokens")); ok {
		totals.TotalTokens = &n
	}
	fold, err := shared.FoldsExclusiveCacheTokens(exclusive, totals, identity)
	if err != nil {
		return nil, err
	}
	if fold {
		input = input + read + write
	}
	split, err := protocol.SplitInclusiveInputTokens(jsonx.Float(input), jsonx.Float(read), jsonx.Float(write))
	if err != nil {
		return nil, err
	}
	counts := jsonx.NewObject(jsonx.M("input", jsonx.Float(split.Input)), jsonx.M("input_cache_read", jsonx.Int(split.CacheRead)), jsonx.M("input_cache_write", jsonx.Int(split.CacheWrite)), jsonx.M("output", jsonx.Float(output)))
	if tier != nil && tier != jsonx.Undefined {
		name, ok := tier.(string)
		if !ok {
			return nil, jsonx.TypeErrorf("tier.trim is not a function")
		}
		if value, billable := pricing.BillableServiceTier(name); billable {
			counts.Set("tier", value)
		}
	}
	return shared.TokenUsage(counts), nil
}

type accumulator struct {
	ctx         common.MeteringStreamUsageContext
	usage, tier jsonx.Value
}

func (a *accumulator) Observe(value any) error {
	if wire.IsErrorEvent(value) {
		return nil
	}
	event := value.(*jsonx.Object)
	if tier, ok := event.Get("service_tier"); ok {
		a.tier = tier
	}
	if protocol.IsOpenAIUsageOnlyEventShape(event) {
		a.usage = event.Field("usage")
	}
	return nil
}

func (a *accumulator) Finish(status common.StreamUsageCompletionStatus) ([]common.UsageEntry, error) {
	if a.usage != nil {
		return usageEntries(a.ctx, a.usage, a.tier)
	}
	if status.CompletedNormally {
		return []common.UsageEntry{common.RequestOnlyUsageEntry(a.ctx.Identity)}, nil
	}
	return nil, nil
}

func usageEntries(ctx common.MeteringStreamUsageContext, usage, tier jsonx.Value) ([]common.UsageEntry, error) {
	opts, _ := ctx.Model.Object("options")
	tokens, err := TokenUsageFromOpenAICompletionsUsage(usage, tier, opts.Field("usageCachedTokensAccounting") == "exclusive", ctx.Identity.Upstream+"/"+ctx.Identity.Model)
	if err != nil {
		return nil, err
	}
	entry, err := common.UsageEntryFromTokenUsage(ctx.Identity, tokens)
	return []common.UsageEntry{entry}, err
}

func extractFromResult(value any, ctx common.MeteringUsageContext) ([]common.UsageEntry, error) {
	result := value.(*jsonx.Object)
	return usageEntries(ctx.MeteringStreamUsageContext, result.Field("usage"), result.Field("service_tier"))
}

func createStreamAccumulator(ctx common.MeteringStreamUsageContext) (common.StreamUsageAccumulator, error) {
	return &accumulator{ctx: ctx}, nil
}

var OpenAICompletionsUsageOptions = common.MeteringUsageOptions{ExtractFromResult: extractFromResult, CreateStreamAccumulator: createStreamAccumulator}
