package app

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/upstreams"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom"
)

func metadataManifest() *j.Object {
	return j.NewObject(j.M("contributions", j.NewObject(j.M("customModelMetadata", j.NewObject()))))
}
func metadataUpstream() shared.UpstreamRecord {
	return shared.UpstreamRecord{ID: "u", Name: "Custom", Kind: "custom", Enabled: true, OptionOverrides: j.NewObject(), Config: j.NewObject(
		j.M("apiKey", ""), j.M("baseUrl", "https://example.test"), j.M("ingressHeadersRules", j.NewArray()),
		j.M("endpoints", j.NewObject(j.M("openaiChatCompletions", j.NewObject()))), j.M("metadataProviders", j.NewArray("sample")))}
}

func TestCustomMetadataDriver(t *testing.T) {
	d := &customMetadataDriver{}
	defer d.Deactivate("sample")
	ctx := t.Context()
	session, err := d.CreateSetupSession("sample", metadataManifest())
	if err != nil {
		t.Fatal(err)
	}
	setup := j.NewObject(j.M("pluginId", "sample"), j.M("kv", j.NewObject()), j.M("files", j.NewObject()))
	if err = session.AttachContext(setup); err != nil {
		t.Fatal(err)
	}
	mod, err := host.LoadServerModule(ctx, "file:///custom-metadata-test.mjs", plugins.LoadOptions{HostImport: host.ServerImport, PluginID: "sample", Source: `
 export default resolve=>({setup(s){
 const registry=resolve("@floway-dev/upstream").getUpstreamContributionRegistry("customModelMetadata")
 const enrich=async(entries,c)=>{
 const e=registry.find("sample")
 if(Object.keys(entries[0].model).join()!=="kind,endpoints,upstreamModelId,display_name,limits")throw Error(Object.keys(entries[0].model).join())
 if(e.pluginId!=="sample"||e.id!=="sample"||e.value.enricher!==enrich||e.value.storage.kv!==s.kv||e.value.storage.files!==s.files)throw Error("registry identity")
 if(!(c.signal instanceof AbortSignal)||c.signal.aborted||c.pluginId!==s.pluginId||c.kv!==s.kv||c.files!==s.files||c.upstreamId!=="u")throw Error("bad context")
 return entries.map(({model,rawItem})=>({...model,publicModelId:rawItem.alias}))
 }
 s.registerCustomModelMetadata(enrich)
 s.registerCustomModelMetadata(()=>[])
 }})`})
	if err != nil {
		t.Fatal(err)
	}
	if err = mod.Setup(ctx, setup); err != nil {
		t.Fatal(err)
	}
	pre, err := session.Preflight()
	if err != nil || pre.OverlayChanged || !pre.HasErrors || !pre.HasActiveContributions || pre.Diagnostics.Len() != 1 {
		t.Fatal(pre, err)
	}
	u := metadataUpstream()
	if _, err = custom.Registration.GetModels(ctx, &u, core.ModelsRequest{}); err == nil {
		t.Fatal("preflight installed provider")
	}
	result, err := session.Activate()
	if err != nil || !result.OverlayChanged || !j.Equal(result.Diagnostics, pre.Diagnostics) {
		t.Fatal(result, err)
	}
	if again, err := session.Activate(); err != nil || again.OverlayChanged {
		t.Fatal(again, err)
	}
	unattached, err := d.CreateSetupSession("sample", metadataManifest())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unattached.Activate(); err == nil || err.Error() != `Plugin "sample" setup session activated without attached storage context.` {
		t.Fatal(err)
	}
	fetch := func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"m","alias":"public","display_name":"D","limits":{"max_output_tokens":3}}]}`))}, nil
	}
	models, err := custom.Registration.GetModels(ctx, &u, core.ModelsRequest{Fetcher: fetch})
	if err != nil || len(models) != 1 || models[0].Field("id") != "public" {
		t.Fatal(models, err)
	}
	if changed, err := d.Deactivate("sample"); err != nil || !changed {
		t.Fatal(changed, err)
	}
}

func TestCustomMetadataDiagnostics(t *testing.T) {
	d := &customMetadataDriver{}
	for _, tc := range []struct {
		manifest *j.Object
		calls    int
		message  string
	}{
		{j.NewObject(), 2, "called registerCustomModelMetadata() without declaring contributions.customModelMetadata in manifest.json."},
		{metadataManifest(), 0, "declared contributions.customModelMetadata in manifest.json but did not call registerCustomModelMetadata() during setup()."},
		{metadataManifest(), 1, `registered an invalid custom model metadata enricher: Custom model metadata enricher for plugin "sample" must be a function.`},
	} {
		s, err := d.CreateSetupSession("sample", tc.manifest)
		if err != nil {
			t.Fatal(err)
		}
		setup := j.NewObject()
		if err = s.AttachContext(setup); err != nil {
			t.Fatal(err)
		}
		for range tc.calls {
			setup.Field("registerCustomModelMetadata").(host.SetupCallback)([]any{false})
		}
		result, err := s.Preflight()
		if err != nil || !result.HasErrors || result.HasActiveContributions || result.Diagnostics.Len() != 1 || result.Diagnostics.At(0).(*j.Object).Field("message") != `Plugin "sample" `+tc.message {
			t.Fatal(result, err)
		}
	}
}

func TestCustomMetadataInvalidFirstRegistration(t *testing.T) {
	d := &customMetadataDriver{}
	session, err := d.CreateSetupSession("sample", metadataManifest())
	if err != nil {
		t.Fatal(err)
	}
	setup := j.NewObject()
	if err := session.AttachContext(setup); err != nil {
		t.Fatal(err)
	}
	register := setup.Field("registerCustomModelMetadata").(host.SetupCallback)
	register([]any{false})
	register([]any{&host.Reference{}})
	result, err := session.Preflight()
	if err != nil || result.HasActiveContributions || result.Diagnostics.Len() != 2 {
		t.Fatal(result, err)
	}
	for i, want := range []string{
		`Plugin "sample" registered an invalid custom model metadata enricher: Custom model metadata enricher for plugin "sample" must be a function.`,
		`Plugin "sample" called registerCustomModelMetadata() more than once during setup().`,
	} {
		if got := result.Diagnostics.At(i).(*j.Object).Field("message"); got != want {
			t.Fatalf("diagnostic %d: got %v, want %s", i, got, want)
		}
	}
}

func TestCustomMetadataUsageAndRefresh(t *testing.T) {
	platform.InitFetch(func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return nil, errors.New("unexpected network request")
	}, platform.FetchOptions{})
	platform.InitEnv(func(string) (string, bool) { return "", false })
	ctx := gw.WithAuth(t.Context(), gw.AuthVars{User: &repo.User{ID: 1, IsAdmin: true}})
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	store := repo.New(db, repo.Options{})
	if _, err = store.Upstreams.Insert(ctx, repo.UpstreamInsertion{Upstream: metadataUpstream()}); err != nil {
		t.Fatal(err)
	}
	d := &customMetadataDriver{}
	entries := []plugins.ManifestEntry{{ID: "sample", Manifest: metadataManifest()}, {ID: "other", Manifest: metadataManifest()}}
	refs, err := d.InspectUsage(ctx, entries, plugins.FromRepo(store))
	if err != nil || refs["sample"].Len() != 1 || refs["other"].Len() != 0 {
		t.Fatal(refs, err)
	}
	ref := refs["sample"].At(0).(*j.Object)
	if ref.Field("resourceId") != "u" || ref.Field("resourceName") != "Custom" || ref.Field("contributionId") != "sample" {
		t.Fatal(ref)
	}
	result, err := d.ValidateUpdate(j.NewObject(), refs["sample"])
	if err != nil || result.OK || result.Error != "Cannot update plugin: custom model metadata contribution is still in use." || !j.Equal(result.InUse, refs["sample"]) {
		t.Fatal(result, err)
	}
	ids, err := d.ResolveMatchingPluginIDs(ctx, entries, plugins.FromRepo(store), plugins.Requirements{"customModelMetadata": {"other"}})
	if err != nil || !slices.Equal(ids, []string{"other"}) {
		t.Fatal(ids, err)
	}
	other := metadataUpstream()
	other.ID = "disabled-fetch"
	other.Config.(*j.Object).Set("metadataProviders", j.NewArray("other"))
	other.Config.(*j.Object).Set("modelsFetch", j.NewObject(j.M("enabled", false), j.M("authStyle", "bearer")))
	if _, err = store.Upstreams.Insert(ctx, repo.UpstreamInsertion{Upstream: other}); err != nil {
		t.Fatal(err)
	}
	ids, err = d.ResolveMatchingPluginIDs(ctx, entries, plugins.FromRepo(store), nil)
	if err != nil || !slices.Equal(ids, []string{"sample"}) {
		t.Fatal(ids, err)
	}
	registry, err := cp.NewRegistry(BuiltinUpstreamRegistrations...)
	if err != nil {
		t.Fatal(err)
	}
	var leases []plugins.Requirements
	deps := upstreams.Deps{Repo: store, Registry: registry, WithModelPlugins: func(ctx context.Context, requirements plugins.Requirements, run func(context.Context) error) error {
		leases = append(leases, requirements)
		return run(ctx)
	}}
	r := httptest.NewRequestWithContext(ctx, "POST", "/api/upstreams/u/list-models", nil)
	r.SetPathValue("id", "u")
	w := httptest.NewRecorder()
	if err = deps.FetchSavedModels(w, r); err != nil {
		t.Fatal(err)
	}
	if len(leases) != 1 || !slices.Equal(leases[0]["customModelMetadata"], []string{"sample"}) || !slices.Equal(leases[0]["upstreams"], []string{"custom"}) {
		t.Fatal(leases)
	}
	body, err := j.Parse(w.Body.String())
	if err != nil || w.Code != 409 || !body.(*j.Object).Has("modelsCache") || body.(*j.Object).Field("error") != `Custom model metadata provider "sample" is not loaded (its owning plugin may be disabled or unavailable).` {
		t.Fatal(w.Code, w.Body, err)
	}
	invalid := metadataUpstream()
	invalid.ID = "invalid"
	invalid.Config.(*j.Object).Set("apiKey", j.Int(1))
	if _, err := store.Upstreams.Insert(ctx, repo.UpstreamInsertion{Upstream: invalid}); err != nil {
		t.Fatal(err)
	}
	const want = "Malformed custom upstream config: apiKey must be a string"
	if _, err := d.InspectUsage(ctx, entries, plugins.FromRepo(store)); err == nil || err.Error() != want {
		t.Fatal(err)
	}
	if _, err := d.ResolveMatchingPluginIDs(ctx, entries, plugins.FromRepo(store), nil); err == nil || err.Error() != want {
		t.Fatal(err)
	}
	if ids, err := d.ResolveMatchingPluginIDs(ctx, entries, plugins.FromRepo(store), plugins.Requirements{metadataContribution: {"sample"}}); err != nil || !slices.Equal(ids, []string{"sample"}) {
		t.Fatal(ids, err)
	}
}
