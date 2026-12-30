package claudecode_test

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
	cc "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type disconnectStore struct {
	*mock
	cancel context.CancelFunc
}

func (d disconnectStore) SaveState(ctx context.Context, id string, mutate func(any, int64) (any, error)) error {
	d.cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	return d.mock.SaveState(ctx, id, mutate)
}

type recoveryStore struct {
	*mock
	cancel context.CancelFunc
}

func (s recoveryStore) GetByID(ctx context.Context, id string) (*core.VersionedUpstream, error) {
	row, err := s.mock.GetByID(ctx, id)
	if s.gets == 2 {
		s.cancel()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return row, err
}

func TestDisconnectDuringInvalidGrantRecovery(t *testing.T) {
	for _, scenario := range []string{"unchanged", "rotated"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				m := &mock{stored: &s.UpstreamRecord{State: sampleState()}, log: j.NewArray()}
				if scenario == "rotated" {
					state := sampleState()
					account := shared.Account(state)
					account.Set("refreshToken", "second")
					account.Set("accessToken", j.NewObject(j.M("token", "next"),
						j.M("expiresAt", j.Int(time.Now().Add(time.Hour).UnixMilli())), j.M("refreshedAt", "now")))
					m.changes = j.NewObject(j.M("2", state))
				}
				_, err := cc.EnsureAccessToken(ctx, cc.TokenRequest{
					UpstreamID: "sample", Repo: &core.RuntimeRepo{Upstreams: recoveryStore{m, cancel}},
					Fetcher: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
						return &httpx.Response{Status: 400, Body: io.NopCloser(strings.NewReader(`{"error":"invalid_grant"}`))}, nil
					},
				})
				synctest.Wait()
				if !errors.Is(err, context.Canceled) || m.gets != 2 {
					t.Fatalf("reads=%d, error=%v", m.gets, err)
				}
				account := shared.Account(m.stored.State.(*j.Object))
				if scenario == "rotated" {
					if m.saves != 0 || account.Field("state") != "active" || account.Field("refreshToken") != "second" {
						t.Fatal("concurrent rotation should be retained")
					}
				} else if m.saves != 1 || account.Field("state") != "refresh_failed" || account.Field("stateMessage") != "invalid_grant" || account.Field("refreshToken") != "synthetic" {
					t.Fatalf("state=%v, saves=%d", account.Field("state"), m.saves)
				}
			})
		})
	}
}

func TestUnauthorizedPersistence(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	state := sampleState()
	shared.Account(state).Set("accessToken", j.NewObject(j.M("token", "old"),
		j.M("expiresAt", j.Int(time.Now().Add(time.Hour).UnixMilli())), j.M("refreshedAt", "then")))
	store := disconnectStore{&mock{stored: &s.UpstreamRecord{State: state}, log: j.NewArray()}, cancel}
	lease, err := cc.AcquireAccessTokenLease(ctx, cc.TokenRequest{UpstreamID: "sample", Repo: &core.RuntimeRepo{Upstreams: store}})
	if err != nil {
		t.Fatal(err)
	}
	if err := lease.Invalidate(ctx); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil || shared.Account(store.stored.State.(*j.Object)).Field("accessToken") != nil {
		t.Fatal("expected rejected token to be cleared despite disconnect")
	}
}

func TestRefreshPersistenceAfterDisconnect(t *testing.T) {
	for _, tc := range []struct {
		state  string
		status int
		body   string
	}{
		{"active", 200, `{"access_token":"next","refresh_token":"second","scope":"test","expires_in":3600}`},
		{"refresh_failed", 400, `{"error":"invalid_refresh_token"}`},
	} {
		t.Run(tc.state, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				store := disconnectStore{&mock{stored: &s.UpstreamRecord{State: sampleState()}, log: j.NewArray()}, cancel}
				_, err := cc.EnsureAccessToken(ctx, cc.TokenRequest{
					UpstreamID: "sample", Repo: &core.RuntimeRepo{Upstreams: store},
					Fetcher: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
						return &httpx.Response{Status: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
					},
				})
				synctest.Wait()
				account := shared.Account(store.stored.State.(*j.Object))
				if !errors.Is(err, context.Canceled) || store.saves != 1 || account.Field("state") != tc.state {
					t.Fatalf("state=%v, saves=%d, error=%v", account.Field("state"), store.saves, err)
				}
				entry, _ := account.Object("accessToken")
				if tc.status == 200 && (account.Field("refreshToken") != "second" || entry.Field("token") != "next") {
					t.Fatal("missing rotated credentials")
				}
			})
		})
	}
}
