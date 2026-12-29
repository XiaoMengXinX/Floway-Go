package claudecode

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func FetchUsageProbe(ctx context.Context, token string, f httpx.Fetcher) (*j.Object, error) {
	headers := bearerHeaders(token)
	headers = append(headers, httpx.HeaderLine{Name: "user-agent", Value: UserAgent}, httpx.HeaderLine{Name: "anthropic-beta", Value: oauthBeta}, httpx.HeaderLine{Name: "anthropic-version", Value: anthropicVersion})
	r, err := f(ctx, UsageProbeURL, httpx.FetchInit{Method: "GET", Headers: headers})
	if err != nil {
		return nil, err
	}
	_, raw, err := readResponse(r)
	if err != nil {
		return nil, err
	}
	const prefix = "Claude Code /api/oauth/usage returned "
	if r.Status < 200 || r.Status >= 300 {
		return nil, fmt.Errorf(prefix+"%d: %s", r.Status, snippet(raw))
	}
	var body any
	if raw != "" {
		body, err = zodx.ParseJSON(raw)
		if err != nil {
			return nil, j.WithCause(fmt.Errorf(prefix+"non-JSON body (%d)", r.Status), err)
		}
	}
	if _, ok := body.(*j.Object); !ok {
		return nil, fmt.Errorf(prefix+"a non-object body (%d)", r.Status)
	}
	return j.NewObject(j.M("fetched_at", iso(time.Now())), j.M("body", body)), nil
}

func dateMS(raw string) float64 {
	t, ok := s.ParseDate(raw)
	if !ok {
		return math.NaN()
	}
	return float64(t.UnixMilli())
}

func MergeUsageProbe(state, probe *j.Object) *j.Object {
	fetched := dateMS(text(probe, "fetched_at"))
	if old := object(shared.Account(state), "usageProbeSnapshot"); old != nil && number(old, "fetchedAt") > fetched {
		return state
	}
	return shared.ReplaceSoleAccount(state, func(a *j.Object) *j.Object {
		next := a.ShallowCopy()
		next.Set("usageProbeSnapshot", j.NewObject(j.M("fetchedAt", j.Float(fetched)), j.M("data", probe.Field("body"))))
		return next
	})
}

func PersistUsageProbe(ctx context.Context, id string, probe *j.Object, repo *core.RuntimeRepo) error {
	err := repo.Upstreams.SaveState(ctx, id, func(raw any, _ int64) (any, error) {
		state, err := shared.ReadUpstreamState(raw)
		if err != nil {
			return nil, err
		}
		return MergeUsageProbe(state, probe), nil
	})
	if err != nil {
		return err
	}
	return core.RecordUpstreamMetrics(ctx, repo, id, shared.ProbeMetrics(object(probe, "body")), dateMS(text(probe, "fetched_at")))
}

func RunScheduledTask(ctx context.Context, record *s.UpstreamRecord, task core.ScheduledTask) error {
	state, err := shared.ReadUpstreamState(record.State)
	if err != nil {
		return err
	}
	a := shared.Account(state)
	if a.Field("state") != "active" || a.Field("tokenKind") != "oauth" {
		return nil
	}
	var last *float64
	if probe, ok := a.Object("usageProbeSnapshot"); ok {
		ms := number(probe, "fetchedAt")
		last = &ms
	}
	return core.RunScheduledUsageRefresh(ctx, record, task, last, func(ctx context.Context, f httpx.Fetcher, repo *core.RuntimeRepo) error {
		access, err := EnsureAccessToken(ctx, TokenRequest{UpstreamID: record.ID, Repo: repo, Fetcher: f})
		if err != nil {
			return err
		}
		probe, err := FetchUsageProbe(ctx, text(access.Entry, "token"), f)
		if err != nil {
			return err
		}
		return PersistUsageProbe(ctx, record.ID, probe, repo)
	})
}
