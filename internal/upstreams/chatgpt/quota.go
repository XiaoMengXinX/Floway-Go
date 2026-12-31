package chatgpt

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const UnknownLimit = "unknown"

var windows = []string{"primary", "secondary"}

func ActiveLimitKey(o *j.Object) (string, error) {
	raw := o.Field("active_limit")
	value, ok := raw.(string)
	if !ok {
		if raw != nil && raw != j.Undefined {
			return "", j.TypeErrorf("snapshot.active_limit?.trim is not a function")
		}
		value = ""
	}
	key := j.Trim(value)
	if key == "" || shared.UnsafeKey(key) {
		return UnknownLimit, nil
	}
	return key, nil
}

func HasQuotaReading(o *j.Object) bool {
	for k := range o.All() {
		if k != "observed_at" {
			return true
		}
	}
	return false
}

func restrictionUntil(o *j.Object) any {
	var latest time.Time
	found := false
	for _, window := range windows {
		used, _ := finiteQuotaNumber(o.Field(window + "_used_percent"))
		if used < 100 {
			continue
		}
		reset, ok := s.ParseDate(text(o, window+"_reset_after_at"))
		if !ok || reset.UnixMilli() <= 0 {
			continue
		}
		if !found || reset.After(latest) {
			latest = reset
			found = true
		}
	}
	if !found {
		return j.Undefined
	}
	stamp, err := iso(float64(latest.UnixMilli()))
	if err != nil {
		return j.Undefined
	}
	return stamp
}

func projectQuota(o *j.Object) *j.Object {
	if !o.Has("ratelimited_until") {
		return o
	}
	out := o.ShallowCopy()
	out.Delete("ratelimited_until")
	out.Set("ratelimited_until", restrictionUntil(o))
	return out
}

func iso(ms float64) (string, error) {
	if math.Abs(ms) > 8640000000000000 || math.IsNaN(ms) {
		return "", j.RangeErrorf("Invalid time value")
	}
	t := time.UnixMilli(int64(ms)).UTC()
	y := t.Year()
	if y < 0 || y > 9999 {
		return fmt.Sprintf("%+07d", y) + t.Format("-01-02T15:04:05.000Z"), nil
	}
	return t.Format("2006-01-02T15:04:05.000Z"), nil
}

func quotaNumber(v any) (float64, bool) {
	if str, ok := v.(string); ok && j.Trim(str) != "" {
		v = j.Float(zodx.ToNumber(str))
	}
	return finiteQuotaNumber(v)
}

func finiteQuotaNumber(v any) (float64, bool) {
	if j.IsRawNumber(v) {
		return 0, false
	}
	return j.ReadFinite(v)
}

func putReset(o *j.Object, w string, ms float64) error {
	stamp, err := iso(ms)
	if err == nil {
		o.Set(w+"_reset_after_at", stamp)
	}
	return err
}

func ParseQuotaHeaders(headers p.Headers, now time.Time, limited bool) (*j.Object, error) {
	var readErr error
	header := func(key string) string {
		v, err := headers.GetAll("x-codex-" + strings.ReplaceAll(key, "_", "-"))
		if err != nil && readErr == nil {
			readErr = err
		}
		for i := range v {
			v[i] = strings.Trim(v[i], " \t\r\n")
		}
		return strings.Join(v, ", ")
	}
	out := j.NewObject(j.M("observed_at", now.UTC().Format("2006-01-02T15:04:05.000Z")))
	for _, k := range []string{"active_limit", "plan_type"} {
		if v := j.Trim(header(k)); v != "" {
			out.Set(k, v)
		}
	}
	for _, w := range windows {
		for _, k := range []string{w + "_used_percent", w + "_window_minutes"} {
			if n, ok := quotaNumber(header(k)); ok {
				out.Set(k, j.Float(n))
			}
		}
		absolute := j.Trim(header(w + "_reset_at"))
		var ms float64
		if n, ok := quotaNumber(absolute); ok {
			ms = n * 1000
			if math.IsInf(ms, 0) || math.IsNaN(ms) {
				ms = 0
			}
		} else if t, ok := s.ParseDate(absolute); ok {
			ms = float64(t.UnixMilli())
		}
		if ms <= 0 {
			if n, ok := quotaNumber(header(w + "_reset_after_seconds")); ok && n > 0 {
				ms = float64(now.UnixMilli()) + 1000*n
			}
		}
		if ms > 0 {
			if err := putReset(out, w, ms); err != nil {
				return nil, err
			}
		}
	}
	switch strings.ToLower(header("credits_has_credits")) {
	case "true":
		out.Set("credits_has_credits", true)
	case "false":
		out.Set("credits_has_credits", false)
	}
	if n, ok := quotaNumber(header("credits_balance")); ok {
		out.Set("credits_balance", j.Float(n))
	}
	if limited {
		out.Set("ratelimited_until", restrictionUntil(out))
	}
	return out, readErr
}

