package shared

import (
	"fmt"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/rerank"
)

type (
	// Model is a model of an upstream's catalog. It has the members id, limits,
	// kind, endpoints, upstreamModelId, opaqueBlobCompatibilityScope and options,
	// the final value of every option. Optional ones are display_name, owned_by,
	// created, pricing, generation, upstreamData (private to the vendor),
	// rerankTarget, decisionTarget and optionOverrides.
	Model = *jsonx.Object

	// GenerationInfo describes a generation model. Optional members:
	//
	//	modalities             {input: [text, image, audio], output: [text, image]}
	//	image_detail_original  bool
	//	reasoning              {effort: {supported, default}, budget_tokens: {min, max}, adaptive, can_disable}
	GenerationInfo = *jsonx.Object

	// OpaqueBlobScope says between which models opaque data such as encrypted
	// reasoning can be exchanged: {bindToUpstream, key?}.
	OpaqueBlobScope = *jsonx.Object

	// OpaqueBlobIdentity is a scope applied to a model: {upstreamId?, key?}.
	// Opaque data is compatible if the identities are equal.
	OpaqueBlobIdentity = *jsonx.Object
)

// RerankTarget is how to reach a rerank model. Path is empty for the default.
type RerankTarget struct {
	Protocol rerank.Protocol
	Path     string
}

// DecisionTarget is how to reach a decision model. Path is empty for the
// default.
type DecisionTarget struct {
	Protocol decision.Protocol
	Path     string
}

// MaterializeOpaqueBlobIdentity applies scope to a model.
func MaterializeOpaqueBlobIdentity(scope OpaqueBlobScope, upstreamID, upstreamModelID string) OpaqueBlobIdentity {
	identity := jsonx.NewObject()
	if bind, _ := scope.Bool("bindToUpstream"); bind {
		identity.Set("upstreamId", upstreamID)
	}
	key, ok := scope.String("key")
	if !ok {
		key = upstreamModelID
	}
	identity.Set("key", key)
	return identity
}

// RequireDecisionTarget returns the decision target of a model that has to have
// one.
func RequireDecisionTarget(model Model) (DecisionTarget, error) {
	protocol, path, err := requireTarget(model, "decisionTarget", "decision")
	return DecisionTarget{decision.Protocol(protocol), path}, err
}

// RequireRerankTarget returns the rerank target of a model that has to have one.
func RequireRerankTarget(model Model) (RerankTarget, error) {
	protocol, path, err := requireTarget(model, "rerankTarget", "rerank")
	return RerankTarget{rerank.Protocol(protocol), path}, err
}

func requireTarget(model Model, key, name string) (protocol, path string, err error) {
	target, ok := model.Object(key)
	if !ok {
		id, _ := model.String("id")
		return "", "", fmt.Errorf("Model %s has no %s target", id, name)
	}
	protocol, _ = target.String("protocol")
	path, _ = target.String("path")
	return protocol, path, nil
}

const (
	textModality  = "text"
	imageModality = "image"
	audioModality = "audio"
)

// OutputModalityOrder lists the output modalities.
var OutputModalityOrder = []string{textModality, imageModality}

var inputModalityOrder = []string{textModality, imageModality, audioModality}

// DefaultOutputModalities returns the output of a model that declares none.
func DefaultOutputModalities(endpoints Endpoints) []string {
	switch {
	case !HasImageEndpoint(endpoints):
		return []string{textModality}
	case HasTextGenerationEndpoint(endpoints):
		return []string{textModality, imageModality}
	}
	return []string{imageModality}
}

// OutputModalityConstraints returns the output modalities that a model with the
// endpoints must and must not declare.
func OutputModalityConstraints(endpoints Endpoints) (required, forbidden []string) {
	required, forbidden = []string{}, []string{}
	if HasImageEndpoint(endpoints) {
		required = append(required, imageModality)
		if !HasTextGenerationEndpoint(endpoints) {
			forbidden = append(forbidden, textModality)
		}
	}
	return required, forbidden
}

// Results of [ValidateOutputModalities].
const (
	MissingImageOutput   = "missing-image-output"
	UnexpectedTextOutput = "unexpected-text-output"
)

// ValidateOutputModalities returns the constraint that declared output
// modalities violate, or "".
func ValidateOutputModalities(endpoints Endpoints, output []string) string {
	required, forbidden := OutputModalityConstraints(endpoints)
	if slices.ContainsFunc(required, func(modality string) bool { return !slices.Contains(output, modality) }) {
		return MissingImageOutput
	}
	if slices.ContainsFunc(forbidden, func(modality string) bool { return slices.Contains(output, modality) }) {
		return UnexpectedTextOutput
	}
	return ""
}

// ReconcileGeneration adapts the modalities of a model to changed endpoints. A
// nil generation and result mean that there is no information.
func ReconcileGeneration(generation GenerationInfo, endpoints Endpoints) GenerationInfo {
	modalities, ok := generation.Object("modalities")
	if !ok {
		return generation
	}
	required, forbidden := OutputModalityConstraints(endpoints)
	declared := slices.Concat(modalityList(modalities, "output"), required)
	output := filter(OutputModalityOrder, func(modality string) bool {
		return slices.Contains(declared, modality) && !slices.Contains(forbidden, modality)
	})
	defaults := DefaultOutputModalities(endpoints)
	if len(output) == 0 {
		output = defaults
	}
	declaredInput := modalityList(modalities, "input")
	input := filter(inputModalityOrder, func(modality string) bool { return slices.Contains(declaredInput, modality) })

	reconciled := generation.ShallowCopy()
	if slices.Equal(input, []string{textModality}) && slices.Equal(output, defaults) {
		reconciled.Delete("modalities")
	} else {
		reconciled.Set("modalities", jsonx.NewObject(jsonx.M("input", toArray(input)), jsonx.M("output", toArray(output))))
	}
	if reconciled.Field("modalities") == jsonx.Undefined && reconciled.Field("image_detail_original") == jsonx.Undefined && !jsvalue.Truthy(reconciled.Field("reasoning")) {
		return nil
	}
	return reconciled
}

func filter(texts []string, keep func(string) bool) []string {
	kept := []string{}
	for _, text := range texts {
		if keep(text) {
			kept = append(kept, text)
		}
	}
	return kept
}

func modalityList(modalities *jsonx.Object, key string) []string {
	array, _ := modalities.Array(key)
	texts := make([]string, 0, array.Len())
	for _, item := range array.All() {
		if text, ok := item.(string); ok {
			texts = append(texts, text)
		}
	}
	return texts
}

// EffectiveOutputModalities returns what a model produces: its declared output
// or the default. Only generation models have output modalities.
func EffectiveOutputModalities(model Model) []string {
	if kind, _ := model.String("kind"); ModelKind(kind) != Generation {
		return []string{}
	}
	generation, _ := model.Object("generation")
	if modalities, ok := generation.Object("modalities"); ok {
		return modalityList(modalities, "output")
	}
	endpoints, _ := model.Object("endpoints")
	return DefaultOutputModalities(endpoints)
}

// SupportsTextOutput reports whether a model produces text.
func SupportsTextOutput(model Model) bool {
	return slices.Contains(EffectiveOutputModalities(model), textModality)
}

// SupportsImageOutput reports whether a model produces images.
func SupportsImageOutput(model Model) bool {
	return slices.Contains(EffectiveOutputModalities(model), imageModality)
}

// SupportsTextChat reports whether a model answers conversations with text.
func SupportsTextChat(model Model) bool {
	endpoints, _ := model.Object("endpoints")
	return SupportsTextOutput(model) && HasChatEndpoint(endpoints)
}
