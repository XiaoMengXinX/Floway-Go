package vertex_test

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
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/vertex"
)

func tokenRequest(t *testing.T, fetch httpx.Fetcher) vertex.TokenRequest {
	t.Helper()
	credentials, err := vertex.ParseCredentials(`{"type":"authorized_user","client_id":"id","client_secret":"secret","refresh_token":"refresh"}`)
	if err != nil {
		t.Fatal(err)
	}
	id := t.Name()
	rows := jsonx.NewObject(jsonx.M(id, jsonx.NewObject(jsonx.M("version", jsonx.Int(1)), jsonx.M("state", nil))))
	return vertex.TokenRequest{
		UpstreamID: id, Version: 1, Credentials: credentials, Fetcher: fetch,
		Repo:   &tokenRepo{rows: rows, trace: jsonx.NewArray()},
		Detach: func(work func()) error { go work(); return nil },
	}
}

func TestDetachedRefreshSurvivesCallerCancellation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reader, writer := io.Pipe()
		defer writer.Close()
		var calls atomic.Int32
		req := tokenRequest(t, func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
			if calls.Add(1) != 1 {
				return nil, errors.New("unexpected second exchange")
			}
			return &httpx.Response{Status: 200, Body: reader}, nil
		})
		type result struct {
			lease vertex.Lease
			err   error
		}
		start := func(ctx context.Context, req vertex.TokenRequest) <-chan result {
			done := make(chan result, 1)
			go func() {
				lease, err := vertex.AcquireAccessToken(ctx, req)
				done <- result{lease, err}
			}()
			return done
		}
		ctx, cancel := context.WithCancelCause(t.Context())
		first := start(ctx, req)
		if _, err := io.WriteString(writer, `{"access_token":"shared",`); err != nil {
			t.Fatal(err)
		}
		other := req
		other.Repo = &tokenRepo{saveError: "caller B"}
		second := start(t.Context(), other)
		synctest.Wait()
		reason := errors.New("caller left")
		cancel(reason)
		if got := <-first; got.err != reason {
			t.Fatalf("cancelled caller got %v", got.err)
		}
		if _, err := io.WriteString(writer, `"expires_in":3600}`); err != nil {
			t.Fatal(err)
		}
		writer.Close()
		got := <-second
		if got.err != nil || !got.lease.FreshlyMinted || got.lease.Token != "shared" || calls.Load() != 1 {
			t.Fatalf("second caller got %+v after %d exchanges", got, calls.Load())
		}
		cached, err := vertex.AcquireAccessToken(ctx, req)
		if err != nil || cached.FreshlyMinted || cached.Token != "shared" {
			t.Fatalf("cache hit after cancellation: %+v %v", cached, err)
		}
		if err := got.lease.Invalidate(t.Context()); err == nil || err.Error() != "caller B" {
			t.Fatalf("invalidate used wrong repo: %v", err)
		}
	})
}

func TestPersistSkipsMalformedStoredState(t *testing.T) {
	t.Parallel()
	creds, err := vertex.ParseCredentials(`{"type":"authorized_user","client_id":"id","client_secret":"secret","refresh_token":"refresh"}`)
	if err != nil {
		t.Fatal(err)
	}
	malformed := jsonx.NewObject(jsonx.M("x", jsonx.Int(1)))
	repo := &tokenRepo{rows: jsonx.NewObject(jsonx.M("malformed", jsonx.NewObject(
		jsonx.M("version", jsonx.Int(1)),
		jsonx.M("state", malformed),
	))), trace: jsonx.NewArray()}
	req := vertex.TokenRequest{
		UpstreamID: "malformed", Version: 1, Credentials: creds, Repo: repo, ForceRefresh: true,
		Fetcher: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
			return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"tok","expires_in":3600}`))}, nil
		},
		Detach: func(work func()) error { go work(); return nil },
	}
	var persistErr error
	req.OnPersistError = func(err error) { persistErr = err }
	lease, err := vertex.AcquireAccessToken(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if lease.Token != "tok" || !lease.FreshlyMinted {
		t.Fatalf("unexpected lease %+v", lease)
	}
	if persistErr == nil || !strings.Contains(persistErr.Error(), "unexpected key 'x'") {
		t.Fatalf("unexpected persist error %v", persistErr)
	}
	row, _ := repo.rows.Object("malformed")
	if !jsonx.Equal(row.Field("state"), malformed) {
		t.Fatalf("stored state changed to %v", row.Field("state"))
	}
}

func TestDetachedRefreshTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		req := tokenRequest(t, func(ctx context.Context, _ string, _ httpx.FetchInit) (*httpx.Response, error) {
			<-ctx.Done()
			return nil, context.Cause(ctx)
		})
		start := time.Now()
		_, err := vertex.AcquireAccessToken(t.Context(), req)
		var timeout *core.OAuthRefreshTimeoutError
		if !errors.As(err, &timeout) || !httpx.IsFailoverTransportError(err) || time.Since(start) != 15*time.Second {
			t.Fatalf("refresh ended after %v with %v", time.Since(start), err)
		}
	})
}

type delayedSaveRepo struct {
	core.UpstreamStateRepo
	saved chan error
}

func (r delayedSaveRepo) SaveState(ctx context.Context, id string, mutate func(jsonx.Value, int64) (jsonx.Value, error)) error {
	time.Sleep(2 * time.Second)
	err := ctx.Err()
	if err == nil {
		err = r.UpstreamStateRepo.SaveState(ctx, id, mutate)
	}
	r.saved <- err
	return err
}
func TestRefreshTimeoutDuringSave(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		req := tokenRequest(t, func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
			time.Sleep(14 * time.Second)
			return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"issued","expires_in":3600}`))}, nil
		})
		repo := delayedSaveRepo{req.Repo, make(chan error, 1)}
		req.Repo = repo
		_, err := vertex.AcquireAccessToken(t.Context(), req)
		var timeout *core.OAuthRefreshTimeoutError
		if !errors.As(err, &timeout) {
			t.Fatalf("refresh: %v", err)
		}
		if err := <-repo.saved; err != nil {
			t.Fatal(err)
		}
		row, err := repo.GetByID(t.Context(), req.UpstreamID)
		if err != nil {
			t.Fatal(err)
		}
		state, err := vertex.ReadUpstreamState(row.State)
		if err != nil || state.AccessToken == nil || state.AccessToken.Token != "issued" {
			t.Fatal(state, err)
		}
	})
}
func TestRawState(t *testing.T) {
	n, _ := jsonx.RawNumber("1.0")
	if _, err := vertex.ReadUpstreamState(n); err == nil || err.Error() != "VertexUpstreamState has unexpected key 'rawJSON'" {
		t.Fatal(err)
	}
}
