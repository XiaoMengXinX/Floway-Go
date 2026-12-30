package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareRequiresReleaseTimestamp(t *testing.T) {
	if _, err := prepare(t.TempDir(), "", release{}, false); err == nil || err.Error() != "missing asset release timestamp" {
		t.Fatalf("expected missing release timestamp error, got %v", err)
	}
}

func TestExtractLayer(t *testing.T) {
	const prefix = "app/web/app/dist/client/"
	layer := func(names ...string) []byte {
		t.Helper()
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		w := tar.NewWriter(z)
		for _, name := range names {
			h := tar.Header{Name: name, Typeflag: tar.TypeReg, Size: 2}
			if name == prefix+"link" {
				h.Typeflag, h.Size, h.Linkname = tar.TypeSymlink, 0, "../other"
			}
			if err := w.WriteHeader(&h); err != nil {
				t.Fatal(err)
			}
			if h.Size != 0 {
				if _, err := w.Write([]byte("ok")); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	root := t.TempDir()
	if err := extract(root, layer(prefix+"assets/app.js", prefix+"assets/app.js.map", "app/server.js")); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "assets", "app.js")); err != nil || string(data) != "ok" {
		t.Fatalf("asset: %q, %v", data, err)
	}
	for _, p := range []string{root, filepath.Join(root, "assets")} {
		if files, err := os.ReadDir(p); err != nil || len(files) != 1 {
			t.Fatalf("unexpected files: %v, %v", files, err)
		}
	}
	for _, name := range []string{"../escape", "/absolute", "link", "assets/app.js"} {
		if err := extract(root, layer(prefix+name)); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
}
