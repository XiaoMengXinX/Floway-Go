package ollama

import (
	"context"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/ollama/shared"
)

const (
	UsageProbeMinIntervalMS   = 60000
	AccountProbeMinIntervalMS = 86400000
	AccountFailureCooldownMS  = 60000
)

type cooldown struct{ version, failedAt int64 }

var accountFailureCooldowns sync.Map

func IsUsageEnabled(config *j.Object) bool {
	return config.Field("cloudUsage") == true && config.Field("apiKey") != j.Undefined
}

func IsUsageProbeDue(state *j.Object, now float64) bool {
	p, _ := state.Object("usageProbe")
	at, _ := p.Number("attemptedAt")
	return p == nil || now-at.Float64() >= UsageProbeMinIntervalMS
}

func IsAccountProbeDue(state *j.Object, now float64, u *s.UpstreamSnapshot) bool {
	a, _ := state.Object("account")
	at, _ := a.Number("fetchedAt")
	if a != nil && now-at.Float64() < AccountProbeMinIntervalMS {
		return false
	}
	if u != nil {
		if v, ok := accountFailureCooldowns.Load(u.ID); ok {
			failure := v.(cooldown)
			if failure.version == u.Version && now-float64(failure.failedAt) < AccountFailureCooldownMS {
				return false
			}
		}
	}
	return true
}

func resolvePersistVersion(ctx context.Context, id string, c *j.Object, repo *core.RuntimeRepo, expected *int64) (*int64, error) {
	if id == "" {
		return nil, nil
	}
	if expected != nil {
		return expected, nil
	}
	row, err := repo.Upstreams.GetByID(ctx, id)
	if err != nil || row == nil {
		return nil, err
	}
	saved, err := AssertRecord(&row.UpstreamRecord)
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"baseUrl", "apiKey", "cloudUsage"} {
		if saved.Config.(*j.Object).Field(key) != c.Field(key) {
			return nil, nil
		}
	}
	return &row.Version, nil
}

func FetchAccount(ctx context.Context, c *j.Object, f httpx.Fetcher) (*j.Object, error) {
	response, err := FetchMe(ctx, c, f)
	if err != nil {
		return nil, err
	}
	data, err := readObservation(response, "/api/me")
	if err != nil {
		return nil, err
	}
	return j.NewObject(j.M("fetchedAt", j.Int(time.Now().UnixMilli())), j.M("plan", optionalString(data.Field("Plan"))), j.M("name", optionalString(data.Field("Name"))), j.M("email", optionalString(data.Field("Email")))), nil
}

func persistAccountEntry(ctx context.Context, repo *core.RuntimeRepo, id string, version int64, account *j.Object) error {
	return repo.Upstreams.SaveState(ctx, id, func(raw any, current int64) (any, error) {
		if current != version {
			return raw, nil
		}
		state, err := ReadUpstreamState(raw)
		if err != nil {
			return nil, err
		}
		prev, _ := state.Object("account")
		old, _ := prev.Number("fetchedAt")
		at, _ := account.Number("fetchedAt")
		if prev != nil && old.Float64() > at.Float64() {
			return raw, nil
		}
		state.Set("account", account)
		return state, nil
	})
}

func RefreshAccount(ctx context.Context, id string, c *j.Object, f httpx.Fetcher, repo *core.RuntimeRepo, expected *int64) (*j.Object, error) {
	version, err := resolvePersistVersion(ctx, id, c, repo, expected)
	if err != nil {
		return nil, err
	}
	account, err := FetchAccount(ctx, c, f)
	if version == nil {
		return account, err
	}
	if err != nil {
		accountFailureCooldowns.Store(id, cooldown{*version, time.Now().UnixMilli()})
		return nil, err
	}
	accountFailureCooldowns.Delete(id)
	if err = persistAccountEntry(ctx, repo, id, *version, account); err != nil {
		return nil, err
	}
	return account, nil
}

func fetchUsageData(ctx context.Context, c *j.Object, f httpx.Fetcher) (*j.Object, error) {
	type result struct {
		key  string
		body *j.Object
		err  error
	}
	// Both readers can finish even after the first failure returns.
	results := make(chan result, 2)
	read := func(key string, request func(context.Context, *j.Object, httpx.Fetcher) (*httpx.Response, error)) {
		response, err := request(ctx, c, f)
		var body *j.Object
		if err == nil {
			body, err = readObservation(response, "/api/"+key)
		}
		results <- result{key, body, err}
	}
	go read("usage", FetchUsage)
	go read("balance", FetchBalance)
	var usage, balance *j.Object
	for range 2 {
		r := <-results
		if r.err != nil {
			return nil, r.err
		}
		if r.key == "usage" {
			usage = r.body
		} else {
			balance = r.body
		}
	}
	data := j.NewObject(j.M("usage", usage), j.M("balance", balance))
	if _, err := shared.ReadAccountUsage(data); err != nil {
		return nil, err
	}
	return j.NewObject(j.M("fetchedAt", j.Int(time.Now().UnixMilli())), j.M("data", data)), nil
}

func persistUsageReading(ctx context.Context, repo *core.RuntimeRepo, id string, version, at int64, obs *j.Object, failure error) error {
	accepted := false
	err := repo.Upstreams.SaveState(ctx, id, func(raw any, current int64) (any, error) {
		accepted = false
		if current != version {
			return raw, nil
		}
		state, err := ReadUpstreamState(raw)
		if err != nil {
			return nil, err
		}
		prev, _ := state.Object("usageProbe")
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
		state.Set("usageProbe", j.NewObject(j.M("attemptedAt", j.Int(at)), j.M("observation", reading), j.M("error", message)))
		accepted = true
		return state, nil
	})
	if err != nil || !accepted || obs == nil {
		return err
	}
	metrics, err := shared.Metrics(obs.Field("data"))
	if err != nil {
		return err
	}
	fetched, _ := obs.Number("fetchedAt")
	return core.RecordUpstreamMetrics(ctx, repo, id, metrics, fetched.Float64())
}

func RefreshUsageProbe(ctx context.Context, id string, c *j.Object, f httpx.Fetcher, repo *core.RuntimeRepo, expected *int64) (*j.Object, error) {
	at := time.Now().UnixMilli()
	version, err := resolvePersistVersion(ctx, id, c, repo, expected)
	if err != nil {
		return nil, err
	}
	obs, err := fetchUsageData(ctx, c, f)
	if version != nil {
		saveErr := persistUsageReading(ctx, repo, id, *version, at, obs, err)
		if saveErr != nil {
			if err != nil {
				return nil, &httpx.AggregateError{Message: "Ollama usage refresh and outcome persistence failed", Errors: []error{err, saveErr}}
			}
			return nil, saveErr
		}
	}
	return obs, err
}

func RunScheduledTask(ctx context.Context, record *s.UpstreamRecord, task core.ScheduledTask) error {
	u, err := AssertRecord(record)
	if err != nil {
		return err
	}
	c := u.Config.(*j.Object)
	if !IsUsageEnabled(c) {
		return nil
	}
	state, err := ReadUpstreamState(u.State)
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
		_, err := RefreshUsageProbe(ctx, u.ID, c, f, repo, nil)
		return err
	})
}
