package claudecode_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	cc "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	h "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
)

type mock struct {
	mu                       sync.Mutex
	stored                   *s.UpstreamRecord
	changes                  *j.Object
	gets, saves              int
	exchanges, requests, log *j.Array
	route                    bool
	gate                     chan struct{}
}

func (m *mock) repo() *core.RuntimeRepo { return &core.RuntimeRepo{Upstreams: m, Metrics: m} }
func (m *mock) record(fields ...any)    { m.log.Append(j.NewArray(fields...)) }
func (m *mock) GetByID(_ context.Context, id string) (*core.VersionedUpstream, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("getById", id)
	m.gets++
	if m.stored == nil {
		return nil, nil
	}
	if value, ok := m.changes.Get(strconv.Itoa(m.gets)); ok {
		m.stored.State = value
	}
	return &core.VersionedUpstream{UpstreamRecord: *m.stored, Version: 1}, nil
}

func (m *mock) SaveState(_ context.Context, id string, mutate func(any, int64) (any, error)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stored == nil {
		return errors.New("no stored row")
	}
	state := m.stored.State
	next, err := mutate(state, 1)
	if err != nil {
		return err
	}
	m.saves++
	m.stored.State = next
	if m.route {
		m.record("saveState", id)
	} else if next == state {
		m.record("saveState", id, "unchanged")
	} else {
		m.record("saveState", id, next)
	}
	return nil
}

func (m *mock) Record(_ context.Context, id string, sample s.MetricSample) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("metric", id, sample.Name, sample.Labels, j.Float(sample.Value), j.Float(sample.Timestamp))
	return nil
}

func (m *mock) RecordAsync(ctx context.Context, id string, sample s.MetricSample, done func(error)) {
	done(m.Record(ctx, id, sample))
}

func (m *mock) fetch(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
	req := j.NewObject(j.M("url", url), j.M("method", init.Method), j.M("headers", coretest.Value(init.Headers)))
	if init.Body != nil {
		data, err := httpx.ReadReplayableBody(ctx, init.Body)
		if err != nil {
			return nil, err
		}
		req.Set("body", string(data))
	}
	m.mu.Lock()
	x, _ := m.exchanges.At(m.requests.Len()).(*j.Object)
	m.requests.Append(req)
	if state, ok := x.Get("stateDuring"); ok {
		m.stored.State = state
	}
	m.mu.Unlock()
	if x == nil {
		return nil, fmt.Errorf("unexpected request to %s", url)
	}
	if m.gate != nil {
		select {
		case <-m.gate:
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		}
	}
	if msg, ok := x.String("error"); ok {
		return nil, errors.New(msg)
	}
	status := 200
	if n, ok := x.Number("status"); ok {
		status = int(n.Float64())
	}
	raw, ok := x.String("body")
	if !ok && x.Has("body") {
		raw = common.JSONText(x.Field("body"))
	}
	return &httpx.Response{Status: status, Headers: httpx.NewHeaders(h.Lines(x)), Body: io.NopCloser(strings.NewReader(raw))}, nil
}

func withMock(run func(*tv.Case, *mock)) func(*tv.Case) {
	return func(c *tv.Case) {
		synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
			time.Sleep(time.Until(time.UnixMilli(1800000000000)))
			current := *c
			current.TB = t
			c := &current
			input, _ := c.Arg(0).(*j.Object)
			m := &mock{requests: j.NewArray(), log: j.NewArray(), changes: h.Obj(input, "stateAtGet"), route: c.Raw.Has("route")}
			m.exchanges, _ = c.Field("exchanges").(*j.Array)
			if m.route {
				if row, ok := c.Field("stored").(*j.Object); ok {
					m.stored = h.Record(row)
					m.stored.UpdatedAt = h.Text(row, "updatedAt")
				}
			} else if raw, ok := input.Get("state"); ok && raw != nil {
				m.stored = &s.UpstreamRecord{ID: "up_c", Kind: cc.Kind, State: raw}
			}
			defer cc.CaptureLogs(func(level string, args ...any) { m.mu.Lock(); defer m.mu.Unlock(); m.record("log", level, args[0]) })()
			run(c, m)
			if c.Raw.Has("requestCount") {
				c.Diff("requestCount", c.Raw.Field("requestCount"), m.requests.Len())
				c.Diff("saveCount", c.Raw.Field("saveCount"), m.saves)
				return
			}
			expected := h.Array(c.Raw, "requests")
			c.Diff("requests", j.NewArray(expected.Items()...), m.requests)
			key := "log"
			if m.route {
				key = "calls"
			}
			events := h.Array(c.Raw, key)
			c.Diff(key, j.NewArray(events.Items()...), m.log)
		})
	}
}

