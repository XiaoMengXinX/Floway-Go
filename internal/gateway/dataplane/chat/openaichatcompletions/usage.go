package openaichatcompletions

import (
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
)

func IsZeroTotalUsage(usage *j.Object) bool {
	for _, key := range []string{"prompt_tokens", "completion_tokens", "total_tokens"} {
		if n, ok := j.ReadFinite(usage.Field(key)); !ok || n != 0 {
			return false
		}
	}
	return true
}

func NormalizeUsageObject(usage *j.Object, exclusive bool, identity, reasoningAccounting string) (*j.Object, error) {
	out := usage
	edit := func() *j.Object {
		if out == usage {
			out = usage.ShallowCopy()
		}
		return out
	}
	move := func(bucket, key string, aliases ...string) {
		details, _ := jsvalue.OwnProperties(usage.Field(bucket))
		_, present := j.ReadFinite(details.Field(key))
		for _, alias := range aliases {
			value := usage.Field(alias)
			if value == j.Undefined {
				continue
			}
			edit().Delete(alias)
			if _, ok := j.ReadFinite(value); ok && !present {
				details = details.ShallowCopy()
				details.Set(key, value)
				out.Set(bucket, details)
				present = true
			}
		}
	}
	move("prompt_tokens_details", "cached_tokens", "prompt_cache_hit_tokens", "cached_tokens")
	if usage.Field("prompt_cache_miss_tokens") != j.Undefined {
		edit().Delete("prompt_cache_miss_tokens")
	}
	move("completion_tokens_details", "reasoning_tokens", "reasoning_tokens")
	prompt, hasPrompt := j.ReadFinite(out.Field("prompt_tokens"))
	completion, hasCompletion := j.ReadFinite(out.Field("completion_tokens"))
	read, write := shared.OpenAICacheTokensFromUsage(out)
	if hasPrompt && hasCompletion && (read != 0 || write != 0) {
		counts := shared.TokenTotals{InputTokens: prompt, OutputTokens: completion, CacheRead: read, CacheWrite: write}
		if n, ok := j.ReadFinite(out.Field("total_tokens")); ok {
			counts.TotalTokens = &n
		}
		fold, err := shared.FoldsExclusiveCacheTokens(exclusive, counts, identity)
		if err != nil {
			return nil, err
		}
		if fold {
			edit().Set("prompt_tokens", j.Float(prompt+read+write))
		}
	}
	return chat.FoldReasoningUsage(out, "prompt_tokens", "completion_tokens", "completion_tokens_details", reasoningAccounting, identity)
}

func billableUsageFromUsage(usage *j.Object, tier any) (*j.Object, error) {
	prompt, err := j.RequireFinite(usage.Field("prompt_tokens"), "OpenAI Chat Completions usage.prompt_tokens")
	if err != nil {
		return nil, err
	}
	completion, err := j.RequireFinite(usage.Field("completion_tokens"), "OpenAI Chat Completions usage.completion_tokens")
	if err != nil {
		return nil, err
	}
	details, _ := usage.Object("prompt_tokens_details")
	read, ok := j.ReadFinite(details.Field("cached_tokens"))
	if !ok {
		read = 0
	}
	write, ok := j.ReadFinite(details.Field("cache_creation_input_tokens"))
	if !ok {
		write, _ = j.ReadFinite(details.Field("cache_write_tokens"))
	}
	split, err := protocol.SplitInclusiveInputTokens(j.Float(prompt), j.Float(read), j.Float(write))
	if err != nil {
		return nil, err
	}
	bill := j.NewObject(j.M("input", j.Float(split.Input)), j.M("cacheRead", j.Int(split.CacheRead)), j.M("cacheWrite", j.Int(split.CacheWrite)), j.M("cacheWrite1h", j.Int(0)), j.M("output", j.Float(completion)))
	if tier != nil && tier != j.Undefined {
		name, ok := tier.(string)
		if !ok {
			return nil, j.TypeErrorf("tier.trim is not a function")
		}
		if name, ok := pricing.BillableServiceTier(name); ok {
			bill.Set("tier", name)
		}
	}
	return bill, nil
}

func billableUsageFromEvent(event *j.Object) (*j.Object, error) {
	if !jsvalue.Truthy(event.Field("usage")) || wire.IsErrorEvent(event) {
		return nil, nil
	}
	return billableUsageFromUsage(child(event, "usage"), event.Field("service_tier"))
}

type usageAccumulator struct {
	ctx  common.MeteringStreamUsageContext
	last *j.Object
}

func (a *usageAccumulator) Observe(value any) error {
	bill, err := billableUsageFromEvent(object(value))
	if bill != nil {
		a.last = bill
	}
	return err
}

func (a *usageAccumulator) Finish(status common.StreamUsageCompletionStatus) ([]common.UsageEntry, error) {
	if a.last != nil {
		entry, err := common.UsageEntryFromTokenUsage(a.ctx.Identity, shared.TokenUsageFromBillableUsage(a.last))
		if err != nil {
			return nil, err
		}
		return []common.UsageEntry{entry}, nil
	}
	if status.CompletedNormally {
		return []common.UsageEntry{common.RequestOnlyUsageEntry(a.ctx.Identity)}, nil
	}
	return nil, nil
}

func createStreamAccumulator(ctx common.MeteringStreamUsageContext) (common.StreamUsageAccumulator, error) {
	return &usageAccumulator{ctx: ctx}, nil
}

var UsageOptions = common.MeteringUsageOptions{CreateStreamAccumulator: createStreamAccumulator}
