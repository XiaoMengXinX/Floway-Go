package geminigeneratecontent

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	"strings"

	cc "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	g "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
)

var detailKeys = map[string]bool{"promptTokensDetails": true, "cacheTokensDetails": true, "candidatesTokensDetails": true, "toolUsePromptTokensDetails": true}

func num(o object, k string) float64 { v, _ := j.ReadFinite(o.Field(k)); return v }
func sumDetails(left, right *j.Array) (any, error) {
	if left == nil && right == nil {
		return j.Undefined, nil
	}
	byName := map[any]object{}
	details, other := j.NewArray(), j.NewArray()
	for _, a := range []*j.Array{left, right} {
		for _, v := range a.All() {
			d := as(v)
			if v == nil {
				return nil, j.TypeErrorf("Cannot read properties of null (reading 'modality')")
			}
			name := d.Field("modality")
			if name == j.Undefined {
				members, _ := jsvalue.OwnProperties(v)
				other.Append(members.ShallowCopy())
				continue
			}
			entry := byName[name]
			if entry == nil {
				entry = j.NewObject(j.M("modality", name))
				byName[name] = entry
				details.Append(entry)
			}
			if n, ok := j.ReadFinite(d.Field("tokenCount")); ok {
				entry.Set("tokenCount", j.Float(num(entry, "tokenCount")+n))
			}
		}
	}
	details.Append(other.Items()...)
	return details, nil
}
func sumUsage(left, right object) (object, error) {
	if left == nil {
		return right, nil
	}
	if right == nil {
		return left, nil
	}
	out := left.ShallowCopy()
	out.Assign(right)
	for _, k := range out.Keys() {
		if detailKeys[k] {
			details, err := sumDetails(arr(left, k), arr(right, k))
			if err != nil {
				return nil, err
			}
			out.Set(k, details)
			continue
		}
		a, ok := j.ReadFinite(left.Field(k))
		b, bok := j.ReadFinite(right.Field(k))
		if ok || bok {
			out.Set(k, j.Float(a+b))
		} else if !has(right, k) {
			out.Set(k, left.Field(k))
		}
	}
	return out, nil
}
func sumImageTokens(u object) (float64, error) {
	details, ok := u.Array("candidatesTokensDetails")
	if !ok && has(u, "candidatesTokensDetails") && !j.IsText(u.Field("candidatesTokensDetails")) {
		return 0, j.TypeErrorf("details is not iterable")
	}
	var total float64
	for _, v := range details.All() {
		d := as(v)
		if v == nil {
			return 0, j.TypeErrorf("Cannot read properties of null (reading 'tokenCount')")
		}
		modality, ok := d.String("modality")
		if !ok && has(d, "modality") && d.Field("modality") != nil {
			return 0, j.TypeErrorf("entry.modality?.toUpperCase is not a function")
		}
		if strings.ToUpper(modality) == "IMAGE" {
			total += max(0, num(d, "tokenCount"))
		}
	}
	return total, nil
}
func billableUsage(u object) (object, error) {
	input, ok := j.ReadFinite(u.Field("promptTokenCount"))
	output, hasOut := j.ReadFinite(u.Field("candidatesTokenCount"))
	if !ok && !hasOut {
		return nil, nil
	}
	split, err := wire.SplitInclusiveInputTokens(j.Float(input+num(u, "toolUsePromptTokenCount")), j.Float(num(u, "cachedContentTokenCount")), j.Undefined)
	if err != nil {
		return nil, err
	}
	images, err := sumImageTokens(u)
	if err != nil {
		return nil, err
	}
	images = min(images, output)
	b := j.NewObject(j.M("input", j.Float(split.Input)), j.M("cacheRead", j.Int(split.CacheRead)), j.M("cacheWrite", j.Int(0)), j.M("cacheWrite1h", j.Int(0)), j.M("output", j.Float(output-images+num(u, "thoughtsTokenCount"))))
	if images > 0 {
		b.Set("outputImage", j.Float(images))
	}
	if tier, ok := pricing.BillableServiceTier(str(u, "serviceTier")); ok {
		b.Set("tier", tier)
	}
	return b, nil
}

type usageAccumulator struct {
	ctx  c.MeteringStreamUsageContext
	last object
}

func (a *usageAccumulator) Observe(v any) error {
	e := as(v)
	if g.IsErrorEvent(e) || !has(e, "usageMetadata") {
		return nil
	}
	raw := e.Field("usageMetadata")
	if raw == nil {
		return j.TypeErrorf("Cannot read properties of null (reading 'promptTokenCount')")
	}
	b, err := billableUsage(as(raw))
	if b != nil {
		a.last = b
	}
	return err
}
func (a *usageAccumulator) Finish(s c.StreamUsageCompletionStatus) ([]c.UsageEntry, error) {
	if a.last != nil {
		entry, err := c.UsageEntryFromTokenUsage(a.ctx.Identity, shared.TokenUsageFromBillableUsage(a.last))
		return []c.UsageEntry{entry}, err
	}
	if s.CompletedNormally {
		return []c.UsageEntry{c.RequestOnlyUsageEntry(a.ctx.Identity)}, nil
	}
	return nil, nil
}
func newUsage(ctx c.MeteringStreamUsageContext) (c.StreamUsageAccumulator, error) {
	return &usageAccumulator{ctx: ctx}, nil
}

var UsageOptions = c.MeteringUsageOptions{CreateStreamAccumulator: newUsage}

type tracker struct {
	terminal   bool
	completion g.CandidateCompletion
}

func newTracker() cc.StreamCompletenessTracker[object] { return &tracker{} }
func (t *tracker) Observe(e object) {
	if g.IsTerminalEvent(e) {
		t.terminal = true
		return
	}
	if err := t.completion.Observe(e); err != nil {
		panic(err)
	}
}
func (t *tracker) IsComplete() bool { return t.terminal || t.completion.IsComplete() }
