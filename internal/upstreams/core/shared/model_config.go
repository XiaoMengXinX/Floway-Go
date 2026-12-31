package shared

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/rerank"
)

// ModelConfig is a model as configured by hand, a result of [ModelsField]. It
// has the members kind, endpoints (never empty) and upstreamModelId. Optional
// ones are display_name, limits, pricing, generation, rerankTarget,
// decisionTarget, opaqueBlobCompatibilityScope, publicModelId and
// optionOverrides. The kind need not agree with the endpoints.
type ModelConfig = *jsonx.Object

// PublicModelID returns the id under which clients see a configured model.
func PublicModelID(model ModelConfig) string {
	if value, ok := model.Get("publicModelId"); ok && value != nil && value != jsonx.Undefined {
		id, ok := value.(string)
		if !ok {
			panic(jsonx.TypeErrorf("model.publicModelId?.trim is not a function"))
		}
		if id = jsonx.Trim(id); id != "" {
			return id
		}
	}
	id, _ := model.String("upstreamModelId")
	return id
}

// IsRecord reports whether value is an object, but not an array.
func IsRecord(value jsonx.Value) bool {
	return jsonx.IsObject(value) || jsonx.IsRawNumber(value)
}

// The validators below take the value of a member, jsonx.Undefined if missing,
// and a label for it that errors start with. For optional members, the result
// is nil or jsonx.Undefined if the member is missing.

func requireObject(value jsonx.Value, label string) (*jsonx.Object, error) {
	object, ok := recordObject(value)
	if !ok {
		return nil, malformed(label, "must be an object")
	}
	return object, nil
}

func optionalMetadataRecord(value jsonx.Value, label string) (*jsonx.Object, error) {
	if value == jsonx.Undefined {
		return nil, nil
	}
	return requireObject(value, label)
}

func rejectUnknownFields(object *jsonx.Object, label string, known ...string) error {
	if unknown := unknownKeys(object, known...); len(unknown) > 0 {
		return malformed(label, "unknown fields: %s", strings.Join(unknown, ", "))
	}
	return nil
}

// NonEmptyStringField requires text that is not blank. It is not trimmed.
func NonEmptyStringField(value jsonx.Value, label string) (string, error) {
	text, _ := value.(string)
	if jsonx.Trim(text) == "" {
		return "", malformed(label, "must be a non-empty string")
	}
	return text, nil
}

// OptionalStringField requires text, possibly empty, or jsonx.Undefined, and
// returns it.
func OptionalStringField(value jsonx.Value, label string) (jsonx.Value, error) {
	if _, ok := value.(string); !ok && value != jsonx.Undefined {
		return nil, malformed(label, "must be a string")
	}
	return value, nil
}

func finiteNumberField(value jsonx.Value, label string) (jsonx.Value, error) {
	if jsonx.IsRawNumber(value) {
		return nil, malformed(label, "must be a finite number")
	}
	if _, ok := jsonx.ReadFinite(value); !ok {
		return nil, malformed(label, "must be a finite number")
	}
	return value, nil
}

func optionalNonNegativeIntField(value jsonx.Value, label string) (jsonx.Value, error) {
	if value == jsonx.Undefined {
		return value, nil
	}
	number, ok := jsonx.ReadFinite(value)
	if jsonx.IsRawNumber(value) || !ok || number < 0 || number != math.Trunc(number) {
		return nil, malformed(label, "must be a non-negative integer")
	}
	return value, nil
}

// optionalTrue reads a flag whose absence means false.
func optionalTrue(value jsonx.Value, label string) (bool, error) {
	flag, ok := value.(bool)
	if !ok && value != jsonx.Undefined {
		return false, malformed(label, "must be a boolean")
	}
	return flag, nil
}

// EndpointsField validates the endpoints of a model. Settings inside an endpoint
// are dropped.
func EndpointsField(value jsonx.Value, label string, allowEmpty bool) (Endpoints, error) {
	object, err := requireObject(value, label)
	if err != nil {
		return nil, err
	}
	endpoints := jsonx.NewObject()
	for key, settings := range object.All() {
		if !slices.Contains(modelEndpointKeys, key) {
			return nil, malformed(label, "unsupported endpoint %s", key)
		}
		if _, err := requireObject(settings, label+"."+key); err != nil {
			return nil, err
		}
		endpoints.Set(key, jsonx.NewObject())
	}
	if endpoints.Len() == 0 && !allowEmpty {
		return nil, malformed(label, "must declare at least one endpoint")
	}
	return endpoints, nil
}

