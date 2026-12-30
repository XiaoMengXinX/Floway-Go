package gwruntime_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func TestReauthenticateEachTurn(t *testing.T) {
	t.Parallel()
	_, stores := authFixture(t)
	ctx := t.Context()
	check := func(key, reason string) gwruntime.AuthVars {
		t.Helper()
		vars, failure, err := gwruntime.ResolveAuthenticatedAPIKey(ctx, stores, key)
		if err != nil {
			t.Fatal(err)
		}
		if reason == "" && failure != nil || reason != "" && (failure == nil || failure.Reason != reason) {
			t.Fatalf("expected %q, received %+v", reason, failure)
		}
		return vars
	}
	initial := check("raw-k2", "")
	ttl := int64(86400)
	if err := stores.ClientSettings.Save(ctx, contracts.KeyScope, "k2", contracts.ClientSettingsOverrides{OpenAIResponsesRetentionSeconds: &ttl}); err != nil {
		t.Fatal(err)
	}
	reloaded := check("raw-k2", "")
	if initial.ClientSettings.OpenAIResponsesRetentionSeconds.Value != 0 || reloaded.ClientSettings.OpenAIResponsesRetentionSeconds.Value != ttl {
		t.Fatal("incorrect settings across turns")
	}
	must(stores.APIKeys.Update(ctx, "k2", repo.APIKeyUpdate{Enabled: repo.Some(false)}))
	check("raw-k2", "api_key_disabled")
	must(stores.APIKeys.Update(ctx, "k2", repo.APIKeyUpdate{Enabled: repo.Some(true), Key: repo.Some("rotated")}))
	check("raw-k2", "invalid_api_key")
	check("rotated", "")
	must(stores.APIKeys.SoftDelete(ctx, "k2"))
	check("rotated", "invalid_api_key")
}

func TestRequestScope(t *testing.T) {
	t.Parallel()
	var wg sync.WaitGroup
	resolver := gwruntime.Resolvers{
		Bindings:   func(r *http.Request) *gwruntime.Bindings { return &gwruntime.Bindings{} },
		Background: func(r *http.Request) platform.BackgroundScheduler { return func(work func()) { wg.Go(work) } },
	}
	for _, id := range []string{"one", "two"} {
		ctx, cancel := context.WithCancel(gwruntime.WithAuth(t.Context(), gwruntime.AuthVars{SessionID: id}))
		r := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
		one := must(resolver.GatewayRuntimeBindingsFromContext(r))
		two := must(resolver.GatewayRuntimeBindingsFromContext(r))
		if one == two {
			cancel()
			t.Fatal("cached bindings")
		}
		schedule := must(resolver.BackgroundSchedulerFromContext(r))
		gwruntime.RunBackground(ctx, schedule, func(detached context.Context) error {
			<-ctx.Done()
			if detached.Err() != nil || gwruntime.SessionIDFromContext(detached) != id {
				t.Error("background task lost its request values or received cancellation")
			}
			return nil
		})
		cancel()
	}
	wg.Wait()
}

func TestWebSocketUpgradeHeaders(t *testing.T) {
	t.Parallel()
	headers := []httpx.HeaderLine{{Name: "X-Value", Value: "a"}, {Name: "X-Value", Value: "b"}}
	resolver := gwruntime.Resolvers{Upgrade: func(w http.ResponseWriter, r *http.Request, _ gwruntime.WebSocketHandlers, lines []httpx.HeaderLine) error {
		for _, line := range lines {
			w.Header().Add(line.Name, line.Value)
		}
		w.WriteHeader(http.StatusSwitchingProtocols)
		return nil
	}}
	w := httptest.NewRecorder()
	err := resolver.WebSocketUpgradeResolver()(w, httptest.NewRequest("GET", "/", nil), gwruntime.WebSocketHandlers{}, headers)
	if err != nil || w.Code != 101 || !slices.Equal(w.Header().Values("X-Value"), []string{"a", "b"}) {
		t.Fatalf("upgrade: %d %v %v", w.Code, w.Header(), err)
	}
}

func TestBodyReadError(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest("POST", "/", iotest.ErrReader(io.ErrUnexpectedEOF))
	r.Header.Set("Content-Type", "application/json")
	_, err := gwruntime.Validate(r, "json", zodx.Unknown())
	var problem *zodx.RequestError
	if !errors.As(err, &problem) || problem.Status != 400 || problem.Message != "Malformed JSON in request body" {
		t.Fatalf("read failure: %v", err)
	}
}

func TestRequestPath(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ target, want string }{
		{"/st%75b/a%2Fb/%23%3F%26/%252F?x=1", "/stub/a%2Fb/%23%3F%26/%252F"},
		{"/a%25b", "/a%25b"},
		{"/x%25%2Fy", "/x%25%2Fy"},
	} {
		r := httptest.NewRequest("GET", tc.target, nil)
		if got := gwruntime.RequestPath(r); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.target, got, tc.want)
		}
	}
}

