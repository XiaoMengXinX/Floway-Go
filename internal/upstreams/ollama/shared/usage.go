package shared

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// A reader retains the first error in wire validation order.
type reader struct{ err error }

func (r *reader) object(v any, path string) *j.Object {
	o, ok := v.(*j.Object)
	if !ok && r.err == nil {
		r.err = j.TypeErrorf("Ollama %s must be an object", path)
	}
	return o
}

func (r *reader) number(v any, path string) j.Number {
	n, ok := j.ReadFinite(v)
	if (!ok || j.IsRawNumber(v)) && r.err == nil {
		r.err = j.TypeErrorf("Ollama %s must be a finite number", path)
	}
	return j.Float(n)
}

func (r *reader) text(v any, path string) string {
	s, _ := v.(string)
	if s == "" && r.err == nil {
		r.err = j.TypeErrorf("Ollama %s must be a nonempty string", path)
	}
	return s
}

func (r *reader) timestamp(v any, path string) string {
	s := r.text(v, path)
	if r.err == nil {
		if _, ok := shared.ParseDate(s); !ok {
			r.err = j.TypeErrorf("Ollama %s must be a timestamp", path)
		}
	}
	return s
}

func (r *reader) window(v any, path string) *j.Object {
	w := r.object(v, path)
	n := r.number(w.Field("remaining_percent"), path+".remaining_percent")
	if r.err == nil && (n.Float64() < 0 || n.Float64() > 100) {
		r.err = j.RangeErrorf("Ollama %s.remaining_percent must be between 0 and 100", path)
	}
	return j.NewObject(j.M("remainingPercent", n), j.M("resetsAt", r.timestamp(w.Field("resets_at"), path+".resets_at")))
}

func ReadAccountUsage(v any) (*j.Object, error) {
	var r reader
	account := r.object(v, "account usage")
	balance := r.object(account.Field("balance"), "balance")
	included := r.object(balance.Field("included"), "balance.included")
	if r.err != nil {
		return nil, r.err
	}
	credits := included.Has("balance_usd")
	if credits == (included.Has("session") || included.Has("weekly")) {
		return nil, j.TypeErrorf("Ollama balance.included must describe either credits or legacy limits")
	}
	var limits *j.Object
	if credits {
		period := r.object(included.Field("period"), "balance.included.period")
		limits = j.NewObject(j.M("kind", "credits"),
			j.M("balanceUsd", r.number(included.Field("balance_usd"), "balance.included.balance_usd")),
			j.M("allowanceUsd", r.number(included.Field("allowance_usd"), "balance.included.allowance_usd")),
			j.M("from", r.timestamp(period.Field("from"), "balance.included.period.from")),
			j.M("until", r.timestamp(period.Field("until"), "balance.included.period.until")))
	} else {
		limits = j.NewObject(j.M("kind", "legacy"),
			j.M("session", r.window(included.Field("session"), "balance.included.session")),
			j.M("weekly", r.window(included.Field("weekly"), "balance.included.weekly")))
	}
	purchased := r.object(balance.Field("purchased"), "balance.purchased")
	usage := r.object(account.Field("usage"), "usage")
	totals := r.object(usage.Field("totals"), "usage.totals")
	count := r.number(totals.Field("request_count"), "usage.totals.request_count")
	if r.err != nil {
		return nil, r.err
	}
	if n, ok := count.SafeInteger(); !ok || n < 0 {
		return nil, j.RangeErrorf("Ollama usage.totals.request_count must be a nonnegative integer")
	}
	amount := r.number(purchased.Field("balance_usd"), "balance.purchased.balance_usd")
	activity := j.NewObject(j.M("range", r.text(usage.Field("range"), "usage.range")),
		j.M("scope", r.text(usage.Field("scope"), "usage.scope")),
		j.M("from", r.timestamp(usage.Field("from"), "usage.from")),
		j.M("until", r.timestamp(usage.Field("until"), "usage.until")), j.M("usageUsd", nil))
	if raw := totals.Field("usage_usd"); raw != j.Undefined {
		activity.Set("usageUsd", r.number(raw, "usage.totals.usage_usd"))
	}
	if r.err != nil {
		return nil, r.err
	}
	return j.NewObject(j.M("included", limits), j.M("purchasedBalanceUsd", amount), j.M("activity", activity)), nil
}
