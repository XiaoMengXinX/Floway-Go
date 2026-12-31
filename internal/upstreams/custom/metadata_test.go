package custom_test

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom/controlplane"
)

func metadataRecord(ids ...any) *shared.UpstreamRecord {
	return &shared.UpstreamRecord{ID: "u", Kind: "custom", OptionOverrides: j.NewObject(), Config: j.NewObject(
		j.M("apiKey", ""), j.M("baseUrl", "https://example.test"), j.M("ingressHeadersRules", j.NewArray()),
		j.M("endpoints", j.NewObject(j.M("openaiChatCompletions", j.NewObject()))), j.M("metadataProviders", j.NewArray(ids...)))}
}

func TestMetadataConfig(t *testing.T) {
	u := metadataRecord("a", "b")
	config := u.Config.(*j.Object)
	for _, serialize := range []cp.RecordSerializer{controlplane.Registration.SerializeFull, controlplane.Registration.SerializeRedacted} {
		value, err := serialize(j.NewObject(), u, nil)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := value.(*j.Object).Object("config")
		if !j.Equal(out.Field("metadataProviders"), j.NewArray("a", "b")) {
			t.Fatal(out)
		}
	}
	if same, err := custom.Registration.SameRemoteConnection(u, metadataRecord("b", "a")); err != nil || same {
		t.Fatal(same, err)
	}
	for _, v := range []any{nil, j.NewArray()} {
		config.Set("metadataProviders", v)
		parsed, err := custom.ParseUpstreamConfig(config)
		if err != nil || parsed.Has("metadataProviders") {
			t.Fatal(parsed, err)
		}
	}
	for _, tc := range []struct {
		value          any
		stored, schema string
	}{
		{"a", "metadataProviders must be an array", ""},
		{j.NewArray("a", "B"), "metadataProviders[1] must be a valid plugin id", "metadataProviders entries must be valid plugin ids"},
		{j.NewArray("a", "a"), "metadataProviders contains duplicate entry a", "metadataProviders must not contain duplicate entries"},
	} {
		config.Set("metadataProviders", tc.value)
		if _, err := custom.ParseUpstreamConfig(config); err == nil || err.Error() != "Malformed custom upstream config: "+tc.stored {
			t.Fatal(err)
		}
		result, err := controlplane.ConfigSchema.Run(t.Context(), config)
		if err != nil || len(result.Issues) != 1 || tc.schema != "" && result.Issues[0].Message != tc.schema {
			t.Fatal(result.Issues, err)
		}
	}
}

func TestMetadataConfigErrorOrder(t *testing.T) {
	config := j.NewObject(j.M("apiKey", j.Int(1)), j.M("metadataProviders", "x"))
	if _, err := custom.ParseUpstreamConfig(config); err == nil || err.Error() != "Malformed custom upstream config: metadataProviders must be an array" {
		t.Fatal(err)
	}
}

func TestMetadataProviderList(t *testing.T) {
	handler := controlplane.Registration.CreateRoutes(cp.RouteDeps{ListPluginsWithContribution: func(_ context.Context, kind string) (*j.Array, error) {
		if kind != "customModelMetadata" {
			t.Fatal(kind)
		}
		return j.NewArray(j.NewObject(j.M("id", "a"), j.M("name", j.NewObject(j.M("en", "A"))))), nil
	}})
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/metadata-providers", nil))
	if w.Code != 200 || w.Body.String() != `{"providers":[{"id":"a","name":{"en":"A"}}]}` {
		t.Fatal(w.Code, w.Body)
	}
}

func metadataFetcher(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
	return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"manual"},{"id":"auto","vendor":{"tag":"keep"},"owned_by":"owner","created":10}]}`))}, nil
}

func TestMetadataDependency(t *testing.T) {
	u := metadataRecord("absent")
	_, err := custom.Registration.GetModels(t.Context(), u, core.ModelsRequest{})
	var dep *core.UpstreamPluginDependencyUnavailableError
	if !errors.As(err, &dep) || dep.ContributionType != "customModelMetadata" || dep.ContributionID != "absent" || err.Error() != `Custom model metadata provider "absent" is not loaded (its owning plugin may be disabled or unavailable).` {
		t.Fatal(err)
	}
	u.Config.(*j.Object).Set("modelsFetch", j.NewObject(j.M("enabled", false), j.M("authStyle", "bearer")))
	if _, err := custom.Registration.GetModels(t.Context(), u, core.ModelsRequest{}); err != nil {
		t.Fatal(err)
	}
}

func TestMetadataEmptyEndpoints(t *testing.T) {
	u := metadataRecord("sample")
	u.Config.(*j.Object).Set("endpoints", j.NewObject())
	defer custom.SetMetadataProvider("sample", nil)
	calls := 0
	custom.SetMetadataProvider("sample", func(_ context.Context, entries *j.Array, _ *j.Object) (any, error) {
		calls++
		if entries.Len() != 0 {
			t.Fatal(entries)
		}
		return j.NewArray(), nil
	})
	fetch := func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"m1"}]}`))}, nil
	}
	models, err := custom.Registration.GetModels(t.Context(), u, core.ModelsRequest{Fetcher: fetch})
	if err != nil || len(models) != 0 || calls != 1 {
		t.Fatal(models, calls, err)
	}
	response := j.NewObject(j.M("data", j.NewArray(j.NewObject(j.M("id", "m1")), j.NewObject(j.M("id", "text-embedding")))))
	models, err = custom.ProjectModels(u, nil, response)
	if err != nil || len(models) != 1 || models[0].Field("id") != "text-embedding" {
		t.Fatal(models, err)
	}
	if keys := strings.Join(models[0].Keys(), ","); keys != "id,upstreamModelId,limits,kind,endpoints,upstreamData,options,opaqueBlobCompatibilityScope" {
		t.Fatal(keys)
	}
}

