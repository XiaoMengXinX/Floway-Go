package upstreams

import (
	"context"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func fetchModelsDeps(t *testing.T, mode string) Deps {
	t.Helper()
	ctx := t.Context()
	mod, err := host.LoadServerModule(ctx, "file:///fetch-models-test.mjs", plugins.LoadOptions{HostImport: host.ServerImport, Source: `
		class Model {
			id="m5"; kind="generation"; endpoints={openaiChatCompletions:{}}; limits={}
		}
		export default ()=>({
			setup(){},
			requiresNetworkForModels:()=>false,
			async getModels(u,{manualModels}){
				if(manualModels.length!==(this.catalogMode==="remote"?0:1))throw Error("manualModels")
				const m=new Model()
				m.upstreamModelId="up-5"
				switch(u.id){
					case "null":return [null]
					case "undefined":return [undefined]
					case "mixed-null":return [m,null,1]
					case "incomplete":return [new Model()]
					case "number":return [1]
					case "mixed":return [m,1]
					case "missing":delete m.limits;return [m]
					case "complete":return [m]
				}
			}
		})
	`})
	if err != nil {
		t.Fatal(err)
	}
	runtime := j.NewObject(j.M("catalogMode", mode))
	for _, key := range []string{"getModels", "requiresNetworkForModels"} {
		hook, err := mod.(*host.Module).Value(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		runtime.Set(key, hook)
	}
	reg, err := host.Registration(j.NewObject(j.M("kind", "manual-test"), j.M("runtime", runtime)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.Registry.SetPluginOverlay(reg.Kind, []*core.Registration{reg.Runtime}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { core.Registry.ClearPluginOverlay(reg.Kind) })
	registry, err := cp.NewRegistry(reg)
	if err != nil {
		t.Fatal(err)
	}
	return Deps{Repo: pluginModelsRepo(t), Registry: registry}
}

func TestLocalManualRefreshNullishEntry(t *testing.T) {
	ctx := t.Context()
	d := fetchModelsDeps(t, "local-manual")
	for _, id := range []string{"null", "undefined"} {
		t.Run(id, func(t *testing.T) {
			u := seedPluginCatalog(t, d, id, true, repo.UpstreamModelsCacheAction{Kind: repo.SetModelsCacheFresh, Revision: 1, FetchedAt: 100})
			_, err := d.refresher().RefreshModelsExplicit(ctx, catalog.RefreshTarget{UpstreamID: id, Version: u.Version}, nil)
			if _, ok := err.(*j.TypeError); !ok {
				t.Errorf("expected TypeError, got %T %v", err, err)
			}
			after, err := d.Repo.Upstreams.GetByID(ctx, id)
			if err != nil || after == nil || after.Version != u.Version || after.ModelsCache.LastError != nil ||
				after.ModelsCache.FetchedAt == nil || *after.ModelsCache.FetchedAt != 100 {
				t.Errorf("changed upstream after invalid refresh: %+v, %v", after, err)
			}
			checkPluginModels(t, d, id, 1, 2)
		})
	}
}

func TestFetchSavedPluginModels(t *testing.T) {
	platform.InitEnv(func(string) (string, bool) { return "", false })
	ctx := gw.WithAuth(t.Context(), gw.AuthVars{User: &repo.User{ID: 1, IsAdmin: true}})
	for _, mode := range []string{"remote", "hybrid"} {
		t.Run(mode, func(t *testing.T) {
			d := fetchModelsDeps(t, mode)
			nullField := "id"
			if mode == "hybrid" {
				nullField = "upstreamModelId"
			}
			nullError := "Cannot read properties of null (reading '" + nullField + "')"
			const constraint = "NOT NULL constraint failed: upstream_models.upstream_model_id"
			const limits = "Cannot convert undefined or null to object"
			for _, tc := range []struct {
				id, message string
				published   bool
				ids         []string
			}{
				{"null", nullError, false, []string{"m1", "m2"}},
				{"mixed-null", nullError, false, []string{"m1", "m2"}},
				{"incomplete", constraint, false, []string{"m1", "m2"}},
				{"number", limits, true, nil},
				{"mixed", limits, true, []string{"m5"}},
				{"missing", limits, true, []string{"m5"}},
				{"complete", "", true, []string{"m5"}},
			} {
				t.Run(tc.id, func(t *testing.T) {
					u := seedPluginModels(t, d, tc.id, true)
					r := httptest.NewRequestWithContext(ctx, "POST", "/api/upstreams/"+u.ID+"/list-models", nil)
					r.SetPathValue("id", u.ID)
					w := httptest.NewRecorder()
					err := d.FetchSavedModels(w, r)
					switch tc.message {
					case "":
						body, parseErr := j.Parse(w.Body.String())
						if err != nil || w.Code != 200 || parseErr != nil {
							t.Fatalf("response %d %s, err %v", w.Code, w.Body, err)
						}
						data, _ := body.(*j.Object).Array("data")
						if data.Len() != 1 || data.At(0).(*j.Object).Field("upstreamModelId") != "up-5" {
							t.Fatalf("response data %v", data)
						}
					case constraint:
						if _, ok := err.(*sqldb.Error); !ok || err.Error() != constraint {
							t.Fatalf("expected SQLite constraint error, got %T %v", err, err)
						}
					default:
						if _, ok := err.(*j.TypeError); !ok || err.Error() != tc.message {
							t.Fatalf("expected TypeError %q, got %T %v", tc.message, err, err)
						}
					}
					current, err := d.Repo.Upstreams.GetByID(ctx, u.ID)
					if err != nil {
						t.Fatal(err)
					}
					cache := current.ModelsCache
					if cache.LastError != nil {
						t.Fatalf("unexpected refresh failure: %+v", cache.LastError)
					}
					if tc.published {
						if current.Version == u.Version || cache.Revision == nil || *cache.Revision != catalog.ModelCatalogRevision {
							t.Fatalf("expected published cache, got %+v", cache)
						}
					} else if current.Version != u.Version || cache.Revision != nil {
						t.Fatalf("unexpected publication: version %d -> %d, cache %+v", u.Version, current.Version, cache)
					}
					rows, err := d.Repo.UpstreamModels.ListByUpstream(ctx, u.ID, repo.AutoModel)
					if err != nil {
						t.Fatal(err)
					}
					var ids []string
					for _, row := range rows {
						ids = append(ids, row.Model.(*j.Object).Field("id").(string))
					}
					if !slices.Equal(ids, tc.ids) {
						t.Errorf("auto IDs %v, want %v", ids, tc.ids)
					}
				})
			}
		})
	}
}

func TestCompletedModelRefreshSignal(t *testing.T) {
	platform.InitEnv(func(string) (string, bool) { return "", false })
	d := fetchModelsDeps(t, "remote")
	u := seedPluginModels(t, d, "complete", true)
	auth := gw.WithAuth(t.Context(), gw.AuthVars{User: &repo.User{ID: 1, IsAdmin: true}})
	reg, err := core.Registry.Get(u.Kind)
	if err != nil {
		t.Fatal(err)
	}
	var signal context.Context
	getModels := reg.GetModels
	reg.GetModels = func(ctx context.Context, record *shared.UpstreamRecord, req core.ModelsRequest) ([]shared.Model, error) {
		signal = ctx
		return getModels(ctx, record, req)
	}
	ctx, finish := context.WithCancel(auth)
	r := httptest.NewRequestWithContext(ctx, "POST", "/api/upstreams/"+u.ID+"/list-models", nil)
	r.SetPathValue("id", u.ID)
	w := httptest.NewRecorder()
	err = d.FetchSavedModels(w, r)
	finish()
	if err != nil || w.Code != 200 {
		t.Fatalf("refresh: %v, status %d", err, w.Code)
	}
	if signal == nil || signal.Err() != nil {
		t.Fatal("completed request canceled the plugin signal")
	}
}
