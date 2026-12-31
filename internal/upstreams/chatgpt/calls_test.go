package chatgpt_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	t "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	g "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt"
	sh "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	ct "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	v "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
)

type fixture struct {
	row                       *core.VersionedUpstream
	reads, used               int
	opt                       *j.Object
	exchanges, requests, logs *j.Array
	route, metricFailure      bool
}

func mock(c *t.Case) *fixture {
	o := arg(c, 0)
	f := &fixture{opt: o, requests: j.NewArray(), logs: j.NewArray(), route: c.Raw.Has("route"), metricFailure: v.Text(c.Raw, "name") == "metric failure after save"}
	f.exchanges, _ = c.Field("exchanges").(*j.Array)
	if f.route {
		o, _ = c.Field("stored").(*j.Object)
	}
	if state := o.Field("state"); o != nil && (f.route || state != nil && state != j.Undefined) {
		f.row = &core.VersionedUpstream{UpstreamRecord: *v.Record(o), Version: 1}
		f.row.UpdatedAt = v.Text(o, "updatedAt")
	}
	return f
}

func (f *fixture) log(level string, args ...any) {
	f.logs.Append(j.NewArray(append([]any{"log", level}, args...)...))
}

func (f *fixture) repo() *core.RuntimeRepo { return &core.RuntimeRepo{Upstreams: f, Metrics: f} }

func (f *fixture) GetByID(ctx context.Context, id string) (*core.VersionedUpstream, error) {
	f.logs.Append(j.NewArray("getById", id))
	f.reads++
	if state, ok := v.Obj(f.opt, "stateAtGet").Get(strconv.Itoa(f.reads)); ok {
		if state == nil {
			f.row = nil
		} else {
			f.row.State = state
		}
	}
	return f.row, nil
}

func (f *fixture) SaveState(ctx context.Context, id string, mutate func(any, int64) (any, error)) error {
	if f.row == nil {
		return &s.UpstreamGoneError{UpstreamID: id}
	}
	if v.Obj(f.opt, "repo").Field("saveFails") == true {
		return errors.New("state store down")
	}
	next, err := mutate(f.row.State, f.row.Version)
	if err != nil {
		return err
	}
	log := j.NewArray("saveState", id)
	if !f.route {
		if f.row.State == next {
			log.Append("unchanged")
		} else {
			log.Append(next)
		}
	}
	f.logs.Append(log)
	f.row.State = next
	if f.opt.Field("deletedAfterRotation") == true {
		f.row = nil
	}
	return nil
}

func (f *fixture) Record(_ context.Context, id string, m s.MetricSample) error {
	f.logs.Append(j.NewArray("metric", id, m.Name, m.Labels, j.Float(m.Value), j.Float(m.Timestamp)))
	if f.metricFailure {
		return errors.New("metric store down")
	}
	return nil
}

func (f *fixture) RecordAsync(ctx context.Context, id string, m s.MetricSample, done func(error)) {
	done(f.Record(ctx, id, m))
}

func (f *fixture) fetch(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
	req := j.NewObject(j.M("url", url), j.M("method", init.Method), j.M("headers", ct.Value(init.Headers)))
	if init.Body != nil {
		b, err := httpx.ReadReplayableBody(ctx, init.Body)
		if err != nil {
			return nil, err
		}
		req.Set("body", string(b))
	}
	f.requests.Append(req)
	if f.used >= f.exchanges.Len() {
		return nil, fmt.Errorf("unexpected request %s", url)
	}
	x := f.exchanges.At(f.used).(*j.Object)
	f.used++
	if message, ok := x.String("error"); ok {
		return nil, errors.New(message)
	}
	status := int(v.Float(x, "status"))
	if status == 0 {
		status = 200
	}
	raw, ok := x.String("body")
	if !ok {
		raw = common.JSONText(x.Field("body"))
	}
	return &httpx.Response{Status: status, Headers: httpx.NewHeaders(v.Lines(x)), Body: io.NopCloser(strings.NewReader(raw))}, nil
}

func (f *fixture) check(c *t.Case) {
	if f.used != f.exchanges.Len() {
		c.Errorf("%d unused exchanges", f.exchanges.Len()-f.used)
	}
	reqs, _ := c.Field("requests").(*j.Array)
	c.Diff("requests", reqs.ShallowCopy(), f.requests)
	key := "log"
	if f.route {
		key = "calls"
	}
	logs, _ := c.Field(key).(*j.Array)
	c.Diff(key, logs.ShallowCopy(), f.logs)
}

