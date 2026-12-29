package cpplugins

import (
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/unicode"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

func contentTypeForAssetPath(path string) string {
	if i := strings.LastIndexByte(path, '.'); i >= 0 {
		switch strings.ToLower(path[i+1:]) {
		case "mjs", "js":
			return "text/javascript; charset=utf-8"
		case "css":
			return "text/css; charset=utf-8"
		case "json":
			return "application/json; charset=utf-8"
		case "svg":
			return "image/svg+xml"
		case "png":
			return "image/png"
		case "webp":
			return "image/webp"
		case "woff2":
			return "font/woff2"
		}
	}
	return "application/octet-stream"
}

var componentEscapes = strings.NewReplacer("+", "%20", "%21", "!", "%27", "'", "%28", "(", "%29", ")", "%2A", "*")

func component(s string) string { return componentEscapes.Replace(url.QueryEscape(s)) }

func buildPluginWebAssetURL(id, sha, path string) string {
	parts := strings.Split(path, "/")
	for i, part := range parts {
		parts[i] = component(part)
	}
	return PluginsAPIBasePath + "/" + component(id) + "/" + component(sha) + "/assets/" + strings.Join(parts, "/")
}

func parsePluginWebAssetPath(full, id, sha string) (string, bool) {
	suffix, ok := strings.CutPrefix(full, buildPluginWebAssetURL(id, sha, ""))
	if !ok {
		return "", false
	}
	parts := strings.Split(suffix, "/")
	for i, part := range parts {
		value, err := url.PathUnescape(part)
		if err != nil || value == "" || !utf8.ValidString(value) || strings.Contains(value, "/") {
			return "", false
		}
		parts[i] = value
	}
	return strings.Join(parts, "/"), true
}

func (d Deps) webRuntime(w http.ResponseWriter, r *http.Request) error {
	out, err := d.PluginManager.GetWebRuntimeResponse(r.Context(), plugins.FromRepo(d.Repo), buildPluginWebAssetURL)
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, out)
}

func (d Deps) webAsset(w http.ResponseWriter, r *http.Request) error {
	id, sha := r.PathValue("id"), r.PathValue("sha256")
	raw := r.URL.RawPath
	if raw == "" {
		raw = r.URL.EscapedPath()
	}
	path, ok := parsePluginWebAssetPath(raw, id, sha)
	if !ok {
		return gwruntime.WriteError(w, r, 404, "Plugin asset not found")
	}
	b, err := d.Resolvers.GatewayRuntimeBindingsFromContext(r)
	if err != nil {
		return err
	}
	data, err := d.PluginManager.ReadWebAsset(r.Context(), id, sha, path, plugins.FromRepo(d.Repo), b.FileStore)
	if err != nil {
		return err
	}
	if data == nil {
		return gwruntime.WriteError(w, r, 404, "Plugin asset not found")
	}
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	return writeAsset(w, data, contentTypeForAssetPath(path))
}

func download(w http.ResponseWriter, data []byte, filename, mime, cache string) error {
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Cache-Control", cache)
	return writeAsset(w, data, mime)
}

func writeAsset(w http.ResponseWriter, data []byte, mime string) error {
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, err := w.Write(data)
	return err
}

func etagMatches(header, etag string) bool {
	etag = strings.TrimPrefix(etag, "W/")
	for item := range strings.SplitSeq(header, ",") {
		token := j.Trim(item)
		if token == "*" || strings.TrimPrefix(token, "W/") == etag {
			return true
		}
	}
	return false
}

func (d Deps) createPluginSDKRoutes(m *routing.Mux) {
	const base = PluginsAPIBasePath + "/sdk/"
	m.Public("GET", base+"meta.json", d.sdkFile("meta.json", "Plugin SDK is not available in this deployment."))
	m.Public("GET", base+"skill.md", d.sdkFile("skill.md", "Plugin SDK skill guide is not available in this deployment."))
	m.Public("GET", base+"tarballs/:filename", d.tarball)
}

func (d Deps) readSDK(r *http.Request, path string) ([]byte, error) {
	b, err := d.Resolvers.GatewayRuntimeBindingsFromContext(r)
	if err != nil {
		return nil, err
	}
	if b.PluginSDKAssets == nil {
		return nil, nil
	}
	return b.PluginSDKAssets.ReadAsset(r.Context(), path)
}

func (d Deps) sdkFile(path, missing string) gwruntime.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		data, err := d.readSDK(r, path)
		if err != nil {
			return err
		}
		if data == nil {
			return gwruntime.WriteError(w, r, 404, missing)
		}
		var meta *j.Object
		if path == "meta.json" {
			text, err := unicode.UTF8.NewDecoder().String(string(data))
			if err != nil {
				return err
			}
			raw, err := j.Parse(strings.TrimPrefix(text, "\uFEFF"))
			if err != nil {
				return err
			}
			meta, err = shared.ParsePluginSDKMeta(raw)
			if err != nil {
				return err
			}
		}
		etag := `"` + platform.SHA256Hex(data) + `"`
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if etagMatches(strings.Join(r.Header.Values("If-None-Match"), ","), etag) {
			w.WriteHeader(304)
			return nil
		}
		if meta != nil {
			return gwruntime.WriteJSON(w, r, 200, meta)
		}
		return writeAsset(w, data, "text/markdown; charset=utf-8")
	}
}

func (d Deps) tarball(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("filename")
	if !shared.IsValidPluginSDKTarballFilename(name) {
		return gwruntime.WriteError(w, r, 400, "Invalid plugin SDK tarball filename.")
	}
	data, err := d.readSDK(r, "tarballs/"+name)
	if err != nil {
		return err
	}
	if data == nil {
		return gwruntime.WriteError(w, r, 404, "Plugin SDK tarball not found.")
	}
	return download(w, data, name, "application/gzip", "public, max-age=31536000, immutable")
}
