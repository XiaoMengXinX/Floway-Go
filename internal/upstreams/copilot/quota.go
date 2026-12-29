package copilot

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/copilot/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const quotaPrefix = "x-quota-snapshot-"

func unsafeQuotaID(id string) bool {
	return id == "" || id == "__proto__" || id == "constructor" || id == "prototype"
}

func resetInstant(raw any) (any, error) {
	if raw == nil || raw == j.Undefined {
		return nil, nil
	}
	v, ok := raw.(string)
	if !ok {
		return nil, j.TypeErrorf("raw.trim is not a function")
	}
	if _, ok := s.ParseDate(v); !ok || j.Trim(v) == "" {
		return nil, nil
	}
	return v, nil
}

func quotaDetail(e, over, percent, remaining float64, permitted, unlimited bool) (*j.Object, error) {
	u, err := shared.ResolveQuotaUnlimited(e, unlimited)
	if err != nil {
		return nil, err
	}
	return j.NewObject(j.M("entitlement", j.Float(e)), j.M("overage_count", j.Float(over)), j.M("overage_permitted", permitted), j.M("percent_remaining", j.Float(percent)), j.M("quota_remaining", j.Float(remaining)), j.M("unlimited", u)), nil
}

func queryValue(q *j.Object, key string) (string, bool) {
	if values, ok := q.Array(key); ok {
		return values.At(0).(string), true
	}
	return q.String(key)
}

func parseNumber(q *j.Object, k string) (float64, bool) {
	value, ok := queryValue(q, k)
	if !ok {
		return 0, false
	}
	return j.ReadFinite(j.Float(zodx.ToNumber(value)))
}

func parseQuotaDetail(q *j.Object) (*j.Object, error) {
	e, a := parseNumber(q, "ent")
	over, b := parseNumber(q, "ov")
	percent, c := parseNumber(q, "rem")
	remaining, d := parseNumber(q, "totRem")
	if !(a && b && c && d) {
		return nil, nil
	}
	permitted, _ := queryValue(q, "ovPerm")
	return quotaDetail(e, over, percent, remaining, permitted == "true", false)
}

func iso(now time.Time) string { return now.UTC().Format("2006-01-02T15:04:05.000Z") }
func quotaSnapshot(now time.Time, reset any, quotas *j.Object) *j.Object {
	if quotas.Len() == 0 {
		return nil
	}
	return j.NewObject(j.M("observed_at", iso(now)), j.M("reset_at", reset), j.M("quotas", quotas))
}

func ParseQuotaHeaders(headers p.Headers, now time.Time) (*j.Object, error) {
	quotas := j.NewObject()
	var reset any
	for _, h := range headers {
		id, ok := strings.CutPrefix(strings.ToLower(h.Name), quotaPrefix)
		if !ok || unsafeQuotaID(id) {
			continue
		}
		q := zodx.QueryValues(strings.TrimPrefix(h.Reveal(), "?"))
		detail, err := parseQuotaDetail(q)
		if err != nil {
			return nil, err
		}
		if detail == nil {
			continue
		}
		quotas.Set(id, detail)
		if reset == nil {
			rst, _ := queryValue(q, "rst")
			reset, _ = resetInstant(rst)
		}
	}
	return quotaSnapshot(now, reset, quotas), nil
}

type quotaEntry struct {
	id    string
	value any
}

func quotaEntries(v any) []quotaEntry {
	switch v := v.(type) {
	case *j.Object:
		if v == nil {
			return nil
		}
		var out []quotaEntry
		for id, value := range v.All() {
			out = append(out, quotaEntry{id, value})
		}
		return out
	case *j.Array:
		if v == nil {
			return nil
		}
		out := make([]quotaEntry, 0, v.Len())
		for i, value := range v.All() {
			out = append(out, quotaEntry{strconv.Itoa(i), value})
		}
		return out
	default:
		return nil
	}
}

func projectQuotaDetail(v any) (*j.Object, error) {
	if v == nil {
		return nil, j.TypeErrorf("Cannot read properties of null (reading 'entitlement')")
	}
	if v == j.Undefined {
		return nil, j.TypeErrorf("Cannot read properties of undefined (reading 'entitlement')")
	}
	o := obj(v)
	e, ok := j.ReadFinite(o.Field("entitlement"))
	r, has := j.ReadFinite(o.Field("quota_remaining"))
	if !ok || !has {
		return nil, nil
	}
	percent, ok := j.ReadFinite(o.Field("percent_remaining"))
	if !ok && e > 0 {
		percent = r / e * 100
	}
	over, _ := j.ReadFinite(o.Field("overage_count"))
	return quotaDetail(e, over, percent, r, o.Field("overage_permitted") == true, o.Field("unlimited") == true)
}

