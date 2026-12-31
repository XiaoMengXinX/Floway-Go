package codex

import (
	"context"
	"io"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

func TestResolutionCache(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const version = "0.144.3-beta.2"
		defer inMemoryCache.Delete(version)
		incoming := make(chan struct{}, 2)
		release := make(chan struct{})
		platform.InitFetch(func(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
			if ctx.Done() != nil || len(init.Headers) != 0 || url != "https://raw.githubusercontent.com/openai/codex/rust-v"+version+"/codex-rs/models-manager/models.json" {
				t.Errorf("version fetch: %s %v", url, init.Headers)
			}
			incoming <- struct{}{}
			<-release
			return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(`{"models":[
 {"slug":"early","input_modalities":["audio"],"supported_reasoning_levels":[{"effort":"ultra","description":"v1"}]},
 {"slug":"second","multi_agent_version":"v2","supported_reasoning_levels":[{"effort":"ultra","description":"v2"},{"effort":"persistent"}],
 "model_messages":{"persistent_instructions":"stay","persistent_turn_budget":[1]}}]}`))}, nil
		}, platform.FetchOptions{})
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		resolve := func() *Resolution {
			r, err := ResolveCodexCatalog(ctx, "Codex/"+version+" build")
			if err != nil {
				t.Error(err)
			}
			return r
		}
		results := make(chan *Resolution, 2)
		for range 2 {
			go func() { results <- resolve() }()
		}
		<-incoming
		<-incoming
		close(release)
		a, b := <-results, <-results
		if a == nil || b == nil || a == b {
			t.Fatal("expected independent concurrent resolutions")
		}
		cached := resolve()
		if cached != a && cached != b || resolve() != cached || len(incoming) != 0 {
			t.Fatal("cache did not reuse the completed resolution")
		}
		caps := cached.Capabilities
		if cached.ClientVersion != version || !caps.AudioInput || text(caps.UltraReasoningLevel, "description") != "v2" || text(caps.PersistentProfile, "instructions") != "stay" || array(caps.PersistentProfile, "turnBudget").Len() != 1 {
			t.Fatal("version capabilities were not inferred from the exact catalog")
		}
	})
}

func TestReasoningOverrides(t *testing.T) {
	t.Parallel()
	m := mustObject(`{"id":"m","endpoints":{"openaiResponses":{}}}`)
	for _, tc := range []struct {
		name, base string
		want       any
	}{
		{"explicit null with valid max", `{"multi_agent_reasoning_effort":null,"supported_reasoning_levels":[{"effort":"max"}]}`, nil},
		{"null pointing outside thinking efforts", `{"multi_agent_reasoning_effort":null,"supported_reasoning_levels":[{"effort":"low"},{"effort":"disabled"}]}`, "low"},
		{"empty levels with none default", `{"default_reasoning_level":"none","supported_reasoning_levels":[]}`, "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := mustObject(tc.base)
			entry, err := SynthesizeCatalogEntry(m, base, Capabilities{ClientVersion: "0.151.0", UltraReasoningLevel: reasoningLevel("ultra")}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			key := "multi_agent_reasoning_effort"
			if base.Has("default_reasoning_level") {
				key = "default_reasoning_level"
			}
			if got := entry.Field(key); got != tc.want {
				t.Errorf("%s = %v, want %v", key, got, tc.want)
			}
		})
	}
}

func TestPersistentProfileAlreadyPresent(t *testing.T) {
	t.Parallel()
	m := mustObject(`{"id":"m","endpoints":{"openaiResponses":{}}}`)
	base := mustObject(`{"supported_reasoning_levels":[{"effort":"persistent","description":"existing"}],"model_messages":{"instructions_template":"kept"}}`)
	sources := []ModelSource{{PersistentEffort: mustObject(`{"value":"high"}`)}}
	got, err := SynthesizeCatalogEntry(m, base, Capabilities{ClientVersion: "0.177.3"}, nil, sources)
	if err != nil {
		t.Fatal(err)
	}
	if !jsonx.Equal(got.Field("model_messages"), base.Field("model_messages")) || got.Has("experimental_supported_tools") || text(levelByEffort(array(got, "supported_reasoning_levels"), "persistent"), "description") != "existing" {
		t.Fatal("expected persistent level and original messages")
	}
}

