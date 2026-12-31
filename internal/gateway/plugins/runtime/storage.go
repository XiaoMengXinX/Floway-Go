package runtime

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// PluginStorage captures the gate of one setup, even across later activations.
type PluginStorage struct {
	Kind, PluginID string
	DB             *repo.Repo
	Files          FileStore
	Active         func() bool
}

func attachStorage(setup *jsonx.Object, id string, db *repo.Repo, files FileStore, active func() bool) {
	for _, kind := range []string{"kv", "files"} {
		setup.Set(kind, PluginStorage{Kind: kind, PluginID: id, DB: db, Files: files, Active: active})
	}
}
