package routes_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routes"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	core "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	upstreamshared "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func newScenario(t *testing.T, raw *j.Object) *cptest.Scenario {
	t.Helper()
	if raw == nil {
		raw = j.NewObject()
	}
	return cptest.New(&testvec.Case{TB: t, Raw: raw})
}

func setOverlay(t *testing.T, s *cptest.Scenario, regs ...*cp.Registration) {
	t.Helper()
	if _, err := s.Registry.SetPluginOverlay("regression", regs); err != nil {
		t.Fatal(err)
	}
}

func registerActions(t *testing.T, s *cptest.Scenario, d routes.UpstreamDeps) {
	t.Helper()
	if d.Registry == nil {
		d.Registry = s.Registry
	}
	t.Cleanup(routes.RegisterUpstreams(s.Mux, d, nil))
}

func addControlPlane(t *testing.T, s *cptest.Scenario, d controlplane.Deps) {
	t.Helper()
	if d.Repo == nil {
		d.Repo = s.Repo
	}
	if d.Registry == nil {
		d.Registry = s.Registry
	}
	if d.PluginManager == nil {
		d.PluginManager = plugins.NewPluginManager(nil, plugins.PluginManagerOptions{})
	}
	if d.Resolvers.Background == nil {
		d.Resolvers.Background = s.Resolvers.Background
	}
	if d.Resolvers.Bindings == nil {
		d.Resolvers.Bindings = s.Resolvers.Bindings
	}
	if d.Now == nil {
		d.Now = s.Now
	}
	if d.UUID == nil {
		d.UUID = func() string { return "11111111-2222-4333-8444-555555555555" }
	}
	if d.Random == nil {
		d.Random = func(p []byte) error { clear(p); return nil }
	}
	if d.Token == nil {
		d.Token = func() string { return "token" }
	}
	t.Cleanup(controlplane.CreateControlPlaneRoutes(s.Mux, d))
}

func scenarioRequest(s *cptest.Scenario, method, target, body string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	req.Header.Set("X-Floway-Session", "sess-admin")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	s.Mux.ServeHTTP(w, req)
	return w
}

func fixedMux(method, path, body string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(method+" "+path, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body)
	})
	return mux
}

func fixedAction(kind, method, path, body string) *cp.Registration {
	return &cp.Registration{Kind: kind, CreateRoutes: func(cp.RouteDeps) http.Handler {
		return fixedMux(method, path, body)
	}}
}

var hostModuleSeq atomic.Int64

