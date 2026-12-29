package server

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestPluginSDKAssets(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"tarballs", "dir.json"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for path, content := range map[string]string{"meta.json": "{}", "skill.md": "S", "tarballs/floway-plugin-sdk-4ae8297f-e2cbc8ee.tgz": "T"} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	// Reproduce the fixture on case-sensitive filesystems.
	if _, err := os.Stat(filepath.Join(root, "META.JSON")); errors.Is(err, os.ErrNotExist) {
		if err = os.Link(filepath.Join(root, "meta.json"), filepath.Join(root, "META.JSON")); err != nil {
			t.Fatal(err)
		}
	}
	store, err := NewNodePluginSDKAssetStore(root)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	testvec.RunFile(t, "testdata/vectors/pluginSdkAssets.json", testvec.Options{Parallel: true}, func(c *testvec.Case) {
		symbol := c.Field("symbol")
		if symbol == "createNodePluginSdkAssetStore" {
			data, err := store.ReadAsset(c.Context(), testvec.Arg[string](c, 0))
			if data == nil {
				c.Check(nil, err)
			} else {
				c.Check(data, err)
			}
			return
		}
		env := make(map[string]string)
		for key, v := range testvec.Arg[*j.Object](c, 0).All() {
			env[key] = v.(string)
		}
		var path string
		switch symbol {
		case "nodeWebDistDir":
			path = NodeWebDistDir(env)
		case "nodePluginSdkDistDir":
			path = NodePluginSDKDistDir(env)
		default:
			c.Fatalf("unexpected symbol %s", symbol)
		}
		c.Check(strings.Replace(path, repo, "<repo>", 1), nil)
	})
}

func pluginFiles(t testing.TB, root string) *j.Object {
	t.Helper()
	out := j.NewObject()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == root {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(path, root+"/")
		mode := fmt.Sprintf("%o", info.Mode().Perm())
		if info.IsDir() {
			out.Set(name+"/", mode)
		} else {
			out.Set(name, j.NewObject(j.M("size", info.Size()), j.M("mode", mode)))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNodePluginLoader(t *testing.T) {
	root := t.TempDir()
	l, err := NewNodePluginServerLoader(root)
	if err != nil {
		t.Fatal(err)
	}
	testvec.RunFile(t, "testdata/vectors/createNodePluginServerLoader.json", testvec.Options{}, func(c *testvec.Case) {
		if c.Field("symbol") == "evictServerModule" {
			c.Check(j.Undefined, l.EvictServerModule(c.Context(), testvec.Arg[string](c, 0), testvec.Arg[string](c, 1)))
		} else {
			input := testvec.Arg[*j.Object](c, 0)
			opts := plugins.LoadOptions{}
			opts.PluginID, _ = input.String("pluginId")
			opts.SHA256, _ = input.String("sha256")
			opts.Source, _ = input.String("source")
			m, err := l.LoadServerModule(c.Context(), opts)
			if err != nil {
				c.CheckError(err)
			} else {
				c.Check(m.(*host.Module).Keys(c.Context()))
			}
		}
		c.Diff("files", c.Raw.Field("files"), pluginFiles(c, root))
	})
}

func TestNodePluginImportMetaURL(t *testing.T) {
	root := t.TempDir()
	l, err := NewNodePluginServerLoader(root)
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("2", 64)
	opts := plugins.LoadOptions{PluginID: "test", SHA256: sha, Source: `export default () => ({setup(){}, value: import.meta.url})`}
	m, err := l.LoadServerModule(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	value, err := m.(*host.Module).Value(t.Context(), "value")
	if err != nil {
		t.Fatal(err)
	}
	want := (&url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(root, "test", sha, "index.mjs"))}).String()
	if value != want {
		t.Fatalf("got %q, want %q", value, want)
	}
}

func TestNodePluginVersions(t *testing.T) {
	root := t.TempDir()
	l, err := NewNodePluginServerLoader(root)
	if err != nil {
		t.Fatal(err)
	}
	testvec.RunFile(t, "testdata/vectors/pluginVersions.json", testvec.Options{}, func(c *testvec.Case) {
		sha := strings.Repeat(testvec.Arg[string](c, 0), 64)
		if c.Arg(1) == nil {
			c.Check(j.Undefined, l.EvictServerModule(c.Context(), "demo", sha))
			return
		}
		opts := plugins.LoadOptions{PluginID: "demo", SHA256: sha, Source: fmt.Sprintf("export default () => ({setup(){}, value:%d})", testvec.IntArg(c, 1))}
		m, err := l.LoadServerModule(c.Context(), opts)
		if err != nil {
			c.Fatal(err)
		}
		value, err := m.(*host.Module).Value(c.Context(), "value")
		if err != nil {
			c.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(root, "demo", sha, "index.mjs"))
		c.Check(j.NewObject(j.M("value", value), j.M("source", string(data))), err)
	})
}

func TestNodePluginErrors(t *testing.T) {
	testvec.RunFile(t, "testdata/vectors/pluginErrors.json", testvec.Options{Parallel: true}, func(c *testvec.Case) {
		fail := testvec.Field[string](c, "name")
		trace := j.NewArray()
		record := func(op, path string) error {
			trace.Append(j.NewArray(op, path))
			if op == fail || op == "rm" {
				return errors.New(op)
			}
			return nil
		}
		l := NodePluginServerLoader{root: "/cache",
			access: func(p string, _ uint32) error {
				if err := record("access", p); err != nil {
					return err
				}
				return os.ErrNotExist
			},
			mkdir:     func(p string, _ os.FileMode) error { return record("mkdir", p) },
			writeFile: func(p string, _ []byte, _ os.FileMode) error { return record("writeFile", p) },
			rename:    func(p, _ string) error { return record("rename", p) },
			random:    bytes.NewReader(bytes.Repeat([]byte{1}, 6)).Read,
		}
		l.remove = func(p string) error { return record("rm", p) }
		l.removeAll = l.remove
		sha := strings.Repeat("a", 64)
		var err error
		if fail == "rm" {
			err = l.EvictServerModule(c.Context(), "demo", sha)
		} else {
			_, err = l.LoadServerModule(c.Context(), plugins.LoadOptions{PluginID: "demo", SHA256: sha})
		}
		c.CheckError(err)
		c.Diff("trace", c.Raw.Field("trace"), trace)
	})
}
