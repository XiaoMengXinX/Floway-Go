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
		entries, response, err := RunModelsCatalog(r, []ModelsCatalogHook{hook}, sampleCatalog)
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
		_, _, err = RunModelsCatalog(req, []ModelsCatalogHook{hook, hook}, func() (*jsonx.Array, error) { return jsonx.NewArray(), nil })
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
		_, _, err = RunModelsCatalog(req, []ModelsCatalogHook{hook}, func() (*jsonx.Array, error) { return jsonx.NewArray(), nil })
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
	_, response, err := RunModelsCatalog(req, hooks, sampleCatalog)
	if err != nil {
		t.Fatal(err)
	}
	response.ServeHTTP(httptest.NewRecorder(), req)
}
