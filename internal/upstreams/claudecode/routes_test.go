package claudecode_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	control "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	h "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
)

func (m *mock) List(context.Context) ([]*repo.Proxy, error) { return nil, nil }
func routes(c *tv.Case, m *mock) {
	deps := cp.RouteDeps{
		FullUpstreamActionError: func(subject *j.Object, id string) (int, string) {
			if h.Float(subject, "id") != 1 {
				c.Error("unexpected user")
			}
			m.record("access", id)
			denied := h.Obj(c.Raw, "accessError")
			return int(h.Float(denied, "status")), h.Text(denied, "error")
		},
		SaveUpstream: func(_ context.Context, change cp.Change) (*s.UpstreamRecord, error) {
			if change.Scheduler == nil || change.PreviousVersion != 1 || change.Previous.ID != change.Next.ID {
				c.Error("incorrect refresh context or previous record")
			}
			m.record("saveUpstream", change.Next.ID, *change.RuntimeLocation)
			m.stored = change.Next
			return m.stored, nil
		},
	}
	services := control.RouteServices{
		Resolve: func(ctx context.Context, opts cp.FetcherOptions) (httpx.Fetcher, *core.RuntimeRepo, error) {
			if opts.RuntimeLocation == nil || *opts.RuntimeLocation != "LOCAL" {
				c.Error("incorrect runtime location")
			}
			if opts.UpstreamID != nil && *opts.UpstreamID == "" {
				c.Error("draft passed an empty upstream ID")
			}
			_, err := dial.NewDetachedFetcher(ctx, opts.Override, opts.RuntimeLocation, &dial.Stores{Proxies: m})
			return m.fetch, m.repo(), err
		},
		GetStored: func(ctx context.Context, id string) (*repo.StoredUpstream, error) {
			row, err := m.GetByID(ctx, id)
			if row == nil {
				return nil, err
			}
			return &repo.StoredUpstream{UpstreamRecord: row.UpstreamRecord, Version: row.Version}, err
		},
		Scheduler: func(*http.Request) platform.BackgroundScheduler { return func(work func()) { work() } },
	}
	ctx := gw.WithAuth(c.Context(), gw.AuthVars{User: &repo.User{ID: 1, Username: "test"}})
	req := httptest.NewRequestWithContext(ctx, "POST", h.Text(c.Raw, "route"), strings.NewReader(common.JSONText(c.Field("body"))))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	services.Handler(deps).ServeHTTP(w, req)
	data, err := j.Parse(w.Body.String())
	if err != nil {
		c.Fatal(err)
	}
	body := data.(*j.Object)
	if w.Code == 500 {
		detail := h.Obj(body, "error")
		body = j.NewObject(j.M("name", detail.Field("name")), j.M("message", detail.Field("message")))
	}
	c.Check(j.NewObject(j.M("status", j.Int(int64(w.Code))), j.M("body", body)), nil)
	if m.stored != nil {
		c.Diff("storedAfter", c.Raw.Field("storedAfter"), j.NewObject(j.M("config", m.stored.Config), j.M("state", m.stored.State), j.M("updatedAt", m.stored.UpdatedAt)))
	} else if c.Raw.Has("storedAfter") {
		c.Error("missing stored upstream")
	}
}
