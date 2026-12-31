package runtime

import (
	"errors"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func str(o *jsonx.Object, key string) string        { s, _ := o.String(key); return s }
func obj(o *jsonx.Object, key string) *jsonx.Object { v, _ := o.Object(key); return v }
func arr(o *jsonx.Object, key string) *jsonx.Array  { v, _ := o.Array(key); return v }
func nullable(o *jsonx.Object) any {
	if o == nil {
		return nil
	}
	return o
}

func ParseStoredManifest(text string) (manifest *jsonx.Object, diagnostics *jsonx.Array, err error) {
	raw, err := zodx.ParseJSON(text)
	if err != nil {
		return nil, nil, err
	}
	var message string
	if v, ok := shared.ReadUnsupportedManifestSchemaVersion(raw).(string); ok {
		message = fmt.Sprintf("Stored plugin targets manifest schemaVersion %s, but host requires schemaVersion %d.", v, shared.PluginManifestSchemaVersion)
	} else {
		m, err := shared.ParsePluginManifest(raw)
		if err == nil {
			return m, jsonx.NewArray(), nil
		}
		message = "Stored plugin manifest is incompatible with host schema: " + err.(*zodx.Error).FirstMessage()
	}
	return nil, jsonx.NewArray(diagnostic("server", "UNSUPPORTED_MANIFEST_SCHEMA", message)), nil
}

func isDiagnosticItem(v any) bool {
	o, ok := v.(*jsonx.Object)
	if !ok {
		return false
	}
	side, severity := str(o, "side"), str(o, "severity")
	if side != "server" && side != "web" || severity != "error" && severity != "warning" {
		return false
	}
	for _, k := range []string{"code", "message", "packageName", "symbolName", "detail"} {
		if _, ok := o.String(k); !ok && (k == "code" || k == "message" || o.Field(k) != jsonx.Undefined) {
			return false
		}
	}
	return true
}

func ParsePersistedDiagnostics(text *string) (*jsonx.Array, error) {
	if text == nil {
		return jsonx.NewArray(), nil
	}
	raw, err := zodx.ParseJSON(*text)
	if err != nil {
		return nil, err
	}
	a, ok := raw.(*jsonx.Array)
	for _, v := range a.All() {
		if !isDiagnosticItem(v) {
			ok = false
			break
		}
	}
	if !ok {
		return nil, errors.New("Stored plugin diagnostics JSON must be an array of valid PluginDiagnosticItem entries.")
	}
	return a, nil
}

func forSide(ds *jsonx.Array, side string) *jsonx.Array {
	out := jsonx.NewArray()
	for _, v := range ds.All() {
		if v.(*jsonx.Object).Field("side") == side {
			out.Append(v)
		}
	}
	return out
}

func hasSeverity(ds *jsonx.Array, severity string) bool {
	for _, v := range ds.All() {
		if v.(*jsonx.Object).Field("severity") == severity {
			return true
		}
	}
	return false
}

func EvaluateWebStatus(enabled bool, manifest, table *jsonx.Object) (string, *jsonx.Array) {
	if !manifest.Has("web") {
		return "not-provided", jsonx.NewArray()
	}
	ds := shared.EvaluateHostCompatSide("web", manifest, table)
	switch {
	case !enabled:
		return "disabled", ds
	case hasSeverity(ds, "error"):
		return "incompatible", ds
	case hasSeverity(ds, "warning"):
		return "warning", ds
	default:
		return "compatible", ds
	}
}

func reconcileStoredServerStatus(r *repo.Plugin, m, table *jsonx.Object) (string, *jsonx.Array, error) {
	if !m.Has("server") {
		return "not-provided", jsonx.NewArray(), nil
	}
	ds := shared.EvaluateHostCompatSide("server", m, table)
	switch {
	case !r.Enabled:
		return "disabled", ds, nil
	case hasSeverity(ds, "error"):
		return "incompatible", ds, nil
	case r.ServerStatus != nil && r.ServerCompatFingerprint != nil && *r.ServerCompatFingerprint == shared.ComputeServerCompatFingerprint(m, table):
		stored, err := ParsePersistedDiagnostics(r.ServerDiagnosticsJSON)
		if err != nil {
			return "", nil, err
		}
		return string(*r.ServerStatus), shared.MergePluginDiagnostics(ds, forSide(stored, "server")), nil
	default:
		return "standby", ds, nil
	}
}

type ReportFields struct {
	Manifest                *jsonx.Object
	ServerStatus, WebStatus string
	InUse, Diagnostics      *jsonx.Array
	HasPartialErrors        *bool
}

func BuildReport(meta *repo.Plugin, f ReportFields) *jsonx.Object {
	partial := false
	if f.HasPartialErrors != nil {
		partial = *f.HasPartialErrors
	} else if f.ServerStatus == "active" || f.ServerStatus == "standby" {
		partial = hasSeverity(forSide(f.Diagnostics, "server"), "error")
	}
	status := shared.ComputePluginOverallStatus(meta.Enabled, f.ServerStatus, f.WebStatus, partial)
	return jsonx.NewObject(
		jsonx.M("id", meta.ID), jsonx.M("name", meta.Name), jsonx.M("version", meta.Version), jsonx.M("sha256", meta.SHA256),
		jsonx.M("enabled", meta.Enabled), jsonx.M("createdAt", meta.CreatedAt), jsonx.M("updatedAt", meta.UpdatedAt),
		jsonx.M("manifest", nullable(f.Manifest)), jsonx.M("serverStatus", f.ServerStatus), jsonx.M("webStatus", f.WebStatus),
		jsonx.M("status", status), jsonx.M("inUse", f.InUse), jsonx.M("diagnostics", f.Diagnostics))
}

func failureReport(meta *repo.Plugin, m *jsonx.Object, ds, inUse *jsonx.Array, server, web string) *jsonx.Object {
	if m != nil && !m.Has("server") {
		server = "not-provided"
	}
	if !m.Has("web") {
		web = "not-provided"
	}
	return BuildReport(meta, ReportFields{m, server, web, inUse, ds, nil})
}

func BuildArchiveIncompatibleReport(meta *repo.Plugin, m *jsonx.Object, ds, inUse *jsonx.Array) *jsonx.Object {
	status := "incompatible"
	if !meta.Enabled {
		status = "disabled"
	}
	return failureReport(meta, m, ds, inUse, status, status)
}

func BuildLoadFailureReport(meta *repo.Plugin, m *jsonx.Object, ds, inUse *jsonx.Array) *jsonx.Object {
	return failureReport(meta, m, ds, inUse, "failed", "incompatible")
}

func BuildStoredReport(r *repo.Plugin, table *jsonx.Object, inUse *jsonx.Array) (*jsonx.Object, error) {
	m, issues, err := ParseStoredManifest(r.ManifestJSON)
	if err != nil {
		return nil, err
	}
	return storedReport(r, table, inUse, m, issues)
}

func storedReport(r *repo.Plugin, table *jsonx.Object, inUse *jsonx.Array, m *jsonx.Object, issues *jsonx.Array) (*jsonx.Object, error) {
	if m == nil || r.ArchiveIncompatible {
		ds, err := ParsePersistedDiagnostics(r.ArchiveDiagnosticsJSON)
		if err != nil {
			return nil, err
		}
		if m == nil {
			if ds.Len() == 0 {
				ds = issues
			}
		} else {
			live := jsonx.NewArray()
			for _, side := range []string{"web", "server"} {
				if m.Has(side) {
					live.Append(shared.EvaluateHostCompatSide(side, m, table).Items()...)
				}
			}
			ds = shared.MergePluginDiagnostics(live, ds)
		}
		return BuildArchiveIncompatibleReport(r, m, ds, inUse), nil
	}
	web, ds := EvaluateWebStatus(r.Enabled, m, table)
	server, serverDs, err := reconcileStoredServerStatus(r, m, table)
	if err != nil {
		return nil, err
	}
	ds.Append(serverDs.Items()...)
	return BuildReport(r, ReportFields{m, server, web, inUse, ds, nil}), nil
}
