package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
)

func NodePluginSDKDistDir(env map[string]string) string {
	if dir, ok := assetEnv(env, "FLOWAY_PLUGIN_SDK_DIR"); ok {
		return dir
	}
	return filepath.Join(NodeWebDistDir(env), "api/plugins/sdk")
}

type NodePluginSDKAssetStore struct{ assetSource }

func NewNodePluginSDKAssetStore(sdkDir string) (*NodePluginSDKAssetStore, error) {
	root, err := filepath.Abs(sdkDir)
	if err != nil {
		return nil, err
	}
	return &NodePluginSDKAssetStore{assetSource{root: root}}, nil
}

func (s *NodePluginSDKAssetStore) ReadAsset(_ context.Context, relPath string) ([]byte, error) {
	if !shared.IsValidPluginSDKAssetPath(relPath) {
		return nil, nil
	}
	path, rel, ok := resolveAsset(s.root, relPath)
	if !ok || rel == "." {
		return nil, nil
	}
	info, err := s.stat(path)
	var data []byte
	if err == nil && info.Mode().IsRegular() {
		if info.Size() > maxReadFileSize {
			return nil, fileTooLarge(info.Size())
		}
		data, err = s.readFile(path)
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil
	}
	return data, fileError(err)
}
