package imagecommon

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
)

func splitModalityCounts(counts, usage *jsonx.Object, key string) bool {
	total, ok := usage.Get(key + "_tokens")
	if !ok {
		return true
	}
	n, ok := jsonx.ReadFinite(total)
	if !ok {
		return false
	}
	details, ok := usage.Object(key + "_tokens_details")
	if !ok && usage.Has(key+"_tokens_details") {
		return false
	}
	if !details.Has("text_tokens") && !details.Has("image_tokens") {
		counts.Set(key, jsonx.Float(n))
		return true
	}
	for _, field := range []string{"text", "image"} {
		v, ok := details.Get(field + "_tokens")
		if !ok {
			continue
		}
		n, ok := jsonx.ReadFinite(v)
		if !ok {
			return false
		}
		name := key
		if field == "image" {
			name += "_image"
		}
		counts.Set(name, jsonx.Float(n))
	}
	return true
}

func tokenUsageFromBody(v any) *jsonx.Object {
	body, _ := v.(*jsonx.Object)
	usage, _ := body.Object("usage")
	if !usage.Has("input_tokens") && !usage.Has("output_tokens") {
		return nil
	}
	counts := jsonx.NewObject()
	if !splitModalityCounts(counts, usage, "input") || !splitModalityCounts(counts, usage, "output") {
		return nil
	}
	return shared.TokenUsage(counts)
}

func usageEntries(id contracts.MeteredModelIdentity, usage *jsonx.Object) ([]common.UsageEntry, error) {
	entry, err := common.UsageEntryFromTokenUsage(id, usage)
	if err != nil {
		return nil, err
	}
	return []common.UsageEntry{entry}, nil
}

type accumulator struct {
	identity  contracts.MeteredModelIdentity
	completed bool
	usage     *jsonx.Object
}

func newAccumulator(ctx common.MeteringStreamUsageContext) (common.StreamUsageAccumulator, error) {
	return &accumulator{identity: ctx.Identity}, nil
}

func (a *accumulator) Observe(v any) error {
	event := v.(openaiimages.StreamItem).Event
	if openaiimages.IsCompletedEvent(event) {
		a.completed = true
		a.usage = tokenUsageFromBody(event)
	}
	return nil
}

func (a *accumulator) Finish(common.StreamUsageCompletionStatus) ([]common.UsageEntry, error) {
	if !a.completed {
		return nil, nil
	}
	return usageEntries(a.identity, a.usage)
}

func extractFromResult(v any, c common.MeteringUsageContext) ([]common.UsageEntry, error) {
	return usageEntries(c.Identity, tokenUsageFromBody(v))
}

var OpenAIImagesUsageOptions = common.MeteringUsageOptions{ExtractFromResult: extractFromResult, CreateStreamAccumulator: newAccumulator}
