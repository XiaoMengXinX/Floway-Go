package app

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/models"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func modelsManifest(t *testing.T, source string) *jsonx.Object {
	t.Helper()
	value, err := jsonx.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	return jsonx.NewObject(jsonx.M("contributions", jsonx.NewObject(jsonx.M("modelsCatalog", value))))
}

func TestModelsCatalogDriver(t *testing.T) {
	d := NewModelsCatalogPluginDriver(&models.Registry{})
	manifest := modelsManifest(t, `{"transforms":[{"id":"demo:a"},{"id":"demo:b"}],"formatters":[{"id":"demo:f"}]}`)
	entries := []plugins.ManifestEntry{{ID: "demo", Manifest: manifest}, {ID: "other", Manifest: jsonx.NewObject()}}
	for _, tc := range []struct {
		req  plugins.Requirements
		want []string
	}{
		{nil, []string{"demo"}}, {plugins.Requirements{}, nil}, {plugins.Requirements{"modelsCatalog": {"*", "a"}}, []string{"demo"}},
	} {
		ids, err := d.ResolveMatchingPluginIDs(t.Context(), entries, plugins.Repository{}, tc.req)
		if err != nil || !slices.Equal(ids, tc.want) {
			t.Fatalf("matching %v: %v %v", tc.req, ids, err)
		}
	}
	_, err := d.ResolveMatchingPluginIDs(t.Context(), entries, plugins.Repository{}, plugins.Requirements{"modelsCatalog": {"a", "b"}})
	if err == nil || err.Error() != "Unsupported modelsCatalog lease requirement: a, b" {
		t.Fatal(err)
	}
	session, err := d.CreateSetupSession("demo", manifest)
	if err != nil {
		t.Fatal(err)
	}
	setup := jsonx.NewObject()
	if err := session.AttachContext(setup); err != nil {
		t.Fatal(err)
	}
	transform := setup.Field("registerModelsTransform").(host.SetupCallback)
	transform(nil)
	transform([]any{"other:a", true})
	transform([]any{"demo:a", &host.Function{}})
	transform([]any{"demo:a", &host.Function{}})
	setup.Field("registerModelsFormatter").(host.SetupCallback)([]any{"demo:f", false})
	result, err := session.Preflight()
	if err != nil || !result.HasDeclaredContributions || !result.HasActiveContributions || !result.HasErrors || result.OverlayChanged {
		t.Fatalf("%+v %v", result, err)
	}
	want := []string{
		`Plugin "demo" called registerModelsTransform() with a non-string or empty id.`,
		`Plugin "demo" registered models catalog transform "other:a" which is not declared in manifest.json contributions.modelsCatalog.transforms.`,
		`Plugin "demo" registered duplicate models catalog transform "demo:a".`,
		`Plugin "demo" declared models catalog transform "demo:b" in manifest.json but did not register it during setup().`,
		`Models catalog formatter "demo:f" must be an object with match(ctx) and format(entries, ctx) functions.`,
	}
	if result.Diagnostics.Len() != len(want) {
		t.Fatal(result.Diagnostics)
	}
	for i, v := range result.Diagnostics.All() {
		item := v.(*jsonx.Object)
		if item.Field("code") != "SETUP_THROW" || item.Field("message") != want[i] || item.Has("detail") != (i != 0) {
			t.Fatalf("%d: %v", i, item)
		}
	}
	if changed, err := d.Deactivate("demo"); changed || err != nil {
		t.Fatalf("preflight published hooks: %v", err)
	}
}

