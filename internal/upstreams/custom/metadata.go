package custom

import (
	"context"
	"fmt"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type MetadataEnricher func(ctx context.Context, entries *jsonx.Array, info *jsonx.Object) (any, error)

// MetadataRegistration resolves the current callback and storage before a model fetch.
type MetadataRegistration struct {
	Resolve func(context.Context) (MetadataEnricher, error)
}

const metadataContribution = "customModelMetadata"

var metadataRegistry = core.GetUpstreamContributionRegistry[*MetadataRegistration](metadataContribution)

// Register uses the setup session's callback identity across activations.
func (enrich *MetadataRegistration) Register(id string) (bool, error) {
	if enrich == nil {
		return metadataRegistry.ClearPluginOverlay(id), nil
	}
	return metadataRegistry.SetPluginOverlay(id, []core.ContributionEntry[*MetadataRegistration]{{ID: id, Value: enrich}}, nil)
}

func SetMetadataProvider(id string, enrich MetadataEnricher) (bool, error) {
	if enrich == nil {
		return metadataRegistry.ClearPluginOverlay(id), nil
	}
	return (&MetadataRegistration{Resolve: func(context.Context) (MetadataEnricher, error) { return enrich, nil }}).Register(id)
}

func ResetMetadataProvidersForTesting() {
	metadataRegistry.ResetForTesting()
}

type metadataProvider struct {
	id     string
	enrich MetadataEnricher
}

func resolveMetadataProviders(ctx context.Context, ids *jsonx.Array) ([]metadataProvider, error) {
	providers := make([]metadataProvider, 0, ids.Len())
	for _, value := range ids.All() {
		id := value.(string)
		entry, ok := metadataRegistry.Find(id)
		if !ok {
			return nil, &core.UpstreamPluginDependencyUnavailableError{
				ContributionType: metadataContribution, ContributionID: id,
				Message: fmt.Sprintf(`Custom model metadata provider "%s" is not loaded (its owning plugin may be disabled or unavailable).`, id),
			}
		}
		enrich, err := entry.Value.Resolve(ctx)
		if err != nil {
			return nil, err
		}
		providers = append(providers, metadataProvider{entry.PluginID, enrich})
	}
	return providers, nil
}

func parseMetadataModels(id string, value any) ([]shared.ModelConfig, error) {
	if _, ok := value.(*jsonx.Array); !ok {
		return nil, fmt.Errorf(`Custom model metadata provider "%s" must return an array of UpstreamModelConfig.`, id)
	}
	models, err := shared.ModelsField(value, `custom metadata provider "`+id+`"`)
	if err != nil {
		return nil, err
	}
	type catalogKey struct {
		publicID string
		kind     shared.ModelKind
	}
	upstream := make(map[string]bool, len(models))
	catalog := make(map[catalogKey]bool, len(models))
	for _, m := range models {
		wire, _ := m.String("upstreamModelId")
		if upstream[wire] {
			return nil, fmt.Errorf(`Custom model metadata provider "%s" produced duplicate upstreamModelId "%s".`, id, wire)
		}
		upstream[wire] = true
		endpoints, _ := m.Object("endpoints")
		key := catalogKey{shared.PublicModelID(m), shared.KindForEndpoints(endpoints)}
		if catalog[key] {
			return nil, fmt.Errorf(`Custom model metadata provider "%s" produced duplicate catalog model "%s" for kind "%s".`, id, key.publicID, key.kind)
		}
		catalog[key] = true
	}
	return models, nil
}

type metadataItem struct {
	raw, parsed *jsonx.Object
}

func enrichModels(ctx context.Context, record *shared.UpstreamRecord, models []shared.Model, manualCount int, rawItems map[string]metadataItem, providers []metadataProvider) ([]shared.Model, error) {
	config := record.Config.(*jsonx.Object)
	fetch, _ := config.Object("modelsFetch")
	manual := make(map[string]bool, manualCount)
	for _, m := range models[:manualCount] {
		manual[m.Field("upstreamModelId").(string)] = true
	}
	auto := models[manualCount:]
	type source struct {
		model shared.Model
		raw   *jsonx.Object
	}
	sources := make(map[string]source, len(auto))
	configs := make([]shared.ModelConfig, len(auto))
	for i, m := range auto {
		id, _ := m.String("upstreamModelId")
		item := rawItems[id]
		c := jsonx.NewObject()
		for _, key := range []string{"kind", "endpoints", "upstreamModelId", "display_name", "limits", "pricing", "generation", "opaqueBlobCompatibilityScope"} {
			v := m.Field(key)
			if key == "limits" || key == "opaqueBlobCompatibilityScope" {
				v = item.parsed.Field(key)
			}
			if v != jsonx.Undefined {
				c.Set(key, v)
			}
		}
		configs[i] = c
		sources[id] = source{m, item.raw}
	}
	for _, p := range providers {
		if err := context.Cause(ctx); err != nil {
			return nil, err
		}
		entries := jsonx.NewArray()
		for _, m := range configs {
			id, _ := m.String("upstreamModelId")
			entry := jsonx.NewObject(jsonx.M("model", jsonx.Clone(m)))
			if raw := sources[id].raw; raw != nil {
				entry.Set("rawItem", jsonx.Clone(raw))
			}
			entries.Append(entry)
		}
		info := jsonx.NewObject(jsonx.M("pluginId", p.id), jsonx.M("upstreamId", record.ID), jsonx.M("baseUrl", config.Field("baseUrl")), jsonx.M("authStyle", fetch.Field("authStyle")))
		value, err := p.enrich(ctx, entries, info)
		if err != nil {
			return nil, err
		}
		returned, err := parseMetadataModels(p.id, value)
		if err != nil {
			return nil, err
		}
		configs = returned
		next := make(map[string]source, len(configs))
		for _, m := range configs {
			id, _ := m.String("upstreamModelId")
			if item, ok := sources[id]; ok {
				next[id] = item
			}
		}
		sources = next
	}
	configs = slices.DeleteFunc(configs, func(m shared.ModelConfig) bool { return manual[m.Field("upstreamModelId").(string)] })
	auto = projectModels(record, configs, nil)
	for i, m := range auto {
		id, _ := m.String("upstreamModelId")
		if old := sources[id].model; old != nil {
			m.Set("created", old.Field("created"))
			m.Set("owned_by", old.Field("owned_by"))
		}
		if overrides, _ := configs[i].Object("optionOverrides"); overrides.Len() > 0 {
			m.Set("optionOverrides", overrides)
		}
	}
	return append(models[:manualCount], auto...), nil
}
