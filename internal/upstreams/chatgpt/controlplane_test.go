package chatgpt_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	t "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	control "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	v "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx/zodtest"
)

func controlHandlers(h t.Handlers) {
	const prefix = "chatgptControlPlaneRegistration"
	r := cp.Registration
	h[prefix] = func(c *t.Case) { c.Check(t.AnyOrder(v.Control(r)), nil) }
	h[prefix+".createBodyFields"] = func(c *t.Case) {
		for _, field := range r.CreateBodyFields {
			if field.Name == str(c, 0) {
				val, err := z.Parse(c.Context(), field.Schema, c.JSArg(1))
				if err != nil {
					c.Fatal(err)
				}
				out := j.NewObject(j.M("success", true))
				out.Define("data", val)
				c.CheckJS(out)
				return
			}
		}
		c.Fatal("unknown field")
	}
	h[prefix+".normalizeConfig"] = func(c *t.Case) { c.Check(r.NormalizeConfig(v.Record(arg(c, 0)))) }
	h[prefix+".mergeConfigPatch"] = func(c *t.Case) { c.Check(r.MergeConfigPatch(arg(c, 0).Field("config"), c.Arg(1))) }
	h[prefix+".validateCreateState"] = func(c *t.Case) { c.Check(r.ValidateCreateState(c.Arg(0))) }
	h[prefix+".normalizeImportState"] = func(c *t.Case) { c.Check(r.NormalizeImportState(c.Arg(0))) }
	h[prefix+".serializeBlueprint"] = func(c *t.Case) { c.Check(r.SerializeBlueprint(arg(c, 0)), nil) }
	for name, fn := range map[string]control.RecordSerializer{"serializeRedacted": r.SerializeRedacted, "serializeFull": r.SerializeFull} {
		h[prefix+"."+name] = func(c *t.Case) {
			base := j.NewObject(
				j.M("id", "up_c"),
				j.M("name", "C"),
				j.M("enabled", true),
				j.M("usage_refresh_interval_minutes", j.Int(0)),
				j.M("sort_order", j.Int(0)),
				j.M("created_at", "a"),
				j.M("updated_at", "b"),
				j.M("option_overrides", j.NewObject()),
				j.M("option_defaults", nil),
				j.M("disabled_public_model_ids", j.NewArray()),
				j.M("proxy_fallback_list", j.NewArray()),
				j.M("model_prefix", nil),
				j.M("hue", j.Int(210)),
			)
			c.Check(fn(base, v.Record(arg(c, 0)), nil))
		}
	}
	h["chatgptImportExchangeBody"] = zodtest.SafeParse(cp.ImportExchangeBody)
	platform.InitEnv(func(string) (string, bool) { return "", false })
	h["controlPlaneRoutes"] = func(c *t.Case) { fixed(c, func(tb *testing.T) { route(tb, c) }) }
}

func route(tb *testing.T, c *t.Case) {
	f := mock(c)
	path := v.Text(c.Raw, "route")
	deps := control.RouteDeps{FullUpstreamActionError: func(_ *j.Object, id string) (int, string) {
		f.logs.Append(j.NewArray("access", id))
		denied := v.Obj(c.Raw, "accessError")
		return int(v.Float(denied, "status")), v.Text(denied, "error")
	}, SaveUpstream: func(_ context.Context, change control.Change) (*s.UpstreamRecord, error) {
		f.logs.Append(j.NewArray("saveUpstream", change.Previous.ID, *change.RuntimeLocation))
		f.row.UpstreamRecord = *change.Next
		return change.Next, nil
	}}
	load := func(ctx context.Context, id string) (*repo.StoredUpstream, error) {
		row, err := f.GetByID(ctx, id)
		if row == nil {
			return nil, err
		}
		return &repo.StoredUpstream{UpstreamRecord: row.UpstreamRecord, Version: row.Version}, nil
	}
	rt := cp.NewRoutes(deps, cp.Services{
		Storage: func() (*core.RuntimeRepo, func(context.Context, string) (*repo.StoredUpstream, error), error) {
			return f.repo(), load, nil
		},
		Resolve: func(ctx context.Context, opts control.FetcherOptions) (httpx.Fetcher, error) {
			for _, proxy := range opts.Override {
				if !s.IsDirectFallbackID(proxy.ID) {
					return nil, fmt.Errorf("unknown proxy id in fallback list: %s", proxy.ID)
				}
			}
			return f.fetch, nil
		},
	})
	ctx := gw.WithAuth(tb.Context(), gw.AuthVars{User: &repo.User{ID: 1, Username: "test"}})
	r := httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader(common.JSONText(c.Field("body"))))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, r)
	raw, err := j.Parse(w.Body.String())
	if err != nil {
		tb.Fatal(err)
	}
	body := raw.(*j.Object)
	if w.Code == 500 {
		detail := v.Obj(body, "error")
		body = j.NewObject(j.M("name", detail.Field("name")), j.M("message", detail.Field("message")))
	}
	want := c.Field("result").(*j.Object)
	c.Diff("result", want, j.NewObject(j.M("status", j.Int(int64(w.Code))), j.M("body", body)))
	if after, ok := c.Field("storedAfter").(*j.Object); ok {
		if f.row == nil {
			tb.Fatal("missing record")
		}
		c.Diff("storedAfter", after, j.NewObject(j.M("config", f.row.Config), j.M("state", f.row.State), j.M("updatedAt", f.row.UpdatedAt)))
	} else if f.row != nil {
		tb.Error("unexpected stored record")
	}
	f.check(c)
}
