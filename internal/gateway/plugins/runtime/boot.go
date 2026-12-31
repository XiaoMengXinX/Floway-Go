package runtime

import (
	"context"
	"fmt"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func reportMetadata(report *jsonx.Object) *repo.Plugin {
	return &repo.Plugin{ID: str(report, "id"), Name: str(report, "name"), Version: str(report, "version"), SHA256: str(report, "sha256"), Enabled: report.Field("enabled") == true, CreatedAt: str(report, "createdAt"), UpdatedAt: str(report, "updatedAt")}
}

func (m *PluginManager) storedUsageBatch(ctx context.Context, records []*repo.Plugin, db Repository) (map[string]*jsonx.Array, error) {
	unique := make([]*repo.Plugin, 0, len(records))
	positions := make(map[string]int, len(records))
	for _, r := range records {
		if i, ok := positions[r.ID]; ok {
			unique[i] = r
		} else {
			positions[r.ID] = len(unique)
			unique = append(unique, r)
		}
	}
	entries := make([]ManifestEntry, 0, len(unique))
	for _, r := range unique {
		manifest, _, err := m.storedManifest(r)
		if err != nil {
			return nil, err
		}
		if manifest == nil {
			continue
		}
		entries = append(entries, ManifestEntry{r.ID, manifest})
	}
	usage, err := m.inspectUsageBatch(ctx, entries, db)
	if err != nil {
		return nil, err
	}
	for _, r := range records {
		if usage[r.ID] == nil {
			usage[r.ID] = jsonx.NewArray()
		}
	}
	return usage, nil
}

func (m *PluginManager) LoadAllEnabled(ctx context.Context, db Repository, files FileStore) (*jsonx.Array, error) {
	defer m.enqueueSync()()
	ctx = context.WithoutCancel(ctx)
	records, err := db.Plugins.List(ctx)
	if err != nil {
		return nil, err
	}
	dirty, err := m.reconcileRuntimeAgainstRecords(records)
	if err != nil {
		return nil, err
	}
	usage, err := m.storedUsageBatch(ctx, records, db)
	if err != nil {
		return nil, err
	}
	gates := pendingGates{}
	activated := map[PluginContributionDriver][]string{}
	results := jsonx.NewArray()
	for _, r := range records {
		var report *jsonx.Object
		if !r.Enabled || m.lazy {
			if !r.Enabled {
				if err = m.deactivatePluginAcrossDrivers(r.ID, &dirty); err != nil {
					return nil, err
				}
				m.web.EvictPlugin(r.ID)
			}
			report, err = m.buildStoredReport(r, usage[r.ID])
			if err != nil {
				return nil, err
			}
		} else {
			a, err := m.activateStoredRecord(ctx, r, usage[r.ID], db, files, true, false)
			if err != nil {
				return nil, err
			}
			report = a.report
			gates[r.ID] = a.gate
			dirty.add(a.dirty...)
			for _, d := range a.dirty {
				activated[d] = append(activated[d], r.ID)
			}
			evicted, err := m.evictUnleasedServerPluginsIfNeeded([]string{r.ID})
			if err != nil {
				return nil, err
			}
			dirty.add(evicted...)
		}
		m.cacheReport(r.ID, report)
		results.Append(report)
	}
	if err = m.commitBatchedDrivers(ctx, dirty, activated, results, db); err != nil {
		return nil, err
	}
	gates.open(m)
	return results, nil
}

func (m *PluginManager) commitBatchedDrivers(ctx context.Context, dirty driverSet, activated map[PluginContributionDriver][]string, results *jsonx.Array, db Repository) error {
	for _, d := range dirty {
		err := d.CommitChanges()
		if err == nil {
			continue
		}
		if len(activated[d]) == 0 {
			return err
		}
		m.logError(fmt.Sprintf("[plugins] driver \"%s\" commitChanges() failed during boot:", d.Type()), err)
		var failed []*jsonx.Object
		seen := map[string]bool{}
		for _, id := range activated[d] {
			if seen[id] {
				continue
			}
			seen[id] = true
			if _, e := d.Deactivate(id); e != nil {
				return e
			}
			m.removeActive(id)
			i := slices.IndexFunc(results.Items(), func(v any) bool { return v.(*jsonx.Object).Field("id") == id })
			if i < 0 {
				continue
			}
			prev := results.At(i).(*jsonx.Object)
			ds := arr(prev, "diagnostics").ShallowCopy()
			ds.Append(diagnostic("server", "CONTRIBUTION_ACTIVATION_FAILED", fmt.Sprintf("Failed to commit driver \"%s\" for plugin \"%s\": %s", d.Type(), id, err), err.Error()))
			report := BuildReport(reportMetadata(prev), ReportFields{obj(prev, "manifest"), "failed", str(prev, "webStatus"), arr(prev, "inUse"), ds, nil})
			results.Set(i, report)
			m.cacheReport(id, report)
			failed = append(failed, report)
		}
		if err = d.CommitChanges(); err != nil {
			return err
		}
		for _, r := range failed {
			eval := buildPersistedEvaluation(obj(r, "manifest"), "failed", forSide(arr(r, "diagnostics"), "server"), m.table)
			if _, err = db.Plugins.UpdateEvaluation(ctx, str(r, "id"), str(r, "sha256"), eval); err != nil {
				return err
			}
		}
	}
	return nil
}
