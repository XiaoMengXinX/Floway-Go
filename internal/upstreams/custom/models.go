package custom

import (
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	defaults "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom/shared"
)

var embeddingTokens = []string{"embed", "embedding", "embeddings", "bge", "e5", "gte", "uae", "nomic", "voyage"}
var audioTokens = []string{"whisper", "transcribe"}

func endpointsFor(names ...string) shared.Endpoints {
	e := jsonx.NewObject()
	for _, name := range names {
		e.Set(name, jsonx.NewObject())
	}
	return e
}

func InferEndpointsFromModelID(id string) shared.Endpoints {
	id = strings.ToLower(strings.ReplaceAll(id, "İ", "i\u0307"))
	tokens := strings.FieldsFunc(id, func(r rune) bool { return strings.ContainsRune("/_-.", r) })
	audio := false
	for _, t := range tokens {
		if slices.Contains(embeddingTokens, t) {
			return endpointsFor("openaiEmbeddings")
		}
		if slices.Contains(audioTokens, t) {
			audio = true
		}
	}
	if id == "gpt-image" || strings.HasPrefix(id, "gpt-image-") {
		return endpointsFor(shared.ImageEndpointKeys...)
	}
	if audio {
		return endpointsFor("openaiAudioTranscriptions")
	}
	if slices.Contains(tokens, "tts") {
		return endpointsFor("openaiAudioSpeech")
	}
	return nil
}

func modelScope(raw *jsonx.Object) *jsonx.Object {
	if scope, ok := raw.Object("opaqueBlobCompatibilityScope"); ok {
		return scope
	}
	return jsonx.NewObject(jsonx.M("bindToUpstream", true))
}

func setAutoModelMetadata(model shared.Model, raw *jsonx.Object) {
	name := raw.Field("display_name")
	if name == nil || name == jsonx.Undefined {
		name = raw.Field("name")
	}
	model.Set("display_name", name)
	model.Set("owned_by", raw.Field("owned_by"))
	if created, ok := raw.Number("created"); ok {
		model.Set("created", created)
	} else if date, ok := raw.String("created_at"); ok {
		if seconds, ok := parseCreatedAt(date); ok {
			model.Set("created", jsonx.Int(seconds))
		}
	}
	model.Set("pricing", raw.Field("pricing"))
}

func withoutImageEndpoints(configured shared.Endpoints) shared.Endpoints {
	out := configured.ShallowCopy()
	for _, key := range shared.ImageEndpointKeys {
		out.Delete(key)
	}
	return out
}

func declaredOutput(generation shared.GenerationInfo) []string {
	modalities, _ := generation.Object("modalities")
	raw, _ := modalities.Array("output")
	var out []string
	for _, v := range raw.All() {
		out = append(out, v.(string))
	}
	return out
}

func autoModelEndpoints(raw *jsonx.Object, configured shared.Endpoints, output []string) shared.Endpoints {
	switch raw.Field("kind") {
	case "embedding":
		return endpointsFor("openaiEmbeddings")
	case "transcription":
		return endpointsFor("openaiAudioTranscriptions")
	case "speech":
		return endpointsFor("openaiAudioSpeech")
	case "generation":
		hasImage := shared.HasImageEndpoint(configured)
		if slices.Contains(output, "image") {
			if !slices.Contains(output, "text") && !hasImage && !configured.Has("geminiGenerateContent") {
				return endpointsFor(shared.ImageEndpointKeys...)
			}
		} else if output != nil && hasImage && shared.HasTextGenerationEndpoint(configured) {
			return withoutImageEndpoints(configured)
		}
	default:
		if inferred := InferEndpointsFromModelID(raw.Field("id").(string)); inferred != nil {
			return inferred
		}
	}
	return configured
}

func autoModelGeneration(kind shared.ModelKind, generation shared.GenerationInfo, endpoints shared.Endpoints, output []string) shared.GenerationInfo {
	if kind != shared.Generation {
		return nil
	}
	if generation != nil {
		if output != nil && shared.ValidateOutputModalities(endpoints, output) != "" {
			return shared.ReconcileGeneration(generation, endpoints)
		}
		return generation
	}
	if shared.HasImageEndpoint(endpoints) && !shared.HasTextGenerationEndpoint(endpoints) {
		return jsonx.NewObject(jsonx.M("modalities", jsonx.NewObject(jsonx.M("input", jsonx.NewArray("text", "image")), jsonx.M("output", jsonx.NewArray("image")))))
	}
	return nil
}

