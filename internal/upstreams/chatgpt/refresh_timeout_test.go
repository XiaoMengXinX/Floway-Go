package chatgpt_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	g "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type pausedTokenStore struct {
	*fixture
	pauseAt int
	pause   func()
}

func (s *pausedTokenStore) SaveState(ctx context.Context, id string, mutate func(any, int64) (any, error)) error {
	s.pauseAt--
	if s.pauseAt == 0 {
		s.pause()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.fixture.SaveState(ctx, id, mutate)
}

func TestRefreshTimeoutDuringSave(t *testing.T) {
	for i, name := range []string{"rotation", "access"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, ref := expiredAccount(t)
				time.Sleep(time.Millisecond) // Ensure refreshedAt is newer than the imported token.
				release := make(chan struct{})
				ref.Repo.Upstreams = &pausedTokenStore{f, i + 1, func() { <-release }}
				_, err := ref.EnsureAccessToken(t.Context(), g.AccessOptions{
					Fetcher: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) { return grant(), nil },
				})
				var timeout *core.OAuthRefreshTimeoutError
				if !errors.As(err, &timeout) || timeout.TimeoutMs != 15000 {
					t.Errorf("refresh error = %v", err)
				}
				synctest.Wait()
				close(release)
				synctest.Wait()
				account := shared.Account(f.row.State.(*j.Object))
				entry, _ := account.Object("accessToken")
				if f.logs.Len() != f.reads+2 || account.Field("refresh_token") != "second" || entry.Field("token") != "next" {
					t.Fatalf("expected both writes to complete after timeout, saves=%d", f.logs.Len()-f.reads)
				}
			})
		})
	}
}

func TestRefreshPersistenceAfterDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, ref := expiredAccount(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		ref.Repo.Upstreams = &pausedTokenStore{f, 1, cancel}
		time.Sleep(time.Millisecond)
		_, err := ref.EnsureAccessToken(ctx, g.AccessOptions{
			Fetcher: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) { return grant(), nil },
		})
		synctest.Wait()
		account := shared.Account(f.row.State.(*j.Object))
		entry, _ := account.Object("accessToken")
		if !errors.Is(err, context.Canceled) || account.Field("refresh_token") != "second" || entry.Field("token") != "next" {
			t.Fatalf("expected caller cancellation and both rotated tokens, got error %v", err)
		}
	})
}

func TestRefreshTimeoutDuringRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, ref := expiredAccount(t)
		ref.Repo.Upstreams = disconnectStore{f, func() {}}
		release := make(chan struct{})
		attempts := 0
		_, err := ref.EnsureAccessToken(t.Context(), g.AccessOptions{
			Fetcher: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
				attempts++
				if attempts == 1 {
					<-release
					return &httpx.Response{Status: 400, Body: io.NopCloser(strings.NewReader(`{"error":"invalid_grant"}`))}, nil
				}
				return grant(), nil
			},
		})
		var timeout *core.OAuthRefreshTimeoutError
		if !errors.As(err, &timeout) || timeout.TimeoutMs != 15000 {
			t.Errorf("refresh error = %v", err)
		}
		synctest.Wait()
		shared.Account(f.row.State.(*j.Object)).Set("refresh_token", "sibling")
		close(release)
		synctest.Wait()
		account := shared.Account(f.row.State.(*j.Object))
		entry, _ := account.Object("accessToken")
		if attempts != 2 || f.reads != 3 || f.logs.Len() != f.reads+2 || account.Field("refresh_token") != "second" || entry.Field("token") != "next" {
			t.Fatalf("expected recovery after sibling rotation, attempts=%d reads=%d saves=%d", attempts, f.reads, f.logs.Len()-f.reads)
		}
	})
}