func resetAtFromUnixSeconds(o *j.Object, w string, v any) error {
	if sec, ok := finiteQuotaNumber(v); ok && sec > 0 {
		return putReset(o, w, sec*1000)
	}
	return nil
}

func ParseQuotaEvent(event *j.Object, now time.Time) (*j.Object, error) {
	if event.Field("type") != "codex.rate_limits" {
		return nil, nil
	}
	out := j.NewObject(j.M("observed_at", now.UTC().Format("2006-01-02T15:04:05.000Z")))
	for _, k := range []string{"metered_limit_name", "limit_name"} {
		if v := j.Trim(text(event, k)); v != "" {
			out.Set("active_limit", strings.ReplaceAll(cases.Lower(language.Und).String(v), "-", "_"))
			break
		}
	}
	if v := j.Trim(text(event, "plan_type")); v != "" {
		out.Set("plan_type", v)
	}
	for _, w := range windows {
		item := object(object(event, "rate_limits"), w)
		used, ok := finiteQuotaNumber(item.Field("used_percent"))
		if !ok {
			continue
		}
		out.Set(w+"_used_percent", j.Float(used))
		if n, ok := finiteQuotaNumber(item.Field("window_minutes")); ok {
			out.Set(w+"_window_minutes", j.Float(n))
		}
		if err := resetAtFromUnixSeconds(out, w, item.Field("reset_at")); err != nil {
			return nil, err
		}
	}
	credits := object(event, "credits")
	if v, ok := credits.Bool("has_credits"); ok {
		out.Set("credits_has_credits", v)
	}
	if n, ok := quotaNumber(credits.Field("balance")); ok {
		out.Set("credits_balance", j.Float(n))
	}
	if !HasQuotaReading(out) {
		return nil, nil
	}
	return out, nil
}

func (a AccountRef) GetQuota(ctx context.Context) (*j.Object, error) {
	account, err := a.load(ctx, false)
	if err != nil {
		return nil, err
	}
	buckets := object(account, "quotaSnapshot")
	if buckets.Len() == 0 {
		return nil, nil
	}
	out := j.NewObject()
	for k, v := range buckets.All() {
		out.Set(k, projectQuota(object(v.(*j.Object), "data")))
	}
	return out, nil
}

func (a AccountRef) PutQuota(ctx context.Context, snapshot *j.Object, metricLimit *string) error {
	key, err := ActiveLimitKey(snapshot)
	if err != nil {
		return err
	}
	at, ok := s.ParseDate(text(snapshot, "observed_at"))
	ms := float64(at.UnixMilli())
	if !ok {
		ms = math.NaN()
	}
	err = a.mutate(ctx, errors.New("putChatGPTQuota: "+a.missing()), func(account *j.Object) *j.Object {
		buckets := object(account, "quotaSnapshot").ShallowCopy()
		buckets.Set(key, j.NewObject(j.M("fetchedAt", j.Float(ms)), j.M("data", snapshot)))
		return j.NewObject(j.M("quotaSnapshot", buckets))
	})
	if err != nil {
		return err
	}
	return core.RecordUpstreamMetrics(ctx, a.Repo, a.UpstreamID, shared.Metrics(snapshot, metricLimit), ms)
}

func (a AccountRef) ClearQuota(ctx context.Context) error {
	return a.mutate(ctx, errors.New("clearChatGPTQuota: "+a.missing()), func(account *j.Object) *j.Object {
		if account.Field("quotaSnapshot") == nil {
			return nil
		}
		return j.NewObject(j.M("quotaSnapshot", nil))
	})
}
