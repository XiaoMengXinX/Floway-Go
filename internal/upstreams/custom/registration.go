package custom

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	defaults "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom/shared"
)

var Registration = &core.Registration{
	Kind: "custom", DefaultOptions: defaults.DefaultOptions, OptionDefaultsForRecord: optionDefaultsForRecord,
	CatalogMode: shared.HybridCatalog, RequiresNetworkForModels: requiresNetworkForModels, SameRemoteConnection: sameRemoteConnection,
	ModelRefreshPluginRequirements: func(record *shared.UpstreamRecord) (map[string][]string, error) {
		ids := MetadataProviderIDs(record.Config)
		if len(ids) == 0 {
			return nil, nil
		}
		return map[string][]string{"customModelMetadata": ids}, nil
	},
	Pipelines: Pipelines, GetModels: getModels, ProjectManualModels: ProjectManualModels,
}

func optionDefaultsForRecord(record *shared.UpstreamRecord) shared.Options {
	config, _ := record.Config.(*jsonx.Object)
	if config.Field("clientProfile") != "claude-code" {
		return defaults.DefaultOptions
	}
	merged := defaults.DefaultOptions.ShallowCopy()
	merged.Assign(shared.ClaudeCodeClientProfileOptions)
	return merged
}

func requiresNetworkForModels(record *shared.UpstreamRecord) bool {
	config, _ := record.Config.(*jsonx.Object)
	fetch, _ := config.Object("modelsFetch")
	return fetch.Field("enabled") != false
}

func sameEndpoints(a, b shared.Endpoints) bool {
	if a.Len() != b.Len() {
		return false
	}
	for key := range a.All() {
		if !b.Has(key) {
			return false
		}
	}
	return true
}

func sameRemoteConnection(previous, next *shared.UpstreamRecord) (bool, error) {
	prev, err := AssertUpstreamRecord(previous)
	if err != nil {
		return false, err
	}
	current, err := AssertUpstreamRecord(next)
	if err != nil {
		return false, err
	}
	a, b := prev.Config.(*jsonx.Object), current.Config.(*jsonx.Object)
	left, _ := a.Object("endpoints")
	right, _ := b.Object("endpoints")
	return a.Field("baseUrl") == b.Field("baseUrl") && a.Field("apiKey") == b.Field("apiKey") &&
		sameEndpoints(left, right) && jsonx.Equal(a.Field("modelsFetch"), b.Field("modelsFetch")) &&
		jsonx.Equal(a.Field("metadataProviders"), b.Field("metadataProviders")), nil
}

func getModels(ctx context.Context, record *shared.UpstreamRecord, req core.ModelsRequest) ([]shared.Model, error) {
	parsed, err := AssertUpstreamRecord(record)
	if err != nil {
		return nil, err
	}
	if !requiresNetworkForModels(parsed) {
		return projectModels(parsed, req.ManualModels, nil), nil
	}
	config := parsed.Config.(*jsonx.Object)
	ids, _ := config.Array("metadataProviders")
	providers, err := resolveMetadataProviders(ctx, ids)
	if err != nil {
		return nil, err
	}
	var rawItems map[string]metadataItem
	if len(providers) > 0 {
		rawItems = make(map[string]metadataItem)
	}
	response, err := fetchModels(ctx, config, req.Fetcher, rawItems)
	if err != nil {
		return nil, err
	}
	models := projectModels(parsed, req.ManualModels, response)
	if len(providers) == 0 {
		return models, nil
	}
	return enrichModels(ctx, parsed, models, len(req.ManualModels), rawItems, providers)
}