func finalizeModels(models []shared.Model, response *jsonx.Object, configured shared.Endpoints, options shared.Options) []shared.Model {
	manual := make(map[string]bool, len(models))
	for _, m := range models {
		manual[m.Field("upstreamModelId").(string)] = true
	}
	data, _ := response.Array("data")
	for _, item := range data.All() {
		raw := item.(*jsonx.Object)
		id, _ := raw.String("id")
		if id == "" || manual[id] || raw.Field("kind") == "decision" || raw.Field("kind") == "rerank" {
			continue
		}
		gen, _ := raw.Object("generation")
		output := declaredOutput(gen)
		endpoints := autoModelEndpoints(raw, configured, output)
		if endpoints.Len() == 0 {
			continue
		}
		kind := shared.KindForEndpoints(endpoints)
		limits, _ := raw.Object("limits")
		model := jsonx.NewObject(jsonx.M("id", id), jsonx.M("upstreamModelId", id), jsonx.M("limits", limits.ShallowCopy()))
		model.Set("kind", string(kind))
		model.Set("endpoints", endpoints)
		model.Set("upstreamData", id)
		model.Set("options", options)
		model.Set("opaqueBlobCompatibilityScope", modelScope(raw))
		setAutoModelMetadata(model, raw)
		if g := autoModelGeneration(kind, gen, endpoints, output); g != nil {
			model.Set("generation", g)
		}
		models = append(models, model)
	}
	return models
}

func ProjectManualModels(record *shared.UpstreamRecord, manual []shared.ModelConfig) ([]shared.Model, error) {
	return ProjectModels(record, manual, nil)
}

func ProjectModels(record *shared.UpstreamRecord, manual []shared.ModelConfig, response *jsonx.Object) ([]shared.Model, error) {
	parsed, err := AssertUpstreamRecord(record)
	if err != nil {
		return nil, err
	}
	return projectModels(parsed, manual, response), nil
}

func profileOptions(config *jsonx.Object) shared.Options {
	if config.Field("clientProfile") == "claude-code" {
		return shared.ClaudeCodeClientProfileOptions
	}
	return nil
}

func projectModels(record *shared.UpstreamRecord, manual []shared.ModelConfig, response *jsonx.Object) []shared.Model {
	config, _ := record.Config.(*jsonx.Object)
	profile := profileOptions(config)
	out := make([]shared.Model, 0, len(manual))
	for _, m := range manual {
		id := m.Field("upstreamModelId")
		limits, _ := m.Object("limits")
		endpoints, _ := m.Object("endpoints")
		kind := shared.KindForEndpoints(endpoints)
		overrides, _ := m.Object("optionOverrides")
		model := jsonx.NewObject(jsonx.M("id", shared.PublicModelID(m)), jsonx.M("upstreamModelId", id), jsonx.M("limits", limits.ShallowCopy()),
			jsonx.M("kind", string(kind)), jsonx.M("endpoints", endpoints), jsonx.M("upstreamData", id),
			jsonx.M("options", shared.ResolveEffectiveOptions(defaults.DefaultOptions, profile, record.OptionOverrides, overrides)),
			jsonx.M("opaqueBlobCompatibilityScope", modelScope(m)))
		for _, key := range []string{"rerankTarget", "decisionTarget", "display_name", "pricing"} {
			model.Set(key, m.Field(key))
		}
		if kind == shared.Generation {
			model.Set("generation", m.Field("generation"))
		}
		out = append(out, model)
	}
	if response == nil || !requiresNetworkForModels(record) {
		return out
	}
	endpoints, _ := config.Object("endpoints")
	return finalizeModels(out, response, endpoints, shared.ResolveEffectiveOptions(defaults.DefaultOptions, profile, record.OptionOverrides))
}
