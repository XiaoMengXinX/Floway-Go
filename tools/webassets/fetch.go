package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

const repository = "menci/floway-server"

type descriptor struct {
	Digest string
	Size   int64
}

func prepare(root, out string, want release, fetchMissing bool) (string, error) {
	if want.Modified.IsZero() {
		return "", fmt.Errorf("missing asset release timestamp")
	}
	if _, err := os.Lstat(root); !fetchMissing || !errors.Is(err, fs.ErrNotExist) {
		return build(root, out, want)
	}
	parent := filepath.Dir(root)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(parent, ".fetch-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := download(tmp, want); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0755); err != nil {
		return "", err
	}
	digest, err := build(tmp, out, want)
	if err != nil {
		return "", err
	}
	return digest, os.Rename(tmp, root)
}

// GHCR grants anonymous read access to public images via a scoped pull token.
func download(root string, want release) error {
	resp, err := http.Get("https://ghcr.io/token?service=ghcr.io&scope=repository:" + repository + ":pull")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GHCR pull authorization: %s", resp.Status)
	}
	var auth struct{ Token string }
	if err := json.NewDecoder(resp.Body).Decode(&auth); err != nil {
		return err
	}
	raw, err := fetch("manifests", want.Image, auth.Token)
	if err != nil {
		return err
	}
	var manifest struct{ Layers []descriptor }
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return err
	}
	for _, digest := range want.Layers {
		var selected descriptor
		for _, l := range manifest.Layers {
			if l.Digest == digest {
				selected = l
				break
			}
		}
		if selected.Digest == "" {
			return fmt.Errorf("layer %s is absent from image %s", digest, want.Image.Digest)
		}
		data, err := fetch("blobs", selected, auth.Token)
		if err != nil {
			return err
		}
		if err = extract(root, data); err != nil {
			return fmt.Errorf("layer %s: %w", digest, err)
		}
	}
	return nil
}

var digestPattern = regexp.MustCompile("^sha256:[0-9a-f]{64}$")

func fetch(kind string, d descriptor, token string) ([]byte, error) {
	if !digestPattern.MatchString(d.Digest) || d.Size <= 0 {
		return nil, fmt.Errorf("invalid OCI descriptor %q", d.Digest)
	}
	req, err := http.NewRequest(http.MethodGet, "https://ghcr.io/v2/"+repository+"/"+kind+"/"+d.Digest, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if kind == "manifests" {
		req.Header.Set("Accept", "application/vnd.oci.image.manifest.v1+json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GHCR %s: %s", d.Digest, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, d.Size+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != d.Size || "sha256:"+platform.SHA256Hex(data) != d.Digest {
		return nil, fmt.Errorf("size or digest mismatch for %s", d.Digest)
	}
	return data, nil
}

// Only verified layers reach this point. Source maps are not distributed.
func extract(root string, data []byte) error {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name, ok := strings.CutPrefix(h.Name, "app/web/app/dist/client/")
		if !ok || h.Typeflag == tar.TypeDir || strings.HasSuffix(name, ".map") {
			continue
		}
		if h.Typeflag != tar.TypeReg || !fs.ValidPath(name) || strings.Contains(name, "\\") {
			return fmt.Errorf("unexpected asset %q", name)
		}
		local, err := filepath.Localize(name)
		if err != nil {
			return err
		}
		dest := filepath.Join(root, local)
		if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			return err
		}
		f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, tr)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
}
