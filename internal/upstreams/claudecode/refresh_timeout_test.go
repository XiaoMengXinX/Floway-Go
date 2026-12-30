package claudecode_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	cc "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type pausedTokenStore struct {
	*mock
	release chan struct{}
}

func (s pausedTokenStore) SaveState(ctx context.Context, id string, mutate func(any, int64) (any, error)) error {
	<-s.release
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.mock.SaveState(ctx, id, mutate)
}

func TestRefreshTimeoutDuringSave(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"rotation", 200, `{"access_token":"next","refresh_token":"second","scope":"test","expires_in":3600}`},
		{"terminal", 400, `{"error":"invalid_refresh_token"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := &mock{stored: &s.UpstreamRecord{State: sampleState()}, log: j.NewArray()}
				store := pausedTokenStore{m, make(chan struct{})}
				_, err := cc.EnsureAccessToken(t.Context(), cc.TokenRequest{
					UpstreamID: "sample", Repo: &core.RuntimeRepo{Upstreams: store},
					Fetcher: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
						return &httpx.Response{Status: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
					},
				})
				var timeout *core.OAuthRefreshTimeoutError
				if !errors.As(err, &timeout) || timeout.TimeoutMs != 15000 {
					t.Errorf("refresh error = %v", err)
				}
				synctest.Wait()
				close(store.release)
				synctest.Wait()
				account := shared.Account(m.stored.State.(*j.Object))
				if m.saves != 1 || (tc.status == 200 && account.Field("refreshToken") != "second") || (tc.status == 400 && account.Field("state") != "refresh_failed") {
					t.Fatalf("expected save to complete after timeout, saves=%d, state=%v", m.saves, account.Field("state"))
				}
			})
		})
	}
}
