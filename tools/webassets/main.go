package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/server"
)

func main() {
	root := flag.String("dist", "web/app/dist/client", "Dashboard distribution")
	out := flag.String("out", "", "new private output directory")
	pin := flag.String("release", "web/release.json", "Dashboard release metadata")
	fetch := flag.Bool("fetch", false, "download the pinned assets if the distribution is missing")
	flag.Parse()
	data, err := os.ReadFile(*pin)
	if err != nil {
		log.Fatal(err)
	}
	var want release
	if err := json.Unmarshal(data, &want); err != nil {
		log.Fatal(err)
	}
	digest, err := prepare(*root, *out, want, *fetch)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(digest)
}

type release struct {
	Image    descriptor `json:"image"`
	Layers   []string   `json:"layers"`
	Modified time.Time  `json:"modified"`
	Commit   string     `json:"commit"`
	SHA256   string     `json:"sha256"`
}

type manifest struct {
	Commit  string                     `json:"commit"`
	Version string                     `json:"version"`
	Tarball string                     `json:"tarball"`
	Files   map[string]server.WebAsset `json:"files"`
}

const sdkDir = "api/plugins/sdk/"

func realDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func build(root, out string, want release) (string, error) {
	if out == "" {
		_, err := inspect(root, want, "")
		return want.SHA256, err
	}
	root, err := realDir(root)
	if err != nil {
		return "", err
	}
	parent, err := realDir(filepath.Dir(out))
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(root, parent); err == nil && filepath.IsLocal(rel) {
		return "", fmt.Errorf("output must be outside %s", root)
	}
	tmp, err := os.MkdirTemp(parent, ".webassets-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	m, err := inspect(root, want, tmp)
	if err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(tmp, "manifest.json"), data, 0644); err != nil {
		return "", err
	}
	if err = os.Rename(tmp, filepath.Join(parent, filepath.Base(out))); err != nil {
		return "", err
	}
	return platform.SHA256Hex(data), nil
}

func inspect(root string, want release, tmp string) (manifest, error) {
	commit := want.Commit
	if !regexp.MustCompile("^[0-9a-f]{40}$").MatchString(commit) {
		return manifest{}, fmt.Errorf("expected a release commit with 40 lowercase hex digits")
	}
	m := manifest{Commit: commit, Version: "0.0.0-" + commit[:8], Files: make(map[string]server.WebAsset)}
	sources := make(map[string]string)
	var meta []byte
	var tarSize int
	err := fs.WalkDir(os.DirFS(root), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("unexpected file type: %s", name)
		}
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			return err
		}
		if name == sdkDir+"meta.json" {
			meta = data
		}
		if path.Dir(name) == sdkDir+"tarballs" {
			if m.Tarball != "" {
				return fmt.Errorf("multiple SDK tarballs")
			}
			m.Tarball = name
			tarSize = len(data)
		}
		f := server.WebAsset{SHA256: platform.SHA256Hex(data)}
		if tmp != "" {
			br, err := server.PrecompressWebAsset(name, data)
			if err != nil {
				return err
			}
			if br != nil {
				f.BrotliSHA256 = platform.SHA256Hex(br)
				if err := os.WriteFile(filepath.Join(tmp, f.SHA256+".br"), br, 0644); err != nil {
					return err
				}
			}
		}
		sources[name] = f.SHA256
		m.Files[name] = f
		return nil
	})
	if err != nil {
		return manifest{}, err
	}
	if m.Files["index.html"].SHA256 == "" || m.Files[sdkDir+"skill.md"].SHA256 == "" || tarSize == 0 {
		return manifest{}, fmt.Errorf("incomplete Dashboard or Plugin SDK")
	}
	raw, err := jsonx.Parse(string(meta))
	if err != nil {
		return manifest{}, err
	}
	sdk, err := shared.ParsePluginSDKMeta(raw)
	if err != nil {
		return manifest{}, err
	}
	sha := m.Files[m.Tarball].SHA256
	filename := fmt.Sprintf("floway-plugin-sdk-%s-%s.tgz", commit[:8], sha[:8])
	size, _ := jsonx.ReadSafeInteger(sdk.Field("sizeBytes"))
	if sdk.Field("commit") != commit || sdk.Field("version") != m.Version ||
		sdk.Field("sha256") != sha || sdk.Field("filename") != filename ||
		m.Tarball != sdkDir+"tarballs/"+filename || size != int64(tarSize) {
		return manifest{}, fmt.Errorf("SDK metadata and tarball must match release %s", commit)
	}
	hashes, err := json.Marshal(sources)
	if err != nil {
		return manifest{}, err
	}
	if sum := platform.SHA256Hex(hashes); sum != want.SHA256 {
		return manifest{}, fmt.Errorf("Dashboard digest mismatch for %s: computed %s", commit, sum)
	}
	return m, nil
}
