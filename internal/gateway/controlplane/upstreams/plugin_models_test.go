package upstreams

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func pluginModelsRepo(t *testing.T) *repo.Repo {
	t.Helper()
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = migrations.Apply(t.Context(), db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	return repo.New(db, repo.Options{})
}

func manualModelsPlugin(t *testing.T, validatorResult any) (Deps, *cp.Registration, *host.Module) {
	t.Helper()
	ctx := t.Context()
	platform.InitFetch(func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return nil, errors.New("unexpected fetch")
	}, platform.FetchOptions{})
	d := Deps{Repo: pluginModelsRepo(t)}
	mod, err := host.LoadServerModule(ctx, "file:///manual-models-test.mjs", plugins.LoadOptions{HostImport: host.ServerImport, Source: `
	export default h=>{
		let save, otherVersion, original
		const projected=new WeakMap()
		class Model { constructor(fields){ Object.assign(this,fields) } }
		function manual(id) {
			switch(id){
				case "empty": return []
				case "null": case "refresh": return null
				case "string": return "bad"
				case "mutate": case "project-json": case "mutate-defaults": case "duplicate": case "project-empty": case "project-undefined": case "project-getter":
					return original=[{upstreamModelId:"m1",kind:"generation"}]
				case "object": case "project": return {data:[]}
				case "length": return {data:[],length:1}
				case "null-item": case "project-null": return [null]
				case "number": return [1]
				case "mixed": return [1,null]
				case "id": return [new Model({id:"m1",kind:"generation"})]
				case "no-kind": return [new Model({upstreamModelId:"m4"})]
				case "model": return [new Model({upstreamModelId:"m4",kind:"generation"})]
				case "class-object": return new (class {data=[]})()
				case "function": return [new Model({upstreamModelId:"m4",kind:"generation",format:()=>1})]
				case "date": return [{upstreamModelId:"m4",kind:"generation",stamp:new Date(0)}]
				case "identity": return original=[{upstreamModelId:"m4",kind:"generation",label:"before"}]
				case "toJSON": return [{upstreamModelId:"m4",kind:"generation",publicModelId:"visible",
					toJSON(key){ return key ? {publicModelId:1} : {label:"stored"} }}]
				case "getter": return [{get kind(){throw Error("storage")}}]
			}
		}
		function rename(id,version,enabled=false) {
			const previous={id,version,enabled,kind:"manual-test",config:{},optionOverrides:{}}
			const change={previous,next:{...previous,name:"renamed"}}
			if(id!=="omitted" && id!=="other")change.manualModels=manual(id)
			return save(change)
		}
		return {
			setup(c){ otherVersion=c.otherVersion; c.registerUpstream({
				kind:"manual-test",runtime:{catalogMode:"hybrid",pipelines:{},
					...(["mutate","mutate-defaults"].includes(c.validatorResult) && {
						sameRemoteConnection:()=>true,
						optionDefaultsForRecord(){
							if(original && c.validatorResult==="mutate-defaults")original[0].upstreamModelId="m2"
							return {}
						},
						projectManualModels(u,m){
							if(c.validatorResult==="mutate")m[0].upstreamModelId="m2"
							return [{...m[0],id:"alias"}]
						}
					}),
					...(["project-json","duplicate","project-getter","project-empty","project-undefined"].includes(c.validatorResult) && {projectManualModels(u,m){
						const model={...m[0],id:"alias"}
						let reads=0
						switch(c.validatorResult){
							case "project-empty":return null
							case "project-undefined":return undefined
							case "duplicate":return [model,{...model,toJSON(){throw Error("duplicate")}}]
							case "project-getter":return [{...model,get label(){return ++reads}}]
							case "project-json":return [{...model,toJSON(key){return {label:key||"stored"}}}]
						}
					}}),
					...(["project","project-null"].includes(c.validatorResult) && {projectManualModels(u,m){
						if(Array.isArray(m.data) || m[0]===null)throw Error("project")
						throw Error("wrong projection input")
					}}),
					...(c.validatorResult==="identity" && {projectManualModels(u,m){
						if(m!==original || m[0]!==original[0])throw Error("projection identity")
						projected.set(m[0],m)
						m[0].label="after"
						return [{...m[0],id:"public",format:()=>1,stamp:new Date(0)}]
					}}),
					...(c.validatorResult==="function" && {projectManualModels(u,m){
						if(!(m[0] instanceof Model) || m[0].format()!==1)throw Error("lost class")
						return []
					}}),
					async getModels(){ await rename("other",otherVersion); return [] }
				},
				normalizeConfig(u){ return u.config },
				validateManualModels(raw){
					if(!Array.isArray(raw) || raw.length)throw Error("expected []")
					return typeof c.validatorResult==="string"?manual(c.validatorResult):c.validatorResult
				},
				serializeRedacted(...args){return this.serializeFull(...args)},
				serializeFull(base,u,manual_models){
					if(c.validatorResult==="identity" && (manual_models!==original || projected.get(manual_models[0])!==original))
						throw Error("serializer identity")
					return {...base,manual_models}
				},
				createRoutes(deps){save=deps.saveUpstream;return new (h("hono").Hono)()}
			}) },
			rename,
			refresh(version,other){ otherVersion=other; return rename("refresh",version,true) }
		}
	}`})
	if err != nil {
		t.Fatal(err)
	}
	var raw *j.Object
	setup := j.NewObject(j.M("validatorResult", validatorResult), j.M("registerUpstream", func(o *j.Object) { raw = o }))
	if _, ok := validatorResult.(string); ok {
		setup.Set("otherVersion", seedPluginModels(t, d, "other", false).Version)
	}
	if err = mod.Setup(ctx, setup); err != nil {
		t.Fatal(err)
	}
	reg, err := host.Registration(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.Registry.SetPluginOverlay(reg.Kind, []*core.Registration{reg.Runtime}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { core.Registry.ClearPluginOverlay(reg.Kind) })
	d.Registry, err = cp.NewRegistry(reg)
	if err != nil {
		t.Fatal(err)
	}
	return d, reg, mod.(*host.Module)
}

func pluginModel(id string) *j.Object {
	return j.NewObject(j.M("id", id), j.M("upstreamModelId", id), j.M("kind", "chat"))
}

func seedPluginModels(t *testing.T, d Deps, id string, enabled bool) *repo.StoredUpstream {
	t.Helper()
	return seedPluginCatalog(t, d, id, enabled, repo.UpstreamModelsCacheAction{})
}

func seedPluginCatalog(t *testing.T, d Deps, id string, enabled bool, cache repo.UpstreamModelsCacheAction) *repo.StoredUpstream {
	t.Helper()
	u, err := d.Repo.Upstreams.Insert(t.Context(), repo.UpstreamInsertion{
		Upstream:     shared.UpstreamRecord{ID: id, Kind: "manual-test", Enabled: enabled, Config: j.NewObject(), OptionOverrides: j.NewObject()},
		ManualModels: repo.ManualModelRows([]shared.ModelConfig{pluginModel("manual")}),
		ModelsWrite:  &repo.UpstreamModelsWrite{CacheAction: cache, Models: []repo.UpstreamModelEntry{{Source: repo.AutoModel, Model: pluginModel("m1")}, {Source: repo.AutoModel, Model: pluginModel("m2")}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func checkPluginModels(t *testing.T, d Deps, id string, wantManual, wantAuto int) {
	t.Helper()
	models := j.NewArray()
	for range wantManual {
		models.Append(pluginModel("manual"))
	}
	checkPluginCatalog(t, d, id, models, wantAuto)
}

func checkPluginCatalog(t *testing.T, d Deps, id string, wantManual *j.Array, wantAuto int) {
	t.Helper()
	manual, err := d.Repo.UpstreamModels.ListManualModels(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	auto, err := d.Repo.UpstreamModels.ListByUpstream(t.Context(), id, repo.AutoModel)
	if err != nil {
		t.Fatal(err)
	}
	if !j.Equal(j.NewArray(manual...), wantManual) || len(auto) != wantAuto {
		t.Fatalf("%s manual/auto = %v/%d, want %v/%d", id, manual, len(auto), wantManual, wantAuto)
	}
}

func TestPluginManualModelsSave(t *testing.T) {
	ctx := t.Context()
	d, reg, mod := manualModelsPlugin(t, j.Undefined)
	reg.CreateRoutes(d.RouteDeps())
	rename, err := mod.Value(ctx, "rename")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id           string
		manual, auto int
	}{
		{"omitted", 1, 2}, {"undefined", 1, 2}, {"null", 1, 0}, {"empty", 0, 0},
	} {
		t.Run(tc.id, func(t *testing.T) {
			u := seedPluginModels(t, d, tc.id, false)
			out, err := host.Call(ctx, rename, nil, tc.id, u.Version)
			if err != nil || out.(*j.Object).Field("name") != "renamed" {
				t.Fatalf("rename: %v, %v", out, err)
			}
			checkPluginModels(t, d, tc.id, tc.manual, tc.auto)
		})
	}
}

func TestPluginManualModelsNestedSave(t *testing.T) {
	ctx := t.Context()
	d, reg, mod := manualModelsPlugin(t, j.Undefined)
	a := seedPluginModels(t, d, "refresh", true)
	b := seedPluginModels(t, d, "other", false)
	deps := d.RouteDeps()
	save := deps.SaveStoredUpstream
	var wait func()
	deps.SaveStoredUpstream = func(ctx context.Context, c cp.Change) (*repo.StoredUpstream, error) {
		c.Scheduler = func(work func()) { wait = work }
		return save(ctx, c)
	}
	reg.CreateRoutes(deps)
	refresh, err := mod.Value(ctx, "refresh")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = host.Call(ctx, refresh, nil, a.Version, b.Version); err != nil {
		t.Fatal(err)
	}
	if wait == nil {
		t.Fatal("explicit null did not schedule a refresh")
	}
	wait()
	refreshed, err := d.Repo.Upstreams.GetByID(ctx, a.ID)
	if err != nil || refreshed == nil || refreshed.ModelsCache.FetchedAt == nil {
		t.Fatalf("refresh did not publish: %v, %v", refreshed, err)
	}
	other, err := d.Repo.Upstreams.GetByID(ctx, b.ID)
	if err != nil || other == nil || other.Name != "renamed" {
		t.Fatalf("getModels did not rename the other upstream: %v, %v", other, err)
	}
	checkPluginModels(t, d, b.ID, 1, 2)
}

func pluginPatch(t *testing.T, id string) *http.Request {
	t.Helper()
	ctx := gw.WithAuth(t.Context(), gw.AuthVars{User: &repo.User{ID: 1, IsAdmin: true}})
	r := httptest.NewRequestWithContext(ctx, "PATCH", "/api/upstreams/"+id, nil)
	r.SetPathValue("id", id)
	return r
}

func TestPluginManualModelsPatch(t *testing.T) {
	platform.InitEnv(func(string) (string, bool) { return "", false })
	for _, tc := range []struct {
		name   string
		result any
		auto   int
	}{
		{"undefined", j.Undefined, 2},
		{"null", nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, _, _ := manualModelsPlugin(t, tc.result)
			u := seedPluginModels(t, d, tc.name, tc.name == "undefined")
			scheduled := false
			d.Resolvers.Background = func(*http.Request) platform.BackgroundScheduler {
				return func(wait func()) { scheduled = true; wait() }
			}
			w := httptest.NewRecorder()
			err := d.updateUpstream(w, pluginPatch(t, u.ID), j.NewObject(j.M("manual_models", j.NewArray())))
			if err != nil || w.Code != 200 || scheduled {
				t.Fatalf("patch: %d %s, scheduled=%v, err=%v", w.Code, w.Body, scheduled, err)
			}
			out, err := j.Parse(w.Body.String())
			if err != nil || !j.Equal(out.(*j.Object).Field("manual_models"), j.NewArray(pluginModel("manual"))) {
				t.Errorf("manual_models in response: %s, %v", w.Body, err)
			}
			checkPluginModels(t, d, u.ID, 1, tc.auto)
		})
	}
}

func TestPluginManualModelsCreate(t *testing.T) {
	platform.InitEnv(func(string) (string, bool) { return "", false })
	d, reg, _ := manualModelsPlugin(t, "identity")
	d.Resolvers.Background = func(*http.Request) platform.BackgroundScheduler { return nil }
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/api/upstreams", nil)
	body := j.NewObject(j.M("kind", reg.Kind), j.M("name", "test"), j.M("enabled", false), j.M("config", j.NewObject()), j.M("manual_models", j.NewArray()))
	w := httptest.NewRecorder()
	if err := d.CreateUpstream(w, req, body); err != nil || w.Code != 201 {
		t.Fatalf("create: %d %s, %v", w.Code, w.Body, err)
	}
	out, err := j.Parse(w.Body.String())
	if err != nil {
		t.Fatal(err)
	}
	id, _ := out.(*j.Object).String("id")
	model := j.NewObject(j.M("upstreamModelId", "m4"), j.M("kind", "generation"), j.M("label", "after"))
	if !j.Equal(out.(*j.Object).Field("manual_models"), j.NewArray(model)) {
		t.Fatalf("manual_models in response: %s", w.Body)
	}
	checkPluginCatalog(t, d, id, j.NewArray(model), 0)
	model.Set("id", "public")
	model.Set("stamp", j.NewObject())
	entries, err := d.Repo.UpstreamModels.ListByUpstream(t.Context(), id, repo.ManualModel)
	if err != nil || len(entries) != 1 || !j.Equal(entries[0].Model, model) {
		t.Fatalf("projected: %v, %v", entries, err)
	}
}

func TestPluginManualProjectionFields(t *testing.T) {
	_, reg, _ := manualModelsPlugin(t, "identity")
	manual, err := reg.ValidateManualModelsInput(j.NewArray(), false)
	if err != nil {
		t.Fatal(err)
	}
	models, err := host.ProjectManualModels(reg.Runtime, &shared.UpstreamRecord{Kind: reg.Kind}, manual)
	if err != nil || len(models) != 1 || models[0].Field("label") != "after" {
		t.Fatalf("projected fields = %v, %v", models, err)
	}
}

func TestPluginManualProjection(t *testing.T) {
	platform.InitEnv(func(string) (string, bool) { return "", false })
	for _, name := range []string{"mutate", "mutate-defaults", "project-json", "duplicate", "project-empty", "project-undefined", "project-getter"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			d, _, _ := manualModelsPlugin(t, name)
			d.Resolvers.Background = func(*http.Request) platform.BackgroundScheduler { return nil }
			u := seedPluginModels(t, d, name, false)
			w := httptest.NewRecorder()
			err := d.updateUpstream(w, pluginPatch(t, u.ID), j.NewObject(j.M("manual_models", j.NewArray())))
			if err != nil || w.Code != 200 {
				t.Fatalf("PATCH: %d %s, %v", w.Code, w.Body, err)
			}
			want := j.NewObject(j.M("label", "stored"))
			switch name {
			case "project-empty", "project-undefined":
				rows, err := d.Repo.UpstreamModels.ListByUpstream(ctx, u.ID, repo.ManualModel)
				if err != nil || len(rows) != 0 {
					t.Fatalf("expected no manual projections, got %v, %v", rows, err)
				}
				return
			case "duplicate", "project-getter":
				want = j.NewObject(j.M("upstreamModelId", "m1"), j.M("kind", "generation"), j.M("id", "alias"))
				if name == "project-getter" {
					want.Set("label", j.Int(1))
				}
			case "mutate", "mutate-defaults":
				model := j.NewObject(j.M("upstreamModelId", "m2"), j.M("kind", "generation"))
				checkPluginCatalog(t, d, u.ID, j.NewArray(model), 1)
				auto, err := d.Repo.UpstreamModels.ListByUpstream(ctx, u.ID, repo.AutoModel)
				if err != nil || len(auto) != 1 {
					t.Fatalf("auto models = %v, err %v", auto, err)
				}
				if !j.Equal(auto[0].Model, pluginModel("m2")) {
					t.Errorf("auto model = %v, want m2", auto[0].Model)
				}
				model.Set("id", "alias")
				want = model
			}
			got, err := d.Repo.UpstreamModels.GetByKey(ctx, u.ID, "alias", shared.Generation)
			if err != nil || !j.Equal(got, want) {
				t.Errorf("alias = %v, want %v, err %v", got, want, err)
			}
		})
	}
}

func TestPluginManualInvalidCreate(t *testing.T) {
	platform.InitEnv(func(string) (string, bool) { return "", false })
	for _, name := range []string{"null", "string"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			d, reg, _ := manualModelsPlugin(t, name)
			d.Resolvers.Background = func(*http.Request) platform.BackgroundScheduler { return nil }
			req := httptest.NewRequestWithContext(ctx, "POST", "/api/upstreams", nil)
			body := j.NewObject(j.M("kind", reg.Kind), j.M("name", "test"), j.M("enabled", false), j.M("config", j.NewObject()), j.M("manual_models", j.NewArray()))
			w := httptest.NewRecorder()
			err := d.CreateUpstream(w, req, body)
			if testvec.ErrorName(err) != "TypeError" {
				t.Errorf("expected TypeError, got %v, status %d", err, w.Code)
			}
			manual, err := reg.ValidateManualModelsInput(j.NewArray(), true)
			if err != nil {
				t.Fatal(err)
			}
			next := &shared.UpstreamRecord{ID: "import", Kind: reg.Kind, Config: j.NewObject(), OptionOverrides: j.NewObject()}
			_, err = d.SaveUpstream(ctx, Change{Next: next, ManualModels: manual.Models, RawManualModels: manual.Raw})
			if testvec.ErrorName(err) != "TypeError" {
				t.Errorf("expected TypeError on import save, got %v", err)
			}
			ids, err := d.Repo.Upstreams.ListIDs(ctx)
			if err != nil || len(ids) != 1 || ids[0] != "other" {
				t.Errorf("upstreams after failed create = %v, %v", ids, err)
			}
		})
	}
}

func TestPluginManualModelsValues(t *testing.T) {
	platform.InitEnv(func(string) (string, bool) { return "", false })
	const (
		nullItem    = "Cannot read properties of null (reading 'upstreamModelId')"
		missingID   = "NOT NULL constraint failed: upstream_manual_models.upstream_model_id"
		missingKind = "NOT NULL constraint failed: upstream_manual_models.kind"
	)
	model := j.NewObject(j.M("upstreamModelId", "m4"), j.M("kind", "generation"))
	for _, tc := range []struct {
		id, name, message string
		same              bool
		response          j.Value
	}{
		{"null-item", "TypeError", nullItem, false, nil},
		{"mixed", "TypeError", nullItem, false, nil},
		{"number", "Error", missingID, false, nil},
		{"id", "Error", missingID, false, nil},
		{"no-kind", "Error", missingKind, false, nil},
		{"length", "TypeError", "items.slice is not a function", false, nil},
		{"project", "Error", "project", false, nil},
		{"project-null", "Error", "project", false, nil},
		{"model", "", "", false, j.NewArray(model)},
		{"class-object", "", "", false, j.NewObject(j.M("data", j.NewArray()))},
		{"function", "", "", false, j.NewArray(model)},
		{"date", "", "", false, j.NewArray(j.NewObject(j.M("upstreamModelId", "m4"), j.M("kind", "generation"), j.M("stamp", "1970-01-01T00:00:00.000Z")))},
		{"identity", "", "", false, j.NewArray(j.NewObject(j.M("upstreamModelId", "m4"), j.M("kind", "generation"), j.M("label", "after")))},
		{"toJSON", "", "", false, j.NewArray(j.NewObject(j.M("publicModelId", j.Int(1))))},
		{"getter", "Error", "storage", false, nil},
		{"object", "", "", false, j.NewObject(j.M("data", j.NewArray()))},
		{"object", "TypeError", "effectiveManual.map is not a function", true, nil},
		{"null-item", "TypeError", nullItem, true, nil},
		{"null", "", "", true, j.NewArray(pluginModel("manual"))},
		{"model", "", "", true, j.NewArray(model)},
	} {
		name := tc.id
		if tc.same {
			name = "same-" + name
		}
		t.Run(name, func(t *testing.T) {
			d, reg, mod := manualModelsPlugin(t, tc.id)
			scheduled := 0
			d.Now = func() int64 { return 200 }
			d.Resolvers.Background = func(*http.Request) platform.BackgroundScheduler {
				return func(wait func()) { scheduled++; wait() }
			}
			if tc.same {
				reg.Runtime.SameRemoteConnection = func(*shared.UpstreamRecord, *shared.UpstreamRecord) (bool, error) { return true, nil }
			}
			reg.CreateRoutes(d.RouteDeps())
			rename, err := mod.Value(t.Context(), "rename")
			if err != nil {
				t.Fatal(err)
			}
			for _, method := range []string{"save", "PATCH"} {
				t.Run(method, func(t *testing.T) {
					ctx := t.Context()
					id := tc.id
					if method == "PATCH" {
						id = "patch"
					}
					cache := repo.UpstreamModelsCacheAction{Kind: repo.SetModelsCacheFresh, Revision: 1, FetchedAt: 100}
					u := seedPluginCatalog(t, d, id, method == "PATCH", cache)
					var err error
					if method == "save" {
						var out any
						out, err = host.Call(ctx, rename, nil, id, u.Version)
						if err == nil && out.(*j.Object).Field("name") != "renamed" {
							t.Errorf("saved: %v", out)
						}
					} else {
						w := httptest.NewRecorder()
						body := j.NewObject(j.M("name", "renamed"), j.M("manual_models", j.NewArray()))
						err = d.updateUpstream(w, pluginPatch(t, id), body)
						wantScheduled := 0
						if tc.message == "" && tc.id != "null" {
							wantScheduled = 1
						}
						if scheduled != wantScheduled {
							t.Errorf("scheduled %d refreshes, want %d", scheduled, wantScheduled)
						}
						if err == nil {
							out, parseErr := j.Parse(w.Body.String())
							if w.Code != 200 || parseErr != nil || !j.Equal(out.(*j.Object).Field("manual_models"), tc.response) {
								t.Errorf("PATCH: %d %s, %v", w.Code, w.Body, parseErr)
							}
						}
					}
					after, readErr := d.Repo.Upstreams.GetByID(ctx, id)
					if readErr != nil || after == nil {
						t.Fatalf("read: %v, %v", after, readErr)
					}
					if tc.message != "" {
						name := testvec.ErrorName(err)
						if err == nil || err.Error() != tc.message || name != tc.name {
							t.Errorf("got %s %v, want %s %s", name, err, tc.name, tc.message)
						}
						if after.Name != u.Name || after.Version != u.Version || after.ModelsCache.FetchedAt == nil || *after.ModelsCache.FetchedAt != cache.FetchedAt {
							t.Errorf("failed write changed upstream: %+v", after)
						}
						checkPluginModels(t, d, id, 1, 2)
						return
					}
					if err != nil || after.Name != "renamed" {
						t.Fatalf("save: %v, %v", after, err)
					}
					if method == "PATCH" {
						wantAt := int64(200)
						if tc.id == "null" {
							wantAt = cache.FetchedAt
						}
						if after.ModelsCache.FetchedAt == nil || *after.ModelsCache.FetchedAt != wantAt || after.ModelsCache.LastError != nil {
							t.Errorf("expected cache at %d, got %+v", wantAt, after.ModelsCache)
						}
					}
					stored, ok := tc.response.(*j.Array)
					if !ok {
						stored = j.NewArray()
					}
					if tc.id == "toJSON" {
						stored = j.NewArray(j.NewObject(j.M("label", "stored")))
					}
					if tc.id == "date" {
						stored = j.NewArray(j.NewObject(j.M("upstreamModelId", "m4"), j.M("kind", "generation"), j.M("stamp", j.NewObject())))
					}
					wantAuto := 0
					if tc.same && (method == "save" || tc.id == "null") {
						wantAuto = 2
					}
					checkPluginCatalog(t, d, id, stored, wantAuto)
				})
			}
		})
	}
}

func TestNullPluginValidation(t *testing.T) {
	ctx := t.Context()
	d := Deps{Repo: pluginModelsRepo(t)}
	check400 := func(err error, message string) {
		t.Helper()
		if e, ok := err.(*zodx.RequestError); !ok || e.Status != 400 || e.Message != message {
			t.Fatalf("want 400 %q, got %v", message, err)
		}
	}
	checkCreate := func(message string, hooks ...string) *cp.Registration {
		t.Helper()
		raw := j.NewObject(j.M("kind", "zz"), j.M("runtime", j.NewObject()), j.M("mergeConfigPatch", nil))
		for _, hook := range hooks {
			raw.Set(hook, nil)
		}
		reg, err := host.Registration(raw)
		if err != nil {
			t.Fatal(err)
		}
		d.Registry, err = cp.NewRegistry()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = d.Registry.SetPluginOverlay("test", []*cp.Registration{reg}); err != nil {
			t.Fatal(err)
		}
		body := j.NewObject(j.M("kind", "zz"), j.M("name", "zz"), j.M("hue", j.Int(1)), j.M("enabled", false))
		req := httptest.NewRequestWithContext(ctx, "POST", "/api/upstreams", nil)
		check400(d.CreateUpstream(httptest.NewRecorder(), req, body), message)
		return reg
	}
	checkCreate("Invalid state for zz: registration.validateCreateState is not a function", "validateCreateState")
	checkCreate("validator is not a function", "validateManualModels")
	reg := checkCreate("validator is not a function", "validateCreateState", "validateManualModels")
	if err := validatePatch("zz", "full", reg, j.NewObject(j.M("manual_models", j.NewArray()))); err != nil {
		t.Fatal(err)
	}
	_, err := validateManualModels(reg, j.NewArray())
	check400(err, "validator is not a function")
	_, err = mergeConfigPatch(reg, &shared.UpstreamRecord{}, true, j.NewObject())
	check400(err, "registration.mergeConfigPatch is not a function")
	model := j.NewObject(j.M("kind", "chat"), j.M("upstreamModelId", "manual"))
	u, err := d.Repo.Upstreams.Insert(ctx, repo.UpstreamInsertion{
		Upstream:     shared.UpstreamRecord{ID: "up_zz", Kind: "zz", Config: j.NewObject(), OptionOverrides: j.NewObject()},
		ManualModels: repo.ManualModelRows([]shared.ModelConfig{model}),
	})
	if err != nil {
		t.Fatal(err)
	}
	manual, err := d.manualModels(ctx, u)
	if err != nil || len(manual) != 1 || !j.Equal(manual[0], model) {
		t.Fatalf("manual models: %v, %v", manual, err)
	}
	body := j.NewObject(j.M("manual_models", j.NewArray()))
	check400(d.updateUpstream(httptest.NewRecorder(), pluginPatch(t, u.ID), body), "validator is not a function")
	body.Set("config", j.NewObject(j.M("b", j.Int(2))))
	check400(d.updateUpstream(httptest.NewRecorder(), pluginPatch(t, u.ID), body), "registration.mergeConfigPatch is not a function")
	after, err := d.Repo.Upstreams.GetByID(ctx, u.ID)
	if err != nil || after == nil || after.Version != u.Version {
		t.Fatalf("failed patch changed upstream: %v, %v", after, err)
	}
}

func TestPluginModelCacheProjection(t *testing.T) {
	ctx := t.Context()
	mod, err := host.LoadServerModule(ctx, "file:///model-cache-test.mjs", plugins.LoadOptions{HostImport: host.ServerImport, Source: `
		export default ()=>({setup(){},hooks:[()=>null,()=>undefined]})
	`})
	if err != nil {
		t.Fatal(err)
	}
	hooks, err := mod.(*host.Module).Value(ctx, "hooks")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"remote", "hybrid"} {
		for i, hook := range hooks.(*j.Array).All() {
			rt := j.NewObject(j.M("catalogMode", mode), j.M("requiresNetworkForModels", hook))
			reg, err := host.Registration(j.NewObject(j.M("kind", "cache-test"), j.M("runtime", rt)))
			if err != nil {
				t.Fatal(err)
			}
			registry, err := cp.NewRegistry(reg)
			if err != nil {
				t.Fatal(err)
			}
			fetched := int64(100)
			u := &repo.StoredUpstream{UpstreamRecord: shared.UpstreamRecord{Kind: reg.Kind}, ModelsCache: repo.UpstreamModelsCacheState{FetchedAt: &fetched, LastError: &repo.UpstreamModelsCacheError{Message: "stale"}}}
			status, err := ModelsCacheStatus(registry, u, nil)
			if err != nil || status.Field("fetchedAt") != nil || status.Field("lastError") != nil {
				t.Fatalf("%s hook %d: status %v, err %v", mode, i, status, err)
			}
			cached, err := (Deps{Registry: registry}).LoadCachedModelsForDashboard(ctx, u)
			if err != nil || !j.Equal(cached, j.NewArray()) {
				t.Fatalf("%s hook %d: cached %v, err %v", mode, i, cached, err)
			}
		}
	}
}
