// Package controlplane provides registration and validation for the management
// API of upstreams.
package controlplane

import (
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/rerank"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var OptionOverridesSchema = z.Custom(func(v jsonx.Value) bool { return v != jsonx.Undefined }, "Invalid input").Transform(func(v jsonx.Value) (jsonx.Value, error) {
	return shared.ParseOptionOverridesWire(v)
})

var DisabledPublicModelIDsSchema = z.Array(z.String()).Transform(func(v jsonx.Value) (jsonx.Value, error) {
	ids, err := shared.NormalizeDisabledPublicModelIDs(v.(*jsonx.Array))
	if err != nil {
		return nil, err
	}
	list := jsonx.NewArray()
	for _, id := range ids {
		list.Append(id)
	}
	return list, nil
})

func optionalFields(schema z.Schema, names ...string) []z.Field {
	fields := make([]z.Field, len(names))
	for i, name := range names {
		fields[i] = z.F(name, z.ExactOptional(schema))
	}
	return fields
}

var ModelEndpointsSchema = z.Object(optionalFields(z.Object(),
	"openaiCompletions", "openaiChatCompletions", "openaiResponses", "anthropicMessages",
	"geminiGenerateContent", "openaiEmbeddings", "openaiImagesGenerations", "openaiImagesEdits",
	"openaiAudioSpeech", "openaiAudioTranscriptions", "rerank", "decision")...)

var LimitsSchema = z.Object(optionalFields(z.Number(), "max_context_window_tokens", "max_prompt_tokens", "max_output_tokens")...)

var ProxyFallbackListSchema = z.Array(z.Object(
	z.F("id", z.String().Min(1)),
	z.F("colos", z.Array(z.String().Min(1)).NonEmpty().ExactOptional()),
))

var addressableFormSchema = z.Enum("unprefixed", "prefixed")
var ModelPrefixSchema = z.Object(
	z.F("prefix", z.String().Max(shared.ModelPrefixMaxLength).Regex(shared.ModelPrefixPattern, "must end with / and use letters, digits, dot, dash, underscore, or slash")),
	z.F("addressable", z.Array(addressableFormSchema).NonEmpty()),
	z.F("listed", z.Array(addressableFormSchema)),
).Nullable()

var UpstreamHueSchema = z.Number().Int().Min(0).Max(shared.UpstreamHueDegrees - 1)

var priceSchema = z.String().Transform(func(v jsonx.Value) (jsonx.Value, error) { return pricing.ParseNonNegativeDecimalString(v, "price") })

// The management API emits rates in schema order.
var pricingMetricShape = optionalFields(priceSchema,
	"input_tokens", "output_tokens", "input_cache_read_tokens", "input_cache_write_tokens",
	"input_cache_write_1h_tokens", "input_image_tokens", "output_image_tokens", "input_audio_tokens",
	"input_audio_seconds", "rerank_searches")

var pricingSchema = z.StrictObject(z.F("entries", z.Array(z.StrictObject(
	z.F("selector", z.Record(z.String(), z.Unknown()).ExactOptional()),
	z.F("rates", z.StrictObject(pricingMetricShape...)),
)).NonEmpty()))

func uniqueStrings(v jsonx.Value) (jsonx.Value, error) {
	result := jsonx.NewArray()
	seen := map[string]bool{}
	for _, item := range v.(*jsonx.Array).All() {
		name := item.(string)
		if !seen[name] {
			result.Append(name)
			seen[name] = true
		}
	}
	return result, nil
}

var modalityArraySchema = z.Array(z.Enum("text", "image")).NonEmpty().Transform(uniqueStrings)
var inputModalityArraySchema = z.Array(z.Enum("text", "image", "audio")).NonEmpty().Transform(uniqueStrings)
var modalitiesSchema = z.Object(z.F("input", inputModalityArraySchema), z.F("output", modalityArraySchema))

var effortSchema = z.Object(
	z.F("supported", z.Array(z.String().Min(1)).NonEmpty().Transform(uniqueStrings)),
	z.F("default", z.String().Min(1)),
).SuperRefine(func(v jsonx.Value, r *z.Refinement) {
	o := v.(*jsonx.Object)
	supported, _ := o.Array("supported")
	if slices.ContainsFunc(supported.Items(), func(item any) bool { return strings.ToLower(item.(string)) == "none" }) {
		r.AddIssueAt(`effort.supported must not include "none"; declare reasoning.can_disable`)
	}
	if !slices.Contains(supported.Items(), o.Field("default")) {
		r.AddIssueAt("effort.default must appear in effort.supported")
	}
})

var budgetTokensSchema = z.Object(optionalFields(z.Number().Int().NonNegative(), "min", "max")...).Refine(func(v jsonx.Value) bool {
	o := v.(*jsonx.Object)
	min, hasMin := o.Number("min")
	max, hasMax := o.Number("max")
	return !hasMin || !hasMax || max.Float64() >= min.Float64()
}, "budget_tokens.max must be >= budget_tokens.min")

