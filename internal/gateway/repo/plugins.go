package repo

import (
	"context"
	"fmt"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
)

// PluginServerStatus is the outcome of loading the server part of a plugin.
type PluginServerStatus string

const (
	PluginServerActive       PluginServerStatus = "active"
	PluginServerIncompatible PluginServerStatus = "incompatible"
	PluginServerFailed       PluginServerStatus = "failed"
	PluginServerNotProvided  PluginServerStatus = "not-provided"
)

// PluginEvaluation is what loading a plugin has revealed.
type PluginEvaluation struct {
	ArchiveIncompatible     bool
	ArchiveDiagnosticsJSON  *string
	ServerStatus            *PluginServerStatus // nil if not evaluated
	ServerDiagnosticsJSON   *string
	ServerCompatFingerprint *string
}

// Plugin is an installed plugin.
type Plugin struct {
	ID           string
	Name         string
	Version      string
	SHA256       string // of the archive
	ArchiveKey   string // in the file store
	ManifestJSON string
	Enabled      bool
	PluginEvaluation
	CreatedAt         string
	UpdatedAt         string
	storageGeneration string
}

const pluginColumns = "id, name, version, sha256, archive_key, manifest_json, enabled, archive_incompatible, archive_diagnostics_json, server_status, server_diagnostics_json, server_compat_fingerprint, created_at, updated_at"

const pluginReadColumns = pluginColumns + ", COALESCE((SELECT generation FROM plugin_storage_scopes WHERE plugin_id = plugins.id), '')"

func (p *Plugin) StorageGeneration() string { return p.storageGeneration }
func (p *Plugin) StorageScope() PluginStorageScope {
	return PluginStorageScope{p.ID, p.storageGeneration}
}

func readPlugin(scan scanFunc) (*Plugin, error) {
	var plugin Plugin
	var enabled, incompatible int64
	err := scan(&plugin.ID, &plugin.Name, &plugin.Version, &plugin.SHA256, &plugin.ArchiveKey, &plugin.ManifestJSON,
		&enabled, &incompatible, &plugin.ArchiveDiagnosticsJSON, &plugin.ServerStatus, &plugin.ServerDiagnosticsJSON,
		&plugin.ServerCompatFingerprint, &plugin.CreatedAt, &plugin.UpdatedAt, &plugin.storageGeneration)
	plugin.Enabled = enabled == 1
	plugin.ArchiveIncompatible = incompatible == 1
	return &plugin, err
}

func pluginValues(plugin *Plugin) []any {
	return []any{
		plugin.ID, plugin.Name, plugin.Version, plugin.SHA256, plugin.ArchiveKey, plugin.ManifestJSON,
		plugin.Enabled, plugin.ArchiveIncompatible, plugin.ArchiveDiagnosticsJSON, (*string)(plugin.ServerStatus),
		plugin.ServerDiagnosticsJSON, plugin.ServerCompatFingerprint, plugin.CreatedAt, plugin.UpdatedAt,
	}
}

// PluginStore stores plugins, except for their archives.
type PluginStore struct{ *database }

// List returns all plugins, the oldest first.
func (s *PluginStore) List(ctx context.Context) ([]*Plugin, error) {
	return queryAll(ctx, s.database, readPlugin, "SELECT "+pluginReadColumns+" FROM plugins ORDER BY created_at, id")
}

// GetByID returns a plugin or nil.
func (s *PluginStore) GetByID(ctx context.Context, id string) (*Plugin, error) {
	return first(queryAll(ctx, s.database, readPlugin, "SELECT "+pluginReadColumns+" FROM plugins WHERE id = ?", id))
}