func TestUnderlyingCatalogMatch(t *testing.T) {
	t.Parallel()
	snapshot := mustObject(`{"models":[{"slug":"base","display_name":"Original","extra":1}]}`)
	model := mustObject(`{"id":"alias","kind":"generation","endpoints":{"openaiResponses":{}}}`)
	source := func(id string) catalog.ModelContribution {
		m := model.ShallowCopy()
		m.Set("upstreamModelId", id)
		return catalog.ModelContribution{Model: m}
	}
	for _, other := range []string{"base", "different"} {
		t.Run(other, func(t *testing.T) {
			t.Parallel()
			entry := catalog.AddressableIDEntry{ID: "alias", Model: model, Contributions: []catalog.ModelContribution{source("base"), source(other)}}
			got, err := AssembleCodexCatalog(t.Context(), snapshot, []catalog.AddressableIDEntry{entry}, Capabilities{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if array(got, "models").At(0).(CatalogModel).Has("extra") != (other == "base") {
				t.Error("underlying slug agreement")
			}
		})
	}
}

func TestPersistentSourcePrecedence(t *testing.T) {
	t.Parallel()
	model := mustObject(`{"id":"m","endpoints":{"openaiResponses":{}}}`)
	enabled := true
	configured := mustObject(`{"value":"high"}`)
	native := ModelSource{Endpoints: object(model, "endpoints"), SupportsDisabledReasoning: &enabled, PersistentEffort: configured}
	shim := ModelSource{PersistentEffort: configured}
	for _, tc := range []struct {
		name              string
		sources           []ModelSource
		persistent, tools bool
	}{
		{"native with configured effort", []ModelSource{native}, true, false},
		{"mixed sources", []ModelSource{shim, native}, true, true},
		{"unsupported source", []ModelSource{native, shim, {}}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := SynthesizeCatalogEntry(model, nil, Capabilities{ClientVersion: "0.177.3"}, nil, tc.sources)
			if err != nil {
				t.Fatal(err)
			}
			persistent := levelByEffort(array(got, "supported_reasoning_levels"), "persistent") != nil
			tools := array(got, "experimental_supported_tools").Len() != 0
			if persistent != tc.persistent || tools != tc.tools {
				t.Errorf("persistent=%t tools=%t, want %t %t", persistent, tools, tc.persistent, tc.tools)
			}
		})
	}
}

func TestCatalogFieldTypes(t *testing.T) {
	if !MeetsCodexMinimum("1.2", "1.2") || MeetsCodexMinimum("1.2", "1.2.0") {
		t.Fatal("missing version component")
	}
	caps, err := capabilitiesFromExactCatalog(mustObject(`{"models":[{"supported_reasoning_levels":[1]}]}`))
	if err != nil || caps != (Capabilities{}) {
		t.Fatalf("%+v %v", caps, err)
	}
	_, err = capabilitiesFromExactCatalog(mustObject(`{"models":[{"supported_reasoning_levels":{}}]}`))
	if err == nil || err.Error() != "model.supported_reasoning_levels?.find is not a function" {
		t.Fatal(err)
	}
	_, err = AssembleCodexCatalog(t.Context(), mustObject(`{"models":[{"slug":"x","service_tiers":null}]}`), nil, Capabilities{}, nil)
	if _, ok := err.(*jsonx.TypeError); !ok {
		t.Fatal(err)
	}
	platform.InitFetch(func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(`{"models":[{"input_modalities":"audio"}]}`))}, nil
	}, platform.FetchOptions{})
	defer inMemoryCache.Delete("0.1.1")
	result, err := ResolveCodexCatalog(t.Context(), "codex/0.1.1")
	if err != nil || !result.Capabilities.AudioInput {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestPrimitiveCatalogEntries(t *testing.T) {
	base := mustObject(`{"slug":"m","supported_reasoning_levels":[1],"service_tiers":[1]}`)
	entry, err := SynthesizeCatalogEntry(mustObject(`{"id":"m","limits":{},"endpoints":{}}`), base, Capabilities{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if levels := array(entry, "supported_reasoning_levels"); levels.Len() != 1 || levels.At(0) != jsonx.Int(1) {
		t.Fatal(levels)
	}
	got, err := AssembleCodexCatalog(t.Context(), jsonx.NewObject(jsonx.M("models", jsonx.NewArray(base))), nil, Capabilities{}, nil)
	if err != nil || !got.Has("models") || array(got, "models").Len() != 0 {
		t.Fatal(got, err)
	}
}
func TestNullCatalogEntries(t *testing.T) {
	_, err := SynthesizeCatalogEntry(mustObject(`{"id":"m","limits":{},"endpoints":{}}`), mustObject(`{"slug":"m","supported_reasoning_levels":[null]}`), Capabilities{}, nil, nil)
	if err == nil || err.Error() != "Cannot destructure property 'effort' of 'object null' as it is null." {
		t.Errorf("reasoning: %v", err)
	}
	_, err = AssembleCodexCatalog(t.Context(), mustObject(`{"models":[{"slug":"m","service_tiers":[null]}]}`), nil, Capabilities{}, nil)
	if err == nil || err.Error() != "Cannot read properties of null (reading 'id')" {
		t.Errorf("tiers: %v", err)
	}
}

func TestAudioRoutes(t *testing.T) {
	const gemini = `{"geminiGenerateContent":{}}`
	const messages = `{"anthropicMessages":{}}`
	const chat = `{"openaiChatCompletions":{}}`
	model := mustObject(`{"id":"gemini","limits":{"max_context_window_tokens":1048576},"generation":{"modalities":{"input":["text","image","audio","audio"]}},"endpoints":` + gemini + `}`)
	source := func(endpoints string) ModelSource {
		return ModelSource{Endpoints: mustObject(endpoints), Generation: object(model, "generation")}
	}
	unspecified := ModelSource{Endpoints: mustObject(chat)}
	for _, tc := range []struct {
		name    string
		alias   bool
		routes  []ModelSource
		allowed bool
	}{
		{"public", false, nil, true},
		{"chat", false, []ModelSource{source(chat)}, true},
		{"responses", false, []ModelSource{source(`{"openaiResponses":{}}`)}, true},
		{"messages", false, []ModelSource{source(messages)}, false},
		{"messages before gemini", false, []ModelSource{source(`{"geminiGenerateContent":{},"anthropicMessages":{}}`)}, false},
		{"responses before messages", false, []ModelSource{source(`{"anthropicMessages":{},"openaiResponses":{}}`)}, true},
		{"direct missing declaration", false, []ModelSource{source(gemini), unspecified}, false},
		{"alias missing declaration", true, []ModelSource{source(gemini), unspecified}, true},
		{"alias messages fallback", true, []ModelSource{source(gemini), source(messages)}, false},
		{"missing endpoint", true, []ModelSource{source(`{}`)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := model.ShallowCopy()
			if tc.alias {
				m.Set("aliasedFrom", jsonx.NewObject())
			}
			for _, version := range []string{"0.144.0", "0.145.0"} {
				caps := Capabilities{ClientVersion: version, AudioInput: MeetsCodexMinimum(version, "0.145.0")}
				entry, err := SynthesizeCatalogEntry(m, nil, caps, nil, tc.routes)
				if err != nil {
					t.Fatal(err)
				}
				want := `["text","image"]`
				if tc.allowed && version == "0.145.0" {
					want = `["text","image","audio","audio"]`
				}
				got, err := jsonx.Encode(entry.Field("input_modalities"))
				if err != nil || string(got) != want || entry.Field("context_window") != jsonx.Int(1048576) || entry.Field("max_context_window") != jsonx.Int(1048576) {
					t.Fatalf("%s: %s, %v", version, got, err)
				}
			}
		})
	}
}

func TestAudioRouteProtocolOverride(t *testing.T) {
	model := mustObject(`{"id":"mixed","limits":{"max_context_window_tokens":1024},"generation":{"modalities":{"input":["text","audio"]}},"endpoints":{"anthropicMessages":{},"geminiGenerateContent":{}},"options":{"openaiResponsesTargetProtocol":"geminiGenerateContent"}}`)
	for _, source := range []bool{false, true} {
		t.Run(map[bool]string{false: "public", true: "contribution"}[source], func(t *testing.T) {
			var sources []ModelSource
			if source {
				sources = []ModelSource{{Endpoints: object(model, "endpoints"), Generation: object(model, "generation"), Options: object(model, "options")}}
			}
			entry, err := SynthesizeCatalogEntry(model, nil, Capabilities{ClientVersion: "0.145.0", AudioInput: true}, nil, sources)
			if err != nil {
				t.Fatal(err)
			}
			got, err := jsonx.Encode(entry.Field("input_modalities"))
			if err != nil || string(got) != `["text","audio"]` {
				t.Fatalf("input_modalities=%s err=%v", got, err)
			}
		})
	}
}
