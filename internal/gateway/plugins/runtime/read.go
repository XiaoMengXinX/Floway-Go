package runtime

import (
	"context"
	"fmt"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func (m *PluginManager) ListReports(ctx context.Context, db Repository) (*jsonx.Array, error) {
	records, err := db.Plugins.List(ctx)
	if err != nil {
		return nil, err
	}
	m.reconcileReportsAgainstRecords(records)
	usage, err := m.storedUsageBatch(ctx, records, db)
	if err != nil {
		return nil, err
	}
	out := jsonx.NewArray()
	for _, r := range records {
		report := m.cachedReport(r)
		if report != nil {
			report = report.ShallowCopy()
			report.Set("createdAt", r.CreatedAt)
			report.Set("updatedAt", r.UpdatedAt)
			report.Set("inUse", usage[r.ID])
		} else {
			report, err = m.buildStoredReport(r, usage[r.ID])
			if err != nil {
				return nil, err
			}
		}
		out.Append(report)
	}
	return out, nil
}

func webLoadable(status string) bool { return status == "compatible" || status == "warning" }
func webRuntimeEntry(report *jsonx.Object, url func(string, string, string) string) *jsonx.Object {
	r := reportMetadata(report)
	manifest := obj(report, "manifest")
	ds := arr(report, "diagnostics")
	status := "incompatible"
	contributions, locales := jsonx.NewObject(), jsonx.NewObject()
	var entry any
	styles := jsonx.NewArray()
	if manifest != nil {
		status = str(report, "webStatus")
		contributions = obj(manifest, "contributions")
		ds = forSide(ds, "web")
		if web, ok := manifest.Object("web"); ok && webLoadable(status) {
			entry = url(r.ID, r.SHA256, str(web, "entry"))
			for _, v := range arr(web, "styles").All() {
				styles.Append(url(r.ID, r.SHA256, v.(string)))
			}
			for locale, v := range obj(web, "locales").All() {
				locales.Set(locale, url(r.ID, r.SHA256, v.(string)))
			}
		}
	}
	return jsonx.NewObject(jsonx.M("id", r.ID), jsonx.M("name", r.Name), jsonx.M("version", r.Version), jsonx.M("sha256", r.SHA256),
		jsonx.M("status", status), jsonx.M("serverStatus", report.Field("serverStatus")), jsonx.M("contributions", contributions),
		jsonx.M("entryUrl", entry), jsonx.M("styleUrls", styles), jsonx.M("localeUrls", locales), jsonx.M("diagnostics", ds))
}

func (m *PluginManager) GetWebRuntimeResponse(ctx context.Context, db Repository, url func(string, string, string) string) (*jsonx.Object, error) {
	records, err := db.Plugins.List(ctx)
	if err != nil {
		return nil, err
	}
	m.reconcileReportsAgainstRecords(records)
	plugins := jsonx.NewArray()
	for _, r := range records {
		if !r.Enabled {
			continue
		}
		report := m.cachedReport(r)
		if report == nil {
			report, err = m.buildStoredReport(r, jsonx.NewArray())
			if err != nil {
				return nil, err
			}
		}
		plugins.Append(webRuntimeEntry(report, url))
	}
	return jsonx.NewObject(jsonx.M("plugins", plugins)), nil
}

type ArchiveDownload struct {
	Bytes    []byte
	Filename string
}

func (m *PluginManager) ReadArchive(ctx context.Context, id string, db Repository, files FileStore) (*ArchiveDownload, error) {
	r, err := db.Plugins.GetByID(ctx, id)
	if err != nil || r == nil {
		return nil, err
	}
	data, err := files.Get(ctx, r.ArchiveKey)
	if err != nil || data == nil {
		return nil, err
	}
	return &ArchiveDownload{data, shared.FormatPluginArchiveFilename(r.ID, r.Version)}, nil
}

func (m *PluginManager) ReadWebAsset(ctx context.Context, id, sha, path string, db Repository, files FileStore) ([]byte, error) {
	if !shared.IsValidPluginArchivePath(path) {
		return nil, nil
	}
	r, err := db.Plugins.GetByID(ctx, id)
	if err != nil || r == nil || !r.Enabled || r.SHA256 != sha || r.ArchiveIncompatible {
		return nil, err
	}
	manifest, _, err := m.storedManifest(r)
	if err != nil || manifest == nil {
		return nil, err
	}
	status, _ := EvaluateWebStatus(true, manifest, m.table)
	if !webLoadable(status) || !slices.Contains(shared.CollectDeclaredWebAssetPaths(manifest), path) {
		return nil, nil
	}
	if data := m.web.Get(id, sha, path); data != nil {
		return data, nil
	}
	data, err := files.Get(ctx, r.ArchiveKey)
	if err != nil || data == nil {
		return nil, err
	}
	entries, err := UnpackPluginArchiveEntries(data)
	if err != nil {
		return nil, fmt.Errorf("Stored plugin \"%s\" archive \"%s\" is corrupt: %w", id, r.ArchiveKey, err)
	}
	assets, err := m.web.Populate(id, sha, manifest, entries)
	if err != nil {
		return nil, err
	}
	return assets.Field(path).([]byte), nil
}

type parsedManifest struct {
	sha      string
	manifest *jsonx.Object
	issues   *jsonx.Array
}

func (m *PluginManager) storedManifest(r *repo.Plugin) (*jsonx.Object, *jsonx.Array, error) {
	m.mu.Lock()
	cached, ok := m.manifests[r.ID]
	m.mu.Unlock()
	if ok && cached.sha == r.SHA256 {
		return cached.manifest, cached.issues, nil
	}
	manifest, issues, err := ParseStoredManifest(r.ManifestJSON)
	if err != nil {
		return nil, nil, err
	}
	m.mu.Lock()
	m.manifests[r.ID] = parsedManifest{r.SHA256, manifest, issues}
	m.mu.Unlock()
	return manifest, issues, nil
}

func (m *PluginManager) buildStoredReport(r *repo.Plugin, usage *jsonx.Array) (*jsonx.Object, error) {
	manifest, issues, err := m.storedManifest(r)
	if err != nil {
		return nil, err
	}
	return storedReport(r, m.table, usage, manifest, issues)
}

func (m *PluginManager) GetEnabledManifest(ctx context.Context, id string, db Repository) (*jsonx.Object, error) {
	r, err := db.Plugins.GetByID(ctx, id)
	if err != nil || r == nil || !r.Enabled || r.ArchiveIncompatible {
		return nil, err
	}
	manifest, _, err := m.storedManifest(r)
	return manifest, err
}

func (m *PluginManager) ListPluginsWithContribution(ctx context.Context, contribution string, db Repository) (*jsonx.Array, error) {
	records, err := db.Plugins.List(ctx)
	if err != nil {
		return nil, err
	}
	m.reconcileReportsAgainstRecords(records)
	out := jsonx.NewArray()
	for _, r := range records {
		if !r.Enabled || r.ArchiveIncompatible {
			continue
		}
		manifest, _, err := m.storedManifest(r)
		if err != nil {
			return nil, err
		}
		if !manifest.Has("server") || !shared.HasDeclaredContribution(obj(manifest, "contributions"), contribution) {
			continue
		}
		report := m.cachedReport(r)
		if report == nil {
			report, err = m.buildStoredReport(r, jsonx.NewArray())
			if err != nil {
				return nil, err
			}
		}
		switch str(report, "serverStatus") {
		case "incompatible", "failed":
			continue
		}
		out.Append(jsonx.NewObject(jsonx.M("id", r.ID), jsonx.M("name", manifest.Field("name"))))
	}
	return out, nil
}
