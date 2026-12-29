package server

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"

	"github.com/XiaoMengXinX/Floway-Go/web"
)

type assetSource struct {
	root     string
	embedded fs.FS
}

func (s assetSource) stat(path string) (fs.FileInfo, error) {
	if s.embedded != nil {
		return fs.Stat(s.embedded, filepath.ToSlash(path))
	}
	return os.Stat(path)
}

func (s assetSource) readFile(path string) ([]byte, error) {
	if s.embedded != nil {
		return fs.ReadFile(s.embedded, filepath.ToSlash(path))
	}
	return os.ReadFile(path)
}

func (s assetSource) open(path string) (fs.File, error) {
	if s.embedded != nil {
		return s.embedded.Open(filepath.ToSlash(path))
	}
	return os.Open(path)
}

func processWebHandler(gateway http.Handler, dir string) (http.Handler, error) {
	if _, ok := os.LookupEnv("FLOWAY_WEB_DIST_DIR"); ok {
		return NewNodeFetchHandler(gateway, dir)
	}
	files, modified, err := web.Client()
	if err != nil {
		return nil, err
	}
	if files == nil {
		return NewNodeFetchHandler(gateway, dir)
	}
	return newStaticHandler(gateway, assetSource{".", files}, modified), nil
}

func processSDKAssets(dir string) (*NodePluginSDKAssetStore, error) {
	_, sdkOverride := os.LookupEnv("FLOWAY_PLUGIN_SDK_DIR")
	_, webOverride := os.LookupEnv("FLOWAY_WEB_DIST_DIR")
	if sdkOverride || webOverride {
		return NewNodePluginSDKAssetStore(dir)
	}
	files, _, err := web.Client()
	if err != nil {
		return nil, err
	}
	if files == nil {
		return NewNodePluginSDKAssetStore(dir)
	}
	return &NodePluginSDKAssetStore{assetSource{"api/plugins/sdk", files}}, nil
}
