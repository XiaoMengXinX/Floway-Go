package server

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

const (
	StaticAssetCacheControl = "public, max-age=31536000, immutable"
	minCompressBytes        = 1024
	maxCacheableFileBytes   = 5 << 20
)

var (
	staticContentEncodings = []string{"br", "gzip"}
	blockedMetadataFiles   = map[string]bool{"_headers": true, "_redirects": true}
	textPlainFileType      = staticFileType{"text/plain; charset=utf-8", true}
	octetStreamFileType    = staticFileType{"application/octet-stream", false}
	staticFileTypes        = map[string]staticFileType{
		".css":   {"text/css; charset=utf-8", true},
		".html":  {"text/html; charset=utf-8", true},
		".js":    {"text/javascript; charset=utf-8", true},
		".json":  {"application/json; charset=utf-8", true},
		".map":   {"application/json; charset=utf-8", true},
		".svg":   {"image/svg+xml", true},
		".ttf":   {"font/ttf", true},
		".txt":   textPlainFileType,
		".ico":   {"image/x-icon", false},
		".png":   {"image/png", false},
		".webp":  {"image/webp", false},
		".woff":  {"font/woff", false},
		".woff2": {"font/woff2", false},
	}
)

type staticFileType struct {
	contentType  string
	compressible bool
}

func fileTypeFor(path string) staticFileType {
	name := filepath.Base(path)
	if name == "LICENSE" {
		return textPlainFileType
	}
	if ext := filepath.Ext(name); ext != name {
		ext = strings.ToLower(strings.ReplaceAll(ext, "\u0130", "i\u0307"))
		if typ, ok := staticFileTypes[ext]; ok {
			return typ
		}
	}
	return octetStreamFileType
}

func assetEnv(env map[string]string, key string) (string, bool) {
	if env == nil {
		return os.LookupEnv(key)
	}
	v, ok := env[key]
	return v, ok
}

func defaultNodeWebDistDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "../../web/app/dist/client") + string(filepath.Separator)
}

func NodeWebDistDir(env map[string]string) string {
	if dir, ok := assetEnv(env, "FLOWAY_WEB_DIST_DIR"); ok {
		return dir
	}
	return defaultNodeWebDistDir()
}