var reasoningSchema = z.Object(
	z.F("effort", effortSchema.ExactOptional()),
	z.F("budget_tokens", budgetTokensSchema.ExactOptional()),
	z.F("adaptive", z.Literal(true).ExactOptional()),
	z.F("can_disable", z.Literal(true).ExactOptional()),
).Refine(func(v jsonx.Value) bool {
	o := v.(*jsonx.Object)
	return o.Has("effort") || o.Has("budget_tokens") || o.Has("adaptive")
}, "reasoning must have at least one of effort, budget_tokens, adaptive")

var GenerationSchema = z.Object(
	z.F("modalities", modalitiesSchema.ExactOptional()),
	z.F("image_detail_original", z.Boolean().ExactOptional()),
	z.F("reasoning", reasoningSchema.ExactOptional()),
)

var opaqueBlobCompatibilityScopeSchema = z.StrictObject(
	z.F("bindToUpstream", z.Boolean()), z.F("key", z.String().Min(1).ExactOptional()),
)

func protocolTarget[T ~string](protocols []T) z.ObjectType {
	return z.StrictObject(z.F("protocol", z.Enum(protocols...)), z.F("path", z.String().ExactOptional()))
}

var UpstreamModelSchema = z.Object(
	z.F("upstreamModelId", z.String().Min(1)),
	z.F("publicModelId", z.String().ExactOptional()),
	z.F("kind", z.Enum(shared.ModelKinds...).ExactOptional()),
	z.F("endpoints", ModelEndpointsSchema),
	z.F("rerankTarget", protocolTarget(rerank.Protocols).ExactOptional()),
	z.F("decisionTarget", protocolTarget(decision.Protocols).ExactOptional()),
	z.F("display_name", z.String().ExactOptional()),
	z.F("pricing", pricingSchema.ExactOptional()),
	z.F("optionOverrides", OptionOverridesSchema.ExactOptional()),
	z.F("limits", LimitsSchema.ExactOptional()),
	z.F("generation", GenerationSchema.ExactOptional()),
	z.F("opaqueBlobCompatibilityScope", opaqueBlobCompatibilityScopeSchema.ExactOptional()),
).SuperRefine(validateModel)

func validateModel(v jsonx.Value, r *z.Refinement) {
	model := v.(*jsonx.Object)
	endpoints, _ := model.Object("endpoints")
	gen, _ := model.Object("generation")
	if gen != nil && model.Has("kind") && model.Field("kind") != "generation" {
		r.AddIssueAt("generation metadata only allowed when kind === 'generation'", "generation")
	}
	modalities, _ := gen.Object("modalities")
	if output, ok := modalities.Array("output"); ok {
		names := make([]string, output.Len())
		for i, value := range output.All() {
			names[i] = value.(string)
		}
		switch shared.ValidateOutputModalities(endpoints, names) {
		case shared.MissingImageOutput:
			r.AddIssue("OpenAI image endpoints require 'image' output modality", "generation", "modalities", "output")
		case shared.UnexpectedTextOutput:
			r.AddIssue("OpenAI image-only endpoints cannot declare 'text' output modality", "generation", "modalities", "output")
		}
	}
	kind := shared.KindForEndpoints(endpoints)
	if kind == shared.Rerank && !model.Has("rerankTarget") {
		r.AddIssueAt("rerankTarget is required when endpoints select rerank", "rerankTarget")
	}
	if kind != shared.Rerank && model.Has("rerankTarget") {
		r.AddIssueAt("rerankTarget is only allowed when endpoints select rerank", "rerankTarget")
	}
	if kind != shared.Decision && model.Has("decisionTarget") {
		r.AddIssueAt("decisionTarget is only allowed when endpoints select decision", "decisionTarget")
	}
}

var UpstreamBaseFields = []z.Field{
	z.F("name", z.String().Min(1)),
	z.F("enabled", z.Boolean().ExactOptional()),
	z.F("usage_refresh_interval_minutes", z.Number().Int().NonNegative().ExactOptional()),
	z.F("sort_order", z.Never().Message("New upstreams always append after the current order.").ExactOptional()),
	z.F("option_overrides", OptionOverridesSchema.ExactOptional()),
	z.F("disabled_public_model_ids", DisabledPublicModelIDsSchema.ExactOptional()),
	z.F("proxy_fallback_list", ProxyFallbackListSchema.ExactOptional()),
	z.F("model_prefix", ModelPrefixSchema.ExactOptional()),
	z.F("hue", UpstreamHueSchema),
}

var UpstreamRecordEnvelope = z.LooseObject(
	z.F("id", z.String()), z.F("kind", z.String()),
	z.F("config", z.Unknown()), z.F("state", z.Unknown()),
	z.F("proxy_fallback_list", ProxyFallbackListSchema.ExactOptional()),
)
var RecordOnlyBody = z.Object(z.F("record", UpstreamRecordEnvelope))
var OAuthAuthorizeURLBody = RecordOnlyBody.Extend(z.F("challenge", z.String().Min(1)), z.F("state", z.String().Min(1)))