func limitsField(value jsonx.Value, label string) (*jsonx.Object, error) {
	object, err := optionalMetadataRecord(value, label)
	if object == nil {
		return nil, err
	}
	limits := jsonx.NewObject()
	for _, key := range []string{"max_context_window_tokens", "max_prompt_tokens", "max_output_tokens"} {
		if limit, ok := object.Get(key); ok && limit != jsonx.Undefined {
			if limit, err = finiteNumberField(limit, label+"."+key); err != nil {
				return nil, err
			}
			limits.Set(key, limit)
		}
	}
	return limits, nil
}

func optionOverridesField(value jsonx.Value, label string) (Options, error) {
	if value == jsonx.Undefined {
		return nil, nil
	}
	return ValidateOptionOverridesRecord(value, OptionOverrideMessages{
		NotObject:    malformed(label, "must be an object").Error(),
		InvalidValue: func(id, reason string) string { return malformed(label+"."+id, "%s", reason).Error() },
		UnknownIDs: func(ids []string) string {
			return malformed(label, "unknown option ids: %s", strings.Join(ids, ", ")).Error()
		},
	})
}

// PricingField validates an optional price list and returns it with canonical
// selectors and prices.
func PricingField(value jsonx.Value, label string) (*jsonx.Object, error) {
	object, err := optionalMetadataRecord(value, label)
	if object == nil {
		return nil, err
	}
	if err := rejectUnknownFields(object, label, "entries"); err != nil {
		return nil, err
	}
	rawEntries, _ := object.Array("entries")
	if rawEntries.Len() == 0 {
		return nil, malformed(label+".entries", "must be a non-empty array")
	}
	entries := jsonx.NewArray()
	for i, raw := range rawEntries.All() {
		entry, err := pricingEntry(raw, fmt.Sprintf("%s.entries[%d]", label, i))
		if err != nil {
			return nil, err
		}
		entries.Append(entry)
	}
	parsed := jsonx.NewObject(jsonx.M("entries", entries))
	if err := PricingOf(parsed).Validate(); err != nil {
		return nil, fmt.Errorf("Malformed %s: %w", label, err)
	}
	return parsed, nil
}

func pricingEntry(raw jsonx.Value, label string) (*jsonx.Object, error) {
	object, err := requireObject(raw, label)
	if err != nil {
		return nil, err
	}
	if err := rejectUnknownFields(object, label, "selector", "rates"); err != nil {
		return nil, err
	}
	rawSelector, err := optionalMetadataRecord(object.Field("selector"), label+".selector")
	if err != nil {
		return nil, err
	}
	selector, err := pricing.CanonicalSelector(rawSelector)
	if err != nil {
		return nil, fmt.Errorf("Malformed %s.selector: %w", label, err)
	}
	rawRates, err := requireObject(object.Field("rates"), label+".rates")
	if err != nil {
		return nil, err
	}
	if unknown := unknownKeys(rawRates, pricing.BillingMetrics...); len(unknown) > 0 {
		return nil, malformed(label+".rates", "unknown metrics: %s", strings.Join(unknown, ", "))
	}
	rates := jsonx.NewObject()
	for _, metric := range pricing.BillingMetrics {
		if rate, ok := rawRates.Get(metric); ok && rate != jsonx.Undefined {
			decimal, err := pricing.ParseNonNegativeDecimalString(rate, label+".rates."+metric)
			if err != nil {
				return nil, err
			}
			rates.Set(metric, decimal)
		}
	}
	entry := jsonx.NewObject()
	if selector.Len() > 0 {
		entry.Set("selector", selector)
	}
	entry.Set("rates", rates)
	return entry, nil
}