func TestModelsCatalogRequest(t *testing.T) {
	ctx := t.Context()
	registry := &models.Registry{}
	d := NewModelsCatalogPluginDriver(registry)
	manifest := modelsManifest(t, `{"transforms":[{"id":"demo:a","order":2},{"id":"demo:b","order":-1}],"formatters":[{"id":"demo:f"}]}`)
	session, err := d.CreateSetupSession("demo", manifest)
	if err != nil {
		t.Fatal(err)
	}
	setup := jsonx.NewObject(jsonx.M("pluginId", "demo"))
	if err := session.AttachContext(setup); err != nil {
		t.Fatal(err)
	}
	module, err := host.LoadServerModule(ctx, "file:///models-catalog/request.mjs", plugins.LoadOptions{PluginID: "demo", HostImport: host.ServerImport, Source: `
 export default ()=>({setup(s){
 s.registerModelsTransform("demo:a",(entries,c)=>{
 if(!Object.isFrozen(entries)||!Object.isFrozen(entries[0])||!Object.isFrozen(entries[0].model)||!Object.isFrozen(entries[0].contributions)||Object.isFrozen(entries[0].model.limits))throw new Error("freeze depth");
 if(c.headers.has("x-mutation")||c.url.searchParams.has("mutation"))throw new Error("shared headers");
 return entries.map(e=>{
  const model={...e.model,id:e.model.id+"!"};
  switch(c.headers.get("x-format")){
   case "rename": model.toJSON=()=>({id:"public/"+model.id});break;
   case "omit": model.toJSON=()=>undefined;break;
   case "date": model.created_at=new Date(0);break;
   case "invalid-date": model.created_at=new Date(NaN);break;
   case "limits": model.limits={max_prompt_tokens:undefined,max_context_window_tokens:512,max_output_tokens:undefined};break;
   case "raw":
    model.pricing={toJSON(key){return {key}}};
    model.big=1n;
    model.extra=model;
    model.toJSON=()=>{throw Error("unexpected model serialization")};
    break;
  }
  return {...e,model}
 })
 });
 s.registerModelsTransform("demo:b",async(entries,c)=>{
 if(c.pluginId!=="demo"||c.user.id!==2||c.apiKey.id!=="k"||c.apiKey.upstreamIds!==null||"key" in c.apiKey||!(c.signal instanceof AbortSignal))throw new Error("unexpected context");
 if(!Object.isFrozen(c)||!Object.isFrozen(c.user)||!Object.isFrozen(c.apiKey)||c.headers.has("authorization")||c.headers.has("cookie")||c.headers.has("x-floway-session")||c.url.searchParams.has("key"))throw new Error("private fields");
 c.headers.set("x-mutation","one");c.url.searchParams.set("mutation","one");
 if(c.headers.get("x-format")==="invalid")return [{}];
 return [{model:{id:"sample",display_name:"Sample",object:"model",type:"model",limits:{},kind:"generation",endpoints:{openaiResponses:{}},opaqueBlobCompatibilityScope:{bindToUpstream:true}},contributions:[]}]
 });
 class Formatter{
 match(c){
 if(this!==formatter)throw Error("match receiver");
 return this.matches(c)
 }

 matches(c){
 if(c.headers.get("x-format")==="bad-match"||c.url.pathname.includes("/models/"))return Promise.resolve(true);
 if(c.headers.get("x-format")==="bad-response")return true;
 return c.headers.get("x-format")==="custom"
 }
 async format(entries,c){
 if(this!==formatter)throw Error("format receiver");
 return c.headers.get("x-format")==="bad-response"?{}:new Response(c.url.pathname+" "+entries[0].model.id,{status:201,headers:{"x-plugin":c.pluginId}})
 }
 }
 const formatter=new Formatter();
 s.registerModelsFormatter("demo:f",formatter)
 }})`})
	if err != nil {
		t.Fatal(err)
	}
	if err = module.Setup(ctx, setup); err != nil {
		t.Fatal(err)
	}
	result, err := session.Activate()
	if err != nil || result.HasErrors || !result.OverlayChanged {
		t.Fatalf("%+v %v", result, err)
	}
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	reader := catalog.NewReader(repo.New(db, repo.Options{}))
	ctx = gwruntime.WithAuth(ctx, gwruntime.AuthVars{User: &repo.User{ID: 2, IsAdmin: true}, APIKey: &repo.APIKey{ID: "k"}})
	request := func(custom bool) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://gateway.test/v1/models?key=a&key=b", nil)
		r.Header.Set("Authorization", "Bearer synthetic")
		r.Header.Set("Cookie", "synthetic")
		r.Header.Set("X-Floway-Session", "synthetic")
		if custom {
			r.Header.Set("X-Format", "custom")
		}
		w := httptest.NewRecorder()
		if err := models.ServeModelsWithProvider(w, r, func() (catalog.Reader, error) { return reader, nil }, registry); err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := request(true)
	if w.Code != 201 || w.Header().Get("X-Plugin") != "demo" || w.Body.String() != "/v1/models sample!" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	w = request(false)
	data, err := jsonx.Parse(w.Body.String())
	if err != nil || w.Code != 200 || data.(*jsonx.Object).Field("first_id") != "sample!" || data.(*jsonx.Object).Field("last_id") != "sample!" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for _, tc := range []struct {
		mode, ua, want string
		status         int
	}{
		{"rename", "", `"first_id":"sample!","last_id":"sample!","data":[{"id":"public/sample!"}]`, 200},
		{"date", "typesafe-sdk/1", `model.created_at?.slice is not a function`, 502},
		{"omit", "", `"first_id":"sample!","last_id":"sample!","data":[null]`, 200},
		{"limits", "genai-js/1", `"inputTokenLimit":512`, 200},
		{"limits", "claude-code/1", `"max_input_tokens":512,"max_tokens":null`, 200},
		{"raw", "genai-js/1", `"baseModelId":"sample!"`, 200},
		{"raw", "typesafe-sdk/1", `"description":"Sample"`, 200},
		{"raw", "claude-code/1", `"display_name":"Sample"`, 200},
		{"raw", "genai-js/1", `"pricing":{"key":"pricing"}`, 200},
		{"invalid-date", "claude-code/1", `"created_at":null`, 200},
		{"date", "claude-code/1", `"created_at":"1970-01-01T00:00:00.000Z"`, 200},
	} {
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://gateway.test/v1/models", nil)
		r.Header.Set("X-Format", tc.mode)
		r.Header.Set("User-Agent", tc.ua)
		w := httptest.NewRecorder()
		if err := models.ServeModelsWithProvider(w, r, func() (catalog.Reader, error) { return reader, nil }, registry); err != nil {
			t.Fatal(err)
		}
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s %s: %d %s", tc.mode, tc.ua, w.Code, w.Body)
		}
	}
	for _, tc := range []struct {
		mode, message string
		loads         int
	}{
		{"invalid", `Models catalog transform "demo:b" returned an invalid ModelsCatalogEntry at index 0`, 1},
		{"bad-match", `Models catalog formatter "demo:f" match() must return a boolean`, 0},
		{"bad-response", `Models catalog formatter "demo:f" must return a Response`, 1},
	} {
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://gateway.test/v1/models", nil)
		r.Header.Set("X-Format", tc.mode)
		w := httptest.NewRecorder()
		loads := 0
		if err := models.ServeModelsWithProvider(w, r, func() (catalog.Reader, error) { loads++; return reader, nil }, registry); err != nil {
			t.Fatal(err)
		}
		result, err := jsonx.Parse(w.Body.String())
		if err != nil || w.Code != 502 || loads != tc.loads {
			t.Fatalf("%s: %d loads=%d %s", tc.mode, w.Code, loads, w.Body)
		}
		detail, _ := result.(*jsonx.Object).Object("error")
		if detail.Field("message") != tc.message || detail.Field("type") != "api_error" {
			t.Fatal(w.Body)
		}
	}
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://gateway.test/v1beta/models/sample!", nil)
	r.Header.Set("X-Format", "raw")
	w = httptest.NewRecorder()
	if err := models.ServeGeminiModelInfoWithProvider(w, r, func() (catalog.Reader, error) { return reader, nil }, registry); err != nil {
		t.Fatal(err)
	}
	data, err = jsonx.Parse(w.Body.String())
	if err != nil || w.Code != 200 || data.(*jsonx.Object).Field("baseModelId") != "sample!" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if changed, err := d.Deactivate("demo"); !changed || err != nil {
		t.Fatal(changed, err)
	}
	w = request(true)
	if w.Code != 200 || w.Body.String() != `{"object":"list","has_more":false,"first_id":null,"last_id":null,"data":[]}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