func calls(c *t.Case) {
	fixed(c, func(tb *testing.T) {
		f := mock(c)
		defer g.CaptureLogs(f.log)()
		got, err := f.invoke(tb.Context(), c)
		f.check(c)
		switch e := err.(type) {
		case *core.ModelsUnavailableError:
			err = t.WithErrorFields(e, j.M("httpResponse", ct.Value(e.HTTPResponse)), j.M("displayResponse", ct.Value(e.DisplayResponse)))
		case *core.OAuthTokenRateLimitError:
			err = t.WithErrorFields(e, j.M("headers", ct.Value(e.Headers)), j.M("body", ct.Value(e.Body)))
		}
		if strings.HasPrefix(symbol(c), "import") && err == nil && c.WantError() == nil {
			c.Diff("import", c.Field("result"), got)
			if err := sh.AssertState(v.Obj(got.(*j.Object), "state")); err != nil {
				tb.Fatal(err)
			}
			return
		}
		c.Check(got, err)
	})
}

func (f *fixture) invoke(ctx context.Context, c *t.Case) (any, error) {
	o := f.opt
	repo := f.repo()
	ref := g.AccountRef{Repo: repo, UpstreamID: "up_c", AccountID: c.Arg(1)}
	api := g.API{Fetcher: f.fetch, AccessToken: v.Text(o, "accessToken"), AccountID: o.Field("accountId")}
	switch symbol(c) {
	case "importChatGPTFromManual":
		return g.ImportManual(o)
	case "importChatGPTFromJson":
		return g.ImportJSON(str(c, 0), c.Arg(1))
	case "importChatGPTFromCallback":
		return g.ImportCallback(ctx, f.fetch, v.Text(o, "code"), v.Text(o, "codeVerifier"))
	case "refreshChatGPTAccessToken":
		return g.RefreshAccessToken(ctx, f.fetch, str(c, 0))
	case "exchangeChatGPTAuthorizationCode":
		return g.ExchangeAuthorizationCode(ctx, f.fetch, v.Text(o, "code"), v.Text(o, "codeVerifier"))
	case "ensureChatGPTAccessToken":
		ref.AccountID = o.Field("accountId")
		if ref.AccountID == j.Undefined {
			ref.AccountID = "acc"
		}
		return ref.EnsureAccessToken(ctx, g.AccessOptions{Fetcher: f.fetch, InitialAccount: v.Obj(o, "initialAccount"), Force: o.Field("force") == true})
	case "invalidateChatGPTAccessToken":
		return ref.Invalidate(ctx, str(c, 2))
	case "persistChatGPTTerminalState":
		return j.Undefined, ref.PersistTerminalState(ctx, str(c, 2), str(c, 3), arg(c, 4).Field("onMissing") == "throw")
	case "persistChatGPTRefreshFailure":
		return j.Undefined, ref.PersistRefreshFailure(ctx, str(c, 2))
	case "persistChatGPTRefreshTokenRotation":
		return j.Undefined, ref.PersistRotation(ctx, str(c, 2), arg(c, 3).Field("onMissing") == "throw")
	case "putChatGPTQuota":
		var metricLimit *string
		if limit, ok := c.Arg(3).(string); ok {
			metricLimit = &limit
		}
		return j.Undefined, ref.PutQuota(ctx, arg(c, 2), metricLimit)
	case "getChatGPTQuota":
		return ref.GetQuota(ctx)
	case "clearChatGPTQuota":
		return j.Undefined, ref.ClearQuota(ctx)
	case "getChatGPTModels":
		return g.GetModels(ctx, v.Record(o), core.ModelsRequest{Fetcher: f.fetch, Repo: repo})
	case "runChatGPTScheduledTask":
		return j.Undefined, g.RunScheduledTask(ctx, v.Record(o), core.ScheduledTask{Repo: repo, Fetcher: func(context.Context, *s.UpstreamRecord) (httpx.Fetcher, error) { return f.fetch, nil }})
	case "fetchChatGPTCatalog":
		return api.FetchCatalog(ctx)
	case "fetchChatGPTRateLimitResetCredits":
		return api.FetchResetCredits(ctx)
	case "consumeChatGPTRateLimitResetCredit":
		return api.ConsumeResetCredit(ctx, v.Text(o, "creditId"), v.Text(o, "idempotencyKey"))
	}
	return nil, errors.New(symbol(c))
}