func hostRegistration(t *testing.T, source string) *cp.Registration {
	t.Helper()
	id := fmt.Sprintf("file:///regression/%d.mjs", hostModuleSeq.Add(1))
	module, err := host.LoadServerModule(t.Context(), id, plugins.LoadOptions{PluginID: "regression", HostImport: host.ServerImport, Source: source})
	if err != nil {
		t.Fatal(err)
	}
	var raw *j.Object
	if err = module.Setup(t.Context(), j.NewObject(j.M("pluginId", "regression"), j.M("registerUpstream", func(v any) { raw, _ = v.(*j.Object) }))); err != nil {
		t.Fatal(err)
	}
	if raw == nil {
		t.Fatal("missing registration")
	}
	staged := raw.ShallowCopy()
	rt, _ := raw.Object("runtime")
	staged.Set("runtime", rt.ShallowCopy())
	reg, err := host.Registration(staged)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func hostAction(t *testing.T, appCode string) *cp.Registration {
	t.Helper()
	source := `export default h=>{
 const {Hono}=h("hono");
 return {setup(c){c.registerUpstream({
  kind:"demo",
  runtime:{defaultOptions:{},pipelines:{}},
  createBodyFields:{},
  normalizeConfig(u){return {};},
  serializeBlueprint(base){return {...base,kind:"demo"};},
  createRoutes(){` + appCode + `}
 });}};
}`
	return hostRegistration(t, source)
}

func TestPluginCreateExactOptional(t *testing.T) {
	reg := hostRegistration(t, `export default h => ({setup(c) {
  const {z} = h("zod");
  c.registerUpstream({kind:"demo", runtime:{}, createBodyFields:{
    config:z.object({apiKey:z.string()}),
    state:z.object({count:z.number()}).nullable().exactOptional(),
    refresh:z.boolean().default(true)
  }});
}})`)
	registry, err := cp.NewRegistry(reg)
	if err != nil {
		t.Fatal(err)
	}
	body := j.NewObject(j.M("name", "Demo"), j.M("kind", reg.Kind), j.M("hue", j.Int(5)))
	if _, err := cp.ValidateCreateUpstreamBody(t.Context(), registry, body); err == nil {
		t.Fatal("accepted missing config")
	}
	body.Set("config", j.NewObject(j.M("apiKey", "test")))
	parsed, err := cp.ValidateCreateUpstreamBody(t.Context(), registry, body)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Has("state") || parsed.Field("refresh") != true {
		t.Fatal("missing state must stay absent and defaults must run")
	}
	for _, state := range []any{nil, j.NewObject(j.M("count", j.Int(1)))} {
		body.Define("state", state)
		parsed, err = cp.ValidateCreateUpstreamBody(t.Context(), registry, body)
		if err != nil || !parsed.Has("state") {
			t.Fatalf("state %v: %v", state, err)
		}
	}
	for _, state := range []any{j.Undefined, false, j.NewObject()} {
		body.Define("state", state)
		if _, err = cp.ValidateCreateUpstreamBody(t.Context(), registry, body); err == nil {
			t.Errorf("accepted invalid state %T %v", state, state)
		}
	}
}

func TestPluginCreateFieldPresence(t *testing.T) {
	const missing = "<missing>"
	required := errors.New("Invalid input: expected string, received undefined")
	nonoptional := errors.New("Invalid input: expected nonoptional, received undefined")
	for _, tc := range []struct {
		schema            string
		absent, undefined any
	}{
		{"z.unknown()", nonoptional, j.Undefined},
		{"z.string().optional()", missing, j.Undefined},
		{"z.string().exactOptional()", missing, required},
		{"z.string().exactOptional().nullable()", missing, required},
		{"z.string().exactOptional().optional()", missing, j.Undefined},
		{"z.string().optional().exactOptional()", missing, j.Undefined},
		{"z.string().default('D').optional()", "D", "D"},
		{"z.string().default('D').exactOptional()", "D", "D"},
		{"z.string().optional().default('D')", "D", "D"},
		{"z.string().exactOptional().default('D')", "D", "D"},
	} {
		for _, nested := range []bool{false, true} {
			fields := "{value:" + tc.schema + "}"
			if nested {
				fields = "{config:z.object(" + fields + ")}"
			}
			t.Run(fields, func(t *testing.T) {
				reg := hostRegistration(t, `export default h => ({setup(c) {
  const {z} = h("zod");
  c.registerUpstream({kind:"demo", runtime:{}, createBodyFields:`+fields+`});
}})`)
				registry, err := cp.NewRegistry(reg)
				if err != nil {
					t.Fatal(err)
				}
				check := func(input, want any) {
					t.Helper()
					body := j.NewObject(j.M("name", "Demo"), j.M("kind", reg.Kind), j.M("hue", j.Int(5)))
					fields := body
					if nested {
						fields = j.NewObject()
						body.Set("config", fields)
					}
					if input != missing {
						fields.Define("value", input)
					}
					parsed, err := cp.ValidateCreateUpstreamBody(t.Context(), registry, body)
					if failure, ok := want.(error); ok {
						if err == nil || err.Error() != failure.Error() {
							t.Errorf("input %#v: got %v, want %v", input, err, failure)
						}
						return
					}
					if err != nil {
						t.Errorf("input %#v: %v", input, err)
						return
					}
					if nested {
						parsed = parsed.Field("config").(*j.Object)
					}
					got, present := parsed.Get("value")
					if present != (want != missing) || present && !j.Equal(got, want) {
						t.Errorf("input %#v: value = %#v, present = %t, want %#v", input, got, present, want)
					}
				}
				check(missing, tc.absent)
				check(j.Undefined, tc.undefined)
				check("input", "input")
				if tc.schema == "z.unknown()" {
					input := j.NewObject(j.M("_zod", j.NewObject(j.M("traits", j.NewObject()))))
					check(input, input)
				}
			})
		}
	}
}

func TestPluginCreateSharedSchema(t *testing.T) {
	reg := hostRegistration(t, `export default h => ({setup(c) {
  const {z} = h("zod");
  const tags = z.array(z.string()).default([]).transform(items => {
    items.push("added");
    return items;
  });
  c.registerUpstream({kind:"demo", runtime:{}, createBodyFields:{first:tags, second:tags}});
}})`)
	registry, err := cp.NewRegistry(reg)
	if err != nil {
		t.Fatal(err)
	}
	body := j.NewObject(j.M("name", "Demo"), j.M("kind", reg.Kind), j.M("hue", j.Int(5)))
	for range 2 {
		parsed, err := cp.ValidateCreateUpstreamBody(t.Context(), registry, body)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"first", "second"} {
			if got := parsed.Field(key); !j.Equal(got, j.NewArray("added")) {
				t.Fatalf("%s = %v, want a fresh default with one item", key, got)
			}
		}
	}
	body.Set("second", j.NewArray(false))
	if _, err := cp.ValidateCreateUpstreamBody(t.Context(), registry, body); err == nil || err.Error() != "Invalid input: expected string, received boolean" {
		t.Fatalf("invalid second array: %v", err)
	}
}

