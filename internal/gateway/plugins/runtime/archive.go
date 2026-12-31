package runtime

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type Archive struct {
	SHA256            string
	Manifest, Entries *jsonx.Object
	ServerSource      *string
}

type AuditResult struct {
	Archive             *Archive
	Kind, Error, SHA256 string
	Manifest, Identity  *jsonx.Object
	ManifestJSON        string
	Diagnostics         *jsonx.Array
}

func decodeUTF8(bytes []byte, label string) (string, error) {
	s, err := jsonx.DecodeUTF8(bytes)
	if err != nil {
		return "", fmt.Errorf("Archive entry \"%s\" is not valid UTF-8: %w", label, err)
	}
	return strings.TrimPrefix(s, "\ufeff"), nil
}

func extractRawIdentity(raw any) *jsonx.Object {
	o, _ := raw.(*jsonx.Object)
	id, version := str(o, "id"), str(o, "version")
	name, err := shared.ParsePluginLocalizedText(o.Field("name"))
	if !shared.PluginIDPattern.MatchString(id) || err != nil || version == "" {
		return nil
	}
	return archiveIdentity(id, name, version)
}

func archiveIdentity(id string, name any, version string) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("id", id), jsonx.M("name", shared.ResolvePluginLocalizedText(name, "en")), jsonx.M("version", version))
}

func stringify(value any) string {
	b, err := jsonx.Encode(value)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func UnpackAndAuditPluginArchive(ctx context.Context, data []byte) AuditResult {
	result := AuditResult{SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	reject := func(message string) AuditResult {
		result.Kind = "rejected"
		result.Error = message
		result.Diagnostics = jsonx.NewArray()
		return result
	}
	entries, err := UnpackPluginArchiveEntries(data)
	if err != nil {
		return reject(err.Error())
	}
	file, ok := entries.Get("manifest.json")
	if !ok {
		return reject("Plugin archive is missing \"manifest.json\"")
	}
	text, err := decodeUTF8(file.([]byte), "manifest.json")
	if err != nil {
		return reject(err.Error())
	}
	raw, err := zodx.ParseJSON(text)
	if err != nil {
		return reject("Plugin manifest.json is not valid JSON: " + err.Error())
	}
	if version, unsupported := shared.ReadUnsupportedManifestSchemaVersion(raw).(string); unsupported {
		result.Kind = "rejected"
		result.Error = fmt.Sprintf("Unsupported plugin manifest schemaVersion %s; host requires schemaVersion %d.", version, shared.PluginManifestSchemaVersion)
		result.Diagnostics = jsonx.NewArray(diagnostic("server", "UNSUPPORTED_MANIFEST_SCHEMA", result.Error, "schemaVersion="+version))
		if result.Identity = extractRawIdentity(raw); result.Identity != nil {
			result.Kind = "incompatible"
			result.ManifestJSON = text
		}
		return result
	}
	manifest, err := shared.ParsePluginManifest(raw)
	if err != nil {
		return reject("Invalid plugin manifest.json: " + err.(*zodx.Error).FirstMessage())
	}
	result.Manifest = manifest
	var paths []string
	if server, ok := manifest.Object("server"); ok {
		paths = append(paths, str(server, "entry"))
	}
	for _, path := range append(paths, shared.CollectDeclaredWebAssetPaths(manifest)...) {
		if !entries.Has(path) {
			return reject(fmt.Sprintf("Plugin archive is missing declared file \"%s\"", path))
		}
	}
	ds := jsonx.NewArray()
	var serverSource *string
	for _, side := range []string{"server", "web"} {
		entry, ok := manifest.Object(side)
		if !ok {
			continue
		}
		path := str(entry, "entry")
		source, err := decodeUTF8(entries.Field(path).([]byte), path)
		if err != nil {
			return reject(err.Error())
		}
		if side == "server" {
			serverSource = &source
		}
		ds.Append(AuditEntryModuleSource(side, path, source).Items()...)
	}
	for locale, file := range obj(obj(manifest, "web"), "locales").All() {
		path := file.(string)
		source, err := decodeUTF8(entries.Field(path).([]byte), path)
		if err != nil {
			return reject(err.Error())
		}
		value, err := zodx.ParseJSON(source)
		var message string
		if err != nil {
			message = fmt.Sprintf("Invalid JSON in web locale \"%s\" file \"%s\": %s", locale, path, err)
		} else if !jsonx.IsObject(value) {
			message = fmt.Sprintf("Declared web locale \"%s\" file \"%s\" must contain a JSON object.", locale, path)
		} else {
			continue
		}
		ds.Append(diagnostic("web", "LOAD_THROW", message, path))
	}
	result.Identity = archiveIdentity(str(manifest, "id"), manifest.Field("name"), str(manifest, "version"))
	result.ManifestJSON = stringify(manifest)
	if ds.Len() > 0 {
		result.Kind = "incompatible"
		result.Error = str(ds.At(0).(*jsonx.Object), "message")
		result.Diagnostics = ds
	} else {
		result.Archive = &Archive{result.SHA256, manifest.ShallowCopy(), entries, serverSource}
	}
	return result
}
