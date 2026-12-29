package server

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

// Set by the linker from the manifest produced alongside this build.
var webManifestSHA256 string

type WebAsset struct {
	SHA256       string `json:"sha256"`
	BrotliSHA256 string `json:"brotliSha256,omitempty"`
}

func PrecompressWebAsset(path string, raw []byte) ([]byte, error) {
	if len(raw) < minCompressBytes || len(raw) > maxCacheableFileBytes || !fileTypeFor(path).compressible {
		return nil, nil
	}
	return compressBuffer(raw, "br")
}

type staticBrotliStore struct {
	dir     string
	digests map[string]string
}

func loadStaticBrotli(dir, digest string) *staticBrotliStore {
	if dir == "" || digest == "" {
		return nil
	}
	data := readStaticDigest(filepath.Join(dir, "manifest.json"), digest)
	if data == nil {
		return nil
	}
	var manifest struct{ Files map[string]WebAsset }
	if json.Unmarshal(data, &manifest) != nil {
		return nil
	}
	s := &staticBrotliStore{dir, make(map[string]string)}
	for _, f := range manifest.Files {
		if f.BrotliSHA256 != "" {
			s.digests[f.SHA256] = f.BrotliSHA256
		}
	}
	return s
}

func readStaticDigest(path, digest string) []byte {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxCompressedCacheBytes {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil || platform.SHA256Hex(data) != digest {
		return nil
	}
	return data
}

func (s *staticBrotliStore) lookup(raw []byte) []byte {
	key := platform.SHA256Hex(raw)
	digest, ok := s.digests[key]
	if !ok {
		return nil
	}
	return readStaticDigest(filepath.Join(s.dir, key+".br"), digest)
}
