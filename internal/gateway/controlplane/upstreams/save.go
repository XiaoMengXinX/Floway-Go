package upstreams

import (
	"context"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// Change keeps the version used to read Previous for the conditional write.
// A nil ManualModels preserves existing definitions where supported.
type Change struct {
	Previous        *repo.StoredUpstream
	Next            *shared.UpstreamRecord
	ManualModels    []shared.ModelConfig
	RuntimeLocation *string
	Scheduler       platform.BackgroundScheduler
}

type modelsPlan struct {
	write   *repo.UpstreamModelsWrite
	refresh bool
}

func supportsManualModelsForKind(kind string) bool {
	reg, ok := core.Registry.Find(kind)
	return ok && reg.CatalogMode != shared.RemoteCatalog
}

func projectManualEntries(reg *core.Registration, u *shared.UpstreamRecord, manual []shared.ModelConfig) ([]repo.UpstreamModelEntry, error) {
	if reg.ProjectManualModels == nil {
		return []repo.UpstreamModelEntry{}, nil
	}
	models, err := reg.ProjectManualModels(u, manual)
	if err != nil {
		return nil, err
	}
	entries := make([]repo.UpstreamModelEntry, len(models))
	for i, m := range models {
		entries[i] = repo.UpstreamModelEntry{Source: repo.ManualModel, Model: m}
	}
	return entries, nil
}

func planWrite(models []repo.UpstreamModelEntry, action repo.UpstreamModelsCacheActionKind, refresh bool) modelsPlan {
	return modelsPlan{write: &repo.UpstreamModelsWrite{Models: models, CacheAction: repo.UpstreamModelsCacheAction{Kind: action}}, refresh: refresh}
}

func (d Deps) localModels(reg *core.Registration, u *shared.UpstreamRecord, manual []shared.ModelConfig) (modelsPlan, error) {
	entries, err := projectManualEntries(reg, u, manual)
	if err != nil {
		return modelsPlan{}, err
	}
	plan := planWrite(entries, repo.SetModelsCacheFresh, false)
	plan.write.CacheAction.Revision = catalog.ModelCatalogRevision
	plan.write.CacheAction.FetchedAt = d.now()
	return plan, nil
}

func (d Deps) planInsertModelsWrite(next *shared.UpstreamRecord, manual []shared.ModelConfig) (modelsPlan, error) {
	reg, ok := core.Registry.Find(next.Kind)
	if !ok {
		return modelsPlan{}, nil
	}
	network, err := catalog.UpstreamRequiresNetworkForModels(next)
	if err != nil {
		return modelsPlan{}, err
	}
	if !network {
		return d.localModels(reg, next, manual)
	}
	if len(manual) == 0 {
		return modelsPlan{refresh: true}, nil
	}
	entries, err := projectManualEntries(reg, next, manual)
	if err != nil {
		return modelsPlan{}, err
	}
	return planWrite(entries, repo.PreserveModelsCache, true), nil
}

func (d Deps) planReplaceModelsWrite(ctx context.Context, c Change) (modelsPlan, error) {
	prev, next := c.Previous, c.Next
	reg, ok := core.Registry.Find(next.Kind)
	if !ok {
		return modelsPlan{}, nil
	}
	kindChanged := prev.Kind != next.Kind
	configChanged := !repo.EqualStoredConfig(prev.Config, next.Config)
	optionsChanged := !repo.EqualStoredConfig(prev.OptionOverrides, next.OptionOverrides)
	transportChanged := !repo.EqualStoredConfig(fallbackArray(prev.ProxyFallbackList), fallbackArray(next.ProxyFallbackList))
	var old repo.ManualModelValues
	manual := c.ManualModels
	manualChanged := false
	if reg.CatalogMode != shared.RemoteCatalog {
		if supportsManualModelsForKind(prev.Kind) {
			var err error
			old, err = d.Repo.UpstreamModels.ListManualModels(ctx, prev.ID)
			if err != nil {
				return modelsPlan{}, err
			}
		}
		if manual == nil {
			manual = old.Configs()
		} else {
			manualChanged = !repo.EqualStoredConfig(jsonx.NewArray(old...), jsonx.NewArray(manualValues(manual)...))
		}
	}
	cache := prev.ModelsCache
	if !kindChanged && !configChanged && !optionsChanged && !manualChanged {
		if transportChanged {
			if cache.LastError != nil {
				return planWrite(nil, repo.MarkModelsCacheStale, true), nil
			}
			return planWrite(nil, repo.PreserveModelsCache, cache.FetchedAt == nil), nil
		}
		if prev.Enabled || !next.Enabled {
			return modelsPlan{}, nil
		}
		network, err := catalog.UpstreamRequiresNetworkForModels(next)
		if err != nil {
			return modelsPlan{}, err
		}
		if catalog.IsModelsCacheDue(cache, d.now(), network) {
			if !network {
				return d.localModels(reg, next, manual)
			}
			return modelsPlan{refresh: true}, nil
		}
		return modelsPlan{}, nil
	}
	network, err := catalog.UpstreamRequiresNetworkForModels(next)
	if err != nil {
		return modelsPlan{}, err
	}
	if !network {
		return d.localModels(reg, next, manual)
	}
	if reg.CatalogMode == shared.HybridCatalog {
		same := false
		if !kindChanged && reg.SameRemoteConnection != nil {
			same, err = reg.SameRemoteConnection(StoredRecord(prev), next)
			if err != nil {
				return modelsPlan{}, err
			}
		}
		if !same {
			entries, err := projectManualEntries(reg, next, manual)
			if err != nil {
				return modelsPlan{}, err
			}
			return planWrite(entries, repo.ClearModelsCache, true), nil
		}
		auto, err := d.Repo.UpstreamModels.ListByUpstream(ctx, prev.ID, repo.AutoModel)
		if err != nil {
			return modelsPlan{}, err
		}
		defaults, err := optionDefaults(reg, next)
		if err != nil {
			return modelsPlan{}, err
		}
		previousDefaults, err := optionDefaults(reg, StoredRecord(prev))
		if err != nil {
			return modelsPlan{}, err
		}
		entries, err := projectManualEntries(reg, next, manual)
		if err != nil {
			return modelsPlan{}, err
		}
		var options shared.Options
		if optionsChanged || !repo.EqualStoredConfig(previousDefaults, defaults) {
			options = shared.ResolveEffectiveOptions(defaults, next.OptionOverrides)
		}
		ids := make(map[string]bool, len(manual))
		for _, m := range manual {
			id, _ := m.String("upstreamModelId")
			ids[id] = true
		}
		for _, row := range auto {
			model, _ := row.Model.(shared.Model)
			e := repo.UpstreamModelEntry{Source: row.Source, Model: model}
			id, _ := e.Model.String("upstreamModelId")
			if ids[id] {
				continue
			}
			if options != nil {
				e.Model.Set("options", options)
			}
			entries = append(entries, e)
		}
		stale := transportChanged && cache.LastError != nil
		for _, m := range old.Configs() {
			id, _ := m.String("upstreamModelId")
			if !ids[id] {
				stale = true
				break
			}
		}
		if stale {
			return planWrite(entries, repo.MarkModelsCacheStale, true), nil
		}
		return planWrite(entries, repo.PreserveModelsCache, cache.FetchedAt == nil), nil
	}
	if !kindChanged && !configChanged && optionsChanged {
		return planWrite(nil, repo.MarkModelsCacheStale, true), nil
	}
	return planWrite([]repo.UpstreamModelEntry{}, repo.ClearModelsCache, true), nil
}

func (d Deps) refresher() *catalog.Refresher {
	r := catalog.NewRefresher(d.Repo)
	r.Now = func() time.Time { return time.UnixMilli(d.now()) }
	if d.Log != nil {
		r.Log = d.Log
	}
	return r
}

func (d Deps) finishWrite(ctx context.Context, c Change, saved *repo.StoredUpstream, plan modelsPlan, err error) (*repo.StoredUpstream, error) {
	if err != nil {
		return nil, err
	}
	if saved == nil {
		return nil, &zodx.RequestError{Status: 409, Message: "Upstream " + c.Next.ID + " changed concurrently"}
	}
	if plan.refresh {
		err = d.refresher().ScheduleUpstreamModelsRefresh(context.WithoutCancel(ctx), saved, c.RuntimeLocation, func(wait func() *catalog.RefreshResult) {
			if c.Scheduler != nil {
				c.Scheduler(func() { wait() })
			}
		}, d.WithUpstreamKind)
		if err != nil {
			return nil, err
		}
	}
	return saved, nil
}

func (d Deps) insertUpstream(ctx context.Context, c Change, atEnd bool) (*repo.StoredUpstream, error) {
	plan, err := d.planInsertModelsWrite(c.Next, c.ManualModels)
	if err != nil {
		return nil, err
	}
	insert := d.Repo.Upstreams.Insert
	if atEnd {
		insert = d.Repo.Upstreams.InsertAtEnd
	}
	saved, err := insert(ctx, repo.UpstreamInsertion{Upstream: *c.Next, ManualModels: c.ManualModels, ModelsWrite: plan.write})
	return d.finishWrite(ctx, c, saved, plan, err)
}

func (d Deps) SaveUpstream(ctx context.Context, c Change) (*repo.StoredUpstream, error) {
	if c.Previous == nil {
		return d.insertUpstream(ctx, c, false)
	}
	plan, err := d.planReplaceModelsWrite(ctx, c)
	if err != nil {
		return nil, err
	}
	manual := c.ManualModels
	if manual == nil && supportsManualModelsForKind(c.Previous.Kind) && !supportsManualModelsForKind(c.Next.Kind) {
		manual = []shared.ModelConfig{}
	}
	saved, err := d.Repo.Upstreams.Replace(ctx, repo.UpstreamReplacement{Previous: c.Previous, Upstream: *c.Next, ManualModels: manual, ModelsWrite: plan.write})
	return d.finishWrite(ctx, c, saved, plan, err)
}

func (d Deps) AppendUpstream(ctx context.Context, c Change) (*repo.StoredUpstream, error) {
	return d.insertUpstream(ctx, c, true)
}

func (d Deps) SaveUpstreams(ctx context.Context, changes []Change) error {
	for _, c := range changes {
		if _, err := d.SaveUpstream(ctx, c); err != nil {
			return err
		}
	}
	return nil
}
