package server

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andybalholm/brotli"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func writeStaticAsset(t testing.TB, path string, data []byte, ms int64) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	stamp := time.UnixMilli(ms)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
}

func staticWebFixture(t *testing.T, root string) map[string][]byte {
	raw, err := os.ReadFile("testdata/vectors/staticWebFiles.json")
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := j.Parse(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	decoder := testvec.Decoder{}
	decoded, err := decoder.Decode(fixture)
	if err != nil {
		t.Fatal(err)
	}
	obj := decoded.(*j.Object)
	ms, _ := j.ReadSafeInteger(obj.Field("mtimeMs"))
	dirs, _ := obj.Array("directories")
	for _, v := range dirs.All() {
		if err := os.MkdirAll(filepath.Join(root, v.(string)), 0755); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := obj.Object("files")
	contents := map[string][]byte{}
	for name, value := range files.All() {
		switch v := value.(type) {
		case string:
			contents[name] = []byte(v)
		case []byte:
			contents[name] = v
		default:
			t.Fatalf("%s: invalid type %T", name, v)
		}
		writeStaticAsset(t, filepath.Join(root, name), contents[name], ms)
	}
	return contents
}

func decodedStaticBody(t testing.TB, encoding string, raw []byte) []byte {
	t.Helper()
	if len(raw) == 0 {
		return []byte{}
	}
	var reader io.Reader = bytes.NewReader(raw)
	switch encoding {
	case "br":
		reader = brotli.NewReader(reader)
	case "gzip":
		gz, err := gzip.NewReader(reader)
		if err != nil {
			t.Fatal(err)
		}
		defer gz.Close()
		reader = gz
	default:
		return raw
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestStaticWeb(t *testing.T) {
	root := t.TempDir()
	contents := staticWebFixture(t, root)
	gateway := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, err := weburl.Parse("http://x.test" + r.RequestURI)
		if err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/plain;charset=UTF-8")
		w.Header().Set("X-Gateway", u.Pathname())
		io.WriteString(w, "gateway")
	})
	handlers := map[string]*nodeFetchHandler{}
	for key, dir := range map[string]string{"": root, "empty": t.TempDir(), "missing": filepath.Join(t.TempDir(), "missing")} {
		h, err := NewNodeFetchHandler(gateway, dir)
		if err != nil {
			t.Fatal(err)
		}
		handlers[key] = h.(*nodeFetchHandler)
	}
	testvec.RunFile(t, "testdata/vectors/staticWeb.json", testvec.Options{Parallel: true}, func(c *testvec.Case) {
		dist, _ := c.Raw.String("dist")
		h := handlers[dist]
		req := testvec.Field[*j.Object](c, "request")
		method, _ := req.String("method")
		r := httptest.NewRequestWithContext(c.Context(), method, "http://x.test/", nil)
		r.RequestURI, _ = req.String("path")
		headers, _ := req.Object("headers")
		for key, v := range headers.All() {
			r.Header.Set(key, v.(string))
		}
		res, err := h.fetch(r)
		if e, ok := errors.AsType[*httpx.SystemError](err); ok {
			copy := *e
			copy.Message = strings.Replace(copy.Message, root, "<dist>", 1)
			err = &copy
		}
		c.CheckError(err)
		if err != nil || c.WantError() != nil {
			return
		}
		if res == nil {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			res = &staticResponse{rec.Code, rec.Header(), io.NopCloser(rec.Body)}
		}
		raw := readStaticResponse(c, res)
		want, _ := c.Raw.Object("response")
		c.Diff("status", want.Field("status"), res.status)
		checkStaticHeaders(c, h, r, res, raw, want)
		body, _ := want.Object("body")
		got := decodedStaticBody(c, res.header.Get("Content-Encoding"), raw)
		if name, ok := body.String("sameAs"); ok {
			expected, found := contents[name]
			if !found || !bytes.Equal(got, expected) {
				c.Errorf("body differs from %s, got %d bytes", name, len(got))
			}
		} else {
			c.Diff("body", body.Field("text"), string(got))
		}
	})
}

func readStaticResponse(t testing.TB, res *staticResponse) []byte {
	if res.body == nil {
		return nil
	}
	defer res.body.Close()
	data, err := io.ReadAll(res.body)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func checkStaticHeaders(c *testvec.Case, h *nodeFetchHandler, r *http.Request, res *staticResponse, raw []byte, want *j.Object) {
	var names []string
	for k := range res.header {
		names = append(names, strings.ToLower(k))
	}
	slices.Sort(names)
	pairs := j.NewArray()
	for _, k := range names {
		v := res.header.Get(k)
		if k == "content-length" && res.header.Get("Content-Encoding") != "" {
			if r.Method == "HEAD" {
				get := r.Clone(r.Context())
				get.Method = "GET"
				reply, err := h.fetch(get)
				if err != nil {
					c.Fatal(err)
				}
				raw = readStaticResponse(c, reply)
			}
			if v != strconv.Itoa(len(raw)) {
				c.Errorf("encoded content-length = %s, got %d bytes", v, len(raw))
			}
			v = "<encoded length>"
		}
		pairs.Append(j.NewArray(k, v))
	}
	c.Diff("headers", want.Field("headers"), pairs)
}

func TestStaticRefresh(t *testing.T) {
	root := t.TempDir()
	h, err := NewNodeFetchHandler(nil, root)
	if err != nil {
		t.Fatal(err)
	}
	testvec.RunFile(t, "testdata/vectors/staticRefresh.json", testvec.Options{}, func(c *testvec.Case) {
		data := bytes.Repeat([]byte(testvec.Arg[string](c, 0)), testvec.IntArg(c, 2))
		writeStaticAsset(c, filepath.Join(root, "index.html"), data, int64(testvec.IntArg(c, 1)))
		r := httptest.NewRequestWithContext(c.Context(), testvec.Arg[string](c, 3), "/dashboard", nil)
		r.Header.Set("Accept-Encoding", testvec.Arg[string](c, 4))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		enc := rec.Header().Get("Content-Encoding")
		var encoding any
		if enc != "" {
			encoding = enc
		}
		c.Check(j.NewObject(j.M("status", rec.Code), j.M("etag", rec.Header().Get("ETag")), j.M("encoding", encoding), j.M("body", decodedStaticBody(c, enc, rec.Body.Bytes()))), nil)
	})
}

func TestStaticWebRegressions(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("hi"), 0644); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1704067200, 999800000)
	if err := os.Chtimes(filepath.Join(root, "index.html"), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "icon.\u0130CO"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	h, err := NewNodeFetchHandler(nil, root)
	if err != nil {
		t.Fatal(err)
	}
	fetch := func(method, target string, headers map[string]string) (*staticResponse, error) {
		r := httptest.NewRequestWithContext(t.Context(), method, "http://x.test/", nil)
		r.RequestURI = target
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		return h.(*nodeFetchHandler).fetch(r)
	}

	res, err := fetch("HEAD", "/index.html", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.header.Get("Last-Modified"); got != "Mon, 01 Jan 2024 00:00:00 GMT" {
		t.Fatalf("Last-Modified = %q", got)
	}
	if got := res.header.Get("ETag"); got != `W/"2-18cc251f7e7"` {
		t.Fatalf("ETag = %q", got)
	}

	oldLocal := time.Local
	time.Local = time.FixedZone("CST", 8*3600)
	defer func() { time.Local = oldLocal }()
	res, err = fetch("GET", "/index.html", map[string]string{"If-Modified-Since": "2024-01-01T00:00:00"})
	if err != nil {
		t.Fatal(err)
	}
	if res.status != http.StatusOK {
		t.Fatalf("If-Modified-Since without zone status = %d", res.status)
	}
	res.body.Close()

	fractional := time.Unix(1700000000, 999600000)
	if err := os.Chtimes(filepath.Join(root, "index.html"), fractional, fractional); err != nil {
		t.Fatal(err)
	}
	res, err = fetch("HEAD", "/index.html", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.header.Get("Last-Modified"); got != "Tue, 14 Nov 2023 22:13:20 GMT" {
		t.Fatalf("fractional Last-Modified = %q", got)
	}
	if got := res.header.Get("ETag"); got != `W/"2-18bcfe56be7"` {
		t.Fatalf("fractional ETag = %q", got)
	}

	res, err = fetch("GET", "/icon.%C4%B0CO", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.header.Get("Content-Type"); got != "application/octet-stream" {
		t.Fatalf("unicode extension Content-Type = %q", got)
	}
	res.body.Close()

	if os.Geteuid() != 0 {
		unreadable := filepath.Join(root, "unreadable.txt")
		if err := os.WriteFile(unreadable, []byte("abc"), 0000); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(unreadable, 0644)
		res, err = fetch("GET", "/unreadable.txt", nil)
		if err != nil {
			t.Fatalf("unreadable fetch error = %v", err)
		}
		if res.status != http.StatusOK || res.header.Get("Content-Length") != "3" {
			t.Fatalf("unreadable response = %d, length %q", res.status, res.header.Get("Content-Length"))
		}
		if _, err = io.ReadAll(res.body); err == nil {
			t.Fatal("unreadable body read succeeded")
		} else if e, ok := errors.AsType[*httpx.SystemError](err); !ok || e.Code != "EACCES" {
			t.Fatalf("unreadable body error = %#v", err)
		}
		res.body.Close()

		large := filepath.Join(root, "large.txt")
		if err := os.WriteFile(large, bytes.Repeat([]byte("a"), maxCacheableFileBytes+1), 0000); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(large, 0644)
		res, err = fetch("GET", "/large.txt", map[string]string{"Accept-Encoding": "gzip"})
		if err != nil {
			t.Fatalf("large unreadable fetch error = %v", err)
		}
		if res.status != http.StatusOK || res.header.Get("Content-Encoding") != "gzip" {
			t.Fatalf("large unreadable response = %d, %q", res.status, res.header.Get("Content-Encoding"))
		}
		if _, err = io.ReadAll(res.body); err == nil {
			t.Fatal("large unreadable body read succeeded")
		} else if e, ok := errors.AsType[*httpx.SystemError](err); !ok || e.Code != "EACCES" {
			t.Fatalf("large unreadable body error = %#v", err)
		}
		res.body.Close()
	}
}

func TestStaticWebErrorResponses(t *testing.T) {
	gateway := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("gateway called for static error response")
	})
	h, err := NewNodeFetchHandler(gateway, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		target, cacheControl string
		status               int
	}{
		{"/%E0%A4%A", "no-store", http.StatusBadRequest},
		{"/assets/nope.js", "no-store", http.StatusNotFound},
		{"/foo", "", http.StatusServiceUnavailable},
	} {
		rec := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://x.test/", nil)
		r.RequestURI = tc.target
		h.ServeHTTP(rec, r)
		if rec.Code != tc.status {
			t.Errorf("%s: status = %d, want %d", tc.target, rec.Code, tc.status)
		}
		if got := rec.Header().Get("Content-Type"); got != "text/plain;charset=UTF-8" {
			t.Errorf("%s: Content-Type = %q", tc.target, got)
		}
		if got := rec.Header().Get("Cache-Control"); got != tc.cacheControl {
			t.Errorf("%s: Cache-Control = %q, want %q", tc.target, got, tc.cacheControl)
		}
	}
}

func TestBlockedMetadataPathUnicode(t *testing.T) {
	for path, want := range map[string]bool{
		"_headers":        true,
		"_redirects":      true,
		"_REDIRECTS":      true,
		"_red\u0130rects": false,
	} {
		if got := isBlockedMetadataPath(path); got != want {
			t.Errorf("isBlockedMetadataPath(%q) = %v, want %v", path, got, want)
		}
	}
}
