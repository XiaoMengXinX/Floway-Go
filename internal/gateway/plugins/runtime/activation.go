package runtime

import (
	"cmp"
	"context"
	"fmt"
	"reflect"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func serializeDiagnosticsOrNull(ds *jsonx.Array) *string {
	if ds.Len() == 0 {
		return nil
	}
	s := stringify(ds)
	return &s
}

func buildArchiveIncompatibleEvaluation(ds *jsonx.Array) repo.PluginEvaluation {
	return repo.PluginEvaluation{ArchiveIncompatible: true, ArchiveDiagnosticsJSON: serializeDiagnosticsOrNull(ds)}
}

func buildPersistedEvaluation(manifest *jsonx.Object, status string, ds *jsonx.Array, table *jsonx.Object) repo.PluginEvaluation {
	value := repo.PluginServerStatus(status)
	e := repo.PluginEvaluation{ServerStatus: &value, ServerDiagnosticsJSON: serializeDiagnosticsOrNull(ds)}
	if manifest != nil {
		fingerprint := shared.ComputeServerCompatFingerprint(obj(manifest, "hostCompat"), table)
		e.ServerCompatFingerprint = &fingerprint
	}
	return e
}

func sameStoredEvaluation(a, b repo.PluginEvaluation) bool { return reflect.DeepEqual(a, b) }
func toStandbyReport(meta *repo.Plugin, report *jsonx.Object, partial *bool) *jsonx.Object {
	if report.Field("serverStatus") != "active" {
		return report
	}
	return BuildReport(meta, ReportFields{obj(report, "manifest"), "standby", str(report, "webStatus"), arr(report, "inUse"), arr(report, "diagnostics"), partial})
}

type setupSummary struct {
	sessions    []ContributionSetupSession
	status      string
	diagnostics *jsonx.Array
	partial     bool
	dirty       driverSet
}

func (m *PluginManager) prepareServerSetupSessions(ctx context.Context, id string, archive *Archive) (setupSummary, error) {
	s := setupSummary{diagnostics: jsonx.NewArray()}
	if archive.ServerSource == nil {
		s.status = "not-provided"
		return s, nil
	}
	s.diagnostics = shared.EvaluateHostCompatSide("server", obj(archive.Manifest, "hostCompat"), m.table)
	if hasSeverity(s.diagnostics, "error") {
		s.status = "incompatible"
		return s, nil
	}
	loader, err := GetPluginServerLoader()
	if err != nil {
		return s, err
	}
	mod, err := loader.LoadServerModule(ctx, LoadOptions{id, archive.SHA256, *archive.ServerSource, m.hostImport})
	if err != nil {
		s.status = "failed"
		s.diagnostics.Append(diagnostic("server", "LOAD_THROW", "Failed to load plugin server module: "+err.Error(), err.Error()))
		return s, nil
	}
	setup := jsonx.NewObject(jsonx.M("pluginId", id))
	for _, d := range m.drivers {
		session, err := d.CreateSetupSession(id, archive.Manifest)
		if err != nil {
			return s, err
		}
		if err = session.AttachContext(setup); err != nil {
			return s, err
		}
		s.sessions = append(s.sessions, session)
	}
	if err = mod.Setup(ctx, setup); err != nil {
		s.status = "failed"
		s.diagnostics.Append(diagnostic("server", "SETUP_THROW", "Plugin setup() threw an error: "+err.Error(), err.Error()))
	}
	return s, nil
}

func (m *PluginManager) summarizeSessions(s *setupSummary, apply bool) error {
	var declared, active, hasErrors bool
	for i, session := range s.sessions {
		var r SessionResult
		var err error
		if apply {
			r, err = session.Activate()
		} else {
			r, err = session.Preflight()
		}
		if err != nil {
			return err
		}
		declared = declared || r.HasDeclaredContributions
		active = active || r.HasActiveContributions
		hasErrors = hasErrors || r.HasErrors
		if r.OverlayChanged {
			s.dirty.add(m.drivers[i])
		}
		s.diagnostics.Append(r.Diagnostics.Items()...)
	}
	if declared && !active || !declared && hasErrors {
		s.status = "failed"
	} else {
		s.status = "active"
		s.partial = hasErrors
	}
	return nil
}

type activation struct {
	report     *jsonx.Object
	evaluation repo.PluginEvaluation
	partial    bool
	dirty      driverSet
}

func (m *PluginManager) preflightArchive(ctx context.Context, r *repo.Plugin, a *Archive, usage *jsonx.Array) (activation, error) {
	return m.evaluateArchive(ctx, r, a, usage, false, false)
}

func (m *PluginManager) activateArchive(ctx context.Context, r *repo.Plugin, a *Archive, usage *jsonx.Array, deferCommit bool) (activation, error) {
	return m.evaluateArchive(ctx, r, a, usage, true, deferCommit)
}

func (m *PluginManager) evaluateArchive(ctx context.Context, r *repo.Plugin, a *Archive, usage *jsonx.Array, apply, deferCommit bool) (activation, error) {
	web, ds := EvaluateWebStatus(true, a.Manifest, m.table)
	s, err := m.prepareServerSetupSessions(ctx, r.ID, a)
	if err != nil {
		return activation{}, err
	}
	prepared := s.status == ""
	if prepared {
		if err = m.summarizeSessions(&s, apply); err != nil {
			return activation{}, err
		}
	}
	if apply {
		if err = m.applySetup(r.ID, a.SHA256, &s, prepared, deferCommit); err != nil {
			return activation{}, err
		}
	}
	ds.Append(s.diagnostics.Items()...)
	report := BuildReport(r, ReportFields{a.Manifest, s.status, web, usage, ds, &s.partial})
	return activation{report, buildPersistedEvaluation(a.Manifest, s.status, s.diagnostics, m.table), s.partial, s.dirty}, nil
}

func (m *PluginManager) activateStoredRecord(ctx context.Context, r *repo.Plugin, usage *jsonx.Array, db Repository, files FileStore, deferCommit, preflight bool) (activation, error) {
	var result activation
	data, err := files.Get(ctx, r.ArchiveKey)
	if err != nil {
		return result, err
	}
	stored, issues, err := ParseStoredManifest(r.ManifestJSON)
	if err != nil {
		return result, err
	}
	var audit AuditResult
	if data != nil {
		audit = UnpackAndAuditPluginArchive(ctx, data)
	}
	if audit.Archive == nil {
		if err = m.deactivatePluginAcrossDrivers(r.ID, &result.dirty); err != nil {
			return result, err
		}
		if !deferCommit {
			if err = commitDrivers(result.dirty); err != nil {
				return result, err
			}
		}
		if data == nil {
			issues.Append(diagnostic("server", "LOAD_THROW", fmt.Sprintf("Plugin archive \"%s\" is missing from file store.", r.ArchiveKey), r.ArchiveKey))
			result.report = BuildLoadFailureReport(r, stored, issues, usage)
			result.evaluation = buildPersistedEvaluation(stored, str(result.report, "serverStatus"), issues, m.table)
		} else {
			ds := audit.Diagnostics.ShallowCopy()
			if ds.Len() == 0 {
				ds.Append(diagnostic("server", "LOAD_THROW", audit.Error))
			}
			result.report = BuildArchiveIncompatibleReport(r, cmp.Or(audit.Manifest, stored), ds, usage)
			result.evaluation = buildArchiveIncompatibleEvaluation(ds)
		}
	} else {
		a := audit.Archive
		if a.Manifest.Has("web") {
			if _, err = m.web.Populate(r.ID, r.SHA256, a.Manifest, a.Entries); err != nil {
				return result, err
			}
		}
		if preflight {
			result, err = m.preflightArchive(ctx, r, a, usage)
			if err == nil {
				result.report = toStandbyReport(r, result.report, &result.partial)
			}
			result.dirty = nil
		} else {
			result, err = m.activateArchive(ctx, r, a, usage, deferCommit)
		}
		if err != nil {
			return result, err
		}
	}
	if !sameStoredEvaluation(r.PluginEvaluation, result.evaluation) {
		_, err = db.Plugins.UpdateEvaluation(ctx, r.ID, r.SHA256, result.evaluation)
	}
	return result, err
}

func (m *PluginManager) applySetup(id, sha string, s *setupSummary, prepared, deferCommit bool) error {
	if !prepared {
		if err := m.deactivatePluginAcrossDrivers(id, &s.dirty); err != nil {
			return err
		}
	} else {
		m.mu.Lock()
		if s.status == "active" {
			m.touchActiveServerPlugin(id, sha)
		} else {
			m.active.Delete(id)
		}
		m.mu.Unlock()
	}
	if deferCommit {
		return nil
	}
	err := commitDrivers(s.dirty)
	if err == nil || !prepared {
		return err
	}
	if rollback := m.deactivateAndCommit(id); rollback != nil {
		return rollback
	}
	s.status, s.partial, s.dirty = "failed", true, nil
	message := fmt.Sprintf("Failed to commit gateway changes for plugin \"%s\": %s", id, err)
	s.diagnostics.Append(diagnostic("server", "CONTRIBUTION_ACTIVATION_FAILED", message, err.Error()))
	return nil
}
