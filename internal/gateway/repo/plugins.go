package repo

import "context"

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
	CreatedAt string
	UpdatedAt string
}

const pluginColumns = "id, name, version, sha256, archive_key, manifest_json, enabled, archive_incompatible, archive_diagnostics_json, server_status, server_diagnostics_json, server_compat_fingerprint, created_at, updated_at"

func readPlugin(scan scanFunc) (*Plugin, error) {
	var plugin Plugin
	var enabled, incompatible int64
	err := scan(&plugin.ID, &plugin.Name, &plugin.Version, &plugin.SHA256, &plugin.ArchiveKey, &plugin.ManifestJSON,
		&enabled, &incompatible, &plugin.ArchiveDiagnosticsJSON, &plugin.ServerStatus, &plugin.ServerDiagnosticsJSON,
		&plugin.ServerCompatFingerprint, &plugin.CreatedAt, &plugin.UpdatedAt)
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
	return queryAll(ctx, s.database, readPlugin, "SELECT "+pluginColumns+" FROM plugins ORDER BY created_at, id")
}

// GetByID returns a plugin or nil.
func (s *PluginStore) GetByID(ctx context.Context, id string) (*Plugin, error) {
	return first(queryAll(ctx, s.database, readPlugin, "SELECT "+pluginColumns+" FROM plugins WHERE id = ?", id))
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