func TestWrappedError(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	err := jsonx.WithCause(errors.New("wrapped"), jsonx.TypeErrorf("cause"))
	if err := gwruntime.InternalErrorResponse(w, r, err); err != nil {
		t.Fatal(err)
	}
	body := must(jsonx.Parse(w.Body.String())).(*jsonx.Object)
	detail, _ := body.Object("error")
	cause, _ := detail.Object("cause")
	if cause.Field("name") != "TypeError" || cause.Field("message") != "cause" {
		t.Fatal(w.Body.String())
	}
}

func TestCredentialSources(t *testing.T) {
	_, stores := authFixture(t)
	platform.InitEnv(func(name string) (string, bool) { return "", false })
	for _, tc := range []struct {
		target  string
		headers http.Header
		wantKey string
	}{
		{"/?k%65y=%EF%BB%BFraw-k2%C2%A0", nil, "k2"},
		{"/?key=%zz", http.Header{"X-Api-Key": {"raw-free"}}, ""},
		{"/?key=raw-k2;extra", http.Header{"X-Api-Key": {"raw-free"}}, ""},
		{"/", http.Header{"X-Api-Key": {"raw-k2", "raw-free"}}, ""},
		{"/", http.Header{"Authorization": {"Bearer\u00a0raw-free"}}, "free"},
	} {
		r := httptest.NewRequest("GET", tc.target, nil)
		r.Header = tc.headers
		auth, failure, err := gwruntime.AuthenticateDataPlaneRequest(r, stores)
		if err != nil {
			t.Fatal(err)
		}
		if tc.wantKey == "" {
			if failure == nil || failure.Reason != "invalid_api_key" {
				t.Errorf("%s: %+v", tc.target, failure)
			}
		} else if failure != nil || must(gwruntime.APIKeyFromContext(auth.Context())).ID != tc.wantKey {
			t.Errorf("%s: %+v", tc.target, failure)
		}
	}
}

func TestCircularArrayCause(t *testing.T) {
	t.Parallel()
	nested := jsonx.NewArray("value")
	cause := jsonx.NewArray(nested, nested)
	nested.Append(cause)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	if err := gwruntime.InternalErrorResponse(w, r, describedError{"Error", "failed", cause}); err != nil {
		t.Fatal(err)
	}
	body := must(jsonx.Parse(w.Body.String())).(*jsonx.Object)
	detail, _ := body.Object("error")
	if got := detail.Field("cause"); got != "value,,value," {
		t.Fatalf("cause = %v", got)
	}
}

func TestAPIKeyAuthReentrantBefore(t *testing.T) {
	db, stores := authFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	must(stores.APIKeys.Update(ctx, "k2", repo.APIKeyUpdate{Enabled: repo.Some(false)}))
	interrupted := errors.New("user lookup interrupted")
	var calls []string
	hooked := repo.New(db, repo.Options{Before: func(ctx context.Context, op string) error {
		calls = append(calls, op)
		if op == "users.getById" {
			if err := db.PingContext(ctx); err != nil {
				return err
			}
			return interrupted
		}
		return nil
	}})
	_, failure, err := gwruntime.ResolveAuthenticatedAPIKey(ctx, hooked, "raw-k2")
	if !errors.Is(err, interrupted) || failure != nil || !slices.Equal(calls, []string{"apiKeys.findByRawKey", "users.getById"}) {
		t.Fatalf("calls %v, failure %v, error %v", calls, failure, err)
	}
}

func TestAPIKeyAuthReadErrors(t *testing.T) {
	db, stores := authFixture(t)
	ctx := t.Context()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, failure, err := gwruntime.ResolveAuthenticatedAPIKey(canceled, stores, "raw-k2"); failure != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled lookup: failure %v, error %v", failure, err)
	}
	must(db.Exec("ALTER TABLE client_settings RENAME TO unavailable_settings"))
	checkStorageError := func(table string) {
		t.Helper()
		_, failure, err := gwruntime.ResolveAuthenticatedAPIKey(ctx, stores, "raw-k2")
		var sqlErr *sqldb.Error
		if failure != nil || !errors.As(err, &sqlErr) || sqlErr.Message != "no such table: "+table {
			t.Fatalf("missing %s: failure %v, error %v", table, failure, err)
		}
		if db.Stats().InUse != 0 {
			t.Fatal("connection still in use")
		}
	}
	checkStorageError("client_settings")
	must(stores.APIKeys.Update(ctx, "k2", repo.APIKeyUpdate{Enabled: repo.Some(false)}))
	if _, failure, err := gwruntime.ResolveAuthenticatedAPIKey(ctx, stores, "raw-k2"); err != nil || failure == nil || failure.Reason != "api_key_disabled" {
		t.Fatalf("disabled key: failure %v, error %v", failure, err)
	}
	must(db.Exec("ALTER TABLE users RENAME TO unavailable_users"))
	checkStorageError("users")
	if _, failure, err := gwruntime.ResolveAuthenticatedAPIKey(ctx, stores, "missing"); err != nil || failure == nil || failure.Reason != "invalid_api_key" {
		t.Fatalf("missing key: failure %v, error %v", failure, err)
	}
}
