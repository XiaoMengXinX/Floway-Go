package chatgpt

import (
	"context"
	"fmt"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func responseObject(v any) (*j.Object, error) {
	o, ok := v.(*j.Object)
	if !ok {
		return nil, j.TypeErrorf("ChatGPT usage response must contain an object")
	}
	return o, nil
}

func finiteNumber(v any) (float64, error) {
	n, ok := j.ReadFinite(v)
	if !ok {
		return 0, j.TypeErrorf("ChatGPT usage response must contain a finite number")
	}
	return n, nil
}

func usageWindows(out *j.Object, raw any) error {
	if first(raw) == nil {
		return nil
	}
	limit, err := responseObject(raw)
	if err != nil {
		return err
	}
	for _, w := range windows {
		v := first(limit.Field(w + "_window"))
		if v == nil {
			continue
		}
		window, err := responseObject(v)
		if err != nil {
			return err
		}
		used, err := finiteNumber(window.Field("used_percent"))
		if err != nil {
			return err
		}
		length, err := finiteNumber(window.Field("limit_window_seconds"))
		if err != nil {
			return err
		}
		reset, err := finiteNumber(window.Field("reset_at"))
		if err != nil {
			return err
		}
		out.Set(w+"_used_percent", j.Float(used))
		out.Set(w+"_window_minutes", j.Float(length/60))
		if err := putReset(out, w, reset*1000); err != nil {
			return err
		}
	}
	return nil
}

func ParseUsage(v any, now time.Time) ([]*j.Object, error) {
	o, err := responseObject(v)
	if err != nil {
		return nil, err
	}
	if _, ok := o.String("plan_type"); !ok && o.Field("plan_type") != j.Undefined {
		return nil, j.TypeErrorf("ChatGPT usage plan_type must be a string")
	}
	stamp := now.UTC().Format("2006-01-02T15:04:05.000Z")
	snapshot := func(limit string) *j.Object {
		return j.NewObject(j.M("observed_at", stamp), j.M("active_limit", limit), j.M("plan_type", o.Field("plan_type")))
	}
	base := snapshot("codex")
	if err := usageWindows(base, o.Field("rate_limit")); err != nil {
		return nil, err
	}
	if v := first(o.Field("credits")); v != nil {
		credits, err := responseObject(v)
		if err != nil {
			return nil, err
		}
		if raw := credits.Field("has_credits"); raw != j.Undefined {
			if _, ok := raw.(bool); !ok {
				return nil, j.TypeErrorf("ChatGPT usage has_credits must be a boolean")
			}
			base.Set("credits_has_credits", raw)
		}
		if raw := first(credits.Field("balance")); raw != nil {
			if str, ok := raw.(string); ok && j.Trim(str) != "" {
				raw = j.Float(zodx.ToNumber(str))
			}
			n, err := finiteNumber(raw)
			if err != nil {
				return nil, err
			}
			base.Set("credits_balance", j.Float(n))
		}
	}
	list := []*j.Object{base}
	if v := first(o.Field("additional_rate_limits")); v != nil {
		additional, ok := v.(*j.Array)
		if !ok {
			return nil, j.TypeErrorf("ChatGPT additional_rate_limits must be an array")
		}
		for _, v := range additional.All() {
			item, err := responseObject(v)
			if err != nil {
				return nil, err
			}
			name, err := shared.RequireString(item.Field("metered_feature"), "ChatGPT metered_feature")
			if err != nil {
				return nil, err
			}
			next := snapshot(name)
			if err := usageWindows(next, item.Field("rate_limit")); err != nil {
				return nil, err
			}
			list = append(list, next)
		}
	}
	return list, nil
}

func RunScheduledTask(ctx context.Context, r *s.UpstreamRecord, task core.ScheduledTask) error {
	state, err := shared.ReadState(r.State)
	if err != nil {
		return err
	}
	account := shared.Account(state)
	if account.Field("state") != "active" {
		return nil
	}
	var oldest *float64
	for _, v := range object(account, "quotaSnapshot").All() {
		ms, _ := j.ReadFinite(v.(*j.Object).Field("fetchedAt"))
		if oldest == nil || ms < *oldest {
			oldest = &ms
		}
	}
	return core.RunScheduledUsageRefresh(ctx, r, task, oldest, func(ctx context.Context, f httpx.Fetcher, repo *core.RuntimeRepo) error {
		if err := AssertRecord(r); err != nil {
			return err
		}
		identity := shared.Account(r.Config.(*j.Object))
		a := AccountRef{repo, r.ID, identity.Field("chatgptAccountId")}
		token, err := a.serviceToken(ctx, f, false)
		if err != nil {
			return err
		}
		r, err := f(ctx, BackendBase+UsagePath, httpx.FetchInit{Method: "GET", Headers: headersFor(text(token, "token"), a.AccountID)})
		if err != nil {
			return err
		}
		data, err := readBytes(r)
		if err != nil {
			return err
		}
		raw := decodeText(data)
		if r.Status < 200 || r.Status >= 300 {
			head, _ := j.CutUTF16(raw, 256)
			return fmt.Errorf("ChatGPT usage returned %d: %s", r.Status, head)
		}
		v, err := zodx.ParseJSON(raw)
		if err != nil {
			return err
		}
		snapshots, err := ParseUsage(v, time.Now())
		if err != nil {
			return err
		}
		for _, snapshot := range snapshots {
			if err := a.PutQuota(ctx, snapshot, nil); err != nil {
				return err
			}
		}
		return nil
	})
}
