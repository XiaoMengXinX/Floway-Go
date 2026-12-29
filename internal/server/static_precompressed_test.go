package server

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

func TestStaticPrecompressed(t *testing.T) {
	dir := t.TempDir()
	raw := bytes.Repeat([]byte("sample"), 1024)
	br, err := PrecompressWebAsset("app.js", raw)
	if err != nil || len(br) == 0 {
		t.Fatalf("precompress: %v", err)
	}
	f := WebAsset{platform.SHA256Hex(raw), platform.SHA256Hex(br)}
	manifest, _ := json.Marshal(map[string]map[string]WebAsset{"files": {"app.js": f}})
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("manifest.json", manifest)
	write(f.SHA256+".br", br)
	digest := platform.SHA256Hex(manifest)
	store := loadStaticBrotli(dir, digest)
	if store == nil || !bytes.Equal(store.lookup(raw), br) {
		t.Fatal("valid entry missed")
	}
	changed := bytes.Repeat([]byte("edited"), 1024)
	if store.lookup(changed) != nil {
		t.Fatal("used stale asset")
	}
	write(f.SHA256+".br", []byte("damaged"))
	if store.lookup(raw) != nil {
		t.Fatal("accepted damaged Brotli")
	}
	cache := newCompressedAssetCache(func(string) ([]byte, error) { return raw, nil })
	cache.brotli = store
	got, err := cache.getOrCompress("key", "app.js", "br")
	if err != nil || !bytes.Equal(got, br) {
		t.Fatalf("fallback: %v", err)
	}
	write("manifest.json", append(manifest, '\n'))
	if loadStaticBrotli(dir, digest) != nil {
		t.Fatal("accepted modified manifest")
	}
}
