package chatgpt_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	g "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt"
	sh "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func expiredAccount(t *testing.T) (*fixture, g.AccountRef) {
	t.Helper()
	data, err := g.ImportManual(j.NewObject(j.M("account_id", "sample"), j.M("access_token", "old"), j.M("refresh_token", "first"), j.M("expires_at", j.Int(1))))
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{row: &core.VersionedUpstream{UpstreamRecord: s.UpstreamRecord{State: data.Field("state")}}, logs: j.NewArray()}
	return f, g.AccountRef{Repo: f.repo(), UpstreamID: "test-upstream", AccountID: "sample"}
}

func grant() *httpx.Response {
	return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"next","refresh_token":"second","expires_in":3600}`))}
}

func TestRefreshSurvivesCallerCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, ref := expiredAccount(t)
		time.Sleep(time.Second)
		started, release := make(chan struct{}), make(chan struct{})
		var requests atomic.Int32
		opt := g.AccessOptions{
			Detach: func(work func()) error { go work(); return nil },
			Fetcher: func(ctx context.Context, _ string, _ httpx.FetchInit) (*httpx.Response, error) {
				if requests.Add(1) == 1 {
					close(started)
				}
				select {
				case <-ctx.Done():
					return nil, context.Cause(ctx)
				case <-release:
					return grant(), nil
				}
			},
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		first := make(chan error, 1)
		go func() { _, err := ref.EnsureAccessToken(ctx, opt); first <- err }()
		<-started
		second := make(chan error, 1)
		go func() {
			token, err := ref.EnsureAccessToken(t.Context(), opt)
			if err == nil && token.Field("token") != "next" {
				err = errors.New("unexpected token after rotation")
			}
			second <- err
		}()
		synctest.Wait()
		cancel()
		err := <-first
		close(release)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("first caller got %v", err)
		}
		if err := <-second; err != nil {
			t.Fatal(err)
		}
		if requests.Load() != 1 || f.logs.Len() != 3 {
			t.Fatalf("requests = %d, repo calls = %d", requests.Load(), f.logs.Len())
		}
		rotation := sh.Account(f.logs.At(1).(*j.Array).At(2).(*j.Object))
		old, _ := rotation.Object("accessToken")
		if rotation.Field("refresh_token") != "second" || old.Field("token") != "old" {
			t.Fatal("expected refresh rotation before access token save")
		}
		retained, err := ref.Invalidate(t.Context(), "old")
		if err != nil || retained.Field("token") != "next" {
			t.Fatalf("invalidating stale token affected current entry: %v", err)
		}
	})
}

func TestRefreshAccountReplaced(t *testing.T) {
	f, ref := expiredAccount(t)
	var warning string
	defer g.CaptureLogs(func(level string, args ...any) {
		if level == "warn" {
			warning = args[0].(string)
		}
	})()
	replacement := j.NewObject(j.M("chatgptAccountId", "replacement"))
	state := sh.ReplaceAccount(f.row.State.(*j.Object), 0, replacement)
	token, err := ref.EnsureAccessToken(t.Context(), g.AccessOptions{
		Fetcher: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
			f.row.State = state
			return grant(), nil
		},
	})
	if err != nil || token.Field("token") != "next" {
		t.Fatalf("refresh result: %v", err)
	}
	if f.row.State != state || f.logs.Len() != 3 {
		t.Fatal("expected two unchanged saves for the replacement account")
	}
	if warning != "ensureChatGPTAccessToken: ChatGPT account sample not found in upstream test-upstream" {
		t.Fatalf("warning = %q", warning)
	}
}

func TestCallerMetadata(t *testing.T) {
	identity := g.RequestIdentity{
		InstallationID:  "device",
		SessionID:       "sess",
		ThreadID:        "thread",
		ClientRequestID: "thread",
		TurnID:          "turn",
		WindowID:        "thread:0",
	}
	payload := j.NewObject(j.M("input", j.NewArray()))
	body := g.ResponsesBody(payload, "sample", identity, `{"t":1}`, nil)
	metadata, _ := body.Object("client_metadata")
	if metadata.Field("x-codex-installation-id") != "device" || metadata.Field("session_id") != "sess" ||
		metadata.Field("thread_id") != "thread" || metadata.Field("x-codex-window-id") != "thread:0" ||
		metadata.Field("turn_id") != "turn" || metadata.Field("x-codex-turn-metadata") != `{"t":1}` ||
		metadata.Has(g.LiteMetadataKey) || body.Field("prompt_cache_key") != "thread" {
		t.Fatal("unexpected default metadata")
	}
	caller := j.NewObject(j.M("thread_id", "caller"), j.M("extra", true), j.M("__proto__", true))
	out := g.WebSocketBody(payload, "sample", identity, `{"t":1}`, caller, true)
	got, _ := out.Object("client_metadata")
	if got.Field("thread_id") != "thread" || got.Field("extra") != true || got.Has("__proto__") || got.Field(g.LiteMetadataKey) != "true" || caller.Has(g.LiteMetadataKey) {
		t.Fatal("unexpected caller metadata after lite encoding")
	}
	if plain := g.ResponsesBody(payload, "sample", identity, `{"t":1}`, caller); plain.Field("client_metadata").(*j.Object).Has(g.LiteMetadataKey) {
		t.Fatal("unexpected lite metadata on HTTP body")
	}
}

type disappearingStore struct {
	*fixture
	unchanged bool
}

func (store *disappearingStore) SaveState(ctx context.Context, id string, mutate func(any, int64) (any, error)) error {
	if sh.Account(store.row.State.(*j.Object)).Field("refresh_token") == "first" {
		return store.fixture.SaveState(ctx, id, mutate)
	}
	next, err := mutate(store.row.State, store.row.Version)
	if err != nil {
		return err
	}
	store.unchanged = next == store.row.State
	return &s.UpstreamGoneError{UpstreamID: id}
}

func TestRefreshKeepsMergedTokenWhenStoreDisappears(t *testing.T) {
	f, ref := expiredAccount(t)
	store := &disappearingStore{fixture: f}
	ref.Repo.Upstreams = store
	defer g.CaptureLogs(f.log)()
	got, err := ref.EnsureAccessToken(t.Context(), g.AccessOptions{Fetcher: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		newer := j.NewObject(j.M("refreshedAt", time.Now().Add(time.Hour).UTC().Format(time.RFC3339)), j.M("token", "sibling"), j.M("expiresAt", j.Int(time.Now().Add(2*time.Hour).UnixMilli())))
		f.row.State = sh.ReplaceAccount(f.row.State.(*j.Object), 0, j.NewObject(j.M("accessToken", newer)))
		return grant(), nil
	}})
	if err != nil || got.Field("token") != "sibling" || !store.unchanged {
		t.Fatalf("token %v, unchanged %v, err %v", got, store.unchanged, err)
	}
}

func TestLeaseRejectsExpiringSibling(t *testing.T) {
	f, ref := expiredAccount(t)
	account := sh.Account(f.row.State.(*j.Object))
	account.Set("refresh_token", nil)
	entry, _ := account.Object("accessToken")
	entry.Set("expiresAt", j.Int(time.Now().Add(time.Hour).UnixMilli()))
	lease, err := ref.AcquireLease(t.Context(), g.AccessOptions{InitialAccount: account})
	if err != nil {
		t.Fatal(err)
	}
	other := entry.ShallowCopy()
	other.Set("token", "sibling")
	other.Set("expiresAt", j.Int(time.Now().Add(time.Minute).UnixMilli()))
	account.Set("accessToken", other)
	if got, err := lease.InvalidateAndCheckSibling(t.Context()); err != nil || got != nil {
		t.Fatalf("sibling %v, err %v", got, err)
	}
}