func TestMetadataChain(t *testing.T) {
	u := metadataRecord("first", "second")
	defer custom.SetMetadataProvider("first", nil)
	defer custom.SetMetadataProvider("second", nil)
	manual := j.NewObject(j.M("upstreamModelId", "manual"), j.M("endpoints", u.Config.(*j.Object).Field("endpoints")))
	custom.SetMetadataProvider("first", func(_ context.Context, entries *j.Array, info *j.Object) (any, error) {
		if entries.Len() != 1 || info.Field("pluginId") != "first" || info.Field("authStyle") != "bearer" || info.Field("baseUrl") != "https://example.test" || info.Field("upstreamId") != "u" {
			t.Fatal(entries, info)
		}
		entry := entries.At(0).(*j.Object)
		raw, _ := entry.Object("rawItem")
		vendor, _ := raw.Object("vendor")
		vendor.Set("tag", "changed")
		model, _ := entry.Object("model")
		if model.Field("upstreamModelId") != "auto" || model.Has("options") || model.Has("owned_by") {
			t.Fatal(model)
		}
		extra := model.ShallowCopy()
		extra.Set("upstreamModelId", "added")
		model.Set("publicModelId", "alias")
		model.Set("optionOverrides", j.NewObject(j.M("stripPromptCacheKey", true)))
		return j.NewArray(extra, manual, model), nil
	})
	custom.SetMetadataProvider("second", func(_ context.Context, entries *j.Array, _ *j.Object) (any, error) {
		if entries.Len() != 3 || entries.At(0).(*j.Object).Has("rawItem") || entries.At(1).(*j.Object).Has("rawItem") {
			t.Fatal(entries)
		}
		auto := entries.At(2).(*j.Object)
		raw, _ := auto.Object("rawItem")
		vendor, _ := raw.Object("vendor")
		if vendor.Field("tag") != "keep" {
			t.Fatal(raw)
		}
		return j.NewArray(auto.Field("model"), entries.At(0).(*j.Object).Field("model"), entries.At(1).(*j.Object).Field("model")), nil
	})
	models, err := custom.Registration.GetModels(t.Context(), u, core.ModelsRequest{ManualModels: []shared.ModelConfig{manual}, Fetcher: metadataFetcher})
	if err != nil || len(models) != 3 || models[0].Field("id") != "manual" || models[1].Field("id") != "alias" || models[2].Field("id") != "added" {
		t.Fatal(models, err)
	}
	m := models[1]
	if m.Has("rawItem") || m.Field("owned_by") != "owner" || !j.Equal(m.Field("created"), j.Int(10)) {
		t.Fatal(m)
	}
	for _, key := range []string{"options", "optionOverrides"} {
		opts, _ := m.Object(key)
		if opts.Field("stripPromptCacheKey") != true {
			t.Fatal(key, opts)
		}
	}
}

func TestMetadataResults(t *testing.T) {
	u := metadataRecord("test")
	defer custom.SetMetadataProvider("test", nil)
	for _, tc := range []struct{ mode, message string }{
		{"type", `must return an array of UpstreamModelConfig.`},
		{"wire", `produced duplicate upstreamModelId "manual".`},
		{"catalog", `produced duplicate catalog model "manual" for kind "generation".`},
	} {
		custom.SetMetadataProvider("test", func(_ context.Context, entries *j.Array, _ *j.Object) (any, error) {
			if tc.mode == "type" {
				return nil, nil
			}
			m, _ := entries.At(0).(*j.Object).Object("model")
			second := m.ShallowCopy()
			if tc.mode == "catalog" {
				second.Set("upstreamModelId", "other")
				second.Set("publicModelId", "manual")
			}
			return j.NewArray(m, second), nil
		})
		_, err := custom.Registration.GetModels(t.Context(), u, core.ModelsRequest{Fetcher: metadataFetcher})
		if err == nil || err.Error() != `Custom model metadata provider "test" `+tc.message {
			t.Fatal(err)
		}
	}
}

func TestMetadataCancellation(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	stop := errors.New("stop")
	defer custom.SetMetadataProvider("one", nil)
	defer custom.SetMetadataProvider("two", nil)
	custom.SetMetadataProvider("one", func(context.Context, *j.Array, *j.Object) (any, error) { cancel(stop); return j.NewArray(), nil })
	custom.SetMetadataProvider("two", func(context.Context, *j.Array, *j.Object) (any, error) {
		t.Fatal("called after cancellation")
		return nil, nil
	})
	_, err := custom.Registration.GetModels(ctx, metadataRecord("one", "two"), core.ModelsRequest{Fetcher: metadataFetcher})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
}

func TestMetadataOverlay(t *testing.T) {
	t.Cleanup(custom.ResetMetadataProvidersForTesting)
	enrich := custom.MetadataEnricher(func(_ context.Context, entries *j.Array, _ *j.Object) (any, error) { return entries, nil })
	registration := &custom.MetadataRegistration{Resolve: func(context.Context) (custom.MetadataEnricher, error) { return enrich, nil }}
	for _, want := range []bool{true, false} {
		if changed, err := registration.Register("one"); err != nil || changed != want {
			t.Fatal(changed, err)
		}
	}
	custom.ResetMetadataProvidersForTesting()
	if changed, err := custom.SetMetadataProvider("one", nil); err != nil || changed {
		t.Fatal("reset retained provider")
	}
}