// PricingOf returns the price list of a model's pricing member, or nil if that
// is missing.
func PricingOf(object *jsonx.Object) *pricing.ModelPricing {
	if object == nil {
		return nil
	}
	list := &pricing.ModelPricing{}
	entries, _ := object.Array("entries")
	for _, raw := range entries.All() {
		entry, _ := raw.(*jsonx.Object)
		selector, _ := entry.Object("selector")
		rates, _ := entry.Object("rates")
		list.Entries = append(list.Entries, pricing.Entry{Selector: selector, Rates: rates})
	}
	return list
}

func modalityArrayField(value jsonx.Value, label string, allowed []string) (*jsonx.Array, error) {
	array, ok := value.(*jsonx.Array)
	if !ok {
		return nil, malformed(label, "must be an array")
	}
	var modalities []string
	for _, entry := range array.All() {
		modality, ok := oneOf(entry, allowed)
		if !ok {
			return nil, malformed(label, "unknown modality %s", stringify(entry))
		}
		modalities = append(modalities, modality)
	}
	if modalities == nil {
		return nil, malformed(label, "must have at least one modality")
	}
	return toArray(unique(modalities)), nil
}

func effortField(value jsonx.Value, reasoningLabel string) (*jsonx.Object, error) {
	label := reasoningLabel + ".effort"
	object, err := optionalMetadataRecord(value, label)
	if object == nil {
		return nil, err
	}
	array, ok := object.Array("supported")
	if !ok {
		return nil, malformed(label+".supported", "must be an array")
	}
	var supported []string
	for _, entry := range array.All() {
		effort, _ := entry.(string)
		if effort == "" {
			return nil, malformed(label+".supported", "every entry must be a non-empty string")
		}
		if strings.EqualFold(effort, "none") {
			return nil, malformed(label+".supported", `"none" is declared via %s.can_disable`, reasoningLabel)
		}
		supported = append(supported, effort)
	}
	if supported == nil {
		return nil, malformed(label+".supported", "must have at least one entry")
	}
	defaultEffort, _ := object.String("default")
	if defaultEffort == "" {
		return nil, malformed(label+".default", "must be a non-empty string")
	}
	if !slices.Contains(supported, defaultEffort) {
		return nil, malformed(label+".default", "%s not in effort.supported", stringify(defaultEffort))
	}
	return jsonx.NewObject(jsonx.M("supported", toArray(unique(supported))), jsonx.M("default", defaultEffort)), nil
}

func budgetTokensField(value jsonx.Value, label string) (*jsonx.Object, error) {
	object, err := optionalMetadataRecord(value, label)
	if object == nil {
		return nil, err
	}
	low, err := optionalNonNegativeIntField(object.Field("min"), label+".min")
	if err != nil {
		return nil, err
	}
	high, err := optionalNonNegativeIntField(object.Field("max"), label+".max")
	if err != nil {
		return nil, err
	}
	least, hasLeast := jsonx.ReadFinite(low)
	most, hasMost := jsonx.ReadFinite(high)
	if hasLeast && hasMost && most < least {
		return nil, malformed(label, "max must be >= min")
	}
	return jsonx.NewObject(jsonx.M("min", low), jsonx.M("max", high)), nil
}

func reasoningField(value jsonx.Value, label string) (*jsonx.Object, error) {
	object, err := optionalMetadataRecord(value, label)
	if object == nil {
		return nil, err
	}
	effort, err := effortField(object.Field("effort"), label)
	if err != nil {
		return nil, err
	}
	budget, err := budgetTokensField(object.Field("budget_tokens"), label+".budget_tokens")
	if err != nil {
		return nil, err
	}
	adaptive, err := optionalTrue(object.Field("adaptive"), label+".adaptive")
	if err != nil {
		return nil, err
	}
	canDisable, err := optionalTrue(object.Field("can_disable"), label+".can_disable")
	if err != nil {
		return nil, err
	}
	if effort == nil && budget == nil && !adaptive {
		return nil, malformed(label, "must have at least one of effort, budget_tokens, adaptive")
	}
	reasoning := jsonx.NewObject()
	setObject(reasoning, "effort", effort)
	setObject(reasoning, "budget_tokens", budget)
	if adaptive {
		reasoning.Set("adaptive", true)
	}
	if canDisable {
		reasoning.Set("can_disable", true)
	}
	return reasoning, nil
}

