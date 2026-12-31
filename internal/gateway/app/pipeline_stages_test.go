package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"testing"
	"weak"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/hosts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

func stageManifest(routes ...string) *jsonx.Object {
	list := jsonx.NewArray()
	for _, id := range []string{"demo:main", "demo:missing"} {
		stage := jsonx.NewObject(jsonx.M("id", id), jsonx.M("anchor", "after-parse"))
		if len(routes) > 0 {
			keys := jsonx.NewArray()
			for _, route := range routes {
				keys.Append(route)
			}
			stage.Set("routes", keys)
		}
		list.Append(stage)
	}
	return jsonx.NewObject(jsonx.M("contributions", jsonx.NewObject(jsonx.M("pipelineStages", list))))
}

func TestPipelineStagesMatching(t *testing.T) {
	driver := NewPipelineStagesDriver(dataplane.New())
	entries := []plugins.ManifestEntry{{ID: "all", Manifest: stageManifest()}, {ID: "demo", Manifest: stageManifest("openaiEmbeddings")}, {ID: "other", Manifest: jsonx.NewObject()}}
	for _, tc := range []struct {
		requirements plugins.Requirements
		want         []string
	}{
		{nil, []string{"all", "demo"}},
		{plugins.Requirements{"upstreams": {"demo"}}, nil},
		{plugins.Requirements{"pipelineStages": {}}, nil},
		{plugins.Requirements{"pipelineStages": {"alphaSearch"}}, []string{"all"}},
		{plugins.Requirements{"pipelineStages": {"alphaSearch", "openaiEmbeddings"}}, []string{"all", "demo"}},
	} {
		ids, err := driver.ResolveMatchingPluginIDs(t.Context(), entries, plugins.Repository{}, tc.requirements)
		if err != nil || !slices.Equal(ids, tc.want) {
			t.Fatalf("requirements=%v ids=%v err=%v", tc.requirements, ids, err)
		}
	}
}

func TestPipelineStagesRegistration(t *testing.T) {
	platform.InitEnv(func(string) (string, bool) { return "", false })
	plane := dataplane.New()
	driver := NewPipelineStagesDriver(plane)
	manifest := stageManifest("openaiEmbeddings")
	contributions, _ := manifest.Object("contributions")
	stages, _ := contributions.Array("pipelineStages")
	stages.Append(jsonx.NewObject(jsonx.M("id", "demo:limit"), jsonx.M("anchor", "before-read-body"), jsonx.M("routes", jsonx.NewArray("openaiEmbeddings", "geminiGenerateContent", "anthropicMessages"))))
	session, err := driver.CreateSetupSession("demo", manifest)
	if err != nil {
		t.Fatal(err)
	}
	setup := jsonx.NewObject(jsonx.M("pluginId", "demo"))
	if err = session.AttachContext(setup); err != nil {
		t.Fatal(err)
	}
	mod, err := host.LoadServerModule(t.Context(), "file:///test-pipeline-stages/setup.mjs", plugins.LoadOptions{PluginID: "demo", HostImport: host.ServerImport, Source: `
export default load=>{
 const {defineStep,required}=load("@floway-dev/pipeline");
 const {jsonErrorHttpResponse}=load("@floway-dev/gateway-data-plane/pipeline-stages");
 return {setup({registerPipelineStage:register}){
 register("demo:limit",defineStep({name:"limit",request:{needs:{"inbound.http.raw":required()},provides:{"inbound.http.maxBodyBytes":required()}},execute(req,s){
   if(!req["inbound.http.raw"])throw Error("missing raw stream");
   return s.next({...req,"inbound.http.maxBodyBytes":32})
 }}));
 const step=defineStep({name:"intercept",request:{needs:{modelId:required()}},shortCircuit:{"inbound.http.response":required()},execute(req){return jsonErrorHttpResponse(409,{model:req.modelId})}});
 register(null,step); register("demo:extra",step); register("demo:main",step); register("demo:main",null);
 }}
}`})
	if err != nil {
		t.Fatal(err)
	}
	if err = mod.Setup(t.Context(), setup); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if changed, _ := driver.Deactivate("demo"); changed {
			if err := driver.CommitChanges(); err != nil {
				t.Error(err)
			}
		}
	})
	for _, run := range []struct {
		fn      func() (plugins.SessionResult, error)
		changed bool
	}{{session.Preflight, false}, {session.Activate, true}, {session.Activate, false}} {
		result, err := run.fn()
		if err != nil || !result.HasErrors || !result.HasDeclaredContributions || !result.HasActiveContributions || result.OverlayChanged != run.changed || result.Diagnostics.Len() != 4 {
			t.Fatalf("%+v %v %v", result, err, result.Diagnostics)
		}
		for i, message := range []string{
			"registered a pipeline stage with an invalid id.",
			`registered pipeline stage "demo:extra" which is not declared in manifest.json contributions.pipelineStages.`,
			`registered duplicate pipeline stage "demo:main".`,
			`declared pipeline stage "demo:missing" in manifest.json but did not register it during setup().`,
		} {
			diag := result.Diagnostics.At(i).(*jsonx.Object)
			if diag.Field("message") != `Plugin "demo" `+message || diag.Field("code") != setupThrow || diag.Has("detail") != (i != 0) {
				t.Fatal(diag)
			}
		}
	}
	if err = driver.CommitChanges(); err != nil {
		t.Fatal(err)
	}
	compiled, err := plane.GetCompiledDataPlane()
	if err != nil {
		t.Fatal(err)
	}
	options := hosts.Options{Assertions: pipeline.AssertAlways, Resolvers: gwruntime.Resolvers{
		Bindings:   func(*http.Request) *gwruntime.Bindings { return &gwruntime.Bindings{Repo: &repo.Repo{}} },
		Background: func(*http.Request) platform.BackgroundScheduler { return func(run func()) { run() } },
	}}
	ctx := gwruntime.WithAuth(t.Context(), gwruntime.AuthVars{APIKey: &repo.APIKey{ID: "demo"}, User: &repo.User{}, ClientSettings: &contracts.ClientSettings{}})
	for _, tc := range []struct {
		key, path, body string
		status          int
		want            string
	}{
		{"openaiEmbeddings", "/v1/embeddings", `{"model":"demo","input":"x"}`, 409, `{"model":"demo"}`},
		{"openaiEmbeddings", "/v1/embeddings", strings.Repeat("x", 33), 413, "maximum allowed size of 32 bytes."},
		{"anthropicMessages", "/v1/messages", strings.Repeat("x", 33), 413, `"request_id":"req_`},
		{"geminiGenerateContent", "/v1beta/models/x:generateContent", strings.Repeat("x", 33), 413, `"status":"INVALID_ARGUMENT"`},
		{"geminiGenerateContent", "/v1beta/models/x:countTokens", strings.Repeat("x", 33), 413, `"status":"INVALID_ARGUMENT"`},
		{"geminiGenerateContent", "/v1beta/models/x:unknown", strings.Repeat("x", 33), 404, "Unknown Gemini model action"},
	} {
		r := httptest.NewRequestWithContext(ctx, "POST", "http://example.test"+tc.path, strings.NewReader(tc.body))
		w := httptest.NewRecorder()
		err := hosts.ServePipelineHTTP(w, r, compiled.HTTPRoutes[tc.key], options)
		if err != nil || w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatalf("status=%d body=%s err=%v", w.Code, w.Body, err)
		}
	}
	if _, err = driver.Deactivate("demo"); err != nil {
		t.Fatal(err)
	}
	if err = driver.CommitChanges(); err != nil {
		t.Fatal(err)
	}
	base, err := plane.GetCompiledDataPlane()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1beta/models/x", "/v1beta/models/x:unknown"} {
		body := strings.NewReader("unread")
		r := httptest.NewRequestWithContext(ctx, "POST", "http://example.test"+path, io.NopCloser(body))
		w := httptest.NewRecorder()
		err = hosts.ServePipelineHTTP(w, r, base.HTTPRoutes["geminiGenerateContent"], options)
		if err != nil || w.Code != 404 || body.Len() != len("unread") {
			t.Fatalf("path=%s status=%d unread=%d err=%v", path, w.Code, body.Len(), err)
		}
	}
}