func TestPluginModelCacheDecision(t *testing.T) {
	for _, tc := range []struct {
		name, mode, hook string
		remote           bool
	}{
		{"undefined uses manual catalog", "local-manual", "undefined", false},
		{"null uses remote catalog", "remote", "null", true},
		{"hook overrides remote catalog", "remote", "() => false", false},
		{"hook overrides manual catalog", "local-manual", "() => true", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScenario(t, nil)
			reg := hostRegistration(t, fmt.Sprintf(`export default () => ({
			  setup(c) { c.registerUpstream({
			    kind: "custom",
			    runtime: {kind: "custom", catalogMode: %q, requiresNetworkForModels: %s,
			      defaultOptions: {}, pipelines: {}, async getModels() { return [] }},
			    createBodyFields: {}, normalizeConfig() { return {} },
			    serializeBlueprint(base) { return {...base, kind: "custom"} },
			    serializeRedacted(base) { return base }, serializeFull(base) { return base }
			  }) }
			})`, tc.mode, tc.hook))
			setOverlay(t, s, reg)
			addControlPlane(t, s, controlplane.Deps{})

			w := scenarioRequest(s, "GET", "/api/upstreams/up_custom", "")
			if w.Code != http.StatusOK {
				t.Fatalf("response: %d %s", w.Code, w.Body)
			}
			body, err := j.Parse(w.Body.String())
			if err != nil {
				t.Fatal(err)
			}
			out := body.(*j.Object)
			var fetchedAt j.Value
			cached := 0
			if tc.remote {
				fetchedAt, cached = j.Int(1780271940000), 4
			}
			want := j.NewObject(j.M("fetchedAt", fetchedAt), j.M("lastError", nil), j.M("modelCount", j.Int(3)))
			if got := out.Field("modelsCache"); !j.Equal(got, want) {
				t.Errorf("modelsCache: got %v, want %v", got, want)
			}
			if models, ok := out.Array("cachedModels"); !ok || models.Len() != cached {
				t.Errorf("cachedModels: got %v, want %d entries", out.Field("cachedModels"), cached)
			}
		})
	}
}

func TestDynamicActionBuildFailureRetries(t *testing.T) {
	s := newScenario(t, nil)
	var builds atomic.Int64
	reg := &cp.Registration{Kind: "demo"}
	reg.CreateRoutes = func(cp.RouteDeps) http.Handler {
		if builds.Add(1) == 1 {
			panic(errors.New("first"))
		}
		return fixedMux("GET", "/pick", "old")
	}
	setOverlay(t, s, reg)
	registerActions(t, s, routes.UpstreamDeps{})

	first := scenarioRequest(s, "GET", "/api/upstreams/demo/pick", "")
	if first.Code != 500 || !strings.Contains(first.Body.String(), `"type":"internal_error"`) || !strings.Contains(first.Body.String(), `"message":"first"`) {
		t.Fatalf("first: %d %s", first.Code, first.Body.String())
	}
	second := scenarioRequest(s, "GET", "/api/upstreams/demo/pick", "")
	if second.Code != 200 || second.Body.String() != "old" {
		t.Fatalf("second: %d %s", second.Code, second.Body.String())
	}
	if n := builds.Load(); n != 2 {
		t.Fatalf("factory calls %d, want 2", n)
	}
}

func TestDynamicActionReleaseErrorReturnsServerError(t *testing.T) {
	s := newScenario(t, nil)
	lease := func(_ *http.Request, _ string, work func() error) error {
		if err := work(); err != nil {
			return err
		}
		return errors.New("release")
	}
	setOverlay(t, s, fixedAction("demo", "GET", "/pick", "old"))
	registerActions(t, s, routes.UpstreamDeps{WithLease: lease})

	w := scenarioRequest(s, "GET", "/api/upstreams/demo/pick", "")
	if w.Code != 500 || !strings.Contains(w.Body.String(), `"message":"release"`) || strings.Contains(w.Body.String(), "old") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestDynamicActionStreamRunsAfterLease(t *testing.T) {
	s := newScenario(t, nil)
	var events []string
	platform.InitFetch(func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		events = append(events, "pull")
		return &httpx.Response{Status: 200, Headers: httpx.NewHeaders(nil), Body: io.NopCloser(strings.NewReader("ok"))}, nil
	}, platform.FetchOptions{})
	reg := hostAction(t, `
 const app=new Hono();
 app.get("/pick",c=>c.body(new ReadableStream({
  async pull(ctrl){await fetch("https://pull.test");ctrl.enqueue(new TextEncoder().encode("ok"));ctrl.close();}
 },{highWaterMark:0}),200,{"content-type":"text/plain"}));
 return app;`)
	lease := func(_ *http.Request, _ string, work func() error) error {
		events = append(events, "acquire")
		err := work()
		events = append(events, "release")
		return err
	}
	setOverlay(t, s, reg)
	registerActions(t, s, routes.UpstreamDeps{WithLease: lease})

	w := scenarioRequest(s, "GET", "/api/upstreams/demo/pick", "")
	if w.Code != 200 || w.Body.String() != "ok" {
		t.Fatalf("response: %d %q", w.Code, w.Body.String())
	}
	if got := strings.Join(events, ","); got != "acquire,release,pull" {
		t.Fatalf("events %q", got)
	}
}

func TestDynamicActionReceivesBindings(t *testing.T) {
	s := newScenario(t, nil)
	reg := hostAction(t, `
 const RT=h("@floway-dev/gateway-runtime");
 const app=new Hono();
 app.get("/pick",c=>c.json({bound:RT.gatewayRuntimeBindingsFromContext(c)!==undefined}));
 return app;`)
	setOverlay(t, s, reg)
	var calls atomic.Int64
	rs := s.Resolvers
	rs.Bindings = func(*http.Request) *gwruntime.Bindings {
		calls.Add(1)
		return s.Bindings
	}
	addControlPlane(t, s, controlplane.Deps{Resolvers: rs})

	w := scenarioRequest(s, "GET", "/api/upstreams/demo/pick", "")
	if w.Code != 200 || w.Body.String() != `{"bound":true}` {
		t.Fatalf("response: %d %s", w.Code, w.Body.String())
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("resolver calls %d, want 1", n)
	}
}

