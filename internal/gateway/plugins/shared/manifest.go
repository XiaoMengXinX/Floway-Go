package shared

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const (
	PluginArchiveExtension      = ".flwplg"
	PluginManifestSchemaVersion = 1
	HostContractEpoch           = 1
)

var (
	controlCharPattern        = regexp.MustCompile("[\x00-\x1f\x7f]")
	unsafeVersionChars        = regexp.MustCompile("[^a-zA-Z0-9._-]+")
	PluginIDPattern           = regexp.MustCompile("^[a-z0-9][a-z0-9._-]{0,63}$")
	contributionIDPattern     = regexp.MustCompile("^[a-z0-9][a-z0-9-]*$")
	sdkTarballFilenamePattern = regexp.MustCompile("^floway-plugin-sdk-[a-z0-9-]+-[0-9a-f]{8}\\.tgz$")
	unsafeSDKAssetPathChars   = regexp.MustCompile("[%?#]")
)

func IsValidPluginArchivePath(path string) bool {
	if strings.Contains(path, "\\") || controlCharPattern.MatchString(path) {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func FormatPluginArchiveFilename(id, version string) string {
	return id + "-" + unsafeVersionChars.ReplaceAllString(version, "_") + PluginArchiveExtension
}

func IsValidPluginSDKTarballFilename(name string) bool {
	return sdkTarballFilenamePattern.MatchString(name)
}

func IsValidPluginSDKAssetPath(path string) bool {
	return IsValidPluginArchivePath(path) && !unsafeSDKAssetPathChars.MatchString(path)
}

func hasUniqueKeys(items *jsonx.Array, keyOf func(*jsonx.Object) string) bool {
	seen := map[string]bool{}
	for _, v := range items.All() {
		k := keyOf(v.(*jsonx.Object))
		if seen[k] {
			return false
		}
		seen[k] = true
	}
	return true
}

var (
	PluginArchivePathSchema = zodx.String().Min(1, "Archive path must be non-empty").Refine(func(v any) bool { return IsValidPluginArchivePath(v.(string)) },
		"Archive path must be a relative POSIX path without \"..\", leading \"/\", backslashes, or control characters")
	nonEmpty                         = zodx.String().Min(1)
	positiveInt                      = zodx.Number().Int().Positive()
	PluginUpstreamContributionSchema = zodx.StrictObject(
		zodx.F("kind", zodx.String().Regex(contributionIDPattern, "Upstream kind must be a lowercase slug")),
		zodx.F("displayName", nonEmpty))
	contributionsSchema = zodx.StrictObject(zodx.F("upstreams", zodx.Array(PluginUpstreamContributionSchema).ExactOptional())).Refine(func(v any) bool {
		a, _ := v.(*jsonx.Object).Array("upstreams")
		return hasUniqueKeys(a, func(item *jsonx.Object) string { return item.Field("kind").(string) })
	}, "contributions.upstreams contains duplicate upstream kinds")
	packageSymbolHashesSchema = zodx.Record(nonEmpty, zodx.Record(nonEmpty, nonEmpty))
	hostCompatSchema          = zodx.StrictObject(zodx.F("hostContractEpoch", positiveInt), zodx.F("server", packageSymbolHashesSchema.ExactOptional()), zodx.F("web", packageSymbolHashesSchema.ExactOptional()))
	serverEntrySchema         = zodx.StrictObject(zodx.F("entry", PluginArchivePathSchema))
	webEntrySchema            = zodx.StrictObject(zodx.F("entry", PluginArchivePathSchema), zodx.F("styles", zodx.Array(PluginArchivePathSchema).ExactOptional()), zodx.F("locales", zodx.Record(nonEmpty, PluginArchivePathSchema).ExactOptional()))
	PluginMetadataFields      = []zodx.Field{
		zodx.F("id", zodx.String().Regex(PluginIDPattern, "Plugin id must match /"+PluginIDPattern.String()+"/")),
		zodx.F("name", nonEmpty), zodx.F("version", nonEmpty),
		zodx.F("description", zodx.String().ExactOptional()), zodx.F("author", zodx.String().ExactOptional()),
		zodx.F("homepage", zodx.WebURL().ExactOptional()), zodx.F("contributions", contributionsSchema),
	}
	PluginManifestSchema = zodx.StrictObject(slices.Concat(
		[]zodx.Field{zodx.F("schemaVersion", zodx.Literal(jsonx.Int(PluginManifestSchemaVersion)))},
		PluginMetadataFields,
		[]zodx.Field{zodx.F("hostCompat", hostCompatSchema), zodx.F("server", serverEntrySchema.ExactOptional()), zodx.F("web", webEntrySchema.ExactOptional())},
	)...).Refine(func(v any) bool {
		m := v.(*jsonx.Object)
		return m.Has("server") || m.Has("web")
	}, "Plugin manifest must declare at least one of server or web entry").Refine(func(v any) bool {
		m := v.(*jsonx.Object)
		s, ok := m.Object("server")
		return !ok || !slices.Contains(CollectDeclaredWebAssetPaths(m), s.Field("entry").(string))
	}, "Server entry path must not overlap with declared web assets")
	sdkMetaSchema = zodx.StrictObject(zodx.F("version", nonEmpty), zodx.F("commit", nonEmpty),
		zodx.F("sha256", zodx.String().Regex(regexp.MustCompile("^[0-9a-f]{64}$"), "SDK sha256 must be a 64-char lowercase hex digest")),
		zodx.F("filename", zodx.String().Regex(sdkTarballFilenamePattern, "SDK filename must match floway-plugin-sdk-<commit>-<sha8>.tgz")),
		zodx.F("hostContractEpoch", positiveInt), zodx.F("generatedAt", nonEmpty), zodx.F("sizeBytes", positiveInt))
)

func CollectDeclaredWebAssetPaths(m *jsonx.Object) []string {
	web, ok := m.Object("web")
	if !ok {
		return []string{}
	}
	seen := map[string]bool{}
	var paths []string
	add := func(v any) {
		path := v.(string)
		if !seen[path] {
			paths = append(paths, path)
			seen[path] = true
		}
	}
	add(web.Field("entry"))
	styles, _ := web.Array("styles")
	for _, s := range styles.All() {
		add(s)
	}
	locales, _ := web.Object("locales")
	for _, s := range locales.All() {
		add(s)
	}
	return paths
}

func parseObject(schema zodx.Schema, raw any) (*jsonx.Object, error) {
	v, err := zodx.Parse(context.Background(), schema, raw)
	if err != nil {
		return nil, err
	}
	return v.(*jsonx.Object), nil
}

func ParsePluginManifest(raw any) (*jsonx.Object, error) {
	return parseObject(PluginManifestSchema, raw)
}

func ParsePluginSDKMeta(raw any) (*jsonx.Object, error) { return parseObject(sdkMetaSchema, raw) }

func ReadUnsupportedManifestSchemaVersion(raw any) any {
	obj, _ := raw.(*jsonx.Object)
	v, ok := obj.Get("schemaVersion")
	if !ok || v == jsonx.Int(PluginManifestSchemaVersion) {
		return nil
	}
	if v == jsonx.Undefined {
		return v
	}
	encoded, err := jsonx.Encode(v)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}