func resolveAsset(root, name string) (path, rel string, ok bool) {
	path = filepath.Join(root, name)
	rel, err := filepath.Rel(root, path)
	return path, rel, err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func isStaticAssetPath(path string) bool { return strings.HasPrefix(path, "/assets/") }
func isStaticAssetRelativePath(path string) bool {
	return strings.HasPrefix(path, "assets/") || strings.HasPrefix(path, `assets\`)
}
func isBlockedMetadataPath(path string) bool {
	return blockedMetadataFiles[strings.ToLower(strings.ReplaceAll(path, "\u0130", "i\u0307"))]
}

func negotiateStaticEncoding(accept string) string {
	return gwruntime.NegotiateContentEncoding(accept, staticContentEncodings)
}

func etagFor(size int64, modifiedMS float64, encoding string) string {
	if encoding != "" {
		encoding = "-" + encoding
	}
	return fmt.Sprintf(`W/"%x-%x%s"`, size, int64(modifiedMS), encoding)
}

func etagMatches(condition, etag string) bool {
	tag := strings.TrimPrefix(etag, "W/")
	for candidate := range strings.SplitSeq(condition, ",") {
		candidate = jsonx.Trim(candidate)
		if candidate == "*" || strings.TrimPrefix(candidate, "W/") == tag {
			return true
		}
	}
	return false
}

func isNotModified(h http.Header, etag string, modifiedMS float64) bool {
	if tags := h.Values("If-None-Match"); tags != nil {
		return etagMatches(strings.Join(tags, ", "), etag)
	}
	date, ok := shared.ParseDate(strings.Join(h.Values("If-Modified-Since"), ", "))
	return ok && date.Unix() >= int64(math.Floor(modifiedMS/1000))
}

type staticResponse struct {
	status int
	header http.Header
	body   io.ReadCloser
}

func staticText(status int, text string) *staticResponse {
	h := make(http.Header)
	h.Set("Content-Type", "text/plain;charset=UTF-8")
	if status != http.StatusServiceUnavailable {
		h.Set("Cache-Control", "no-store")
	}
	return &staticResponse{status, h, io.NopCloser(strings.NewReader(text))}
}

type nodeFetchHandler struct {
	assetSource
	modified time.Time
	digests  sync.Map
	gateway  http.Handler
	cache    *compressedAssetCache
}

func NewNodeFetchHandler(gateway http.Handler, distDir string) (http.Handler, error) {
	root, err := filepath.Abs(distDir)
	if err != nil {
		return nil, err
	}
	return newStaticHandler(gateway, assetSource{root: root}, time.Time{}), nil
}

func newStaticHandler(gateway http.Handler, source assetSource, modified time.Time) *nodeFetchHandler {
	cache := newCompressedAssetCache(source.readFile)
	cache.brotli = loadStaticBrotli(os.Getenv("FLOWAY_WEB_BROTLI_DIR"), webManifestSHA256)
	return &nodeFetchHandler{assetSource: source, modified: modified, gateway: gateway, cache: cache}
}

func (h *nodeFetchHandler) embeddedETag(path, encoding string) (string, error) {
	digest, ok := h.digests.Load(path)
	if !ok {
		f, err := h.open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		hash := sha256.New()
		if _, err = io.Copy(hash, f); err != nil {
			return "", err
		}
		digest = fmt.Sprintf("%x", hash.Sum(nil))
		h.digests.Store(path, digest)
	}
	if encoding != "" {
		encoding = "-" + encoding
	}
	return `W/"` + digest.(string) + encoding + `"`, nil
}

func (h *nodeFetchHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	res, err := h.fetch(r)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if res == nil {
		h.gateway.ServeHTTP(w, r)
		return
	}
	for name, values := range res.header {
		w.Header()[name] = values
	}
	w.WriteHeader(res.status)
	if res.body != nil {
		defer res.body.Close()
		if _, err = io.Copy(w, res.body); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}

// The request target preserves invalid escapes and encoded slashes.
func (h *nodeFetchHandler) fetch(r *http.Request) (*staticResponse, error) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return nil, nil
	}
	target := r.RequestURI
	if target == "" {
		target = r.URL.RequestURI()
	}
	if strings.HasPrefix(target, "/") {
		target = "http://localhost" + target
	}
	u, err := weburl.Parse(target)
	if err != nil {
		return nil, err
	}
	if contracts.IsGatewayPath(u.Pathname()) {
		return nil, nil
	}
	path, err := url.PathUnescape(u.Pathname())
	if err != nil || !utf8.ValidString(path) {
		return staticText(400, "Malformed URL path"), nil
	}
	requested, relative, ok := resolveAsset(h.root, "."+path)
	if !ok || isBlockedMetadataPath(relative) {
		return staticText(404, "Not found"), nil
	}
	immutable := isStaticAssetRelativePath(relative)
	res, err := h.responseFromFile(requested, r, immutable)
	if err != nil || res != nil {
		return res, err
	}
	if immutable || isStaticAssetPath(path) {
		return staticText(404, "Not found"), nil
	}
	res, err = h.responseFromFile(filepath.Join(h.root, "index.html"), r, false)
	if err != nil || res != nil {
		return res, err
	}
	return staticText(503, "Dashboard assets are unavailable; run pnpm run build:web before starting the Node target."), nil
}

func (h *nodeFetchHandler) responseFromFile(path string, r *http.Request, immutable bool) (*staticResponse, error) {
	info, err := h.stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fileError(err)
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	size := info.Size()
	mtime := info.ModTime()
	if h.embedded != nil {
		mtime = h.modified
	}
	ms := float64(mtime.Unix())*1000 + float64(mtime.Nanosecond())/1e6
	typ := fileTypeFor(path)
	headers := make(http.Header)
	encoding := ""
	if typ.compressible && size >= minCompressBytes {
		headers.Set("Vary", "Accept-Encoding")
		encoding = negotiateStaticEncoding(strings.Join(r.Header.Values("Accept-Encoding"), ", "))
		if encoding != "" {
			headers.Set("Content-Encoding", encoding)
		}
	}
	headers.Set("Content-Type", typ.contentType)
	control := "no-cache"
	if immutable {
		control = StaticAssetCacheControl
	}
	headers.Set("Cache-Control", control)
	var etag string
	if h.embedded != nil {
		etag, err = h.embeddedETag(path, encoding)
		if err != nil {
			return nil, err
		}
	} else {
		etag = etagFor(size, ms, encoding)
	}
	headers.Set("ETag", etag)
	headers.Set("Last-Modified", time.UnixMilli(int64(ms)).UTC().Format(http.TimeFormat))
	if isNotModified(r.Header, etag, ms) {
		return &staticResponse{304, headers, nil}, nil
	}
	res := &staticResponse{status: 200, header: headers}
	head := r.Method == http.MethodHead
	switch {
	case encoding == "":
		headers.Set("Content-Length", strconv.FormatInt(size, 10))
		if !head {
			res.body = &lazyFileReader{assetSource: h.assetSource, path: path}
		}
	case size <= maxCacheableFileBytes:
		key := strings.Join([]string{path, jsonx.Float(ms).String(), strconv.FormatInt(size, 10), encoding}, "\x00")
		var data []byte
		data, err = h.cache.getOrCompress(key, path, encoding)
		headers.Set("Content-Length", strconv.Itoa(len(data)))
		if !head {
			res.body = io.NopCloser(bytes.NewReader(data))
		}
	case !head:
		res.body, err = h.compressedStream(r.Context(), path, size, encoding)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fileError(err)
	}
	return res, nil
}