func call(c *tv.Case, m *mock) {
	ctx := c.Context()
	arg := c.Arg(0)
	o, _ := arg.(*j.Object)
	str, _ := arg.(string)
	symbol := h.Text(c.Raw, "symbol")
	r := cc.TokenRequest{UpstreamID: "up_c", Repo: m.repo(), Fetcher: m.fetch, InitialAccount: h.Obj(o, "initialAccount"), Force: o.Field("force") == true}
	var got any = j.Undefined
	var err error
	switch symbol {
	case "logWarn", "logInfo":
		fields, _ := c.JSArg(1).(*j.Object)
		if symbol == "logWarn" {
			cc.LogWarn(str, fields)
		} else {
			cc.LogInfo(str, fields)
		}
	case "detectClaudeCodeTerminalSentinel":
		sentinel := cc.DetectTerminalSentinel(int(arg.(j.Number).Float64()), tv.Arg[string](c, 1))
		got = nil
		if sentinel != nil {
			got = j.NewObject(j.M("reason", sentinel.Reason), j.M("message", sentinel.Message))
		}
	case "fetchClaudeCodeIdentity":
		got, err = cc.FetchIdentity(ctx, str, m.fetch)
	case "fetchClaudeCodeUsageProbe":
		got, err = cc.FetchUsageProbe(ctx, str, m.fetch)
	case "fetchClaudeCodeModelsList":
		got, err = cc.FetchModelsList(ctx, str, m.fetch)
	case "getClaudeCodeModels":
		got, err = cc.Registration.GetModels(ctx, h.Record(o), core.ModelsRequest{Fetcher: m.fetch, Repo: m.repo()})
	case "importClaudeCodeFromCredentialsJson":
		got, err = cc.ImportFromCredentialsJSON(ctx, str, m.fetch)
	case "importClaudeCodeFromCallback", "importClaudeCodeFromSetupTokenCallback":
		kind := "oauth"
		if symbol == "importClaudeCodeFromSetupTokenCallback" {
			kind = "setup-token"
		}
		got, err = cc.ImportFromCallback(ctx, m.fetch, h.Text(o, "code"), h.Text(o, "pkceVerifier"), h.Text(o, "state"), kind)
	case "exchangeClaudeCodeAuthorizationCode":
		got, err = cc.ExchangeAuthorizationCode(ctx, m.fetch, h.Text(o, "code"), h.Text(o, "codeVerifier"), h.Text(o, "state"), h.Text(o, "kind"))
	case "refreshClaudeCodeAccessToken":
		got, err = cc.RefreshAccessToken(ctx, m.fetch, str)
	case "ensureClaudeCodeAccessToken":
		var token core.OAuthAccessToken[*j.Object]
		token, err = cc.EnsureAccessToken(ctx, r)
		if err == nil {
			got = j.NewObject(j.M("entry", token.Entry), j.M("freshlyMinted", token.FreshlyMinted))
		}
	case "invalidateClaudeCodeAccessToken":
		err = cc.InvalidateAccessToken(ctx, r.Repo, r.UpstreamID, tv.Arg[string](c, 1))
	case "persistClaudeCodeUsageProbe":
		err = cc.PersistUsageProbe(ctx, r.UpstreamID, h.Arg(c, 1), r.Repo)
	case "runClaudeCodeScheduledTask":
		err = cc.Registration.RunScheduledTask(ctx, h.Record(o), core.ScheduledTask{Repo: m.repo(), Fetcher: func(context.Context, *s.UpstreamRecord) (httpx.Fetcher, error) { return m.fetch, nil }})
	default:
		c.Fatalf("unhandled symbol %s", symbol)
	}
	switch e := err.(type) {
	case *core.OAuthTokenRateLimitError:
		err = tv.WithErrorFields(err, j.M("headers", coretest.Value(e.Headers)), j.M("body", coretest.Value(e.Body)))
	case *core.ModelsUnavailableError:
		err = tv.WithErrorFields(err, j.M("httpResponse", coretest.Value(e.HTTPResponse)), j.M("displayResponse", coretest.Value(e.DisplayResponse)))
	}
	c.Check(got, err)
}

func concurrent(c *tv.Case, m *mock) {
	m.gate = make(chan struct{})
	calls := h.Array(h.Arg(c, 0), "calls")
	results := make([]any, calls.Len())
	var abort []context.CancelCauseFunc
	var wg sync.WaitGroup
	for i, raw := range calls.All() {
		opts := raw.(*j.Object)
		ctx, cancel := context.WithCancelCause(c.Context())
		defer cancel(nil)
		if opts.Field("abort") == true {
			abort = append(abort, cancel)
		}
		req := cc.TokenRequest{UpstreamID: "up_c", Repo: m.repo(), Fetcher: m.fetch, Force: opts.Field("force") == true}
		if opts.Field("detach") == true {
			req.Detach = func(work func()) error { wg.Go(work); return nil }
		}
		wg.Go(func() {
			lease, err := cc.AcquireAccessTokenLease(ctx, req)
			if err != nil {
				results[i] = j.NewObject(j.M("error", j.NewObject(j.M("name", tv.ErrorName(err)), j.M("message", err.Error()))))
				return
			}
			token := h.Text(lease.Entry, "token")
			if lease.AuthorizationHeader.Reveal() != "Bearer "+token {
				c.Error("incorrect authorization")
			}
			results[i] = j.NewObject(j.M("result", j.NewObject(j.M("token", token), j.M("tokenKind", lease.TokenKind), j.M("freshlyMinted", lease.FreshlyMinted))))
		})
		synctest.Wait()
	}
	for _, cancel := range abort {
		cancel(errors.New("client gone"))
	}
	synctest.Wait()
	close(m.gate)
	wg.Wait()
	c.Check(j.NewArray(results...), nil)
}
