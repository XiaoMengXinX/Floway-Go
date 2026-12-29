package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

func TestBuildRelease(t *testing.T) {
	root := t.TempDir()
	commit := strings.Repeat("a", 40)
	tar := []byte("example")
	sha := platform.SHA256Hex(tar)
	name := "floway-plugin-sdk-aaaaaaaa-" + sha[:8] + ".tgz"
	sources := make(map[string]string)
	write := func(path string, data []byte) {
		t.Helper()
		sources[path] = platform.SHA256Hex(data)
		p := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("index.html", []byte(strings.Repeat("a", 2048)))
	write(sdkDir+"skill.md", []byte("skill"))
	write(sdkDir+"tarballs/"+name, tar)
	write(sdkDir+"meta.json", fmt.Appendf(nil, `{"version":"0.0.0-aaaaaaaa","commit":%q,"sha256":%q,"filename":%q,"sizeBytes":7,"generatedAt":"now","hostContractEpoch":1}`, commit, sha, name))
	hashes, err := json.Marshal(sources)
	if err != nil {
		t.Fatal(err)
	}
	pin := release{Commit: commit, SHA256: platform.SHA256Hex(hashes), Modified: time.Unix(1700000000, 0)}
	// A populated cache must work without a registry descriptor.
	if got, err := prepare(root, "", pin, true); err != nil || got != pin.SHA256 {
		t.Fatalf("offline verification: %q, %v", got, err)
	}
	out := filepath.Join(t.TempDir(), "private")
	for _, bad := range []string{"", commit[:8], commit[:39] + "b"} {
		if _, err := build(root, out, release{Commit: bad, SHA256: pin.SHA256}); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	if _, err := build(root, filepath.Join(root, "public"), pin); err == nil {
		t.Fatal("published under dist")
	}
	digest, err := build(root, out, pin)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(out, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if platform.SHA256Hex(data) != digest {
		t.Fatal("wrong manifest digest")
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if m.Commit != commit || m.Version != "0.0.0-aaaaaaaa" ||
		m.Files[m.Tarball].SHA256 != sha || m.Files["index.html"].BrotliSHA256 == "" {
		t.Fatal("invalid manifest")
	}
	write("index.html", []byte("stale UI"))
	if _, err := prepare(root, "", pin, true); err == nil || !strings.Contains(err.Error(), "Dashboard digest mismatch") {
		t.Fatalf("stale cache: %v", err)
	}
	if _, err := build(root, out+"2", pin); err == nil || !strings.Contains(err.Error(), "Dashboard digest mismatch") {
		t.Fatalf("changed Dashboard: %v", err)
	}
	write(sdkDir+"tarballs/"+name, []byte("changed"))
	if _, err := build(root, out+"2", pin); err == nil || !strings.Contains(err.Error(), "SDK metadata") {
		t.Fatal("accepted modified tarball")
	}
}