func TestDynamicActionKeepsBuiltHandlerOnRegistryUpdate(t *testing.T) {
	s := newScenario(t, nil)
	var builds atomic.Int64
	newReg := fixedAction("demo", "GET", "/pick", "new")
	oldReg := &cp.Registration{Kind: "demo"}
	oldReg.CreateRoutes = func(cp.RouteDeps) http.Handler {
		builds.Add(1)
		if _, err := s.Registry.SetPluginOverlay("regression", []*cp.Registration{newReg}); err != nil {
			t.Errorf("replace registration: %v", err)
		}
		return fixedMux("GET", "/pick", "old")
	}
	setOverlay(t, s, oldReg)
	registerActions(t, s, routes.UpstreamDeps{})

	for i := range 2 {
		w := scenarioRequest(s, "GET", "/api/upstreams/demo/pick", "")
		if w.Code != 200 || w.Body.String() != "old" {
			t.Fatalf("request %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	if n := builds.Load(); n != 1 {
		t.Fatalf("factory calls %d, want 1", n)
	}
}

type findCountingRegistry struct {
	cp.Registry
	finds atomic.Int64
}

func (r *findCountingRegistry) Find(kind string) (*cp.Registration, bool) {
	r.finds.Add(1)
	return r.Registry.Find(kind)
}

func TestDynamicActionChecksRegistrationOnCacheHit(t *testing.T) {
	s := newScenario(t, nil)
	reg := fixedAction("demo", "GET", "/pick", "old")
	setOverlay(t, s, reg)
	registry := &findCountingRegistry{Registry: s.Registry}
	registerActions(t, s, routes.UpstreamDeps{Registry: registry})

	first := scenarioRequest(s, "GET", "/api/upstreams/demo/pick", "")
	if first.Code != 200 || first.Body.String() != "old" {
		t.Fatalf("first: %d %s", first.Code, first.Body.String())
	}
	reg.CreateRoutes = nil
	second := scenarioRequest(s, "GET", "/api/upstreams/demo/pick", "")
	if second.Code != 404 || second.Body.String() != "404 Not Found" {
		t.Fatalf("second: %d %s", second.Code, second.Body.String())
	}
	if n := registry.finds.Load(); n != 2 {
		t.Fatalf("registry finds %d, want 2", n)
	}
}

func demoRegistration() *cp.Registration {
	serialize := func(base *j.Object, u *upstreamshared.UpstreamRecord, _ []j.Value) (j.Value, error) {
		out := base.ShallowCopy()
		out.Set("kind", u.Kind)
		out.Set("config", u.Config)
		out.Set("state", u.State)
		return out, nil
	}
	return &cp.Registration{
		Kind:    "demo",
		Runtime: &core.Registration{Kind: "demo", DefaultOptions: j.NewObject()},
		NormalizeConfig: func(*upstreamshared.UpstreamRecord) (j.Value, error) {
			return j.NewObject(), nil
		},
		SerializeRedacted: serialize,
		SerializeFull:     serialize,
		SerializeBlueprint: func(base *j.Object) *j.Object {
			out := base.ShallowCopy()
			out.Set("kind", "demo")
			return out
		},
	}
}

func TestCreateLeasesResolveBindingsIndependently(t *testing.T) {
	raw := j.NewObject(j.M("random", j.NewArray("0102030405060708", "1112131415161718", "2122232425262728", "3132333435363738")))
	s := newScenario(t, raw)
	var mu sync.Mutex
	var seen []*gwruntime.Bindings
	rs := s.Resolvers
	rs.Bindings = func(*http.Request) *gwruntime.Bindings {
		mu.Lock()
		defer mu.Unlock()
		b := &gwruntime.Bindings{Repo: s.Repo, FileStore: s.Bindings.FileStore}
		seen = append(seen, b)
		return b
	}
	setOverlay(t, s, demoRegistration())
	addControlPlane(t, s, controlplane.Deps{Resolvers: rs})

	w := scenarioRequest(s, "POST", "/api/upstreams", `{"kind":"demo","name":"x","hue":10}`)
	if w.Code != 201 {
		t.Fatalf("response: %d %s", w.Code, w.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen[0] == seen[1] {
		t.Fatalf("bindings %v, want two distinct", seen)
	}
}

type failingSchema struct{}

func (failingSchema) Run(context.Context, j.Value) (zodx.Result, error) {
	return zodx.Result{}, errors.New("synthetic")
}
func (failingSchema) Optional() bool { return false }

func TestCreateValidatorPluginErrorIsInternalError(t *testing.T) {
	s := newScenario(t, nil)
	reg := &cp.Registration{Kind: "demo", CreateBodyFields: []zodx.Field{zodx.F("x", failingSchema{})}}
	setOverlay(t, s, reg)
	addControlPlane(t, s, controlplane.Deps{})

	w := scenarioRequest(s, "POST", "/api/upstreams", `{"kind":"demo","name":"x","hue":10,"x":"x"}`)
	if w.Code != 500 || !strings.Contains(w.Body.String(), `"type":"internal_error"`) || !strings.Contains(w.Body.String(), `"message":"synthetic"`) {
		t.Fatalf("response: %d %s", w.Code, w.Body.String())
	}
}

func TestDynamicActionNamespacedKind(t *testing.T) {
	s := newScenario(t, nil)
	reg := hostRegistration(t, `export default h=>{
 const {Hono}=h("hono"),{sessionIdFromContext}=h("@floway-dev/gateway-runtime");
 let builds=0;
 return {setup(c){c.registerUpstream({kind:"demo:id",runtime:{},createBodyFields:{},createRoutes(){
  builds++;
  return new Hono().get("/item/:id",c=>c.json([builds,c.req.param("id"),c.req.param("kind"),c.req.path,c.req.url,sessionIdFromContext(c)]));
 }})}}
}`)
	setOverlay(t, s, reg)
	var leases []string
	registerActions(t, s, routes.UpstreamDeps{WithLease: func(_ *http.Request, kind string, work func() error) error {
		leases = append(leases, kind)
		return work()
	}})
	for _, method := range []string{"GET", "HEAD"} {
		for _, segment := range []string{"demo:id", "demo%3Aid", "demo%3aid"} {
			path := "/api/upstreams/" + segment + "/item/42"
			leases = nil
			w := scenarioRequest(s, method, "https://test.invalid"+path+"?a=1", "")
			want := fmt.Sprintf(`[1,"42","demo:id",%q,%q,"sess-admin"]`, path, "https://test.invalid"+path+"?a=1")
			if method == "HEAD" {
				want = ""
			}
			if w.Code != 200 || w.Body.String() != want || !slices.Equal(leases, []string{"demo:id"}) {
				t.Errorf("%s %s: %d %s leases %q", method, path, w.Code, w.Body, leases)
			}
		}
		for _, segment := range []string{"demo%253Aid", "demo%2Fid"} {
			leases = nil
			w := scenarioRequest(s, method, "/api/upstreams/"+segment+"/item/42", "")
			if w.Code != 404 || len(leases) != 0 {
				t.Errorf("%s %s: %d leases %q", method, segment, w.Code, leases)
			}
		}
	}
}

func TestDynamicActionDecodesPercentEncodedPath(t *testing.T) {
	s := newScenario(t, nil)
	reg := hostAction(t, `
 const app=new Hono();
 app.get("/pick",c=>c.text("old"));
 return app;`)
	setOverlay(t, s, reg)
	registerActions(t, s, routes.UpstreamDeps{})

	w := scenarioRequest(s, "GET", "/api/upstreams/demo/%70ick", "")
	if w.Code != 200 || w.Body.String() != "old" {
		t.Fatalf("response: %d %s", w.Code, w.Body.String())
	}
}

func TestDynamicActionDuplicateSlashFallsThrough(t *testing.T) {
	s := newScenario(t, nil)
	var released atomic.Bool
	lease := func(_ *http.Request, _ string, work func() error) error {
		err := work()
		released.Store(true)
		return err
	}
	setOverlay(t, s, fixedAction("demo", "GET", "/pick", "old"))
	registerActions(t, s, routes.UpstreamDeps{WithLease: lease})

	w := scenarioRequest(s, "GET", "/api/upstreams/demo//pick", "")
	if w.Code != 404 || w.Body.String() != "404 Not Found" || w.Header().Get("Location") != "" {
		t.Fatalf("response: %d %q location=%q", w.Code, w.Body.String(), w.Header().Get("Location"))
	}
	if !released.Load() {
		t.Fatal("lease was not released")
	}
}

type countingLeaseManager struct {
	*plugins.PluginManager
	leases atomic.Int64
	err    error
}

func (m *countingLeaseManager) WithPluginLease(_ context.Context, _ plugins.Requirements, _ func() (plugins.Repository, plugins.FileStore), fn func() (any, error)) (any, error) {
	m.leases.Add(1)
	if m.err != nil {
		return nil, m.err
	}
	return fn()
}

func TestBlueprintWithoutKindSkipsLease(t *testing.T) {
	s := newScenario(t, nil)
	registry, err := cp.NewRegistry(&cp.Registration{Kind: "demo", Runtime: &core.Registration{Kind: "demo", DefaultOptions: j.NewObject()}})
	if err != nil {
		t.Fatal(err)
	}
	manager := &countingLeaseManager{PluginManager: plugins.NewPluginManager(nil, plugins.PluginManagerOptions{}), err: errors.New("lease")}
	addControlPlane(t, s, controlplane.Deps{Registry: registry, PluginManager: manager})

	w := scenarioRequest(s, "GET", "/api/upstreams/blueprint", "")
	if n := manager.leases.Load(); n != 0 {
		t.Fatalf("lease calls %d, want 0", n)
	}
	if w.Code != 400 || w.Body.String() != `{"error":"kind must be one of: demo"}` {
		t.Fatalf("response: %d %s", w.Code, w.Body.String())
	}
}

func TestDynamicActionAsRegularUser(t *testing.T) {
	for _, tc := range []struct {
		pattern, path string
		status        int
		body          string
	}{
		{"/", "/", 404, "404 Not Found"},
		{"/foo/*", "/foo", 200, "yes"},
	} {
		t.Run(tc.pattern, func(t *testing.T) {
			s := newScenario(t, nil)
			setOverlay(t, s, hostAction(t, fmt.Sprintf(`const app=new Hono();app.get(%q,c=>c.text("yes"));return app;`, tc.pattern)))
			registerActions(t, s, routes.UpstreamDeps{})
			req := httptest.NewRequest("GET", "/api/upstreams/demo"+tc.path, nil)
			req.Header.Set("X-Floway-Session", "sess-alice")
			w := httptest.NewRecorder()
			s.Mux.ServeHTTP(w, req)
			if w.Code != tc.status || w.Body.String() != tc.body {
				t.Fatalf("response: %d %q", w.Code, w.Body.String())
			}
		})
	}
}

func TestDynamicActionRootHandlerDoesNotMatch(t *testing.T) {
	s := newScenario(t, nil)
	reg := hostAction(t, `
 const app=new Hono();
 app.get("/",c=>c.text("root"));
 return app;`)
	setOverlay(t, s, reg)
	registerActions(t, s, routes.UpstreamDeps{})

	w := scenarioRequest(s, "GET", "/api/upstreams/demo/", "")
	if w.Code != 404 || w.Body.String() != "404 Not Found" {
		t.Fatalf("response: %d %s", w.Code, w.Body.String())
	}
}

func TestDynamicActionNotFoundUsesOuterDefault(t *testing.T) {
	s := newScenario(t, nil)
	reg := hostAction(t, `
 const app=new Hono();
 app.notFound(c=>c.text("mine",418));
 app.get("/pick",c=>c.notFound());
 return app;`)
	setOverlay(t, s, reg)
	registerActions(t, s, routes.UpstreamDeps{})

	w := scenarioRequest(s, "GET", "/api/upstreams/demo/pick", "")
	if w.Code != 404 || w.Body.String() != "404 Not Found" {
		t.Fatalf("response: %d %s", w.Code, w.Body.String())
	}
}

func TestDynamicActionHeadDoesNotConsumeStream(t *testing.T) {
	s := newScenario(t, nil)
	reg := hostAction(t, `
 const events=[];
 const app=new Hono();
 app.get("/pick",c=>c.body(new ReadableStream({
  async pull(ctrl){events.push("pull");ctrl.enqueue(new TextEncoder().encode("ok"));ctrl.close();},
  cancel(){events.push("cancel");}
 },{highWaterMark:0}),200,{"content-type":"text/plain"}));
 app.get("/events",c=>c.json(events));
 return app;`)
	setOverlay(t, s, reg)
	registerActions(t, s, routes.UpstreamDeps{})

	head := scenarioRequest(s, "HEAD", "/api/upstreams/demo/pick", "")
	if head.Code != 200 || head.Body.Len() != 0 {
		t.Fatalf("HEAD: %d %q", head.Code, head.Body.String())
	}
	events := scenarioRequest(s, "GET", "/api/upstreams/demo/events", "")
	if events.Code != 200 || events.Body.String() != "[]" {
		t.Fatalf("events: %d %s", events.Code, events.Body.String())
	}
}

func TestDynamicActionCORSOriginIsWildcard(t *testing.T) {
	s := newScenario(t, nil)
	reg := &cp.Registration{Kind: "demo", CreateRoutes: func(cp.RouteDeps) http.Handler {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /pick", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Add("Access-Control-Allow-Origin", "example")
			w.WriteHeader(200)
			_, _ = io.WriteString(w, "ok")
		})
		return mux
	}}
	setOverlay(t, s, reg)
	registerActions(t, s, routes.UpstreamDeps{})

	w := scenarioRequest(s, "GET", "/api/upstreams/demo/pick", "")
	if w.Code != 200 || w.Body.String() != "ok" {
		t.Fatalf("response: %d %q", w.Code, w.Body.String())
	}
	if values := w.Header().Values("Access-Control-Allow-Origin"); len(values) != 1 || values[0] != "*" {
		t.Fatalf("Access-Control-Allow-Origin %q", values)
	}
}

func TestPreflightEmptyRequestHeadersOmitsFields(t *testing.T) {
	mux := routing.New(routing.Options{Output: func(string) {}, NoColor: true})
	req := httptest.NewRequest("OPTIONS", "/api/keys", nil)
	req.Header["Access-Control-Request-Headers"] = []string{""}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 204 {
		t.Fatalf("status %d", w.Code)
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "*" || w.Header().Get("Access-Control-Allow-Methods") == "" {
		t.Fatalf("preflight headers %v", w.Header())
	}
	if values := w.Header().Values("Access-Control-Allow-Headers"); len(values) != 0 {
		t.Fatalf("Access-Control-Allow-Headers %q", values)
	}
	if values := w.Header().Values("Vary"); len(values) != 0 {
		t.Fatalf("Vary %q", values)
	}
}

func TestDynamicActionMatchesRegisteredDuplicateSlash(t *testing.T) {
	s := newScenario(t, nil)
	setOverlay(t, s, hostAction(t, `const app=new Hono();app.get("/a//b",c=>c.text("matched"));return app;`))
	registerActions(t, s, routes.UpstreamDeps{})
	w := scenarioRequest(s, "GET", "/api/upstreams/demo/a//b", "")
	if w.Code != 200 || w.Body.String() != "matched" {
		t.Fatalf("response: %d %q", w.Code, w.Body.String())
	}
}

func TestDynamicActionWildcardMatchesRoot(t *testing.T) {
	s := newScenario(t, nil)
	setOverlay(t, s, hostAction(t, `const app=new Hono();app.get("/*",c=>c.text("yes"));return app;`))
	registerActions(t, s, routes.UpstreamDeps{})
	w := scenarioRequest(s, "GET", "/api/upstreams/demo/", "")
	if w.Code != 200 || w.Body.String() != "yes" {
		t.Fatalf("response: %d %q", w.Code, w.Body.String())
	}
}

func TestPluginSerializerConsumers(t *testing.T) {
	const missingList = "Cannot read properties of undefined (reading 'filter')"
	for _, tc := range []struct {
		name, body     string
		exportJSON     string
		dashboardError string
	}{
		{"object", "return {proxy_fallback_list: []}", `{"proxy_fallback_list":[]}`, ""},
		{"primitive proxies", "return {proxy_fallback_list: [1,'x']}", `{"proxy_fallback_list":[1,"x"]}`, ""},
		{"null proxy", "return {proxy_fallback_list: [null]}", `{"proxy_fallback_list":[null]}`, "Cannot read properties of null (reading 'id')"},
		{"undefined proxy", "return {proxy_fallback_list: [undefined]}", `{"proxy_fallback_list":[null]}`, "Cannot read properties of undefined (reading 'id')"},
		{"missing list", "return {}", "{}", missingList},
		{"invalid list", "return {proxy_fallback_list: 1}", `{"proxy_fallback_list":1}`, "entries.filter is not a function"},
		{"null", "return null", "null", "Cannot read properties of null (reading 'proxy_fallback_list')"},
		{"undefined", "return undefined", "null", "Cannot read properties of undefined (reading 'proxy_fallback_list')"},
		{"string", "return 'sample'", `"sample"`, missingList},
		{"number", "return 42", "42", missingList},
		{"array", "return [1, undefined]", "[1,null]", missingList},
		{"function", "return () => 123", "null", missingList},
		{"symbol", "return Symbol('x')", "null", missingList},
		{"date", "return new Date(0)", `"1970-01-01T00:00:00.000Z"`, missingList},
		{"map", "return new Map()", "{}", missingList},
		{"nested", "return {a: () => 1, b: [Symbol('x')], c: new Date(0)}", `{"b":[null],"c":"1970-01-01T00:00:00.000Z"}`, missingList},
		{"toJSON", "return {toJSON(key) { return [key, 'value'] }}", `["%d","value"]`, missingList},
		{"exception", "throw new Error('boom')", "", "boom"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScenario(t, nil)
			reg := hostRegistration(t, fmt.Sprintf(`export default () => ({
				setup(c) {
					function serialize() { %s }
					c.registerUpstream({
						kind: "azure", runtime: {kind: "azure", catalogMode: "local-manual",
							defaultOptions: {}, pipelines: {}, async getModels() { return [] }},
						createBodyFields: {}, normalizeConfig() { return {} },
						serializeBlueprint(base) { return {...base, kind: "azure"} },
						serializeRedacted: serialize, serializeFull: serialize
					})
				}
			})`, tc.body))
			setOverlay(t, s, reg)
			addControlPlane(t, s, controlplane.Deps{})
			stored, err := s.Repo.Upstreams.ListIDs(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			index := slices.Index(stored, "up_azure")
			if index <= 0 {
				t.Fatal("expected a nonzero index for up_azure")
			}
			w := scenarioRequest(s, "GET", "/api/export", "")
			if tc.exportJSON == "" {
				if w.Code != 500 || !strings.Contains(w.Body.String(), `"message":"boom"`) {
					t.Fatalf("export: %d %s", w.Code, w.Body)
				}
			} else {
				if w.Code != 200 {
					t.Fatalf("export: %d %s", w.Code, w.Body)
				}
				value, err := j.Parse(w.Body.String())
				if err != nil {
					t.Fatal(err)
				}
				data, _ := value.(*j.Object).Object("data")
				rows, _ := data.Array("upstreams")
				if rows.Len() != len(stored) {
					t.Fatalf("exported %d of %d upstreams", rows.Len(), len(stored))
				}
				got, err := j.Encode(rows.At(index))
				want := strings.ReplaceAll(tc.exportJSON, "%d", fmt.Sprint(index))
				if err != nil || string(got) != want {
					t.Fatalf("exported upstream %d: got %s (%v), want %s", index, got, err, want)
				}
			}
			for _, path := range []string{"/api/upstreams", "/api/upstreams/up_azure"} {
				w := scenarioRequest(s, "GET", path, "")
				if tc.dashboardError == "" {
					if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"proxy_fallback_list":[]`) {
						t.Fatalf("%s: %d %s", path, w.Code, w.Body)
					}
				} else if w.Code != 500 || !strings.Contains(w.Body.String(), `"type":"internal_error"`) || !strings.Contains(w.Body.String(), tc.dashboardError) {
					t.Fatalf("%s: %d %s", path, w.Code, w.Body)
				}
			}
		})
	}
}

func TestPluginSerializerOrder(t *testing.T) {
	s := newScenario(t, nil)
	if err := s.Repo.Upstreams.DeleteAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"a", "b", "c"} {
		_, err := s.DB.Exec(`INSERT INTO upstreams (id,kind,name,enabled,sort_order,created_at,updated_at,config_json,state_json,option_overrides,disabled_public_model_ids,proxy_fallback_list_json,hue,version)
 VALUES (?,'custom',?,1,?,'c','u','{}','{}','{}','[]','[]',1,?)`, id, id, i, i+1)
		if err != nil {
			t.Fatal(err)
		}
	}
	reg := hostRegistration(t, `export default ()=>({setup(c){
  let encoded=false, count=0, ids=[], order=[], ticks=0, source, defaults;
  function checkTick(){if(ticks)throw Error("early tick");Promise.resolve().then(()=>ticks++)}
  c.registerUpstream({
   kind:'custom',runtime:{kind:'custom',catalogMode:'local-manual',defaultOptions:{},pipelines:{},async getModels(){return []},
    optionDefaultsForRecord(u){source=u;defaults={};return defaults}},
   createBodyFields:{}, normalizeConfig(){return {}}, serializeBlueprint(b){return b},
   serializeFull(base,u){
    if(source!==u||defaults!==base.option_defaults)throw Error("record identity");
    if(encoded)throw Error('early encoding');
    count++;
    return {toJSON(key){checkTick();encoded=true;return [key,count,JSON.rawJSON('"\\u0061"')]}}
   },
   async projectResponse(u){
    ticks=0; ids.push(u.id); u.name='projected-'+u.id;
    return {toJSON(){checkTick();return this},nested:new Date(0),get atProjection(){return order.length}}
   },
   serializeRedacted(base,u){
    if(base.option_overrides===u.optionOverrides || base.proxy_fallback_list===u.proxyFallbackList ||
       base.disabled_public_model_ids===u.disabledPublicModelIds)throw Error("aliased base");
    order.push(u.id);
    const row={name:base.name,ids:ids.join(),order:order.join()};
    return Object.defineProperty(row,'proxy_fallback_list',{value:[,
       {id:'gone',get unused(){throw Error('filtered')}},
       {id:'direct_fetch'}]})
   }
  })
 }})`)
	setOverlay(t, s, reg)
	addControlPlane(t, s, controlplane.Deps{})
	w := scenarioRequest(s, "GET", "/api/export", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"upstreams":[["0",3,"\u0061"],["1",3,"\u0061"],["2",3,"\u0061"]]`) {
		t.Fatalf("export: %d %.600s", w.Code, w.Body)
	}
	w = scenarioRequest(s, "GET", "/api/upstreams", "")
	value, err := j.Parse(w.Body.String())
	rows, ok := value.(*j.Array)
	if w.Code != 200 || err != nil || !ok || rows.Len() != 3 {
		t.Fatalf("list: %d %s (%v)", w.Code, w.Body, err)
	}
	for i, id := range []string{"a", "b", "c"} {
		row := rows.At(i).(*j.Object)
		proxies, _ := j.Encode(row.Field("proxy_fallback_list"))
		if row.Field("name") != "projected-"+id || row.Field("ids") != "a,b,c" || row.Field("order") != []string{"a", "a,b", "a,b,c"}[i] || row.Field("atProjection") != j.Int(int64(i+1)) || row.Field("nested") != "1970-01-01T00:00:00.000Z" || string(proxies) != `[{"id":"direct_fetch"}]` {
			t.Fatalf("row %d: %s", i, w.Body)
		}
	}
}

func TestPluginSerializerThrownValues(t *testing.T) {
	for _, tc := range []struct{ expression, message, cause string }{
		{"'boom'", "boom", `"boom"`},
		{"null", "", "null"},
		{"undefined", "", ""},
		{"{a:1}", "", `{"a":1}`},
		{"new Date(0)", "", `"1970-01-01T00:00:00.000Z"`},
		{"(()=>1)", "", ""},
		{"Symbol('x')", "", ""},
		{"new class {reason='failed'}", "", `{"reason":"failed"}`},
		{"1n", "", `"1"`},
	} {
		t.Run(tc.expression, func(t *testing.T) {
			s := newScenario(t, nil)
			reg := hostRegistration(t, fmt.Sprintf(`export default ()=>({setup(c){
				function serialize(){throw %s}
				c.registerUpstream({
					kind:"azure",runtime:{kind:"azure",catalogMode:"local-manual",defaultOptions:{},pipelines:{},async getModels(){return []}},
					createBodyFields:{}, normalizeConfig(){return {}}, serializeBlueprint(b){return {...b,kind:"azure"}},
					serializeFull:serialize,serializeRedacted:serialize
				})
			}})`, tc.expression))
			setOverlay(t, s, reg)
			addControlPlane(t, s, controlplane.Deps{})
			for _, path := range []string{"/api/export", "/api/upstreams", "/api/upstreams/up_azure"} {
				w := scenarioRequest(s, "GET", path, "")
				v, err := j.Parse(w.Body.String())
				if w.Code != 500 || err != nil {
					t.Fatalf("%s: %d %v", path, w.Code, err)
				}
				detail, ok := v.(*j.Object).Object("error")
				if !ok || detail.Field("name") != "Error" || detail.Field("message") != tc.message || detail.Has("cause") != (tc.cause != "") {
					t.Errorf("%s: %.160s", path, w.Body)
					continue
				}
				if tc.cause != "" {
					got, err := j.Encode(detail.Field("cause"))
					if err != nil || string(got) != tc.cause {
						t.Errorf("%s: cause = %s (%v)", path, got, err)
					}
				}
			}
		})
	}
}
