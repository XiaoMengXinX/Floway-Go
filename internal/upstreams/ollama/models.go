package ollama

import (
	"context"
	"slices"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var (
	generationEndpoints = j.NewObject(j.M("openaiCompletions", j.NewObject()), j.M("openaiChatCompletions", j.NewObject()), j.M("openaiResponses", j.NewObject()), j.M("anthropicMessages", j.NewObject()))
	embeddingEndpoints  = j.NewObject(j.M("openaiEmbeddings", j.NewObject()))
	speechEndpoints     = j.NewObject(j.M("openaiAudioSpeech", j.NewObject()))
	decisionEndpoints   = j.NewObject(j.M("decision", j.NewObject()))
)

func GenerationFromRaw(raw RawModel) *j.Object {
	g := j.NewObject()
	if slices.Contains(raw.Capabilities, "vision") {
		g.Set("modalities", j.NewObject(j.M("input", j.NewArray("text", "image")), j.M("output", j.NewArray("text"))))
	}
	if slices.Contains(raw.Capabilities, "thinking") {
		effort := j.NewObject(j.M("supported", j.NewArray("low", "medium", "high")), j.M("default", "medium"))
		g.Set("reasoning", j.NewObject(j.M("effort", effort)))
	}
	if g.Len() == 0 {
		return nil
	}
	return g
}

func model(id, upstream string, automatic bool, limits, endpoints, opts, scope *j.Object) s.Model {
	m := j.NewObject(j.M("id", id), j.M("upstreamModelId", upstream))
	if automatic {
		m.Set("owned_by", Kind)
	}
	if scope == nil {
		scope = j.NewObject(j.M("bindToUpstream", true))
	}
	kind := s.KindForEndpoints(endpoints)
	m.Set("limits", limits)
	m.Set("kind", string(kind))
	m.Set("endpoints", endpoints)
	m.Set("upstreamData", upstream)
	m.Set("options", opts)
	m.Set("opaqueBlobCompatibilityScope", scope)
	if kind == s.Decision {
		m.Set("decisionTarget", j.NewObject(j.M("protocol", "typesafe-systemone")))
	}
	return m
}

func finalizeModels(raw []RawModel, opts s.Options, manual []s.ModelConfig) []s.Model {
	hidden := map[string]bool{}
	for _, item := range manual {
		id, _ := item.String("upstreamModelId")
		hidden[id] = true
	}
	models := make([]s.Model, 0, len(raw))
	for _, r := range raw {
		if hidden[r.ID] {
			continue
		}
		endpoints := generationEndpoints
		if slices.Contains(r.Capabilities, "embedding") {
			endpoints = embeddingEndpoints
		} else if slices.Contains(r.Capabilities, "speech") {
			endpoints = speechEndpoints
		} else if slices.Contains(r.Capabilities, "decision") {
			endpoints = decisionEndpoints
		}
		limits := j.NewObject()
		if r.ContextLength != nil {
			limits.Set("max_context_window_tokens", j.Float(*r.ContextLength))
		}
		m := model(r.ID, r.ID, true, limits, endpoints, opts, nil)
		if r.ModifiedAt != nil {
			m.Set("created", j.Int(*r.ModifiedAt))
		}
		if p := PricingForModelID(r.ID); p != nil {
			m.Set("pricing", p)
		}
		if m.Field("kind") == "generation" {
			if g := GenerationFromRaw(r); g != nil {
				m.Set("generation", g)
			}
		}
		models = append(models, m)
	}
	return models
}

func projectManual(record *s.UpstreamRecord, manual []s.ModelConfig) []s.Model {
	models := make([]s.Model, 0, len(manual))
	for _, item := range manual {
		id, _ := item.String("upstreamModelId")
		limits, _ := item.Object("limits")
		endpoints, _ := item.Object("endpoints")
		scope, _ := item.Object("opaqueBlobCompatibilityScope")
		layer, _ := item.Object("optionOverrides")
		opts := s.ResolveEffectiveOptions(DefaultOptions, record.OptionOverrides, layer)
		m := model(s.PublicModelID(item), id, false, limits.ShallowCopy(), endpoints, opts, scope)
		if label, ok := item.String("display_name"); ok {
			m.Set("display_name", label)
		}
		p, ok := item.Object("pricing")
		if !ok {
			p = PricingForModelID(id)
		}
		if p != nil {
			m.Set("pricing", p)
		}
		if g, ok := item.Object("generation"); ok && m.Field("kind") == "generation" {
			m.Set("generation", g)
		}
		models = append(models, m)
	}
	return models
}

func ProjectManualModels(record *s.UpstreamRecord, manual []s.ModelConfig) ([]s.Model, error) {
	if _, err := AssertRecord(record); err != nil {
		return nil, err
	}
	return projectManual(record, manual), nil
}

func GetModels(ctx context.Context, record *s.UpstreamRecord, req core.ModelsRequest) ([]s.Model, error) {
	u, err := AssertRecord(record)
	if err != nil {
		return nil, err
	}
	catalog, err := FetchCatalog(ctx, u.Config.(*j.Object), req.Fetcher)
	if err != nil {
		return nil, err
	}
	opts := s.ResolveEffectiveOptions(DefaultOptions, u.OptionOverrides)
	return append(projectManual(u, req.ManualModels), finalizeModels(catalog, opts, req.ManualModels)...), nil
}
