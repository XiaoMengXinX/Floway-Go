package azure

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var Registration = &core.Registration{
	Kind: "azure", CatalogMode: shared.LocalManualCatalog, DefaultOptions: DefaultOptions,
	Pipelines: Pipelines, GetModels: getModels, ProjectManualModels: ProjectModels,
}

func getModels(_ context.Context, record *shared.UpstreamRecord, req core.ModelsRequest) ([]shared.Model, error) {
	return ProjectModels(record, req.ManualModels)
}

func ProjectModels(record *shared.UpstreamRecord, manual []shared.ModelConfig) ([]shared.Model, error) {
	if _, err := AssertUpstreamRecord(record); err != nil {
		return nil, err
	}
	out := make([]shared.Model, 0, len(manual))
	for _, m := range manual {
		id := m.Field("upstreamModelId")
		limits, _ := m.Object("limits")
		endpoints, _ := m.Object("endpoints")
		kind := shared.KindForEndpoints(endpoints)
		overrides, _ := m.Object("optionOverrides")
		scope, ok := m.Object("opaqueBlobCompatibilityScope")
		if !ok {
			scope = jsonx.NewObject(jsonx.M("bindToUpstream", true))
		}
		model := jsonx.NewObject(jsonx.M("id", shared.PublicModelID(m)), jsonx.M("upstreamModelId", id), jsonx.M("limits", limits.ShallowCopy()))
		model.Set("display_name", m.Field("display_name"))
		model.Set("pricing", m.Field("pricing"))
		if generation, ok := m.Object("generation"); ok && kind == shared.Generation {
			model.Set("generation", generation)
		}
		model.Set("kind", string(kind))
		model.Set("endpoints", endpoints)
		model.Set("upstreamData", jsonx.NewObject(jsonx.M("upstreamModelId", id)))
		model.Set("options", shared.ResolveEffectiveOptions(DefaultOptions, record.OptionOverrides, overrides))
		model.Set("opaqueBlobCompatibilityScope", scope)
		if kind == shared.Decision {
			model.Set("decisionTarget", jsonx.NewObject(jsonx.M("protocol", "typesafe-systemone")))
		}
		out = append(out, model)
	}
	return out, nil
}
