package shared_test

import (
	"errors"
	"math/big"
	"reflect"
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestNormalizeDisabledPublicModelIDsMalformed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		input     jsonx.Value
		want      []string
		wantErr   string
		typeError bool
	}{
		{"string iterates characters", "abc", []string{"a", "b", "c"}, "", false},
		{"string iterates code points", "😀a😀", []string{"😀", "a"}, "", false},
		{"array trims and dedupes", jsonx.NewArray(" a ", "a", "", "b"), []string{"a", "b"}, "", false},
		{"object is not iterable", jsonx.NewObject(jsonx.M("a", jsonx.Int(1))), nil, "ids is not iterable", true},
		{"null is not iterable", nil, nil, "ids is not iterable", true},
		{"number element", jsonx.NewArray(jsonx.Int(1), "x", nil), nil, "disabledPublicModelIds entries must be strings, got number", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := shared.NormalizeDisabledPublicModelIDs(c.input)
			if c.wantErr != "" {
				if err == nil || err.Error() != c.wantErr {
					t.Fatalf("got error %v, want %s", err, c.wantErr)
				}
				var typeErr *jsonx.TypeError
				if errors.As(err, &typeErr) != c.typeError {
					t.Fatalf("error %T, want TypeError=%v", err, c.typeError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, c.want) {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestResolveOptionsExplicitUndefined(t *testing.T) {
	t.Parallel()
	defaults := jsonx.NewObject()
	for _, id := range shared.UpstreamOptionIDs {
		defaults.Set(id, "default-"+id)
	}
	defaults.Set("inlineSystem", "keep")
	layer := jsonx.NewObject(jsonx.M("openaiChatCompletionsDisableThinkingStyle", "deepseek-thinking-disabled"))
	layer.Define("inlineSystem", jsonx.Undefined)

	effective := shared.ResolveEffectiveOptions(defaults, layer)
	if effective.Len() != len(shared.UpstreamOptionIDs) {
		t.Fatalf("got %d options, want %d", effective.Len(), len(shared.UpstreamOptionIDs))
	}
	if got := effective.Field("inlineSystem"); got != "keep" {
		t.Fatalf("inlineSystem = %v, want keep", got)
	}
	if got := effective.Field("openaiChatCompletionsDisableThinkingStyle"); got != "deepseek-thinking-disabled" {
		t.Fatalf("openaiChatCompletionsDisableThinkingStyle = %v, want deepseek-thinking-disabled", got)
	}

	sourced := shared.ResolveUpstreamOptionsWithSource(defaults, shared.OptionLayer{Scope: "upstream", Overrides: layer})
	var inline, thinking *shared.SourcedOption
	for i := range sourced {
		if sourced[i].ID == "inlineSystem" {
			inline = &sourced[i]
		}
		if sourced[i].ID == "openaiChatCompletionsDisableThinkingStyle" {
			thinking = &sourced[i]
		}
	}
	if inline == nil || inline.Value != "keep" || inline.Source != "default" {
		t.Fatalf("inlineSystem = %#v, want keep from default", inline)
	}
	if thinking == nil || thinking.Value != "deepseek-thinking-disabled" || thinking.Source != "upstream" {
		t.Fatalf("openaiChatCompletionsDisableThinkingStyle = %#v, want deepseek-thinking-disabled from upstream", thinking)
	}
}

func TestTypeOfBigInt(t *testing.T) {
	t.Parallel()
	value := big.NewInt(1)
	if _, err := shared.NormalizeUpstreamHue(value); err == nil || err.Error() != "upstreamHue must be a number, got bigint" {
		t.Fatalf("NormalizeUpstreamHue: %v", err)
	}
	if _, err := shared.NormalizeDisabledPublicModelIDs(jsonx.NewArray(value)); err == nil ||
		err.Error() != "disabledPublicModelIds entries must be strings, got bigint" {
		t.Fatalf("NormalizeDisabledPublicModelIDs: %v", err)
	}
}

func TestRawNumbersInValidators(t *testing.T) {
	t.Parallel()
	raw, err := jsonx.RawNumber("1.0")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := shared.NormalizeUpstreamHue(raw); err == nil || err.Error() != "upstreamHue must be a number, got object" {
		t.Fatalf("NormalizeUpstreamHue: %v", err)
	}
	if _, err := shared.NormalizeDisabledPublicModelIDs(jsonx.NewArray(raw)); err == nil ||
		err.Error() != "disabledPublicModelIds entries must be strings, got object" {
		t.Fatalf("NormalizeDisabledPublicModelIDs: %v", err)
	}
	spec := shared.OptionSpec{ID: "n", Kind: shared.NumberOption, Group: "general"}
	if got := shared.DescribeOptionValueError(spec, raw); got != "must be a finite number" {
		t.Fatalf("DescribeOptionValueError = %q", got)
	}
	if _, err := shared.ParseOptionOverridesWire(raw); err == nil ||
		err.Error() != "Unknown option_overrides ids: rawJSON" {
		t.Fatalf("ParseOptionOverridesWire: %v", err)
	}
	if _, err := shared.EndpointsField(raw, "e", false); err == nil ||
		err.Error() != "Malformed e: unsupported endpoint rawJSON" {
		t.Fatalf("EndpointsField: %v", err)
	}
	if _, err := shared.PricingField(raw, "m.pricing"); err == nil ||
		err.Error() != "Malformed m.pricing: unknown fields: rawJSON" {
		t.Fatalf("PricingField: %v", err)
	}
}

func TestPublicModelIDRejectsNonString(t *testing.T) {
	t.Parallel()
	raw, err := jsonx.RawNumber("1.0")
	if err != nil {
		t.Fatal(err)
	}
	model := jsonx.NewObject(jsonx.M("upstreamModelId", "m"), jsonx.M("publicModelId", raw))
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		shared.PublicModelID(model)
	}()
	typeErr, ok := recovered.(*jsonx.TypeError)
	if !ok || typeErr.Error() != "model.publicModelId?.trim is not a function" {
		t.Fatalf("got %v, want model.publicModelId?.trim is not a function TypeError", recovered)
	}
}

func definedObject(members ...jsonx.Member) *jsonx.Object {
	object := jsonx.NewObject()
	for _, member := range members {
		object.Define(member.Key, member.Value)
	}
	return object
}

func parseOneModel(t *testing.T, model *jsonx.Object) shared.ModelConfig {
	t.Helper()
	models, err := shared.ModelsField(jsonx.NewArray(model), "custom")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 {
		t.Fatalf("got %d models, want 1", len(models))
	}
	return models[0]
}

func TestModelFieldsExplicitUndefined(t *testing.T) {
	t.Parallel()
	base := func(endpoint string, extra ...jsonx.Member) *jsonx.Object {
		endpoints := jsonx.NewObject(jsonx.M(endpoint, jsonx.NewObject()))
		members := append([]jsonx.Member{jsonx.M("upstreamModelId", "m"), jsonx.M("endpoints", endpoints)}, extra...)
		return jsonx.NewObject(members...)
	}

	limitsModel := parseOneModel(t, base("openaiChatCompletions",
		jsonx.M("limits", definedObject(jsonx.M("max_output_tokens", jsonx.Undefined)))))
	limits, ok := limitsModel.Object("limits")
	if !ok || limits.Len() != 0 {
		t.Fatalf("limits = %v, want empty object", limitsModel.Field("limits"))
	}

	rerankModel := parseOneModel(t, base("rerank",
		jsonx.M("rerankTarget", definedObject(jsonx.M("protocol", "cohere-v2"), jsonx.M("path", jsonx.Undefined)))))
	rerankTarget, ok := rerankModel.Object("rerankTarget")
	if !ok || rerankTarget.Has("path") || rerankTarget.Field("protocol") != "cohere-v2" {
		t.Fatalf("rerankTarget = %v, want protocol only", rerankModel.Field("rerankTarget"))
	}

	decisionModel := parseOneModel(t, base("decision",
		jsonx.M("decisionTarget", definedObject(jsonx.M("protocol", "openai-decisions"), jsonx.M("path", jsonx.Undefined)))))
	decisionTarget, ok := decisionModel.Object("decisionTarget")
	if !ok || decisionTarget.Has("path") || decisionTarget.Field("protocol") != "openai-decisions" {
		t.Fatalf("decisionTarget = %v, want protocol only", decisionModel.Field("decisionTarget"))
	}

	scopeModel := parseOneModel(t, base("openaiChatCompletions",
		jsonx.M("opaqueBlobCompatibilityScope", definedObject(jsonx.M("bindToUpstream", true), jsonx.M("key", jsonx.Undefined)))))
	scope, ok := scopeModel.Object("opaqueBlobCompatibilityScope")
	if !ok || scope.Has("key") || scope.Field("bindToUpstream") != true {
		t.Fatalf("scope = %v, want bindToUpstream only", scopeModel.Field("opaqueBlobCompatibilityScope"))
	}

	pricingModel := parseOneModel(t, base("openaiChatCompletions",
		jsonx.M("pricing", jsonx.NewObject(jsonx.M("entries", jsonx.NewArray(
			jsonx.NewObject(jsonx.M("rates", definedObject(
				jsonx.M("input_tokens", "1"), jsonx.M("output_tokens", jsonx.Undefined))))))))))
	pricing := shared.PricingOf(pricingModel.Field("pricing").(*jsonx.Object))
	if pricing == nil || len(pricing.Entries) != 1 || pricing.Entries[0].Rates.Len() != 1 ||
		pricing.Entries[0].Rates.Field("input_tokens") != "1" {
		t.Fatalf("pricing = %v, want input_tokens only", pricingModel.Field("pricing"))
	}
}

func TestParseProxyFallbackListMalformed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		input     jsonx.Value
		want      []shared.ProxyFallbackEntry
		wantErr   string
		typeError bool
	}{
		{"empty string", "", []shared.ProxyFallbackEntry{}, "", false},
		{"nonempty string", "abc", nil, "Cannot read properties of undefined (reading 'trim')", true},
		{"object is not iterable", jsonx.NewObject(jsonx.M("id", "x")), nil, "entries is not iterable", true},
		{"null is not iterable", nil, nil, "entries is not iterable", true},
		{"null entry", jsonx.NewArray(nil), nil, "Cannot read properties of null (reading 'id')", true},
		{"number entry", jsonx.NewArray(jsonx.Int(1)), nil, "Cannot read properties of undefined (reading 'trim')", true},
		{"missing id", jsonx.NewArray(jsonx.NewObject()), nil, "Cannot read properties of undefined (reading 'trim')", true},
		{"null id", jsonx.NewArray(jsonx.NewObject(jsonx.M("id", nil))), nil, "Cannot read properties of null (reading 'trim')", true},
		{"number id", jsonx.NewArray(jsonx.NewObject(jsonx.M("id", jsonx.Int(5)))), nil, "raw.id.trim is not a function", true},
		{"number colos", jsonx.NewArray(jsonx.NewObject(jsonx.M("id", "p"), jsonx.M("colos", jsonx.Int(5)))), nil, "colos is not iterable", true},
		{"null colos entry", jsonx.NewArray(jsonx.NewObject(jsonx.M("id", "p"), jsonx.M("colos", jsonx.NewArray(nil)))), nil, "Cannot read properties of null (reading 'trim')", true},
		{"number colos entry", jsonx.NewArray(jsonx.NewObject(jsonx.M("id", "p"), jsonx.M("colos", jsonx.NewArray(jsonx.Int(1))))), nil, "raw.trim is not a function", true},
		{"string colos", jsonx.NewArray(jsonx.NewObject(jsonx.M("id", " p "), jsonx.M("colos", "ab"))),
			[]shared.ProxyFallbackEntry{{ID: "p", Colos: []string{"A", "B"}}}, "", false},
		{"astral string colos", jsonx.NewArray(jsonx.NewObject(jsonx.M("id", "p"), jsonx.M("colos", "😀a"))),
			[]shared.ProxyFallbackEntry{{ID: "p", Colos: []string{"😀", "A"}}}, "", false},
		{"duplicates skip colos", jsonx.NewArray(
			jsonx.NewObject(jsonx.M("id", " "), jsonx.M("colos", jsonx.Int(5))),
			jsonx.NewObject(jsonx.M("id", "p"), jsonx.M("colos", "ab")),
			jsonx.NewObject(jsonx.M("id", "p"), jsonx.M("colos", jsonx.Int(5))),
		), []shared.ProxyFallbackEntry{{ID: "p", Colos: []string{"A", "B"}}}, "", false},
		{"null colos", jsonx.NewArray(jsonx.NewObject(jsonx.M("id", "p"), jsonx.M("colos", nil))), nil, "colos is not iterable", true},
		{"missing colos", jsonx.NewArray(jsonx.NewObject(jsonx.M("id", "q"))),
			[]shared.ProxyFallbackEntry{{ID: "q"}}, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := shared.ParseProxyFallbackList(c.input)
			if c.wantErr != "" {
				if err == nil || err.Error() != c.wantErr {
					t.Fatalf("got error %v, want %s", err, c.wantErr)
				}
				var typeErr *jsonx.TypeError
				if errors.As(err, &typeErr) != c.typeError {
					t.Fatalf("error %T, want TypeError=%v", err, c.typeError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %#v, want %#v", got, c.want)
			}
		})
	}
}

func TestEndpointValuesAndGenerationDefaults(t *testing.T) {
	e := definedObject(jsonx.M("openaiResponses", jsonx.Undefined), jsonx.M("openaiImagesEdits", jsonx.Undefined), jsonx.M("openaiCompletions", jsonx.Undefined), jsonx.M("rerank", nil))
	if shared.HasChatEndpoint(e) || shared.HasImageEndpoint(e) || shared.HasTextGenerationEndpoint(e) || shared.KindForEndpoints(e) != shared.Generation {
		t.Fatal("unexpected endpoint support")
	}
	e.Set("openaiResponses", jsonx.NewObject())
	modalities := jsonx.NewObject(jsonx.M("input", jsonx.NewArray("text")), jsonx.M("output", jsonx.NewArray("text")))
	generation := definedObject(jsonx.M("modalities", modalities), jsonx.M("image_detail_original", jsonx.Undefined))
	if got := shared.ReconcileGeneration(generation, e); got != nil {
		t.Fatalf("generation = %v", got)
	}
}

func TestProtocolOptionValidationAndInheritance(t *testing.T) {
	input := jsonx.NewObject(
		jsonx.M("anthropicMessagesSafeguards", "native"), jsonx.M("geminiGenerateContentMissingThoughtSignature", "skip-sentinel"),
		jsonx.M("budgetToEffortThresholds", jsonx.NewObject(jsonx.M("highMax", jsonx.Int(5)), jsonx.M("mediumMax", jsonx.Int(4)), jsonx.M("lowMax", jsonx.Int(3)))),
		jsonx.M("anthropicMessagesFallbackMaxTokens", jsonx.NewObject(jsonx.M("value", " 100 "))),
		jsonx.M("openaiChatCompletionsTargetProtocol", "anthropicMessages"),
		jsonx.M("openaiChatCompletionsContinuousUsageStats", true),
	)
	got, err := shared.NormalizeOptionOverrides(input)
	if err != nil {
		t.Fatal(err)
	}
	budget, _ := got.Object("budgetToEffortThresholds")
	if !slices.Equal(budget.Keys(), []string{"lowMax", "mediumMax", "highMax"}) {
		t.Fatal("budget key order")
	}
	fallback, _ := got.Object("anthropicMessagesFallbackMaxTokens")
	if fallback.Field("value") != "100" {
		t.Fatal("fallback not trimmed")
	}
	resolved := shared.ResolveEffectiveOptions(jsonx.NewObject(), got, jsonx.NewObject(jsonx.M("openaiChatCompletionsTargetProtocol", "auto"), jsonx.M("openaiChatCompletionsContinuousUsageStats", false)))
	if resolved.Field("openaiChatCompletionsTargetProtocol") != "auto" || resolved.Field("openaiChatCompletionsContinuousUsageStats") != false {
		t.Fatal("explicit default did not override inherited values")
	}
	for _, raw := range []string{
		`{"vendorDialect":"standard"}`,
		`{"budgetToEffortThresholds":{"lowMax":1,"mediumMax":1,"highMax":2}}`,
		`{"budgetToEffortThresholds":{"lowMax":1,"mediumMax":2,"highMax":10000001}}`,
		`{"budgetToEffortThresholds":{"lowMax":1,"mediumMax":2,"highMax":3,"extra":0}}`,
		`{"anthropicMessagesFallbackMaxTokens":{"value":"01"}}`,
		`{"anthropicMessagesFallbackMaxTokens":{"value":"1e3"}}`,
		`{"anthropicMessagesFallbackMaxTokens":{"value":"0"}}`,
		`{"minMaxTokens":0.5}`,
		`{"geminiGenerateContentMissingThoughtSignature":"native"}`,
		`{"anthropicMessagesSafeguards":"omit"}`,
	} {
		v, err := jsonx.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = shared.NormalizeOptionOverrides(v); err == nil {
			t.Errorf("accepted invalid options: %s", raw)
		}
	}
}
