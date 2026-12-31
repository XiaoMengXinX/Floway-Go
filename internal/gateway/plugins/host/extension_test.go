package host

import (
	"context"
	"net/http/httptest"
	"os"
	"testing"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func loadFixture(t *testing.T, name string) *cp.Registration {
	t.Helper()
	r := testRealm(t)
	ctx := t.Context()
	data, err := os.ReadFile("../testdata/plugins/" + name + ".flwplg")
	if err != nil {
		t.Fatal(err)
	}
	audited := plugins.UnpackAndAuditPluginArchive(ctx, data)
	a := audited.Archive
	if a == nil || a.ServerSource == nil {
		t.Fatalf("audit %s: %s", audited.Kind, audited.Error)
	}
	id, _ := a.Manifest.String("id")
	m, err := r.load(ctx, "file:///"+name+"/index.mjs", plugins.LoadOptions{PluginID: id, Source: *a.ServerSource, SHA256: a.SHA256, HostImport: ServerImport})
	if err != nil {
		t.Fatal(err)
	}
	var raw *jsonx.Object
	if err = m.Setup(ctx, object("pluginId", id, "registerUpstream", func(v any) { raw = asObject(v) })); err != nil {
		t.Fatal(err)
	}
	if raw == nil {
		t.Fatal("missing registration")
	}
	staged := raw.ShallowCopy()
	rt, _ := raw.Object("runtime")
	staged.Set("runtime", rt.ShallowCopy())
	reg, err := Registration(staged)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}
func TestControlHooks(t *testing.T) {
	t.Parallel()
	reg := loadFixture(t, "control")
	u := &shared.UpstreamRecord{Kind: reg.Kind, Config: object("baseUrl", "https://unit.test", "level", "3")}
	cfg, err := reg.NormalizeConfig(u)
	if err != nil {
		t.Fatal(err)
	}
	if got := asObject(cfg); got.Field("level") != num(3) || !got.Has("tags") {
		t.Fatal(got.Keys())
	}
	if _, err = zodx.Parse(t.Context(), zodx.Object(reg.CreateBodyFields...), object("config", u.Config)); err != nil {
		t.Fatal(err)
	}
	if _, err = reg.ValidateManualModels(jsonx.NewArray()); err == nil || err.Error() != "no manual models: []" {
		t.Fatal(err)
	}
	if got := reg.SerializeBlueprint(object("id", "")); got.Field("kind") != reg.Kind {
		t.Fatal(got.Keys())
	}
	if _, err := reg.ProjectResponse(t.Context(), u, true); err != nil {
		t.Fatal(err)
	}
	routes := reg.CreateRoutes(cp.RouteDeps{})
	w := httptest.NewRecorder()
	routes.ServeHTTP(w, httptest.NewRequest("GET", "http://gw.test/api/upstreams/acme.control:acme-control/query?n=4&tag=a&tag=b", nil))
	if w.Code != 200 || w.Body.String() != `{"n":4,"all":["a","b"]}` {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}
func TestPipelineHooks(t *testing.T) {
	t.Parallel()
	reg := loadFixture(t, "pipeline")
	for op, graph := range reg.Runtime.Pipelines {
		compiled, err := p.Compile(graph)
		if op == core.AnthropicMessagesCountTokens {
			const want = `Pipeline "acme.pipeline:acme-pipeline:anthropic-messages-count-tokens" stage "upstream:attach-anthropic-beta-header" requires request key "outbound.http.headers", but it is unavailable`
			if err == nil || err.Error() != want {
				t.Errorf("%s: %v", op, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", op, err)
			continue
		}
		if op != core.OpenAIEmbeddings {
			continue
		}
		host := p.NewHost(context.Background(), p.HostOptions{})
		call := host.Run(compiled, p.NewRecord(core.Upstream.Of(&shared.UpstreamSnapshot{}), core.RequestModel.Of(object()), core.Payload.Of(object("input", "cached"))), &core.UpstreamServices{})
		res, err := call.Wait()
		if err != nil {
			t.Fatal(err)
		}
		if got := core.Response.Get(res); !got.OK() || asObject(got.Value.Body).Field("model") != "cached" {
			t.Fatal(got)
		}
		if err = host.Cancel(call); err != nil {
			t.Error(err)
		}
		if err = host.Close(); err != nil {
			t.Error(err)
		}
	}
}

func TestHonoClient(t *testing.T) {
	ctx := t.Context()
	mod, err := testRealm(t).load(ctx, "file:///client/index.mjs", plugins.LoadOptions{HostImport: ServerImport, Source: `export default h=>({async setup(){
 const {Hono}=h("hono"),{hc,parseResponse,DetailedError}=h("hono/client");
 const app=new Hono().post("/items/:id", async c=>c.json({id:c.req.param("id"),value:await c.req.json()}))
  .get("/missing",c=>c.json({error:"unknown"},404));
 const client=hc("https://test.invalid",{fetch:(url,init)=>app.request(url,init)});
 const out=await parseResponse(client.items[":id"].$post({param:{id:"42"},json:{enabled:true}}));
 if(out.id!=="42"||out.value.enabled!==true)throw Error("client POST");
 try{await parseResponse(client.missing.$get())}catch(e){if(e instanceof DetailedError&&e.statusCode===404)return;throw e}
 throw Error("missing client error")
}})`})
	if err != nil {
		t.Fatal(err)
	}
	if err = mod.Setup(ctx, object()); err != nil {
		t.Fatal(err)
	}
}

func TestRouteActionMount(t *testing.T) {
	ctx := gw.WithAuth(t.Context(), gw.AuthVars{SessionID: "session"})
	m, err := testRealm(t).load(ctx, "file:///actions/index.mjs", plugins.LoadOptions{HostImport: ServerImport, Source: `export default h=>({
 setup(){},createRoutes(){
  const {Hono}=h("hono"),{z}=h("zod");
  const {sessionIdFromContext,zValidator}=h("@floway-dev/gateway-runtime");
  return new Hono().use(async(c,next)=>{await next();c.header("X-Session",sessionIdFromContext(c))})
   .get("/strict/:id",zValidator("param",z.strictObject({id:z.string()})),c=>c.json(c.req.valid("param")))
   .get("/lookup/:id",zValidator("param",z.strictObject({id:z.string(),kind:z.string()})),
     zValidator("query",z.object({tag:z.array(z.string())})),c=>c.json([c.req.valid("param"),c.req.valid("query")]))
   .get("/item/:id",c=>c.json([c.req.param(),c.req.path,c.req.url]))
 }
})`})
	if err != nil {
		t.Fatal(err)
	}
	fn, err := m.Value(ctx, "createRoutes")
	if err != nil {
		t.Fatal(err)
	}
	handler, err := createRoutes(object("kind", "demo:id", "createRoutes", fn), cp.RouteDeps{})
	if err != nil {
		t.Fatal(err)
	}
	routes := handler.(*Routes)
	if _, pattern := routes.Handler(httptest.NewRequest("GET", "/other", nil)); pattern != "" {
		t.Fatal("unexpected route match")
	}
	t.Run("strict params include kind", func(t *testing.T) {
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "https://test.invalid/api/upstreams/demo%3Aid/strict/7", nil))
		if w.Code != 400 || w.Body.String() != `{"error":"Unrecognized key: \"kind\""}` {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("validators", func(t *testing.T) {
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "https://test.invalid/api/upstreams/demo:id/lookup/7?tag=a&tag=b", nil))
		if w.Code != 200 || w.Body.String() != `[{"id":"7","kind":"demo:id"},{"tag":["a","b"]}]` {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	for _, method := range []string{"GET", "HEAD"} {
		action, pattern := routes.Handler(httptest.NewRequest(method, "/item/1", nil))
		if pattern != "GET /item/:id" {
			t.Fatal(pattern)
		}
		w := httptest.NewRecorder()
		action.ServeHTTP(w, httptest.NewRequestWithContext(ctx, method, "https://test.invalid/api/upstreams/demo:id/item/a%2Fb?q=x", nil))
		want := `[{"id":"a/b","kind":"demo:id"},"/api/upstreams/demo:id/item/a%2Fb","https://test.invalid/api/upstreams/demo:id/item/a%2Fb?q=x"]`
		if method == "HEAD" {
			want = ""
		}
		if w.Code != 200 || w.Header().Get("X-Session") != "session" || w.Body.String() != want {
			t.Fatalf("%s: %d %v %s", method, w.Code, w.Header(), w.Body)
		}
	}
}

func TestPluginHostContracts(t *testing.T) {
	ctx := t.Context()
	m, err := testRealm(t).load(ctx, "file:///contracts/index.mjs", plugins.LoadOptions{HostImport: ServerImport, Source: `export default h=>({
 setup(){},
 async check(){
  const {Hono}=h("hono"), {hc}=h("hono/client");
  const url=hc("https://example.org").users[":id"].$url({param:{id:"abc"},query:{x:"1"}});
  const app=new Hono();
  app.basePath("/api").get("/x",c=>{
   const before=c.get("secret");c.set("secret","local");
   return c.json([before,c.get("secret"),c.env.secret,c.req.queries()],201)
  });
  const get=await app.request("/api/x?a=1&a=2",{},{secret:"s"});
  const head=await app.request("/api/x",{method:"HEAD"},{secret:"s"});
  return JSON.stringify([url.href,await get.json(),head.status,head.headers.get("content-type"),await head.text()]);
 },
 async mounted(){
  const {Hono}=h("hono");
  const app=new Hono().get("/",c=>c.text("root")).get("/foo/*",c=>c.text("yes"));
  const mounted=new Hono().route("/api",app);
  const get=path=>mounted.fetch(new Request("https://example.org/api"+path));
  return JSON.stringify([(await get("/")).status,await (await get("/foo")).text(),await (await get("/foo/a")).text()]);
 },
 async optional(){
  const {Hono}=h("hono"), {hc}=h("hono/client");
  const app=new Hono().get("/opt/:id?",c=>c.json(c.req.param()));
  app.get("/m/:a?/:b?",c=>c.json(c.req.param()));
  return JSON.stringify([await (await app.request("/m/x/y")).json(),await (await app.request("/m/x")).json(),await (await app.request("/opt")).json(),await (await app.request("/opt/42")).json(),hc("https://e.org/api/").index.$url().href]);
 },
 hidden(){return Object.defineProperty({},"fetch",{value(){}})},
 broken(){return new class{get fetch(){throw new Error("getter failed")}}},
 merge(existing,patch){return existing.name+":"+existing.config.region+":"+patch.level}
})`})
	if err != nil {
		t.Fatal(err)
	}
	get := func(key string) any {
		t.Helper()
		v, e := m.Value(ctx, key)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	got, err := Call(ctx, get("check"), jsonx.Undefined)
	if err != nil || got != `["https://example.org/users/abc?x=1",[null,"local","s",{"a":["1","2"]}],201,"application/json",""]` {
		t.Fatal(got, err)
	}
	got, err = Call(ctx, get("mounted"), jsonx.Undefined)
	if err != nil || got != `[404,"yes","yes"]` {
		t.Fatal(got, err)
	}
	got, err = Call(ctx, get("optional"), jsonx.Undefined)
	if err != nil || got != `[{"b":"y","a":"x"},{"a":"x"},{},{"id":"42"},"https://e.org/api"]` {
		t.Fatal(got, err)
	}
	if err := ValidateRoutes(ctx, get("hidden"), object()); err != nil {
		t.Error(err)
	}
	if err := ValidateRoutes(ctx, get("broken"), object()); err == nil || err.Error() != "getter failed" {
		t.Error(err)
	}
	reg, err := Registration(object("runtime", object(), "mergeConfigPatch", get("merge")))
	if err != nil {
		t.Fatal(err)
	}
	got, err = reg.MergeConfigPatch(&shared.UpstreamRecord{Name: "test", Config: object("region", "east")}, object("level", "3"))
	if err != nil || got != "test:east:3" {
		t.Fatal(got, err)
	}
}

func TestPipelineInPlaceEdits(t *testing.T) {
	ctx := t.Context()
	m, err := testRealm(t).load(ctx, "file:///edits/index.mjs", plugins.LoadOptions{HostImport: ServerImport, Source: `export default h=>({setup(){},build(){
 const {defineSpace,defineStep,defineTerminal,compose,compile,required}=h("@floway-dev/pipeline");
 return compile(compose({name:"edits",spaces:[defineSpace()],request:{payload:required},response:{reply:required},stages:[
  defineStep({name:"edit",request:{needs:{payload:required()},provides:{payload:required()}},response:{needs:{reply:required()},provides:{reply:required()}},async execute(req,s){
   req.payload.nested.text+="-request";
   const out=await s.next(req);
   out.reply.nested.text+="-response";
   return out
  }}),
  defineTerminal({name:"echo",request:{payload:required()},response:{reply:required()},execute(req){return {reply:req.payload}}})
 ]}))
}})`})
	if err != nil {
		t.Fatal(err)
	}
	build, err := m.Value(ctx, "build")
	if err != nil {
		t.Fatal(err)
	}
	graph, err := Call(ctx, build, jsonx.Undefined)
	if err != nil {
		t.Fatal(err)
	}
	host := p.NewHost(ctx, p.HostOptions{})
	defer host.Close()
	call := host.Run(graph.(*p.Compiled), p.NewRecord(p.F("payload", object("nested", object("text", "value")))), nil)
	defer host.Cancel(call)
	out, err := call.Wait()
	if err != nil {
		t.Fatal(err)
	}
	reply, _ := out.Get("reply")
	if got := asObject(asObject(reply).Field("nested")).Field("text"); got != "value-request-response" {
		t.Fatal(got)
	}
}
