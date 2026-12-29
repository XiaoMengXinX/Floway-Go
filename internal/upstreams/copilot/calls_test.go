package copilot

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/copilot/fixture"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	ct "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	v "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
)

func checkCall(c *tv.Case) {
	ClearInProcessTokenCache()
	defer ClearInProcessTokenCache()
	name := text(c.Raw, "symbol")
	row := child(c.Raw, "row")
	if row == nil {
		row = obj(c.Arg(0))
		if row == nil {
			row = j.NewObject(j.M("version", j.Int(1)))
		}
		if name == "putCopilotSeat" || name == "putCopilotQuota" {
			state := EmptyUpstreamState()
			state.Set("copilotToken", j.NewObject(j.M("token", "tok-0"), j.M("expiresAt", j.Int(4102444800)), j.M("baseUrl", "https://api.copilot.example")))
			row.Set("state", state)
		}
	}
	if c.Raw.Field("removed") == true {
		row = nil
	}
	m := &fixture.Mock{Row: row}
	steps := array(c.Raw, "steps")
	if steps == nil {
		steps = j.NewArray(c.Raw)
	}
	for _, raw := range steps.All() {
		step := obj(raw)
		if text(step, "op") == "clearInProcess" {
			ClearInProcessTokenCache()
			continue
		}
		synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
			local := *c
			local.TB = t
			local.Raw = step
			m.Begin(step)
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			m.Cancel = cancel
			if step.Field("aborted") == true {
				cancel(errors.New("client gone"))
			}
			got, err := invoke(ctx, &local, m, name)
			if e, ok := err.(*core.ModelsUnavailableError); ok {
				local.CheckError(tv.WithErrorFields(e, j.M("httpResponse", ct.Value(e.HTTPResponse)), j.M("displayResponse", ct.Value(e.DisplayResponse))))
			} else {
				local.Check(got, err)
			}
			m.Check(&local)
		})
	}
}

func tokenValue(t AcquiredToken) *j.Object {
	return j.NewObject(j.M("token", t.Token), j.M("freshlyMinted", t.FreshlyMinted))
}

func invoke(ctx context.Context, c *tv.Case, m *fixture.Mock, name string) (any, error) {
	a, _ := c.Arg(0).(string)
	b, _ := c.Arg(1).(string)
	repo := m.Repo()
	switch name {
	case "startGitHubDeviceFlow":
		return StartGitHubDeviceFlow(ctx, a, m.Fetch)
	case "pollGitHubDeviceFlow":
		return PollGitHubDeviceFlow(ctx, a, b, m.Fetch)
	case "fetchGitHubUser":
		return FetchGitHubUser(ctx, a, b, m.Fetch)
	case "exchangeCopilotToken":
		return ExchangeToken(ctx, a, b, m.Fetch)
	case "fetchCopilotUsage":
		r, err := FetchUsage(ctx, a, b, m.Fetch)
		if err != nil {
			return nil, err
		}
		if r.Body != nil {
			r.Body.Close()
		}
		return j.NewObject(j.M("status", j.Int(int64(r.Status)))), nil
	case "putCopilotSeat":
		return j.Undefined, PutSeat(ctx, a, v.Arg(c, 1), repo)
	case "putCopilotQuota":
		return j.Undefined, PutQuota(ctx, a, v.Arg(c, 1), repo)
	case "getCopilotModels":
		return Registration.GetModels(ctx, v.Record(v.Arg(c, 0)), core.ModelsRequest{Fetcher: m.Fetch, Repo: repo})
	case "runCopilotScheduledTask":
		return j.Undefined, Registration.RunScheduledTask(ctx, v.Record(v.Arg(c, 0)), core.ScheduledTask{Repo: repo, Fetcher: func(context.Context, *s.UpstreamRecord) (httpx.Fetcher, error) {
			m.Event("fetcher")
			return m.Fetch, nil
		}})
	case "fetchCopilotModels":
		o := v.Arg(c, 0)
		return FetchModels(ctx, authFor(text(o, "id"), int64(number(o, "version")), o), m.Fetch, repo)
	case "acquireCopilotToken":
		o := j.NewObject(j.M("id", "up"), j.M("version", j.Int(1)), j.M("githubHost", "github.com"), j.M("githubToken", " test-github-token "))
		o.Assign(child(m.Step, "auth"))
		auth := authFor(text(o, "id"), int64(number(o, "version")), o)
		switch text(m.Step, "op") {
		case "invalidate":
			return j.Undefined, InvalidateToken(ctx, auth.ID, text(m.Step, "token"), repo)
		case "resolve":
			r, err := ResolveToken(ctx, auth, m.Fetch, repo, TokenOptions{})
			if err != nil {
				return nil, err
			}
			if !r.OK() {
				return tv.AnyOrder(c.Decode(ct.Value(r))), nil
			}
			return j.NewObject(j.M("ok", true), j.M("value", tokenValue(r.Value))), nil
		case "acquire":
			r, err := AcquireToken(ctx, auth, m.Fetch, repo, TokenOptions{})
			return tokenValue(r), err
		}
	}
	c.Fatal(name)
	return nil, nil
}
