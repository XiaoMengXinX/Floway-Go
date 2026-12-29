//go:build embed_web

package server

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/web"
)

func TestEmbeddedProcessAssets(t *testing.T) {
	for _, key := range []string{"FLOWAY_WEB_DIST_DIR", "FLOWAY_PLUGIN_SDK_DIR"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	files, modified, err := web.Client()
	if err != nil {
		t.Fatal(err)
	}
	index, err := fs.ReadFile(files, "index.html")
	if err != nil || len(index) == 0 || modified.IsZero() {
		t.Fatalf("embedded index: %v", err)
	}
	p := newNodeProcess()
	check := func(wantIndex, wantSDK []byte) {
		t.Helper()
		h, err := p.handler(nil, p.webDir(nil))
		if err != nil {
			t.Fatal(err)
		}
		if got := requestAsset(t, h, "GET", "/", "", ""); got.Code != 200 || !bytes.Equal(got.Body.Bytes(), wantIndex) {
			t.Fatalf("unexpected dashboard response: %d, %d bytes", got.Code, got.Body.Len())
		}
		store, err := p.assets(p.sdkDir(nil))
		if err != nil {
			t.Fatal(err)
		}
		data, err := store.ReadAsset(t.Context(), "meta.json")
		if err != nil || !bytes.Equal(data, wantSDK) {
			t.Fatalf("SDK: %d bytes, %v", len(data), err)
		}
		if data, err := store.ReadAsset(t.Context(), "../../../index.html"); err != nil || data != nil {
			t.Fatal("SDK traversal")
		}
	}
	meta, err := fs.ReadFile(files, "api/plugins/sdk/meta.json")
	if err != nil || len(meta) == 0 {
		t.Fatalf("embedded SDK: %v", err)
	}
	check(index, meta)
	tarballs, err := fs.Glob(files, "api/plugins/sdk/tarballs/*.tgz")
	if err != nil || len(tarballs) == 0 {
		t.Fatalf("embedded SDK tarballs: %v", err)
	}
	store, err := p.assets(p.sdkDir(nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range tarballs {
		want, err := fs.ReadFile(files, path)
		if err != nil {
			t.Fatal(err)
		}
		data, err := store.ReadAsset(t.Context(), strings.TrimPrefix(path, "api/plugins/sdk/"))
		if err != nil || len(data) == 0 || !bytes.Equal(data, want) {
			t.Fatalf("%s: %d bytes, %v", path, len(data), err)
		}
	}
	root := t.TempDir()
	writeStaticAsset(t, filepath.Join(root, "index.html"), []byte("disk"), 0)
	writeStaticAsset(t, filepath.Join(root, "api/plugins/sdk/meta.json"), []byte("web sdk"), 0)
	writeStaticAsset(t, filepath.Join(root, "meta.json"), []byte("sdk"), 0)
	t.Setenv("FLOWAY_PLUGIN_SDK_DIR", root)
	check(index, []byte("sdk"))
	t.Setenv("FLOWAY_WEB_DIST_DIR", root)
	check([]byte("disk"), []byte("sdk"))
	if err := os.Unsetenv("FLOWAY_PLUGIN_SDK_DIR"); err != nil {
		t.Fatal(err)
	}
	check([]byte("disk"), []byte("web sdk"))
}
