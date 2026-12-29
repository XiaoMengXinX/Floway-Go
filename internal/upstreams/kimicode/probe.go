package kimicode

import (
	"context"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/kimicode/shared"
)

const (
	usageIntervalMS   = 60000
	accountIntervalMS = 86400000
)

func due(state *j.Object, key string, now, interval float64) bool {
	p, _ := state.Object(key)
	at, _ := p.Number("attemptedAt")
	return p == nil || now-at.Float64() >= interval
}

func IsUsageProbeDue(state *j.Object, now float64) bool {
	return due(state, "usageProbe", now, usageIntervalMS)
}

func IsAccountProbeDue(state *j.Object, now float64) bool {
	return due(state, "accountProbe", now, accountIntervalMS)
}

func sameConfig(row *core.VersionedUpstream, c *j.Object) (bool, error) {
	record, err := AssertRecord(&row.UpstreamRecord)
	if err != nil {
		return false, err
	}
	saved := record.Config.(*j.Object)
	return saved.Field("region") == c.Field("region") && saved.Field("apiKey") == c.Field("apiKey"), nil
}

func persistProbe(ctx context.Context, repo *core.RuntimeRepo, id, key string, version, at int64, obs *j.Object, failure error) (bool, error) {
	accepted := false
	err := repo.Upstreams.SaveState(ctx, id, func(raw any, current int64) (any, error) {
		accepted = false
		if current != version {
			return raw, nil
		}
		state, err := shared.ReadUpstreamState(raw)
		if err != nil {
			return nil, err
		}
		prev, _ := state.Object(key)
		old, _ := prev.Number("attemptedAt")
		if prev != nil && old.Float64() > float64(at) {
			return raw, nil
		}
		var message any
		var reading any = obs
		if failure != nil {
			message = failure.Error()
			reading, _ = prev.Get("observation")
		}
		state.Set(key, j.NewObject(j.M("attemptedAt", j.Int(at)), j.M("observation", reading), j.M("error", message)))
		accepted = true
		return state, nil
	})
	return accepted, err
}

func fetchObservation(ctx context.Context, c *j.Object, path string, f httpx.Fetcher) (*j.Object, error) {
	r, err := Fetch(ctx, c, path, httpx.FetchInit{Method: "GET", Headers: []httpx.HeaderLine{{Name: "accept", Value: "application/json"}}}, f)
	if err != nil {
		return nil, err
	}
	at := time.Now().UnixMilli()
	data, err := ReadJSON(r, path)
	if err != nil {
		return nil, err
	}
	if path == "/me" {
		data, err = shared.ReadAccount(data)
	} else {
		_, err = shared.ReadUsage(data)
	}
	if err != nil {
		return nil, err
	}
	return j.NewObject(j.M("fetchedAt", j.Int(at)), j.M("data", data)), nil
}

func refreshProbe(ctx context.Context, id string, c *j.Object, f httpx.Fetcher, repo *core.RuntimeRepo, version *int64, key, path string) (*j.Object, error) {
	at := time.Now().UnixMilli()
	if id == "" {
		version = nil
	} else if version == nil {
		row, err := repo.Upstreams.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		if row != nil {
			same, err := sameConfig(row, c)
			if err != nil {
				return nil, err
			}
			if same {
				version = &row.Version
			}
		}
	}
	obs, err := fetchObservation(ctx, c, path, f)
	if version == nil {
		return obs, err
	}
	accepted, saveErr := persistProbe(ctx, repo, id, key, *version, at, obs, err)
	if err != nil {
		if saveErr != nil {
			return nil, &httpx.AggregateError{Message: err.Error(), Errors: []error{err, saveErr}}
		}
		return nil, err
	}
	if saveErr != nil {
		return nil, saveErr
	}
	if accepted && key == "usageProbe" {
		metrics, err := shared.Metrics(obs.Field("data"))
		if err != nil {
			return nil, err
		}
		fetched, _ := obs.Number("fetchedAt")
		if err = core.RecordUpstreamMetrics(ctx, repo, id, metrics, fetched.Float64()); err != nil {
			return nil, err
		}
	}
	return obs, nil
}

func RefreshUsageProbe(ctx context.Context, id string, c *j.Object, f httpx.Fetcher, repo *core.RuntimeRepo, version *int64) (*j.Object, error) {
	return refreshProbe(ctx, id, c, f, repo, version, "usageProbe", "/usages")
}

func RefreshAccountProbe(ctx context.Context, id string, c *j.Object, f httpx.Fetcher, repo *core.RuntimeRepo, version *int64) (*j.Object, error) {
	return refreshProbe(ctx, id, c, f, repo, version, "accountProbe", "/me")
}

func RunScheduledTask(ctx context.Context, record *s.UpstreamRecord, task core.ScheduledTask) error {
	u, err := AssertRecord(record)
	if err != nil {
		return err
	}
	c := u.Config.(*j.Object)
	state, err := shared.ReadUpstreamState(u.State)
	if err != nil {
		return err
	}
	p, _ := state.Object("usageProbe")
	obs, _ := p.Object("observation")
	var last *float64
	if n, ok := obs.Number("fetchedAt"); ok {
		last = new(n.Float64())
	}
	return core.RunScheduledUsageRefresh(ctx, u, task, last, func(ctx context.Context, f httpx.Fetcher, repo *core.RuntimeRepo) error {
		var account chan error
		if IsAccountProbeDue(state, float64(time.Now().UnixMilli())) {
			account = make(chan error, 1)
			go func() { _, err := RefreshAccountProbe(ctx, u.ID, c, f, repo, nil); account <- err }()
		}
		var failures []error
		if _, err := RefreshUsageProbe(ctx, u.ID, c, f, repo, nil); err != nil {
			failures = append(failures, err)
		}
		if account != nil {
			if err := <-account; err != nil {
				failures = append(failures, err)
			}
		}
		if len(failures) > 0 {
			return &httpx.AggregateError{Message: "Kimi Code scheduled probes failed", Errors: failures}
		}
		return nil
	})
}