// setObject sets a member unless value is nil.
func setObject(object *jsonx.Object, key string, value *jsonx.Object) {
	if value != nil {
		object.Set(key, value)
	}
}

// GenerationField validates the optional description of a generation model. The
// result is nil if it says nothing.
func GenerationField(value jsonx.Value, label string) (GenerationInfo, error) {
	object, err := optionalMetadataRecord(value, label)
	if object == nil {
		return nil, err
	}
	generation := jsonx.NewObject()
	modalities, err := optionalMetadataRecord(object.Field("modalities"), label+".modalities")
	if err != nil {
		return nil, err
	}
	if modalities != nil {
		input, err := modalityArrayField(modalities.Field("input"), label+".modalities.input", inputModalityOrder)
		if err != nil {
			return nil, err
		}
		output, err := modalityArrayField(modalities.Field("output"), label+".modalities.output", OutputModalityOrder)
		if err != nil {
			return nil, err
		}
		generation.Set("modalities", jsonx.NewObject(jsonx.M("input", input), jsonx.M("output", output)))
	}
	if original, ok := object.Get("image_detail_original"); ok {
		if _, err := optionalTrue(original, label+".image_detail_original"); err != nil {
			return nil, err
		}
		generation.Set("image_detail_original", original)
	}
	reasoning, err := reasoningField(object.Field("reasoning"), label+".reasoning")
	if err != nil {
		return nil, err
	}
	setObject(generation, "reasoning", reasoning)
	if generation.Len() == 0 {
		return nil, nil
	}
	return generation, nil
}

func kindField(value jsonx.Value, endpoints Endpoints, label string) (ModelKind, error) {
	if value == jsonx.Undefined {
		return KindForEndpoints(endpoints), nil
	}
	kind, ok := oneOf(value, ModelKinds)
	if !ok {
		kinds := make([]string, len(ModelKinds))
		for i, candidate := range ModelKinds {
			kinds[i] = string(candidate)
		}
		return "", malformed(label, "must be one of %s", strings.Join(kinds, ", "))
	}
	return kind, nil
}

func rerankTargetField(value jsonx.Value, label string) (*jsonx.Object, error) {
	object, err := optionalMetadataRecord(value, label)
	if object == nil {
		return nil, err
	}
	return target(object, label, "rerank", rerank.Protocols)
}

func decisionTargetField(value jsonx.Value, label string) (*jsonx.Object, error) {
	object, err := optionalMetadataRecord(value, label)
	if object == nil {
		return nil, err
	}
	if err := rejectUnknownFields(object, label, "protocol", "path"); err != nil {
		return nil, err
	}
	return target(object, label, "decision", decision.Protocols)
}

func target[P ~string](object *jsonx.Object, label, name string, protocols []P) (*jsonx.Object, error) {
	raw := object.Field("protocol")
	protocol, ok := oneOf(raw, protocols)
	if !ok {
		return nil, malformed(label+".protocol", "unsupported %s protocol %s", name, stringify(raw))
	}
	parsed := jsonx.NewObject(jsonx.M("protocol", string(protocol)))
	if raw, ok := object.Get("path"); ok && raw != jsonx.Undefined {
		path, err := ValidateUpstreamPath(raw, label+".path")
		if err != nil {
			return nil, err
		}
		parsed.Set("path", path)
	}
	return parsed, nil
}

// OpaqueBlobScopeField validates an optional [OpaqueBlobScope].
func OpaqueBlobScopeField(value jsonx.Value, label string) (OpaqueBlobScope, error) {
	object, err := optionalMetadataRecord(value, label)
	if object == nil {
		return nil, err
	}
	if err := rejectUnknownFields(object, label, "bindToUpstream", "key"); err != nil {
		return nil, err
	}
	bind, ok := object.Bool("bindToUpstream")
	if !ok {
		return nil, malformed(label+".bindToUpstream", "must be a boolean")
	}
	scope := jsonx.NewObject(jsonx.M("bindToUpstream", bind))
	if raw, ok := object.Get("key"); ok && raw != jsonx.Undefined {
		key, err := NonEmptyStringField(raw, label+".key")
		if err != nil {
			return nil, err
		}
		scope.Set("key", key)
	}
	return scope, nil
}

