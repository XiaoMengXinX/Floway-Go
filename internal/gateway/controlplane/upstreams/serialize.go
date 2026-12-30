// Package upstreams manages upstream records and their model catalogs.
package upstreams

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// StoredRecord gives hooks a snapshot of the persisted metadata.
func StoredRecord(u *repo.StoredUpstream) *shared.UpstreamRecord {
	return u.UpstreamRecord.WithStoredFields(host.StoredFields(u))
}

func optionDefaults(reg *core.Registration, u *shared.UpstreamRecord) (shared.Options, error) {
	if reg.OptionDefaultsForRecord != nil {
		if defaults, err := core.CallHook(reg.OptionDefaultsForRecord, u); err != nil || defaults != nil {
			return defaults, err
		}
	}
	return reg.DefaultOptions, nil
}

func fallbackArray(entries []shared.ProxyFallbackEntry) *j.Array {
	a := j.NewArray()
	for _, e := range entries {
		a.Append(e.Object())
	}
	return a
}

func manualValues(models []shared.ModelConfig) repo.ManualModelValues {
	values := make(repo.ManualModelValues, len(models))
	for i, model := range models {
		values[i] = model
	}
	return values
}

func serializeBase(u *shared.UpstreamRecord, defaults shared.Options) *j.Object {
	disabled := j.NewArray()
	for _, id := range u.DisabledPublicModelIDs {
		disabled.Append(id)
	}
	var prefix, opts j.Value
	if u.ModelPrefix != nil {
		prefix = u.ModelPrefix.Object()
	}
	if defaults != nil {
		opts = defaults
	}
	return j.NewObject(j.M("id", u.ID), j.M("name", u.Name), j.M("enabled", u.Enabled),
		j.M("usage_refresh_interval_minutes", j.Float(u.UsageRefreshIntervalMinutes)), j.M("sort_order", j.Float(u.SortOrder)),
		j.M("created_at", u.CreatedAt), j.M("updated_at", u.UpdatedAt),
		j.M("option_overrides", u.OptionOverrides.ShallowCopy()), j.M("option_defaults", opts),
		j.M("disabled_public_model_ids", disabled), j.M("proxy_fallback_list", fallbackArray(u.ProxyFallbackList)),
		j.M("model_prefix", prefix), j.M("hue", j.Float(u.Hue)))
}

func serializeDegraded(u *shared.UpstreamRecord, config j.Value) *j.Object {
	out := serializeBase(u, nil)
	out.Set("kind", u.Kind)
	out.Set("config", config)
	out.Set("state", nil)
	out.Set("pluginUnavailable", true)
	return out
}

func CreateUpstreamBlueprintBase(defaults shared.Options) *j.Object {
	out := serializeBase(&shared.UpstreamRecord{}, defaults)
	out.Delete("hue")
	return out
}

func recordBase(reg *cp.Registration, u *shared.UpstreamRecord) (*j.Object, error) {
	defaults, err := optionDefaults(reg.Runtime, u)
	if err != nil {
		return nil, err
	}
	return serializeBase(u, defaults), nil
}

func SerializeUpstreamRedacted(registry cp.Registry, u *shared.UpstreamRecord, manual []j.Value) (j.Value, error) {
	reg, _ := registry.Find(u.Kind)
	return serializeRecord(reg, u, manual, false)
}

func SerializeUpstreamFull(registry cp.Registry, u *shared.UpstreamRecord, manual []j.Value) (j.Value, error) {
	reg, _ := registry.Find(u.Kind)
	return serializeRecord(reg, u, manual, true)
}

func serializeRecord(reg *cp.Registration, u *shared.UpstreamRecord, manual []j.Value, full bool) (j.Value, error) {
	if reg == nil {
		if full {
			return serializeDegraded(u, cp.CloneValue(u.Config)), nil
		}
		return serializeDegraded(u, j.NewObject()), nil
	}
	base, err := recordBase(reg, u)
	if err != nil {
		return nil, err
	}
	if full {
		return reg.SerializeFull(base, u, manual)
	}
	return reg.SerializeRedacted(base, u, manual)
}

func SerializeUpstreamForExport(registry cp.Registry, u *shared.UpstreamRecord, manual []j.Value) (j.Value, error) {
	reg, _ := registry.Find(u.Kind)
	if reg != nil && reg.PrepareExport != nil {
		return reg.SerializeFull(nil, u, manual)
	}
	return serializeNativeExport(reg, u, manual)
}

// PrepareExport keeps plugin calls pending so the host controls when the
// serializer and its Promise callbacks run relative to the next kind.
func PrepareExport(reg *cp.Registration, u *shared.UpstreamRecord, manual []j.Value) (j.Value, error) {
	if reg != nil && reg.PrepareExport != nil {
		return reg.PrepareExport(u, manual), nil
	}
	return serializeNativeExport(reg, u, manual)
}

