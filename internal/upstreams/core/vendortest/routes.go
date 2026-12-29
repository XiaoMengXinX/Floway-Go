package vendortest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane/usageapi"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func (f *Fixture) List(context.Context) ([]*repo.Proxy, error) {
	f.record("proxies.list")
	return nil, nil
}

func (f *Fixture) resolve(ctx context.Context, opts cp.FetcherOptions) (httpx.Fetcher, *core.RuntimeRepo, error) {
	if opts.RuntimeLocation == nil || *opts.RuntimeLocation != "HKG" {
		f.t.Error("wrong runtime location")
	}
	stores := &dial.Stores{Proxies: f}
	if opts.Override != nil || opts.UpstreamID == nil {
		if _, err := dial.NewDetachedFetcher(ctx, opts.Override, opts.RuntimeLocation, stores); err != nil {
			return nil, nil, err
		}
	} else {
		row, err := f.GetByID(ctx, *opts.UpstreamID)
		if err != nil {
			return nil, nil, err
		}
		var snapshots []*s.UpstreamSnapshot
		if row != nil {
			snapshots = append(snapshots, s.ToUpstreamSnapshot(&row.UpstreamRecord, row.Version))
		}
		get, err := dial.NewPerRequestFetcher(ctx, opts.RuntimeLocation, snapshots, stores)
		if err != nil {
			return nil, nil, err
		}
		if _, err = get(*opts.UpstreamID); err != nil {
			return nil, nil, err
		}
	}
	return f.Fetch, f.Repo(), nil
}

func Route(newRoutes func(cp.RouteDeps, usageapi.Resolver) http.Handler) func(*tv.Case) {
	platform.InitEnv(func(key string) (string, bool) { return "hkg", key == "RUNTIME_LOCATION" })
	platform.InitFetch(func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return nil, errors.New("unexpected platform fetch")
	}, platform.FetchOptions{})
	return func(c *tv.Case) {
		f := fixture(c)
		synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
			f.start(t, c.Raw)
			deps := cp.RouteDeps{FullUpstreamActionError: func(user *j.Object, id string) (int, string) {
				f.record("fullUpstreamActionError", id)
				denied := Obj(c.Raw, "accessError")
				return int(Float(denied, "status")), Text(denied, "error")
			}}
			ctx := gwruntime.WithAuth(t.Context(), gwruntime.AuthVars{User: &repo.User{ID: 1, Username: "test"}})
			r := httptest.NewRequestWithContext(ctx, "POST", "/usage", strings.NewReader(Text(c.Raw, "body")))
			if typ, ok := c.Raw.Get("contentType"); !ok {
				r.Header.Set("Content-Type", "application/json")
			} else if typ != nil {
				r.Header.Set("Content-Type", typ.(string))
			}
			w := httptest.NewRecorder()
			newRoutes(deps, f.resolve).ServeHTTP(w, r)
			for key, got := range map[string]any{"status": w.Code, "contentType": w.Header().Get("Content-Type"), "body": w.Body.String()} {
				if diff := tv.Diff(f.expect.Field(key), got); diff != "" {
					t.Errorf("%s: %s", key, diff)
				}
			}
			f.check(t)
		})
		f.final(c)
	}
}
