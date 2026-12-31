package host

import (
	"archive/zip"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"io"
	"strings"
	"testing"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestEpoch1ArchiveOptionDefaults(t *testing.T) {
	archive, err := zip.OpenReader("../testdata/plugins/control.flwplg")
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	var source []byte
	for _, f := range archive.File {
		if f.Name != "server/index.mjs" {
			continue
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		source, err = io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(source) == 0 {
		t.Fatal("missing fixture server entry")
	}
	ctx := t.Context()
	module, err := testRealm(t).load(ctx, "file:///legacy-control/server/index.mjs", plugins.LoadOptions{PluginID: "acme-control", HostImport: ServerImport, Source: string(source)})
	if err != nil {
		t.Fatal(err)
	}
	v, err := module.Value(ctx, "registration")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := SnapshotRegistration(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := Registration(raw)
	if err != nil {
		t.Fatal(err)
	}
	legacy := reg.Runtime.DefaultOptions
	if legacy.Has("vendorDialect") || legacy.Field("openaiChatCompletionsMaxTokensParam") != "max_completion_tokens" {
		t.Fatal("legacy static default not adapted")
	}
	u := &shared.UpstreamRecord{Config: object("tags", jsonx.NewArray("deepseek"))}
	options, err := core.CallHook(reg.Runtime.OptionDefaultsForRecord, u)
	if err != nil || options.Field("openaiChatCompletionsDisableThinkingStyle") != "deepseek-thinking-disabled" || options.Field("openaiChatCompletionsJsonSchemaFallback") != "downgrade-json-object" || options.Field("openaiChatCompletionsStrictFieldWhitelist") != "none" {
		t.Fatalf("legacy dynamic default not adapted: %v", err)
	}
	u.OptionOverrides = object("openaiChatCompletionsMaxTokensParam", "max_tokens")
	if _, err := core.CallHook(reg.Runtime.OptionDefaultsForRecord, u); err == nil {
		t.Fatal("unrepresentable sparse option silently passed to legacy hook")
	}
}

func TestEpoch1SDKOptionContract(t *testing.T) {
	module, err := testRealm(t).load(t.Context(), "file:///legacy-options/index.mjs", plugins.LoadOptions{PluginID: "legacy-options", HostImport: ServerImport, Source: `export default resolve=>({setup(){
	  const u=resolve("@floway-dev/upstream-shared");
	  if(u.UPSTREAM_OPTION_IDS[0]!=="vendorDialect"||u.UPSTREAM_OPTION_IDS.includes("openaiChatCompletionsMaxTokensParam"))throw Error("IDs");
	  const a=u.resolveEffectiveOptions({vendorDialect:"mistral"},[{vendorDialect:"qwen"}]);
	  if(a.vendorDialect!=="qwen"||Object.hasOwn(a,"openaiChatCompletionsMaxTokensParam"))throw Error("resolution");
	  if(u.normalizeOptionOverrides({vendorDialect:"deepseek"}).vendorDialect!=="deepseek")throw Error("validation");
	  let rejected=false;
	  try{u.normalizeOptionOverrides({openaiChatCompletionsMaxTokensParam:"max_tokens"})}catch{rejected=true}
	  if(!rejected)throw Error("accepted v2 option");
	}})`})
	if err != nil {
		t.Fatal(err)
	}
	if err = module.Setup(t.Context(), object()); err != nil {
		t.Fatal(err)
	}
}

func TestLegacySerializedOptionEnvelopePreservesRawConfig(t *testing.T) {
	raw := `{"config":{"vendorDialect":"foreign","raw":900719925474099312345678,"n":1.000},"option_defaults":{"vendorDialect":"deepseek"},"other":[-0,1.00e+03]}`
	got, err := rewriteLegacyOptionEnvelope(raw, legacySerializedOptionEnvelope)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, `{"config":{"vendorDialect":"foreign","raw":900719925474099312345678,"n":1.000},"option_defaults":`) || !strings.HasSuffix(got, `,"other":[-0,1.00e+03]}`) {
		t.Fatalf("unrelated bytes changed: %s", got)
	}
	parsed, err := jsonx.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	options, _ := parsed.(*jsonx.Object).Object("option_defaults")
	if options.Field("openaiChatCompletionsDisableThinkingStyle") != "deepseek-thinking-disabled" || options.Has("vendorDialect") {
		t.Fatal("legacy options not expanded")
	}
}

func TestLegacyStageModelProjection(t *testing.T) {
	atomic, err := atomicPluginOptions(object("vendorDialect", "deepseek"), true)
	if err != nil {
		t.Fatal(err)
	}
	original := object("id", "m", "options", atomic)
	request := pipeline.NewRecord(pipeline.F("model", original), pipeline.F("other", "unchanged"))
	projected, err := stagePluginValue(request, gatewayRecord)
	if err != nil {
		t.Fatal(err)
	}
	pmodel, _ := projected.(*jsonx.Object).Object("model")
	options, _ := pmodel.Object("options")
	if options.Field("vendorDialect") != "deepseek" || options.Has("openaiChatCompletionsMaxTokensParam") {
		t.Fatal("old stage model options not preserved")
	}
	result, err := legacyStageInput(projected, gatewayRecord, request)
	if err != nil {
		t.Fatal(err)
	}
	out := gatewayRecord.record(result, request)
	if value, _ := out.Get("model"); value != original {
		t.Fatal("unchanged model identity lost")
	}
	atomic.Set("openaiChatCompletionsStrictFieldWhitelist", "mistral")
	if _, err := stagePluginValue(request, gatewayRecord); err == nil {
		t.Fatal("unrepresentable tuple accepted by old stage")
	}
}

func TestEpoch1ArchivedManualModelCacheOptions(t *testing.T) {
	archive, err := zip.OpenReader("../testdata/plugins/pipeline.flwplg")
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	var source []byte
	for _, file := range archive.File {
		if file.Name != "server/index.mjs" {
			continue
		}
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		source, err = io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(source) == 0 {
		t.Fatal("missing original archive source")
	}
	ctx := t.Context()
	module, err := testRealm(t).load(ctx, "file:///archived-manual/server/index.mjs", plugins.LoadOptions{PluginID: "archived-manual", HostImport: ServerImport, Source: string(source)})
	if err != nil {
		t.Fatal(err)
	}
	value, err := module.Value(ctx, "registration")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := SnapshotRegistration(ctx, value)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := Registration(raw)
	if err != nil {
		t.Fatal(err)
	}
	legacyOverride := object("vendorDialect", "deepseek")
	atomic, err := atomicPluginOptions(legacyOverride, false)
	if err != nil {
		t.Fatal(err)
	}
	// Native storage receives normalized model configs, including kind derived
	// from endpoints. Exercise the same production normalizer before saving.
	manual, err := shared.ModelsField(jsonx.NewArray(object("upstreamModelId", "test-model", "optionOverrides", atomic, "endpoints", object("openaiChatCompletions", object()))), reg.Kind)
	if err != nil {
		t.Fatal(err)
	}
	u := shared.UpstreamRecord{ID: "archive-manual", Kind: reg.Kind, Name: "archive manual", Enabled: true, CreatedAt: "2026-01-01T00:00:00.000Z", UpdatedAt: "2026-01-01T00:00:00.000Z", Config: object("baseUrl", "https://example.invalid"), OptionOverrides: object()}
	models, err := reg.Runtime.ProjectManualModels(&u, manual)
	if err != nil || len(models) != 1 {
		t.Fatalf("project %v %v", models, err)
	}
	check := func(model *jsonx.Object) {
		t.Helper()
		opts, _ := model.Object("options")
		if opts.Has("vendorDialect") || opts.Field("openaiChatCompletionsDisableThinkingStyle") != "deepseek-thinking-disabled" || opts.Field("openaiChatCompletionsJsonSchemaFallback") != "downgrade-json-object" || opts.Field("openaiChatCompletionsStrictFieldWhitelist") != "none" {
			t.Fatalf("legacy model dialect not atomized: %v", opts)
		}
	}
	check(models[0])
	db := initRepoFixture(t)
	insertion := repo.UpstreamInsertion{Upstream: u, ManualModels: repo.ManualModelRows(manual), ModelsWrite: &repo.UpstreamModelsWrite{Models: []repo.UpstreamModelEntry{{Source: repo.ManualModel, Model: models[0]}}}}
	if got, err := db.Upstreams.Insert(ctx, insertion); err != nil || got == nil {
		t.Fatalf("save archive model: %v", err)
	}
	rows, err := db.UpstreamModels.ListByUpstream(ctx, u.ID, repo.ManualModel)
	if err != nil || len(rows) != 1 {
		t.Fatalf("read stored model: %v %v", rows, err)
	}
	check(rows[0].Model.(*jsonx.Object))
}