func serializeNativeExport(reg *cp.Registration, u *shared.UpstreamRecord, manual []j.Value) (j.Value, error) {
	if reg != nil {
		base, err := recordBase(reg, u)
		if err != nil {
			return nil, err
		}
		return reg.SerializeFull(base, u, manual)
	}
	out := serializeBase(u, nil)
	out.Set("kind", u.Kind)
	out.Set("config", cp.CloneValue(u.Config))
	out.Set("state", cp.CloneValue(u.State))
	if len(manual) > 0 {
		out.Set("manual_models", cp.CloneValue(j.NewArray(manual...)))
	}
	return out, nil
}

func SerializeUpstreamBlueprint(registry cp.Registry, kind string) (*j.Object, error) {
	reg, err := registry.Get(kind)
	if err != nil {
		return nil, err
	}
	return core.CallHook(reg.SerializeBlueprint, CreateUpstreamBlueprintBase(reg.Runtime.DefaultOptions))
}

func ReshapeModelForDashboard(model shared.Model) *j.Object {
	out := j.NewObject(j.M("upstreamModelId", model.Field("upstreamModelId")), j.M("publicModelId", model.Field("id")),
		j.M("kind", model.Field("kind")), j.M("endpoints", model.Field("endpoints")), j.M("display_name", model.Field("display_name")))
	if limits, _ := model.Object("limits"); limits.Len() > 0 {
		out.Set("limits", limits)
	}
	for _, key := range []string{"pricing", "generation", "rerankTarget", "decisionTarget", "opaqueBlobCompatibilityScope", "optionOverrides"} {
		out.Set(key, model.Field(key))
	}
	return out
}

func dashboardModels(entries []repo.UpstreamModelEntry) (*j.Array, error) {
	data := j.NewArray()
	for _, e := range entries {
		if e.Source == repo.AutoModel {
			if limits := e.Model.Field("limits"); limits == nil || limits == j.Undefined {
				return nil, j.TypeErrorf("Cannot convert undefined or null to object")
			}
			data.Append(ReshapeModelForDashboard(e.Model))
		}
	}
	return data, nil
}

func usesRemoteModelCache(runtime *core.Registration, u *repo.StoredUpstream) (bool, error) {
	record := &u.UpstreamRecord
	if runtime.RequiresNetworkForModels != nil {
		record = StoredRecord(u)
	}
	return runtime.ModelsNeedNetwork(record)
}

func (d Deps) LoadCachedModelsForDashboard(ctx context.Context, u *repo.StoredUpstream) (j.Value, error) {
	reg, ok := d.Registry.Find(u.Kind)
	if !ok {
		return j.NewArray(), nil
	}
	network, err := usesRemoteModelCache(reg.Runtime, u)
	if err != nil {
		return nil, err
	}
	if !network {
		return j.NewArray(), nil
	}
	if u.ModelsCache.FetchedAt == nil {
		return nil, nil
	}
	entries, err := d.Repo.UpstreamModels.ListByUpstream(ctx, u.ID, repo.AutoModel)
	if err != nil {
		return nil, err
	}
	data := j.NewArray()
	for _, entry := range entries {
		model, _ := entry.Model.(shared.Model)
		data.Append(ReshapeModelForDashboard(model))
	}
	return data, nil
}

func nullableInt(n *int64) j.Value {
	if n == nil {
		return nil
	}
	return j.Int(*n)
}

func cacheStatus(cache repo.UpstreamModelsCacheState, count *int64) *j.Object {
	var last j.Value
	if e := cache.LastError; e != nil {
		last = j.NewObject(j.M("message", e.Message), j.M("at", j.Int(e.At)))
	}
	return j.NewObject(j.M("fetchedAt", nullableInt(cache.FetchedAt)), j.M("lastError", last), j.M("modelCount", nullableInt(count)))
}

func ModelsCacheStatus(registry cp.Registry, u *repo.StoredUpstream, count *int64) (*j.Object, error) {
	reg, _ := registry.Find(u.Kind)
	return recordCacheStatus(reg, StoredRecord(u), u.ModelsCache, count)
}

func recordCacheStatus(reg *cp.Registration, record *shared.UpstreamRecord, cache repo.UpstreamModelsCacheState, count *int64) (*j.Object, error) {
	if reg == nil {
		return cacheStatus(repo.UpstreamModelsCacheState{}, nil), nil
	}
	network, err := reg.Runtime.ModelsNeedNetwork(record)
	if err != nil {
		return nil, err
	}
	if !network {
		return cacheStatus(repo.UpstreamModelsCacheState{}, count), nil
	}
	return cacheStatus(cache, count), nil
}
