package runtime

import (
	"context"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func archiveKeyFor(id, sha string) string {
	return "plugins/" + id + "/" + sha + shared.PluginArchiveExtension
}

func (m *PluginManager) persistArchiveAndRecord(ctx context.Context, existing, next *repo.Plugin, data []byte, db Repository, files FileStore) error {
	write := existing == nil || existing.ArchiveKey != next.ArchiveKey
	if write {
		if err := files.Put(ctx, next.ArchiveKey, data); err != nil {
			return err
		}
	}
	var ok bool
	var err error
	if existing == nil {
		ok, err = db.Plugins.Insert(ctx, next)
		if err == nil && !ok {
			err = NewPluginOperationError("conflict", fmt.Sprintf("Plugin \"%s\" is already installed.", next.ID), nil, nil)
		}
	} else {
		ok, err = db.Plugins.Update(ctx, next)
		if err == nil && !ok {
			err = notFound(next.ID)
		}
	}
	if err != nil && write {
		current, cleanup := db.Plugins.GetByID(ctx, next.ID)
		if cleanup == nil && (current == nil || current.ArchiveKey != next.ArchiveKey) {
			cleanup = files.DeleteKeys(ctx, []string{next.ArchiveKey})
		}
		if cleanup != nil {
			m.logError(fmt.Sprintf("[plugins] failed to clean up uncommitted archive \"%s\":", next.ArchiveKey), cleanup)
		}
	}
	return err
}

func (a AuditResult) candidate(now string) *repo.Plugin {
	id := str(a.Identity, "id")
	return &repo.Plugin{ID: id, Name: str(a.Identity, "name"), Version: str(a.Identity, "version"), SHA256: a.SHA256, Enabled: true,
		CreatedAt: now, UpdatedAt: now, ManifestJSON: a.ManifestJSON, ArchiveKey: archiveKeyFor(id, a.SHA256)}
}

func (m *PluginManager) ValidateArchive(ctx context.Context, data []byte, db Repository) (*jsonx.Object, error) {
	defer m.enqueueSync()()
	ctx = context.WithoutCancel(ctx)
	now := m.timestamp()
	audit := UnpackAndAuditPluginArchive(ctx, data)
	if audit.Kind == "rejected" {
		return nil, NewPluginOperationError("invalid-archive", audit.Error, nil, audit.Diagnostics)
	}
	r := audit.candidate(now)
	existing, err := db.Plugins.GetByID(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	usage, err := m.resolveUsageForCandidate(ctx, existing, audit.Manifest, db)
	if err != nil {
		return nil, err
	}
	if audit.Archive == nil {
		return BuildArchiveIncompatibleReport(r, audit.Manifest, audit.Diagnostics, usage), nil
	}
	result, err := m.preflightArchive(ctx, r, audit.Archive, db, nil, usage)
	return result.report, err
}

func (m *PluginManager) InstallOrUpdate(ctx context.Context, data []byte, db Repository, files FileStore) (*jsonx.Object, error) {
	defer m.enqueueSync()()
	ctx = context.WithoutCancel(ctx)
	loader, err := GetPluginServerLoader()
	if err != nil {
		return nil, err
	}
	audit := UnpackAndAuditPluginArchive(ctx, data)
	if audit.Kind == "rejected" {
		return nil, NewPluginOperationError("invalid-archive", audit.Error, nil, audit.Diagnostics)
	}
	existing, err := db.Plugins.GetByID(ctx, str(audit.Identity, "id"))
	if err != nil {
		return nil, err
	}
	var oldUsage *jsonx.Array
	if existing != nil {
		oldUsage, err = m.assertUpdateAllowed(ctx, existing, audit.Manifest, db)
		if err != nil {
			return nil, err
		}
	}
	r := audit.candidate(m.timestamp())
	if existing != nil {
		r.Enabled, r.CreatedAt = existing.Enabled, existing.CreatedAt
	}
	if audit.Archive == nil {
		r.PluginEvaluation = buildArchiveIncompatibleEvaluation(audit.Diagnostics)
	}
	if err = m.persistArchiveAndRecord(ctx, existing, r, data, db, files); err != nil {
		return nil, err
	}
	var report *jsonx.Object
	if audit.Archive == nil {
		if err = m.deactivateAndCommit(r.ID); err != nil {
			return nil, err
		}
		m.web.EvictPlugin(r.ID)
		if oldUsage == nil {
			oldUsage, err = m.inspectUsageSingle(ctx, audit.Manifest, db)
			if err != nil {
				return nil, err
			}
		}
		report = BuildArchiveIncompatibleReport(r, audit.Manifest, audit.Diagnostics, oldUsage)
	} else {
		if existing != nil {
			for _, driver := range m.drivers {
				if hook, ok := originalDriver(driver).(PluginUpdateHook); ok {
					if err = hook.OnUpdate(ctx, r.ID, audit.Archive.Manifest, db); err != nil {
						return nil, err
					}
				}
			}
			if existing.SHA256 != r.SHA256 {
				m.web.Delete(existing.ID, existing.SHA256)
			}
		}
		report, err = m.installArchive(ctx, r, audit.Archive, db, files)
		if err != nil {
			return nil, err
		}
	}
	m.cacheReport(r.ID, report)
	if existing != nil && existing.ArchiveKey != r.ArchiveKey {
		if err = files.DeleteKeys(ctx, []string{existing.ArchiveKey}); err != nil {
			return nil, err
		}
	}
	if existing != nil && existing.SHA256 != r.SHA256 {
		if err = loader.EvictServerModule(ctx, existing.ID, existing.SHA256); err != nil {
			return nil, err
		}
	}
	return jsonx.NewObject(jsonx.M("report", report), jsonx.M("created", existing == nil)), nil
}

func (m *PluginManager) installArchive(ctx context.Context, r *repo.Plugin, a *Archive, db Repository, files FileStore) (*jsonx.Object, error) {
	if a.Manifest.Has("web") {
		if _, err := m.web.Populate(r.ID, r.SHA256, a.Manifest, a.Entries); err != nil {
			return nil, err
		}
	}
	usage, err := m.inspectUsageSingle(ctx, a.Manifest, db)
	if err != nil {
		return nil, err
	}
	if !r.Enabled || m.lazy {
		if err = m.deactivateAndCommit(r.ID); err != nil {
			return nil, err
		}
	}
	if !r.Enabled {
		return m.buildStoredReport(r, usage)
	}
	var result activation
	if m.lazy {
		result, err = m.preflightArchive(ctx, r, a, db, files, usage)
	} else {
		result, err = m.activateArchive(ctx, r, a, db, files, usage, false)
	}
	if err != nil {
		return nil, err
	}
	if _, err = db.Plugins.UpdateEvaluation(ctx, r.ID, r.SHA256, result.evaluation); err != nil {
		return nil, err
	}
	if m.lazy {
		return toStandbyReport(r, result.report, &result.partial), nil
	}
	if err = m.evictAndCommit([]string{r.ID}); err != nil {
		return nil, err
	}
	return result.report, nil
}

func (m *PluginManager) storedUsage(ctx context.Context, r *repo.Plugin, db Repository) (*jsonx.Array, error) {
	manifest, _, err := m.storedManifest(r)
	if err != nil {
		return nil, err
	}
	return m.inspectUsageSingle(ctx, manifest, db)
}

func (m *PluginManager) SetEnabled(ctx context.Context, id string, enabled bool, db Repository, files FileStore) (*jsonx.Object, error) {
	defer m.enqueueSync()()
	ctx = context.WithoutCancel(ctx)
	old, err := db.Plugins.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if old == nil {
		return nil, notFound(id)
	}
	now := m.timestamp()
	ok, err := db.Plugins.SetEnabled(ctx, id, enabled, now)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, notFound(id)
	}
	r := *old
	r.Enabled, r.UpdatedAt = enabled, now
	usage, err := m.storedUsage(ctx, &r, db)
	if err != nil {
		return nil, err
	}
	if !enabled || m.lazy {
		if err = m.deactivateAndCommit(id); err != nil {
			return nil, err
		}
	}
	var report *jsonx.Object
	if !enabled {
		m.web.EvictPlugin(id)
		report, err = m.buildStoredReport(&r, usage)
	} else {
		result, e := m.activateStoredRecord(ctx, &r, usage, db, files, false, m.lazy)
		if e != nil {
			return nil, e
		}
		report = result.report
		if !m.lazy {
			err = m.evictAndCommit([]string{id})
		}
	}
	if err != nil {
		return nil, err
	}
	m.cacheReport(id, report)
	return report, nil
}

func (m *PluginManager) Uninstall(ctx context.Context, id string, db Repository, files FileStore) error {
	defer m.enqueueSync()()
	ctx = context.WithoutCancel(ctx)
	r, err := db.Plugins.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if r == nil {
		return notFound(id)
	}
	usage, err := m.storedUsage(ctx, r, db)
	if err != nil {
		return err
	}
	if usage.Len() > 0 {
		return NewPluginOperationError("conflict", fmt.Sprintf("Plugin \"%s\" cannot be uninstalled while in use by %d resource(s).", id, usage.Len()), usage, nil)
	}
	loader, err := GetPluginServerLoader()
	if err != nil {
		return err
	}
	ok, err := db.Plugins.DeleteByID(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return notFound(id)
	}
	if err = m.deactivateAndCommit(id); err != nil {
		return err
	}
	m.cacheReport(id, nil)
	m.web.EvictPlugin(id)
	if err = loader.EvictServerModule(ctx, r.ID, r.SHA256); err != nil {
		return err
	}
	for _, driver := range m.drivers {
		if hook, ok := originalDriver(driver).(PluginUninstallHook); ok {
			if err = hook.OnUninstall(ctx, id, db); err != nil {
				return err
			}
		}
	}
	keys := []string{r.ArchiveKey}
	if db.Native != nil {
		storage := db.Native.PluginStorage.ForPlugin(id)
		if err = storage.KVDeleteAll(ctx); err != nil {
			return err
		}
		blobs, err := storage.FileDeleteAll(ctx)
		if err != nil {
			return err
		}
		keys = append(keys, blobs...)
	}
	return files.DeleteKeys(ctx, keys)
}
