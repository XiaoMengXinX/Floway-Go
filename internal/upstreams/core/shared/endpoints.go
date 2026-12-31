package shared

import (
	"fmt"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
)

// ModelKind says what a model is used for.
type ModelKind string

const (
	Generation    ModelKind = "generation"
	Embedding     ModelKind = "embedding"
	Rerank        ModelKind = "rerank"
	Transcription ModelKind = "transcription"
	Speech        ModelKind = "speech"
	Decision      ModelKind = "decision"
)

// ModelKinds lists the kinds.
var ModelKinds = []ModelKind{Generation, Embedding, Rerank, Transcription, Speech, Decision}

// ParseModelKind returns value as a kind. Label names it in the error, for
// example "model kind".
func ParseModelKind(value jsonx.Value, label string) (ModelKind, error) {
	kind, ok := oneOf(value, ModelKinds)
	if !ok {
		return "", fmt.Errorf("%s is invalid: %s", label, stringify(value))
	}
	return kind, nil
}

// Endpoints maps the endpoints that a model supports to empty objects.
type Endpoints = *jsonx.Object

// GenerationEndpointKeys lists the endpoints of generation models.
var GenerationEndpointKeys = []string{
	"openaiCompletions", "openaiChatCompletions", "openaiResponses", "anthropicMessages", "geminiGenerateContent",
	"openaiImagesGenerations", "openaiImagesEdits",
}

var chatEndpointKeys = []string{"openaiChatCompletions", "openaiResponses", "anthropicMessages", "geminiGenerateContent"}

// ImageEndpointKeys lists the endpoints that produce images.
var ImageEndpointKeys = []string{"openaiImagesGenerations", "openaiImagesEdits"}

var modelEndpointKeys = slices.Concat(GenerationEndpointKeys,
	[]string{"openaiEmbeddings", "openaiAudioSpeech", "openaiAudioTranscriptions", "rerank", "decision"})

// HasChatEndpoint reports whether there is an endpoint for conversations.
func HasChatEndpoint(endpoints Endpoints) bool {
	return slices.ContainsFunc(chatEndpointKeys, func(key string) bool { return endpoints.Field(key) != jsonx.Undefined })
}

// HasTextGenerationEndpoint is [HasChatEndpoint] or support for completions.
func HasTextGenerationEndpoint(endpoints Endpoints) bool {
	return endpoints.Field("openaiCompletions") != jsonx.Undefined || HasChatEndpoint(endpoints)
}

// HasImageEndpoint reports whether there is one of [ImageEndpointKeys].
func HasImageEndpoint(endpoints Endpoints) bool {
	return slices.ContainsFunc(ImageEndpointKeys, func(key string) bool { return endpoints.Field(key) != jsonx.Undefined })
}

// KindForEndpoints derives the kind of a model.
func KindForEndpoints(endpoints Endpoints) ModelKind {
	present := func(key string) bool { return jsvalue.Truthy(endpoints.Field(key)) }
	switch {
	case present("openaiEmbeddings"):
		return Embedding
	case present("rerank"):
		return Rerank
	case present("openaiAudioTranscriptions"):
		return Transcription
	case present("openaiAudioSpeech"):
		return Speech
	case present("decision"):
		return Decision
	}
	return Generation
}