func modelField(value jsonx.Value, label string) (ModelConfig, error) {
	object, err := requireObject(value, label)
	if err != nil {
		return nil, err
	}
	prices, err := PricingField(object.Field("pricing"), label+".pricing")
	if err != nil {
		return nil, err
	}
	endpoints, err := EndpointsField(object.Field("endpoints"), label+".endpoints", false)
	if err != nil {
		return nil, err
	}
	kind, err := kindField(object.Field("kind"), endpoints, label+".kind")
	if err != nil {
		return nil, err
	}
	generation, err := GenerationField(object.Field("generation"), label+".generation")
	if err != nil {
		return nil, err
	}
	rerankTarget, err := rerankTargetField(object.Field("rerankTarget"), label+".rerankTarget")
	if err != nil {
		return nil, err
	}
	decisionTarget, err := decisionTargetField(object.Field("decisionTarget"), label+".decisionTarget")
	if err != nil {
		return nil, err
	}

	if generation != nil && kind != Generation {
		return nil, malformed(label, "generation field is only allowed when kind === 'generation'")
	}
	if modalities, ok := generation.Object("modalities"); ok {
		switch ValidateOutputModalities(endpoints, modalityList(modalities, "output")) {
		case MissingImageOutput:
			return nil, malformed(label+".generation.modalities.output", "OpenAI image endpoints require 'image' output modality")
		case UnexpectedTextOutput:
			return nil, malformed(label+".generation.modalities.output", "OpenAI image-only endpoints cannot declare 'text' output modality")
		}
	}
	switch derived := KindForEndpoints(endpoints); {
	case derived == Rerank && rerankTarget == nil:
		return nil, malformed(label, "rerankTarget is required when endpoints select rerank")
	case derived != Rerank && rerankTarget != nil:
		return nil, malformed(label, "rerankTarget is only allowed when endpoints select rerank")
	case derived != Decision && decisionTarget != nil:
		return nil, malformed(label, "decisionTarget is only allowed when endpoints select decision")
	}

	displayName, err := OptionalStringField(object.Field("display_name"), label+".display_name")
	if err != nil {
		return nil, err
	}
	limits, err := limitsField(object.Field("limits"), label+".limits")
	if err != nil {
		return nil, err
	}
	scope, err := OpaqueBlobScopeField(object.Field("opaqueBlobCompatibilityScope"), label+".opaqueBlobCompatibilityScope")
	if err != nil {
		return nil, err
	}
	upstreamModelID, err := NonEmptyStringField(object.Field("upstreamModelId"), label+".upstreamModelId")
	if err != nil {
		return nil, err
	}
	publicModelID, err := OptionalStringField(object.Field("publicModelId"), label+".publicModelId")
	if err != nil {
		return nil, err
	}
	overrides, err := optionOverridesField(object.Field("optionOverrides"), label+".optionOverrides")
	if err != nil {
		return nil, err
	}

	model := jsonx.NewObject(jsonx.M("kind", string(kind)), jsonx.M("endpoints", endpoints), jsonx.M("display_name", displayName))
	setObject(model, "limits", limits)
	setObject(model, "pricing", prices)
	setObject(model, "generation", generation)
	setObject(model, "rerankTarget", rerankTarget)
	setObject(model, "decisionTarget", decisionTarget)
	setObject(model, "opaqueBlobCompatibilityScope", scope)
	model.Set("upstreamModelId", upstreamModelID)
	model.Set("publicModelId", publicModelID)
	setObject(model, "optionOverrides", overrides)
	return model, nil
}

// ModelsField validates the models member of an upstream's configuration.
// UpstreamLabel names the vendor in errors.
func ModelsField(value jsonx.Value, upstreamLabel string) ([]ModelConfig, error) {
	array, ok := value.(*jsonx.Array)
	if !ok {
		return nil, malformed(upstreamLabel+" upstream config", "models must be an array")
	}
	models := make([]ModelConfig, 0, array.Len())
	for i, raw := range array.All() {
		model, err := modelField(raw, fmt.Sprintf("%s models[%d]", upstreamLabel, i))
		if err != nil {
			return nil, err
		}
		models = append(models, model)
	}
	return models, nil
}
