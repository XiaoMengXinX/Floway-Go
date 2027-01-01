package host

import (
	"net/http"
	"net/http/httptest"
	"testing"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestModelsCatalogTransform(t *testing.T) {
	runtime := testRealm(t)
	ctx := gw.WithAuth(t.Context(), gw.AuthVars{User: &repo.User{ID: 1}, APIKey: &repo.APIKey{ID: "key", UpstreamIDs: []string{"a"}}})
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://example.test/models?Key=1&key=2&key=3&api_key=4&q=%20x", nil)
	for _, name := range []string{"authorization", "cookie", "api-key", "proxy-authorization", "set-cookie", "x-api-key", "x-floway-admin-key", "x-floway-session", "x-goog-api-key", "x-auth-token"} {
		r.Header.Set(name, "synthetic")
	}

	for _, tc := range []struct{ expr, err string }{
		{`(entries,c)=>{
 const e=entries[0],s=e.contributions[0];
 if(s!==entries[1].contributions[0])throw Error("alias identity");
 if(![entries,e,e.model,e.contributions,s,s.upstream,s.model,c,c.apiKey,c.apiKey.upstreamIds,c.user].every(Object.isFrozen))throw Error("freeze depth");
 if(c.url.search!=="?Key=1&api_key=4&q=+x")throw Error(c.url.search);
 if([...c.headers.keys()].join()!=="host,x-auth-token")throw Error([...c.headers.keys()].join());
 e.model.limits.max_output_tokens=42;
 return [e,e]
 }`, ""},
		{`()=>new Set()`, `Models catalog transform "p:a" must return an array of ModelsCatalogEntry`},
		{`([e])=>[{...e,contributions:Array(1)}]`, `Models catalog transform "p:a" returned an invalid ModelsCatalogEntry at index 0`},
		{`([e])=>[e,,e]`, `Models catalog transform "p:a" returned an invalid ModelsCatalogEntry at index 1`},
		{`([e])=>[{...e,contributions:[{...e.contributions[0],model:e.model}]}]`, `Models catalog transform "p:a" returned an invalid ModelsCatalogEntry at index 0`},
		{`async()=>{throw Error("plugin rejection")}`, "plugin rejection"},
	} {
		fn, err := runtime.run(ctx, "evaluate", tc.expr)
		if err != nil {
			t.Fatal(err)
		}
		hook := ModelsCatalogHook{ID: "p:a", PluginID: "p", Setup: object(), Transform: &Function{fn.(*Reference)}}
		entries, response, err := RunModelsCatalog(r, []ModelsCatalogHook{hook}, CatalogJSON, sampleCatalog)
		if tc.err != "" {
			if ex, ok := err.(*Exception); !ok || ex.Name != "Error" || ex.Message != tc.err {
				t.Fatalf("%s: %v", tc.expr, err)
			}
			continue
		}
		if err != nil || response != nil || entries.Len() != 2 {
			t.Fatalf("%s: %v %v", tc.expr, entries, err)
		}
	}
}

func TestModelsCatalogScratchArray(t *testing.T) {
	runtime := testRealm(t)
	ctx := gw.WithAuth(t.Context(), gw.AuthVars{User: &repo.User{}, APIKey: &repo.APIKey{}})
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://example.test/models", nil)
	fn, err := runtime.run(ctx, "evaluate", `(() => {
  "use strict";
  const scratch=[];
  let writing=true;
  return entries=>{
   if(writing) scratch.length=0;
   else if(entries===scratch||!Object.isFrozen(entries)||Object.isFrozen(scratch))throw Error("scratch ownership");
   writing=!writing;
   return scratch
  }
 })()`)
	if err != nil {
		t.Fatal(err)
	}
	hook := ModelsCatalogHook{ID: "p:a", PluginID: "p", Setup: object(), Transform: &Function{fn.(*Reference)}}
	for range 2 {
		_, _, err = RunModelsCatalog(req, []ModelsCatalogHook{hook, hook}, CatalogJSON, func() (*jsonx.Array, error) { return jsonx.NewArray(), nil })
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestModelsCatalogFormatterErrors(t *testing.T) {
	runtime := testRealm(t)
	ctx := gw.WithAuth(t.Context(), gw.AuthVars{User: &repo.User{}, APIKey: &repo.APIKey{}})
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://example.test/models", nil)
	for _, tc := range []struct{ match, want string }{
		{"1", `Models catalog formatter "p:f" match() must return a boolean`},
		{"true", `Models catalog formatter "p:f" must return a Response`},
	} {
		v, err := runtime.run(ctx, "evaluate", "({match:()=>"+tc.match+",format:()=>({})})")
		if err != nil {
			t.Fatal(err)
		}
		f, err := ModelsFormatter(v)
		if err != nil {
			t.Fatal(err)
		}
		hook := ModelsCatalogHook{ID: "p:f", PluginID: "p", Setup: object(), Formatter: f}
		_, _, err = RunModelsCatalog(req, []ModelsCatalogHook{hook}, CatalogJSON, func() (*jsonx.Array, error) { return jsonx.NewArray(), nil })
		if ex, ok := err.(*Exception); !ok || ex.Name != "Error" || ex.Message != tc.want {
			t.Fatalf("%#v", err)
		}
	}
}

func sampleCatalog() (*jsonx.Array, error) {
	m := object("id", "sample", "kind", "generation", "endpoints", object(), "limits", object(), "opaqueBlobCompatibilityScope", object("bindToUpstream", true))
	source := m.ShallowCopy()
	source.Set("upstreamModelId", "upstream")
	source.Set("options", object())
	m.Set("display_name", "Sample")
	m.Set("object", "model")
	m.Set("type", "model")
	c := object("upstream", object("id", "a", "kind", "custom", "name", "A", "hue", 1), "model", source)
	alias := m.ShallowCopy()
	alias.Set("id", "alias")
	other := source.ShallowCopy()
	other.Set("upstreamModelId", "other")
	other.Set("id", "other")
	second := object("upstream", object("id", "a", "kind", "custom", "name", "A", "hue", 1), "model", other)
	return jsonx.NewArray(object("model", m, "contributions", jsonx.NewArray(c)), object("model", alias, "contributions", jsonx.NewArray(c, second))), nil
}

func TestModelsCatalogIdentity(t *testing.T) {
	ctx := gw.WithAuth(t.Context(), gw.AuthVars{User: &repo.User{}, APIKey: &repo.APIKey{}})
	mod, err := testRealm(t).load(ctx, "file:///catalog/index.mjs", plugins.LoadOptions{PluginID: "p", HostImport: ServerImport, Source: `
 let initial,result;
 function check(c){if(c.kv!==initial.kv||c.files!==initial.files)throw Error("setup storage")}
 function transform(entries,c){
  check(c);
  if(entries[0].contributions[0].upstream!==entries[1].contributions[1].upstream)throw Error("shared upstream");
  return result=Object.freeze([...entries])
 }
 const formatter={
  match(c){check(c);return true},
  format(entries,c){check(c);if(entries!==result)throw Error("frozen array");return new Response(null)}
 };
 export default ()=>({setup(s){
  initial??=s;
  s.registerModelsTransform("p:t",transform);
  s.registerModelsFormatter("p:f",formatter)
 }})`})
	if err != nil {
		t.Fatal(err)
	}
	var transform *Function
	var formatter *jsonx.Object
	setup := object("kv", plugins.PluginStorage{Kind: "kv", PluginID: "p"}, "files", plugins.PluginStorage{Kind: "files", PluginID: "p"},
		"registerModelsTransform", SetupCallback(func(args []any) { transform = args[1].(*Function) }),
		"registerModelsFormatter", SetupCallback(func(args []any) { formatter = args[1].(*jsonx.Object) }))
	if err := mod.Setup(ctx, setup); err != nil {
		t.Fatal(err)
	}
	hooks := []ModelsCatalogHook{{PluginID: "p", ID: "p:t", Transform: transform, Setup: setup}, {PluginID: "p", ID: "p:f", Formatter: formatter, Setup: setup}}
	// A later setup can register the same handlers while the first lease is active.
	if err := mod.Setup(ctx, setup); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://example.test/models", nil)
	_, response, err := RunModelsCatalog(req, hooks, CatalogJSON, sampleCatalog)
	if err != nil {
		t.Fatal(err)
	}
	response.ServeHTTP(httptest.NewRecorder(), req)
}

func TestModelsCatalogDefaultTransformJSON(t *testing.T) {
	runtime := testRealm(t)
	ctx := gw.WithAuth(t.Context(), gw.AuthVars{User: &repo.User{}, APIKey: &repo.APIKey{}})
	fn, err := runtime.run(ctx, "evaluate", `entries=>entries.map(e=>{
 const entry={...e,toJSON(){throw Error("unexpected entry serialization")}};
 entry.contributions=e.contributions.map(c=>({...c,entry}));
 entry.model={...e.model,created_at:new Date(0),
  toJSON(index){return {...this,index}},
  key:{toJSON(k){return k}},self:{value:42,toJSON(){return this}},
  single:{toJSON(){return {value:1,toJSON(){throw Error("repeated toJSON")}}}}
 };
 return entry
})`)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://example.test/models", nil)
	hook := ModelsCatalogHook{ID: "p:date", PluginID: "p", Setup: object(), Transform: &Function{fn.(*Reference)}}
	entries, _, err := RunModelsCatalog(req, []ModelsCatalogHook{hook}, CatalogJSON, sampleCatalog)
	if err != nil {
		t.Fatal(err)
	}
	model := entries.At(0).(*jsonx.Object).Field("model").(*jsonx.Object)
	if got := model.Field("created_at"); got != "1970-01-01T00:00:00.000Z" {
		t.Fatalf("created_at = %#v", got)
	}

	if model.Field("index") != "0" || model.Field("key") != "key" || obj(model, "self").Field("value") != jsonx.Int(42) || obj(model, "single").Field("value") != jsonx.Int(1) {
		t.Fatalf("toJSON: %v", model)
	}
}

func TestModelsCatalogSharedSubtrees(t *testing.T) {
	runtime := testRealm(t)
	ctx := gw.WithAuth(t.Context(), gw.AuthVars{User: &repo.User{}, APIKey: &repo.APIKey{}})
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://example.test/models", nil)
	entries, _ := sampleCatalog()
	first := entries.At(0).(*jsonx.Object)
	a := obj(first, "model")
	cs, _ := first.Array("contributions")
	source := obj(asObject(cs.At(0)), "model")
	reasoning := object("modes", jsonx.NewArray("auto"))
	source.Set("generation", object("reasoning", reasoning))
	a.Set("generation", object("reasoning", reasoning, "image_detail_original", false))
	price := object("rate", jsonx.Float(0.5))
	source.Set("pricing", price)
	a.Set("pricing", price)
	alias := entries.At(1).(*jsonx.Object)
	obj(alias, "model").Set("pricing", price)
	obj(alias, "model").Set("generation", object("image_detail_original", true))
	cs, _ = alias.Array("contributions")
	other := obj(asObject(cs.At(1)), "model")
	other.Set("upstreamModelId", source.Field("upstreamModelId"))
	other.Set("pricing", price.ShallowCopy())
	prefixed := a.ShallowCopy()
	prefixed.Set("id", "p/sample")
	entries.Append(object("model", prefixed, "contributions", jsonx.NewArray(cs.At(0))))
	fn, err := runtime.run(ctx, "evaluate", `entries=>{
 const [a,alias]=entries,src=a.contributions[0].model,other=alias.contributions[1].model;
 if(src.generation===a.model.generation||src.generation.reasoning!==a.model.generation.reasoning||
    a.model.generation.image_detail_original!==false||alias.model.generation.image_detail_original!==true)throw Error("model projection");
 if(src.pricing!==a.model.pricing||src.pricing===other.pricing||other.pricing.rate!==0.5)throw Error("price identity");
 for(const {model} of entries)model.pricing.rate*=2;
 if(src.pricing.rate!==4||other.pricing.rate!==0.5)throw Error("shared rates");
 return entries
}`)
	if err != nil {
		t.Fatal(err)
	}
	hook := ModelsCatalogHook{ID: "p:price", PluginID: "p", Transform: &Function{fn.(*Reference)}}
	out, _, err := RunModelsCatalog(req, []ModelsCatalogHook{hook}, CatalogJSON, func() (*jsonx.Array, error) { return entries, nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range out.All() {
		if obj(obj(asObject(v), "model"), "pricing").Field("rate") != jsonx.Int(4) {
			t.Fatal("incorrect public price")
		}
	}
}

func TestModelsCatalogClientFields(t *testing.T) {
	runtime := testRealm(t)
	ctx := gw.WithAuth(t.Context(), gw.AuthVars{User: &repo.User{}, APIKey: &repo.APIKey{}})
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://example.test/models", nil)
	fn, err := runtime.run(ctx, "evaluate", `entries=>entries.map(({model,contributions})=>({
 model:{...model,aliasedFrom:undefined,extra:1n,get privateField(){throw Error("private field")},toJSON(){throw Error("unexpected model serialization")}},
 contributions:contributions.map(c=>({...c,extra:1n,upstream:{...c.upstream,kind:"chatgpt",extra:1n},
  model:{...c.model,extra:1n,upstreamData:{extra:1n,supportsDisabledReasoning:true}}}))
}))`)
	if err != nil {
		t.Fatal(err)
	}
	hook := ModelsCatalogHook{ID: "p:project", PluginID: "p", Transform: &Function{fn.(*Reference)}}
	for _, output := range []CatalogOutput{CatalogAgent, CatalogCodex, CatalogClaude, CatalogTypeSafe, CatalogGemini} {
		out, _, err := RunModelsCatalog(req, []ModelsCatalogHook{hook}, output, sampleCatalog)
		if err != nil {
			t.Fatalf("%s: %v", output, err)
		}
		entry := asObject(out.At(0))
		if obj(entry, "model").Field("display_name") != "Sample" {
			t.Fatalf("%s: %v", output, entry)
		}
		if output == CatalogCodex {
			if obj(entry, "model").Has("aliasedFrom") {
				t.Fatal("cleared alias still present")
			}
			src := obj(asObject(array(entry, "contributions").At(0)), "model")
			if src.Field("upstreamModelId") != "upstream" || obj(src, "upstreamData").Field("supportsDisabledReasoning") != true {
				t.Fatal(src)
			}
		}
	}
}