func ProjectUsageResponse(body any, now time.Time) (*j.Object, error) {
	if body == nil {
		return nil, j.TypeErrorf("Cannot read properties of null (reading 'quota_snapshots')")
	}
	if body == j.Undefined {
		return nil, j.TypeErrorf("Cannot read properties of undefined (reading 'quota_snapshots')")
	}
	o := obj(body)
	quotas := j.NewObject()
	for _, entry := range quotaEntries(o.Field("quota_snapshots")) {
		if unsafeQuotaID(entry.id) {
			continue
		}
		detail, err := projectQuotaDetail(entry.value)
		if err != nil {
			return nil, err
		}
		if detail != nil {
			quotas.Set(entry.id, detail)
		}
	}
	if quotas.Len() == 0 {
		return nil, nil
	}
	reset, err := resetInstant(o.Field("quota_reset_date_utc"))
	if err != nil {
		return nil, err
	}
	return quotaSnapshot(now, reset, quotas), nil
}

func ProjectSeat(body any, now time.Time) (*j.Object, error) {
	o, err := common.ReadableObject(body, "copilot_plan")
	if err != nil {
		return nil, err
	}
	field := func(k string) any {
		if s := text(o, k); s != "" {
			return s
		}
		return nil
	}
	plan, sku := field("copilot_plan"), field("access_type_sku")
	if plan == nil && sku == nil {
		return nil, nil
	}
	return j.NewObject(j.M("observed_at", iso(now)), j.M("plan", plan), j.M("sku", sku)), nil
}

func putSnapshot(ctx context.Context, id, key string, data *j.Object, ms int64, repo *core.RuntimeRepo) error {
	return repo.Upstreams.SaveState(ctx, id, func(raw any, _ int64) (any, error) {
		state, err := ReadUpstreamState(raw)
		if err != nil {
			return nil, err
		}
		state.Set(key, j.NewObject(j.M("fetchedAt", j.Int(ms)), j.M("data", data)))
		return state, nil
	})
}

func PutSeat(ctx context.Context, id string, seat *j.Object, repo *core.RuntimeRepo) error {
	return putSnapshot(ctx, id, "seat", seat, time.Now().UnixMilli(), repo)
}

func PutQuota(ctx context.Context, id string, snapshot *j.Object, repo *core.RuntimeRepo) error {
	metrics, err := shared.Metrics(snapshot)
	if err != nil {
		return err
	}
	at, _ := s.ParseDate(text(snapshot, "observed_at"))
	ms := at.UnixMilli()
	if err := putSnapshot(ctx, id, "quotaSnapshot", snapshot, ms, repo); err != nil {
		return err
	}
	return core.RecordUpstreamMetrics(ctx, repo, id, metrics, float64(ms))
}

func RunScheduledTask(ctx context.Context, record *s.UpstreamRecord, task core.ScheduledTask) error {
	state, err := ReadUpstreamState(record.State)
	if err != nil {
		return err
	}
	var last *float64
	if q := child(state, "quotaSnapshot"); q != nil {
		ms := number(q, "fetchedAt")
		last = &ms
	}
	return core.RunScheduledUsageRefresh(ctx, record, task, last, func(ctx context.Context, fetch httpx.Fetcher, repo *core.RuntimeRepo) error {
		r, err := AssertUpstreamRecord(record)
		if err != nil {
			return err
		}
		cfg := obj(r.Config)
		res, err := FetchUsage(ctx, text(cfg, "githubHost"), text(cfg, "githubToken"), fetch)
		if err != nil {
			return err
		}
		raw, err := ReadResponseText(res)
		if err != nil {
			return err
		}
		if !success(res) {
			snippet, _ := j.CutUTF16(raw, 256)
			return fmt.Errorf("Copilot usage returned %d: %s", res.Status, snippet)
		}
		data, err := zodx.ParseJSON(raw)
		if err != nil {
			return err
		}
		now := time.Now()
		q, err := ProjectUsageResponse(data, now)
		if err != nil {
			return err
		}
		if q != nil {
			if err := PutQuota(ctx, r.ID, q, repo); err != nil {
				return err
			}
		}
		seat, err := ProjectSeat(data, now)
		if err != nil {
			return err
		}
		if seat != nil {
			return PutSeat(ctx, r.ID, seat, repo)
		}
		return nil
	})
}
