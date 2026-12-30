package routes_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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
	serialize := func(base *j.Object, u *upstreamshared.UpstreamRecord, _ []j.Value) (*j.Object, error) {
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