// Insert adds a plugin and reports whether its id was free.
func (s *PluginStore) Insert(ctx context.Context, plugin *Plugin) (bool, error) {
	return s.requireHit(ctx, "plugins.insert("+plugin.ID+")", "INSERT INTO plugins ("+pluginColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`, pluginValues(plugin)...)
}

// Update replaces everything but CreatedAt and reports whether the plugin
// exists.
func (s *PluginStore) Update(ctx context.Context, plugin *Plugin) (bool, error) {
	return s.requireHit(ctx, "plugins.update("+plugin.ID+")", updatePluginSQL, append(pluginValues(plugin)[:12], plugin.UpdatedAt)...)
}

const updatePluginSQL = `UPDATE plugins SET name = ?2, version = ?3, sha256 = ?4, archive_key = ?5, manifest_json = ?6,
			enabled = ?7, archive_incompatible = ?8, archive_diagnostics_json = ?9, server_status = ?10,
			server_diagnostics_json = ?11, server_compat_fingerprint = ?12, updated_at = ?13
		WHERE id = ?1`

// UpdateEvaluation stores the evaluation of the archive with the given hash and
// reports whether the plugin still has that archive.
func (s *PluginStore) UpdateEvaluation(ctx context.Context, id, sha256 string, evaluation PluginEvaluation) (bool, error) {
	return s.requireHit(ctx, "plugins.updateEvaluation("+id+")", `UPDATE plugins SET archive_incompatible = ?, archive_diagnostics_json = ?, server_status = ?,
			server_diagnostics_json = ?, server_compat_fingerprint = ?
		WHERE id = ? AND sha256 = ?`,
		evaluation.ArchiveIncompatible, evaluation.ArchiveDiagnosticsJSON, (*string)(evaluation.ServerStatus),
		evaluation.ServerDiagnosticsJSON, evaluation.ServerCompatFingerprint, id, sha256)
}

// SetEnabled reports whether the plugin exists.
func (s *PluginStore) SetEnabled(ctx context.Context, id string, enabled bool, updatedAt string) (bool, error) {
	return s.requireHit(ctx, "plugins.setEnabled("+id+")", "UPDATE plugins SET enabled = ?, updated_at = ? WHERE id = ?", enabled, updatedAt, id)
}

// DeleteByID reports whether the plugin existed.
func (s *PluginStore) DeleteByID(ctx context.Context, id string) (bool, error) {
	return s.requireHit(ctx, "plugins.deleteById("+id+")", "DELETE FROM plugins WHERE id = ?", id)
}

func pluginStorageGeneration(ctx context.Context, q queryer, id string) (string, error) {
	return first(queryAllOn(ctx, q, readColumn[string], "SELECT generation FROM plugin_storage_scopes WHERE plugin_id=?", id))
}
func (s *PluginStore) InsertWithStorageScope(ctx context.Context, p *Plugin) (bool, error) {
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return false, sqldb.AsError(e)
	}
	defer tx.Rollback()
	n, e := executeCount(ctx, tx, statement("INSERT INTO plugins ("+pluginColumns+") VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING", pluginValues(p)...))
	if e != nil || n != 1 {
		return false, e
	}
	g, e := pluginStorageGeneration(ctx, tx, p.ID)
	if e != nil {
		return false, e
	}
	if g == "" {
		return false, fmt.Errorf("missing generation")
	}
	if e = tx.Commit(); e != nil {
		return false, sqldb.AsError(e)
	}
	p.storageGeneration = g
	return true, nil
}
func (s *PluginStore) UpdateWithScheduledJobs(ctx context.Context, expected, p *Plugin, ids []string) (bool, error) {
	if expected == nil || p == nil || expected.ID != p.ID {
		return false, nil
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return false, sqldb.AsError(e)
	}
	defer tx.Rollback()
	args := append(append(pluginValues(p)[:12], p.UpdatedAt), expected.SHA256, expected.CreatedAt, expected.UpdatedAt, expected.Enabled, expected.storageGeneration)
	n, e := executeCount(ctx, tx, statement(updatePluginSQL+" AND sha256=?14 AND created_at=?15 AND updated_at=?16 AND enabled=?17 AND COALESCE((SELECT generation FROM plugin_storage_scopes WHERE plugin_id=plugins.id),'')=?18", args...))
	if e != nil || n != 1 {
		return false, e
	}
	if _, e = execute(ctx, tx, statement(deleteStalePluginJobsSQL, p.ID, jsonArray(ids))); e != nil {
		return false, e
	}
	g, e := pluginStorageGeneration(ctx, tx, p.ID)
	if e != nil {
		return false, e
	}
	if g == "" {
		return false, fmt.Errorf("missing generation")
	}
	if e = tx.Commit(); e != nil {
		return false, sqldb.AsError(e)
	}
	p.storageGeneration = g
	return true, nil
}
func (s *PluginStore) SetEnabledWithStorageScope(ctx context.Context, expected, p *Plugin) (bool, error) {
	if expected == nil || p == nil || expected.ID != p.ID || expected.storageGeneration == "" {
		return false, nil
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return false, sqldb.AsError(e)
	}
	defer tx.Rollback()
	n, e := executeCount(ctx, tx, statement("UPDATE plugins SET enabled=?,updated_at=? WHERE id=? AND sha256=? AND EXISTS(SELECT 1 FROM plugin_storage_scopes WHERE plugin_id=plugins.id AND generation=?)", p.Enabled, p.UpdatedAt, p.ID, expected.SHA256, expected.storageGeneration))
	if e != nil || n != 1 {
		return false, e
	}
	g, e := pluginStorageGeneration(ctx, tx, p.ID)
	if e != nil {
		return false, e
	}
	if g == "" {
		return false, fmt.Errorf("missing generation")
	}
	if e = tx.Commit(); e != nil {
		return false, sqldb.AsError(e)
	}
	p.storageGeneration = g
	return true, nil
}
func (s *PluginStore) UpdateEvaluationForStorageScope(ctx context.Context, p *Plugin, e PluginEvaluation) (bool, error) {
	if p == nil || p.storageGeneration == "" {
		return false, nil
	}
	return s.requireHit(ctx, "plugins.updateEvaluationForStorageScope", "UPDATE plugins SET archive_incompatible=?,archive_diagnostics_json=?,server_status=?,server_diagnostics_json=?,server_compat_fingerprint=? WHERE id=? AND sha256=? AND EXISTS(SELECT 1 FROM plugin_storage_scopes WHERE plugin_id=plugins.id AND generation=?)", e.ArchiveIncompatible, e.ArchiveDiagnosticsJSON, (*string)(e.ServerStatus), e.ServerDiagnosticsJSON, e.ServerCompatFingerprint, p.ID, p.SHA256, p.storageGeneration)
}

// DeleteWithStorageScope removes only the expected incarnation. SQLite's
// lifecycle triggers atomically retire its storage and reject active pins.
func (s *PluginStore) DeleteWithStorageScope(ctx context.Context, p *Plugin) (bool, error) {
	if p == nil || p.storageGeneration == "" {
		return false, nil
	}
	return s.requireHit(ctx, "plugins.deleteById("+p.ID+")", "DELETE FROM plugins WHERE id = ? AND sha256 = ? AND EXISTS (SELECT 1 FROM plugin_storage_scopes WHERE plugin_id = plugins.id AND generation = ?)", p.ID, p.SHA256, p.storageGeneration)
}
