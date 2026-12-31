package openairesponses

import (
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	api "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

func sumTokenDetails(left, right any) *j.Object {
	out := j.NewObject()
	leftMembers, _ := jsvalue.OwnProperties(left)
	rightMembers, _ := jsvalue.OwnProperties(right)
	seen := map[string]bool{}
	add := func(k string, x, y any) {
		seen[k] = true
		xn, xok := j.ReadFinite(x)
		yn, yok := j.ReadFinite(y)
		if xok || yok {
			out.Set(k, j.Float(xn+yn))
			return
		}
		lx, _ := x.(*j.Object)
		ry, _ := y.(*j.Object)
		if lx != nil || ry != nil {
			out.Set(k, sumTokenDetails(lx, ry))
		}
	}
	for k, x := range leftMembers.All() {
		add(k, x, rightMembers.Field(k))
	}
	for k, y := range rightMembers.All() {
		if !seen[k] {
			add(k, leftMembers.Field(k), y)
		}
	}
	return out
}
func usageCount(v any, path string) (int64, error) {
	return j.RequireNonNegativeSafeInteger(v, "OpenAI Responses usage."+path)
}
func sumCounts(a, b *j.Object, k, prefix string) (j.Number, error) {
	var sum float64
	for _, o := range []*j.Object{a, b} {
		v := o.Field(k)
		if prefix != "" && nullish(v) {
			continue
		}
		n, err := usageCount(v, prefix+k)
		if err != nil {
			return j.Number{}, err
		}
		sum += float64(n)
	}
	return j.Float(sum), nil
}
func SumUsage(a, b *j.Object) (*j.Object, error) {
	if a == nil {
		return b, nil
	}
	if b == nil {
		return a, nil
	}
	var total any = j.Undefined
	var sum float64
	for _, o := range []*j.Object{a, b} {
		if v := o.Field("total_tokens"); !nullish(v) {
			n, err := usageCount(v, "total_tokens")
			if err != nil {
				return nil, err
			}
			sum += float64(n)
		}
	}
	if !nullish(a.Field("total_tokens")) && !nullish(b.Field("total_tokens")) {
		total = j.Float(sum)
	}
	out := j.NewObject()
	for _, k := range []string{"input_tokens", "output_tokens"} {
		n, e := sumCounts(a, b, k, "")
		if e != nil {
			return nil, e
		}
		out.Set(k, n)
	}
	out.Set("total_tokens", total)
	for _, pair := range [][2]string{{"input_tokens_details", "cached_tokens"}, {"output_tokens_details", "reasoning_tokens"}} {
		k, key := pair[0], pair[1]
		x, y := a.Field(k), b.Field(k)
		if nullish(x) && nullish(y) {
			continue
		}
		d := sumTokenDetails(x, y)
		n, e := sumCounts(hObj(x), hObj(y), key, k+".")
		if e != nil {
			return nil, e
		}
		d.Set(key, n)
		out.Set(k, d)
	}
	return out, nil
}
func billableUsage(result *j.Object) (*j.Object, error) {
	rawUsage := result.Field("usage")
	if !jsvalue.Truthy(rawUsage) {
		return nil, nil
	}
	u := hObj(rawUsage)
	if u == nil {
		u = j.NewObject()
	}
	d := obj(u, "input_tokens_details")
	input, err := usageCount(u.Field("input_tokens"), "input_tokens")
	if err != nil {
		return nil, err
	}
	output, err := usageCount(u.Field("output_tokens"), "output_tokens")
	if err != nil {
		return nil, err
	}
	for _, k := range []string{"cached_tokens", "cache_write_tokens"} {
		if v := d.Field(k); v != j.Undefined {
			if _, err := usageCount(v, "input_tokens_details."+k); err != nil {
				return nil, err
			}
		}
	}
	split, err := protocol.SplitInclusiveInputTokens(j.Int(input), d.Field("cached_tokens"), d.Field("cache_write_tokens"))
	if err != nil {
		return nil, err
	}
	out := j.NewObject(j.M("input", j.Float(split.Input)), j.M("cacheRead", j.Int(split.CacheRead)), j.M("cacheWrite", j.Int(split.CacheWrite)), j.M("cacheWrite1h", j.Int(0)), j.M("output", j.Int(output)))
	if tier := result.Field("service_tier"); !nullish(tier) {
		name, ok := tier.(string)
		if !ok {
			return nil, j.TypeErrorf("tier.trim is not a function")
		}
		if name, ok := pricing.BillableServiceTier(name); ok {
			out.Set("tier", name)
		}
	}
	return out, nil
}
func billableEvent(e *j.Object) (*j.Object, error) { return billableUsage(obj(e, "response")) }

type usageAccumulator struct {
	ctx  c.MeteringStreamUsageContext
	last *j.Object
}

func newUsageAccumulator(ctx c.MeteringStreamUsageContext) (c.StreamUsageAccumulator, error) {
	return &usageAccumulator{ctx: ctx}, nil
}

var usageOptions = c.MeteringUsageOptions{CreateStreamAccumulator: newUsageAccumulator}

func (a *usageAccumulator) Observe(event any) error {
	u, err := billableEvent(event.(*j.Object))
	if u != nil {
		a.last = u
	}
	return err
}
func (a *usageAccumulator) Finish(status c.StreamUsageCompletionStatus) ([]c.UsageEntry, error) {
	if a.last != nil {
		entry, err := c.UsageEntryFromTokenUsage(a.ctx.Identity, shared.TokenUsageFromBillableUsage(a.last))
		if err != nil {
			return nil, err
		}
		return []c.UsageEntry{entry}, nil
	}
	if status.CompletedNormally {
		return []c.UsageEntry{c.RequestOnlyUsageEntry(a.ctx.Identity)}, nil
	}
	return nil, nil
}

type completenessTracker struct{ complete bool }

func newTracker() chat.StreamCompletenessTracker[*j.Object] { return &completenessTracker{} }
func (t *completenessTracker) Observe(e *j.Object) {
	t.complete = t.complete || api.IsTerminalEvent(e) || api.IsErrorEvent(e)
}
func (t *completenessTracker) IsComplete() bool { return t.complete }
func normalizeUsage(u *j.Object, exclusive bool, identity, reasoningAccounting string) (*j.Object, error) {
	d := obj(u, "input_tokens_details")
	if v := d.Field("cache_creation_input_tokens"); v != j.Undefined {
		d = without(d, "cache_creation_input_tokens")
		_, ok := j.ReadFinite(d.Field("cache_write_tokens"))
		if _, finite := j.ReadFinite(v); finite && !ok {
			if n, raw := v.(j.Number); raw && n.IsRaw() {
				d.Set("cache_write_tokens", j.Float(n.Float64()))
			} else {
				d.Set("cache_write_tokens", v)
			}
		}
		u = with(u, "input_tokens_details", d)
	}
	input, iok := j.ReadFinite(u.Field("input_tokens"))
	output, ook := j.ReadFinite(u.Field("output_tokens"))
	read, _ := j.ReadFinite(d.Field("cached_tokens"))
	write, _ := j.ReadFinite(d.Field("cache_write_tokens"))
	if iok && ook && (read != 0 || write != 0) {
		counts := shared.TokenTotals{InputTokens: input, OutputTokens: output, CacheRead: read, CacheWrite: write}
		if total, ok := j.ReadFinite(u.Field("total_tokens")); ok {
			counts.TotalTokens = &total
		}
		fold, err := shared.FoldsExclusiveCacheTokens(exclusive, counts, identity)
		if err != nil {
			return nil, err
		}
		if fold {
			u = with(u, "input_tokens", j.Float(input+read+write))
		}
	}
	return chat.FoldReasoningUsage(u, "input_tokens", "output_tokens", "output_tokens_details", reasoningAccounting, identity)
}
func rewriteUsage(e *j.Object, exclusive bool, identity, reasoningAccounting string) (*j.Object, error) {
	if !e.Has("response") {
		return e, nil
	}
	raw, err := jsProperty(e.Field("response"), "usage")
	if err != nil {
		return nil, err
	}
	if nullish(raw) {
		return e, nil
	}
	u, ok := raw.(*j.Object)
	if !ok || u == nil {
		return e, nil
	}
	n, err := normalizeUsage(u, exclusive, identity, reasoningAccounting)
	if err != nil {
		return nil, err
	}
	if n == u {
		return e, nil
	}
	r := obj(e, "response")
	return with(e, "response", with(r, "usage", n)), nil
}