func TestPipelineStagesCompilationDiagnostics(t *testing.T) {
	driver := NewPipelineStagesDriver(dataplane.New())
	session, err := driver.CreateSetupSession("demo", stageManifest("geminiGenerateContent", "alphaSearch", "openaiEmbeddings"))
	if err != nil {
		t.Fatal(err)
	}
	setup := jsonx.NewObject()
	if err = session.AttachContext(setup); err != nil {
		t.Fatal(err)
	}
	register := setup.Field("registerPipelineStage").(host.SetupCallback)
	register([]any{"demo:main", pipeline.MustStep(pipeline.StepDef{Name: "requires-stream", Request: pipeline.Edge{Needs: pipeline.Spec{common.Stream.Required()}}})})
	register([]any{"demo:missing", pipeline.MustStep(pipeline.StepDef{Name: "valid"})})
	result, err := session.Preflight()
	if err != nil || result.HasActiveContributions || !result.HasErrors || result.Diagnostics.Len() != 3 {
		t.Fatalf("%+v %v", result, err)
	}
	for i, key := range []string{"alphaSearch", "geminiGenerateContent", "openaiEmbeddings"} {
		diag := result.Diagnostics.At(i).(*jsonx.Object)
		detail, _ := diag.String("detail")
		if !strings.Contains(detail, "stream") || diag.Field("code") != activationFailed || diag.Field("message") != `Plugin "demo" pipeline stages failed compilation on route "`+key+`": `+detail {
			t.Fatal(diag)
		}
	}
}

func TestPipelineStagesSessionLifetime(t *testing.T) {
	module, err := host.LoadServerModule(t.Context(), "file:///test-pipeline-stages/session.mjs", plugins.LoadOptions{PluginID: "demo", HostImport: host.ServerImport, Source: `
export default load=>({setup(ctx){
 const {defineStep}=load("@floway-dev/pipeline");
 ctx.registerPipelineStage("demo:main",defineStep({name:"captured",execute(r,s){
    if(ctx.pluginId!=="demo")throw new Error("missing setup context");
    return s.next(r);
 }}));
}})`})
	if err != nil {
		t.Fatal(err)
	}
	prepare := func() weak.Pointer[pipelineStagesSession] {
		session, err := NewPipelineStagesDriver(dataplane.New()).CreateSetupSession("demo", stageManifest("openaiEmbeddings"))
		if err != nil {
			t.Fatal(err)
		}
		setup := jsonx.NewObject(jsonx.M("pluginId", "demo"))
		if err := session.AttachContext(setup); err != nil {
			t.Fatal(err)
		}
		if err := module.Setup(t.Context(), setup); err != nil {
			t.Fatal(err)
		}
		r, err := session.Preflight()
		if err != nil || !r.HasActiveContributions {
			t.Fatalf("preflight %+v %v", r, err)
		}
		return weak.Make(session.(*pipelineStagesSession))
	}
	ref := prepare()
	runtime.GC()
	if ref.Value() != nil {
		t.Fatal("stage retaining setup also retained the preflight session")
	}
}
