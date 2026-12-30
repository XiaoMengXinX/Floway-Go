package chatgpt_test

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy"
	proxycfg "github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	g "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/controlplane"
	sh "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	control "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type disconnectStore struct {
	*fixture
	cancel context.CancelFunc
}

func (d disconnectStore) GetByID(ctx context.Context, id string) (*core.VersionedUpstream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return d.fixture.GetByID(ctx, id)
}

func (d disconnectStore) SaveState(ctx context.Context, id string, mutate func(any, int64) (any, error)) error {
	d.cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	return d.fixture.SaveState(ctx, id, mutate)
}

type disconnectBackoffs struct {
	cancel context.CancelFunc
}

func (disconnectBackoffs) ListForUpstream(context.Context, string) ([]repo.ProxyBackoff, error) {
	return nil, nil
}

func (b disconnectBackoffs) RecordDialSuccess(context.Context, string, string) error {
	b.cancel()
	// Let cancellation propagate before the fetcher returns the response.
	synctest.Wait()
	return nil
}

func (disconnectBackoffs) RecordDialFailure(context.Context, string, string, string, repo.ProxyDialBackoffPolicy) error {
	return errors.New("unexpected proxy failure")
}

type disconnectBody struct {
	io.Reader
	cancel context.CancelFunc
}

func (b disconnectBody) Close() error {
	b.cancel()
	return nil
}

type tokenBody struct {
	release <-chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc
	io.Reader
}

func (b *tokenBody) Read(p []byte) (int, error) {
	if b.cancel != nil {
		b.cancel()
	}
	if b.release != nil {
		<-b.release
	}
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	return b.Reader.Read(p)
}

func TestUnauthorizedPersistence(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		f, ref := expiredAccount(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		ref.Repo.Upstreams = disconnectStore{f, cancel}
		entry, _ := sh.Account(f.row.State.(*j.Object)).Object("accessToken")
		entry.Set("expiresAt", j.Int(time.Now().Add(time.Hour).UnixMilli()))
		lease, err := ref.AcquireLease(ctx, g.AccessOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if terminal {
			err = ref.PersistTerminalState(ctx, "session_terminated", "rejected", true)
		} else {
			_, err = lease.InvalidateAndCheckSibling(ctx)
		}
		account := sh.Account(f.row.State.(*j.Object))
		if err != nil || ctx.Err() == nil || account.Field("accessToken") != nil || terminal && account.Field("state") != "session_terminated" {
			t.Errorf("terminal=%v, state=%v, error=%v", terminal, account.Field("state"), err)
		}
	}
}

func TestRefreshCancellationBeforeRotation(t *testing.T) {
	for _, before := range []bool{true, false} {
		f, ref := expiredAccount(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if before {
			cancel()
		}
		_, err := ref.EnsureAccessToken(ctx, g.AccessOptions{Fetcher: func(ctx context.Context, _ string, _ httpx.FetchInit) (*httpx.Response, error) {
			cancel()
			if ctx.Err() == nil {
				t.Error("refresh did not receive cancellation")
			}
			return nil, context.Canceled
		}})
		if !errors.Is(err, context.Canceled) || before && f.reads != 0 || f.logs.Len() != f.reads {
			t.Errorf("before=%v, reads=%d, calls=%d, error=%v", before, f.reads, f.logs.Len(), err)
		}
	}
}

func TestCanceledImportParseErrors(t *testing.T) {
	platform.InitEnv(func(string) (string, bool) { return "", false })
	handler := cp.NewRoutes(control.RouteDeps{
		FullUpstreamActionError: func(*j.Object, string) (int, string) { return 0, "" },
	}, cp.Services{})
	for _, tc := range []struct{ source, input, want string }{
		{"manual", `{"access_token":"test","expires_at":"nonsense"}`, "manual expires_at must be a unix-seconds number or ISO 8601 string"},
		{"json", `{"raw_json":"{","source_index":0}`, "ChatGPT credential JSON is not valid JSON"},
	} {
		t.Run(tc.source, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			ctx = gw.WithAuth(ctx, gw.AuthVars{User: &repo.User{ID: 1, Username: "test"}})
			body := `{"record":{"id":"sample","kind":"chatgpt","config":{},"state":{}},"` + tc.source + `":` + tc.input + `}`
			req := httptest.NewRequestWithContext(ctx, "POST", "/import/exchange", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			cancel()
			handler.ServeHTTP(w, req)
			if w.Code != 400 || strings.TrimSpace(w.Body.String()) != `{"error":"`+tc.want+`"}` {
				t.Fatalf("response=%d %s", w.Code, w.Body)
			}
		})
	}
}

func TestControlPersistenceAfterDisconnect(t *testing.T) {
	platform.InitEnv(func(string) (string, bool) { return "", false })
	for _, tc := range []struct{ action, at string }{
		{"refresh", "save"}, {"refresh", "body"}, {"refresh", "terminal"}, {"refresh", "timeout"},
		{"exchange", "close"}, {"exchange", "body"}, {"manual", "load"}, {"json", "load"},
		{"refresh", "before"}, {"exchange", "before"}, {"manual", "before"}, {"json", "before"},
		{"refresh", "awaiting-head"}, {"exchange", "awaiting-head"},
		{"refresh", "proxy-success"}, {"exchange", "proxy-success"}, {"refresh", "proxy-timeout"},
		{"reset", "close"}, {"already_redeemed", "close"},
	} {
		t.Run(tc.action+"/"+tc.at, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { controlDisconnect(t, tc.action, tc.at) })
		})
	}
}

