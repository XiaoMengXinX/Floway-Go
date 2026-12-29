package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"syscall"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

var sha256HexPattern = regexp.MustCompile("^[0-9a-f]{64}$")

func assertLoaderIdentifiers(id, sha string) error {
	if !shared.PluginIDPattern.MatchString(id) {
		return fmt.Errorf(`Invalid plugin id "%s" for Node plugin server loader`, id)
	}
	if !sha256HexPattern.MatchString(sha) {
		return fmt.Errorf(`Invalid plugin sha256 "%s" for Node plugin server loader`, sha)
	}
	return nil
}

type NodePluginServerLoader struct {
	root      string
	access    func(string, uint32) error
	mkdir     func(string, os.FileMode) error
	writeFile func(string, []byte, os.FileMode) error
	rename    func(string, string) error
	remove    func(string) error
	removeAll func(string) error
	random    func([]byte) (int, error)
}

func NewNodePluginServerLoader(cacheRootDir string) (*NodePluginServerLoader, error) {
	root, err := filepath.Abs(cacheRootDir)
	if err != nil {
		return nil, err
	}
	return &NodePluginServerLoader{
		root: root, access: syscall.Access, mkdir: os.MkdirAll, writeFile: os.WriteFile,
		rename: os.Rename, remove: os.Remove, removeAll: os.RemoveAll, random: rand.Read,
	}, nil
}

func (l *NodePluginServerLoader) fileExists(path string) (bool, error) {
	err := l.access(path, 0)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if _, ok := err.(syscall.Errno); ok {
		return false, fileError(&os.PathError{Op: "access", Path: path, Err: err})
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (l *NodePluginServerLoader) materialize(path, source string) error {
	dir := filepath.Dir(path)
	if err := l.mkdir(dir, 0777); err != nil {
		return fileError(err)
	}
	var suffix [6]byte
	if _, err := l.random(suffix[:]); err != nil {
		return err
	}
	tmp := filepath.Join(dir, ".index."+hex.EncodeToString(suffix[:])+".tmp.mjs")
	err := l.writeFile(tmp, []byte(jsonx.ToWellFormed(source)), 0666)
	if err == nil {
		err = l.rename(tmp, path)
	}
	if err != nil {
		_ = l.remove(tmp)
	}
	return fileError(err)
}

func (l *NodePluginServerLoader) LoadServerModule(ctx context.Context, opts plugins.LoadOptions) (plugins.PluginModule, error) {
	if err := assertLoaderIdentifiers(opts.PluginID, opts.SHA256); err != nil {
		return nil, err
	}
	path := filepath.Join(l.root, opts.PluginID, opts.SHA256, "index.mjs")
	exists, err := l.fileExists(path)
	if err != nil {
		return nil, err
	}
	if !exists {
		if err = l.materialize(path, opts.Source); err != nil {
			return nil, err
		}
	}
	// Concurrent materializations may have replaced the caller's source.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fileError(err)
	}
	opts.Source = string(data)
	fileURL := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	mod, err := host.LoadServerModule(ctx, fileURL.String(), opts)
	if ex, ok := errors.AsType[*host.Exception](err); ok && ex.Name == "SyntaxError" && ex.Message == "unexpected token in expression: ''" {
		translated := *ex
		translated.Message = "Unexpected end of input"
		return nil, &translated
	}
	return mod, err
}

func (l *NodePluginServerLoader) EvictServerModule(_ context.Context, id, sha string) error {
	if err := assertLoaderIdentifiers(id, sha); err != nil {
		return err
	}
	return fileError(l.removeAll(filepath.Join(l.root, id, sha)))
}
