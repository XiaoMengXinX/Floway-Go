package controlplane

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
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/copilot/fixture"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	v "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx/zodtest"
)

func TestVectors(t *testing.T) {
	r := Registration
	platform.InitEnv(func(string) (string, bool) { return "", false })
	platform.InitFetch(func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return nil, errors.New("unexpected platform fetch")
	}, platform.FetchOptions{})
	tv.Run(t, tv.Handlers{
		"constants": func(c *tv.Case) {
			out := v.Control(r)
			list := j.NewArray()
			for _, f := range r.CreateBodyFields {
				list.Append(f.Name)
			}
			out.Set("createBodyFields", list)
			c.Check(out, nil)
		},
		"createBodyFields":                zodtest.SafeParse(z.Object(r.CreateBodyFields...)),
		"normalizeConfig":                 func(c *tv.Case) { c.Check(r.NormalizeConfig(v.Record(v.Arg(c, 0)))) },
		"normalizeImportConfig":           func(c *tv.Case) { c.Check(r.NormalizeImportConfig(v.Record(v.Arg(c, 0)))) },
		"mergeConfigPatch":                func(c *tv.Case) { c.Check(r.MergeConfigPatch(c.Arg(0), c.Arg(1))) },
		"validateCreateState":             func(c *tv.Case) { c.Check(r.ValidateCreateState(c.JSArg(0))) },
		"serializeRedacted":               v.Serialize(r.SerializeRedacted),
		"serializeFull":                   v.Serialize(r.SerializeFull),
		"serializeBlueprint":              func(c *tv.Case) { c.Check(r.SerializeBlueprint(v.Arg(c, 0)), nil) },
		"createCopilotControlPlaneRoutes": checkRoute,
	})
}

type proxies struct{}

func (proxies) List(context.Context) ([]*repo.Proxy, error) { return nil, nil }
func wireRecord(r *s.UpstreamRecord, version int64) *j.Object {
	list := j.NewArray()
	for _, e := range r.ProxyFallbackList {
		list.Append(e.Object())
	}
	disabled := j.NewArray()
	for _, id := range r.DisabledPublicModelIDs {
		disabled.Append(id)
	}
	return j.NewObject(
		j.M("id", r.ID),
		j.M("kind", r.Kind),
		j.M("name", r.Name),
		j.M("enabled", r.Enabled),
		j.M("usageRefreshIntervalMinutes", j.Float(r.UsageRefreshIntervalMinutes)),
		j.M("sortOrder", j.Float(r.SortOrder)),
		j.M("createdAt", r.CreatedAt),
		j.M("updatedAt", r.UpdatedAt),
		j.M("config", r.Config),
		j.M("state", r.State),
		j.M("optionOverrides", r.OptionOverrides),
		j.M("disabledPublicModelIds", disabled),
		j.M("proxyFallbackList", list),
		j.M("modelPrefix", tv.Normalize(r.ModelPrefix)),
		j.M("hue", j.Float(r.Hue)),
		j.M("version", j.Int(version)),
	)
}

func checkRoute(c *tv.Case) {
	synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
		local := *c
		local.TB = t
		c := &local
		m := &fixture.Mock{Row: v.Obj(c.Raw, "row"), Control: true}
		m.Begin(c.Raw)
		svc := RouteServices{Resolve: func(ctx context.Context, opts cp.FetcherOptions) (httpx.Fetcher, *core.RuntimeRepo, error) {
			if opts.UpstreamID != nil || *opts.RuntimeLocation != "LOCAL" {
				t.Fatal("unexpected fetch options")
			}
			_, err := dial.NewDetachedFetcher(ctx, opts.Override, opts.RuntimeLocation, &dial.Stores{Proxies: proxies{}})
			return m.Fetch, m.Repo(), err
		},
			GetStored: func(ctx context.Context, id string) (*repo.StoredUpstream, error) {
				row, err := m.GetByID(ctx, id)
				if row == nil || err != nil {
					return nil, err
				}
				return &repo.StoredUpstream{UpstreamRecord: row.UpstreamRecord, Version: row.Version}, nil
			}, Scheduler: func(*http.Request) platform.BackgroundScheduler { return func(fn func()) { fn() } }}
		deps := cp.RouteDeps{FullUpstreamActionError: func(_ *j.Object, id string) (int, string) {
			m.Event("access", id)
			denied := v.Obj(c.Raw, "denied")
			return int(v.Float(denied, "status")), field(denied, "error")
		},
			SaveUpstream: func(_ context.Context, input cp.Change) (*s.UpstreamRecord, error) {
				if input.Scheduler == nil {
					t.Error("missing scheduler")
				}
				m.Event("saveUpstream", j.NewObject(j.M("previous", wireRecord(input.Previous, input.PreviousVersion)), j.M("next", wireRecord(input.Next, input.PreviousVersion)), j.M("runtimeLocation", *input.RuntimeLocation)))
				if c.Raw.Field("saveFails") == true {
					return nil, errors.New("Concurrent upstream modification")
				}
				return input.Next, nil
			}}
		ctx := gw.WithAuth(t.Context(), gw.AuthVars{User: &repo.User{ID: 1, Username: "test"}})
		req := httptest.NewRequestWithContext(ctx, "POST", field(c.Raw, "path"), strings.NewReader(common.JSONText(c.Raw.Field("body"))))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		svc.Handler(deps).ServeHTTP(res, req)
		body, err := j.Parse(res.Body.String())
		if err != nil {
			t.Fatal(err)
		}
		if e := v.Obj(asObject(body), "error"); e.Field("type") == "internal_error" {
			body = j.NewObject(j.M("internalError", j.NewObject(j.M("name", e.Field("name")), j.M("message", e.Field("message")))))
		}
		c.Check(j.NewObject(j.M("status", j.Int(int64(res.Code))), j.M("body", body)), nil)
		m.Check(c)
	})
}

func asObject(v any) *j.Object { o, _ := v.(*j.Object); return o }