func controlDisconnect(t *testing.T, action, at string) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	patch, err := g.ImportManual(j.NewObject(j.M("access_token", "old"), j.M("refresh_token", "first"),
		j.M("expires_at", j.Int(time.Now().Add(time.Hour).UnixMilli()))))
	if err != nil {
		t.Fatal(err)
	}
	row := &core.VersionedUpstream{UpstreamRecord: s.UpstreamRecord{ID: "sample", Kind: g.Kind, Config: patch.Field("config"), State: patch.Field("state")}}
	store := disconnectStore{&fixture{row: row, logs: j.NewArray()}, cancel}
	sh.Account(row.State.(*j.Object)).Set("quotaSnapshot", j.NewObject(j.M("default", j.NewObject(j.M("fetchedAt", j.Int(1)), j.M("data", j.NewObject())))))
	time.Sleep(time.Millisecond)
	load := func(ctx context.Context, id string) (*repo.StoredUpstream, error) {
		if at == "load" {
			cancel()
		}
		return &repo.StoredUpstream{UpstreamRecord: row.UpstreamRecord}, ctx.Err()
	}
	deps := control.RouteDeps{
		FullUpstreamActionError: func(*j.Object, string) (int, string) { return 0, "" },
		SaveUpstream: func(ctx context.Context, change control.Change) (*s.UpstreamRecord, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			row.UpstreamRecord = *change.Next
			return change.Next, nil
		},
	}
	body := j.NewObject(j.M("record", j.NewObject(j.M("id", row.ID), j.M("kind", row.Kind), j.M("config", row.Config), j.M("state", row.State))))
	var path, response string
	switch action {
	case "refresh":
		path = "/oauth/refresh"
		response = `{"access_token":"next","refresh_token":"second","expires_in":3600}`
	case "exchange":
		path = "/import/exchange"
		body.Set("callback", j.NewObject(j.M("code", "test"), j.M("verifier", "test")))
		response = `{"access_token":"next","refresh_token":"second","expires_in":3600,"id_token":"test.e30.test"}`
	case "manual", "json":
		path = "/import/exchange"
		credentials := j.NewObject(j.M("access_token", "next"), j.M("refresh_token", "second"))
		if action == "manual" {
			body.Set("manual", credentials)
		} else {
			raw := common.JSONText(j.NewObject(j.M("tokens", credentials)))
			body.Set("json", j.NewObject(j.M("raw_json", raw), j.M("source_index", j.Int(0))))
		}
	default:
		path = "/reset-credits/consume"
		body.Set("credit_id", "sample")
		body.Set("idempotency_key", "key")
		response = `{"code":"` + action + `"}`
	}
	var listErr error
	release := make(chan struct{})
	var calls int
	fetch := func(ctx context.Context, _ string, init httpx.FetchInit) (*httpx.Response, error) {
		calls++
		if init.Method == "GET" {
			listErr = ctx.Err()
			return nil, context.Canceled
		}
		if ctx.Err() != nil {
			t.Error("expected live request")
		}
		switch at {
		case "awaiting-head":
			cancel()
			synctest.Wait()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
		case "save":
			return grant(), nil
		case "body":
			return &httpx.Response{Status: 200, Body: io.NopCloser(&tokenBody{ctx: ctx, cancel: cancel, Reader: strings.NewReader(response)})}, nil
		case "timeout":
			return &httpx.Response{Status: 200, Body: io.NopCloser(&tokenBody{ctx: ctx, cancel: cancel, Reader: strings.NewReader(response), release: release})}, nil
		case "terminal":
			return &httpx.Response{Status: 400, Body: disconnectBody{strings.NewReader(`{"error":"invalid_grant"}`), cancel}}, nil
		}
		return &httpx.Response{Status: 200, Body: disconnectBody{strings.NewReader(response), cancel}}, nil
	}
	handler := cp.NewRoutes(deps, cp.Services{
		Storage: func() (*core.RuntimeRepo, func(context.Context, string) (*repo.StoredUpstream, error), error) {
			return &core.RuntimeRepo{Upstreams: store}, load, nil
		},
		Resolve: func(_ context.Context, opts control.FetcherOptions) (httpx.Fetcher, error) {
			if at != "proxy-success" && at != "proxy-timeout" {
				return fetch, nil
			}
			return dial.NewFetcher(dial.FetcherConfig{
				FallbackConfig: dial.FallbackConfig{
					Backoffs:     disconnectBackoffs{cancel},
					UpstreamID:   opts.UpstreamID,
					FallbackList: []s.ProxyFallbackEntry{{ID: "saved"}},
					Catalog:      dial.NewProxyCatalog(map[string]dial.ProxyEntry{"saved": {Config: &proxycfg.HTTP{}}}),
					SocketDial:   func() platform.SocketDial { return nil },
				},
				Proxied: func(ctx context.Context, _ proxycfg.Config, _ proxy.RequestTarget, _ *httpx.Request, _ proxy.Options) (*httpx.Response, error) {
					calls++
					body := tokenBody{ctx: ctx, Reader: strings.NewReader(response)}
					if at == "proxy-timeout" {
						body.release = release
					}
					return &httpx.Response{Status: 200, Body: io.NopCloser(&body)}, nil
				},
			}), nil
		},
	})
	ctx = gw.WithAuth(ctx, gw.AuthVars{User: &repo.User{ID: 1, Username: "test"}})
	req := httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader(common.JSONText(body)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	if at == "before" {
		cancel()
	}
	start := time.Now()
	handler.ServeHTTP(w, req)
	if (at == "proxy-success" || at == "proxy-timeout") && w.Code == 502 && time.Since(start) == 0 {
		t.Fatalf("aborted during proxy accounting: %s", w.Body)
	}
	// A canceled refresh waiter can return before the token writes finish.
	synctest.Wait()
	account := sh.Account(row.State.(*j.Object))
	if ctx.Err() == nil {
		t.Fatalf("did not trigger disconnect: %d %s", w.Code, w.Body)
	}
	switch {
	case at == "before", at == "timeout", at == "proxy-timeout":
		wantCalls := 1
		if at == "before" {
			wantCalls = 0
		}
		if calls != wantCalls || row.State != patch.Field("state") {
			t.Fatalf("requests=%d, state changed=%v", calls, row.State != patch.Field("state"))
		}
		if at == "timeout" || at == "proxy-timeout" {
			if time.Since(start) != 15*time.Second || w.Code != 502 || !strings.Contains(w.Body.String(), "OAuth token refresh timed out after 15000ms") {
				t.Fatalf("elapsed=%v, response=%d %s", time.Since(start), w.Code, w.Body)
			}
			close(release)
			synctest.Wait()
			if sh.Account(row.State.(*j.Object)).Field("refresh_token") != "second" {
				t.Fatal("missing late rotation")
			}
		} else if time.Since(start) != 0 {
			t.Fatalf("cancellation took %v", time.Since(start))
		}
	case at == "terminal":
		if account.Field("state") != "refresh_failed" || account.Field("state_message") != "invalid_grant" || account.Field("accessToken") != nil || w.Code != 400 {
			t.Fatalf("state=%v, response=%d %s", account.Field("state"), w.Code, w.Body)
		}
	case action == "reset", action == "already_redeemed":
		if account.Field("quotaSnapshot") != nil || listErr != context.Canceled || w.Code != 200 {
			t.Fatalf("quota=%v, list error=%v, response=%d %s", account.Field("quotaSnapshot"), listErr, w.Code, w.Body)
		}
	default:
		entry, _ := account.Object("accessToken")
		if account.Field("refresh_token") != "second" || entry.Field("token") != "next" {
			t.Fatalf("missing saved credentials: %d %s", w.Code, w.Body)
		}
		if w.Code != 200 {
			t.Fatalf("expected saved patch, got status %d", w.Code)
		}
	}
}
