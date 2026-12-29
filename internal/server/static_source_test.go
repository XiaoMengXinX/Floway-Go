package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"testing/fstest"
	"time"
)

func requestAsset(t *testing.T, h http.Handler, method, path, encoding, tag string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	if encoding != "" {
		r.Header.Set("Accept-Encoding", encoding)
	}
	if tag != "" {
		r.Header.Set("If-None-Match", tag)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestEmbeddedWebResponses(t *testing.T) {
	stamp := time.Unix(1700000000, 0).UTC()
	handler := func(data []byte) http.Handler {
		files := fstest.MapFS{
			"index.html":    {Data: []byte("dashboard")},
			"assets/app.js": {Data: data},
			"_headers":      {Data: []byte("private")},
		}
		return newStaticHandler(nil, assetSource{".", files}, stamp)
	}
	raw := bytes.Repeat([]byte("a"), minCompressBytes)
	h := handler(raw)
	const path = "/assets/app.js"
	plain := requestAsset(t, h, "GET", path, "", "")
	tag := plain.Header().Get("ETag")
	if tag == "" || !bytes.Equal(plain.Body.Bytes(), raw) || plain.Header().Get("Last-Modified") != stamp.Format(http.TimeFormat) || plain.Header().Get("Cache-Control") != StaticAssetCacheControl {
		t.Fatalf("plain response: %v", plain.Header())
	}
	changed := requestAsset(t, handler(bytes.Repeat([]byte("b"), len(raw))), "GET", path, "", tag)
	if changed.Code != 200 || changed.Header().Get("ETag") == tag {
		t.Fatal("same-size replacement reused ETag")
	}
	for _, enc := range []string{"gzip", "br"} {
		get := requestAsset(t, h, "GET", path, enc, tag)
		encodedTag := get.Header().Get("ETag")
		if get.Code != 200 || encodedTag == "" || encodedTag == tag || get.Header().Get("Content-Encoding") != enc || !bytes.Equal(decodedStaticBody(t, enc, get.Body.Bytes()), raw) {
			t.Fatalf("%s GET: %v", enc, get.Header())
		}
		head := requestAsset(t, h, "HEAD", path, enc, "")
		if head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(get.Body.Len()) || head.Header().Get("ETag") != encodedTag {
			t.Fatalf("%s HEAD: %v", enc, head.Header())
		}
		cached := requestAsset(t, h, "GET", path, enc, encodedTag)
		if cached.Code != 304 || cached.Body.Len() != 0 {
			t.Fatalf("%s conditional GET: %d", enc, cached.Code)
		}
	}
	for _, target := range []string{"/_headers", "/assets/missing.js", "/..%2findex.html"} {
		if got := requestAsset(t, h, "GET", target, "", ""); got.Code != 404 {
			t.Errorf("%s: %d", target, got.Code)
		}
	}
	if got := requestAsset(t, h, "GET", "/dashboard/settings", "", ""); got.Body.String() != "dashboard" {
		t.Errorf("SPA: %d %q", got.Code, got.Body.String())
	}
}

func TestEmbeddedWebStream(t *testing.T) {
	raw := make([]byte, maxCacheableFileBytes+1)
	files := fstest.MapFS{"large.js": {Data: raw}}
	h := newStaticHandler(nil, assetSource{".", files}, time.Unix(1700000000, 0))
	got := requestAsset(t, h, "GET", "/large.js", "gzip", "")
	if got.Header().Get("Content-Encoding") != "gzip" || !bytes.Equal(decodedStaticBody(t, "gzip", got.Body.Bytes()), raw) {
		t.Fatal("invalid streamed response")
	}
}
