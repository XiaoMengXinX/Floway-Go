package runtime

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type HostImport func(string) (any, error)
type LoadOptions struct {
	PluginID, SHA256, Source string
	HostImport               HostImport
}

type PluginServerLoader interface {
	LoadServerModule(context.Context, LoadOptions) (PluginModule, error)
	EvictServerModule(context.Context, string, string) error
}

type PluginModule interface {
	Setup(context.Context, *jsonx.Object) error
}

var currentLoader struct {
	sync.RWMutex
	loader PluginServerLoader
}

func InitPluginServerLoader(loader PluginServerLoader) {
	currentLoader.Lock()
	defer currentLoader.Unlock()
	currentLoader.loader = loader
}

func ResetPluginServerLoaderForTesting() { InitPluginServerLoader(nil) }
func GetPluginServerLoader() (PluginServerLoader, error) {
	currentLoader.RLock()
	defer currentLoader.RUnlock()
	if currentLoader.loader == nil {
		return nil, errors.New("PluginServerLoader not initialized — call initPluginServerLoader() first")
	}
	return currentLoader.loader, nil
}

type PluginStore interface {
	List(context.Context) ([]*repo.Plugin, error)
	GetByID(context.Context, string) (*repo.Plugin, error)
	Insert(context.Context, *repo.Plugin) (bool, error)
	Update(context.Context, *repo.Plugin) (bool, error)
	UpdateEvaluation(context.Context, string, string, repo.PluginEvaluation) (bool, error)
	SetEnabled(context.Context, string, bool, string) (bool, error)
	DeleteByID(context.Context, string) (bool, error)
}

type UpstreamStore interface {
	ListMeta(context.Context) ([]*repo.UpstreamMeta, error)
}

type Repository struct {
	Native    *repo.Repo
	Plugins   PluginStore
	Upstreams UpstreamStore
}

func FromRepo(r *repo.Repo) Repository {
	return Repository{Native: r, Plugins: r.Plugins, Upstreams: r.Upstreams}
}

type FileStore interface {
	Get(context.Context, string) ([]byte, error)
	Put(context.Context, string, []byte) error
	DeleteKeys(context.Context, []string) error
}

type ManifestEntry struct {
	ID       string
	Manifest *jsonx.Object
}

type Requirements = map[string][]string
type PluginContributionDriver interface {
	Type() string
	InspectUsage(context.Context, []ManifestEntry, Repository) (map[string]*jsonx.Array, error)
	ValidateUpdate(manifest *jsonx.Object, usage *jsonx.Array) (UpdateValidationResult, error)
	ResolveMatchingPluginIDs(context.Context, []ManifestEntry, Repository, Requirements) ([]string, error)
	CreateSetupSession(pluginID string, manifest *jsonx.Object) (ContributionSetupSession, error)
	Deactivate(pluginID string) (bool, error)
	CommitChanges() error
}

type PluginUpdateHook interface {
	OnUpdate(context.Context, string, *jsonx.Object, Repository) error
}
type PluginUninstallHook interface {
	OnUninstall(context.Context, string, Repository) error
}

type UpdateValidationResult struct {
	OK    bool
	Error string
	InUse *jsonx.Array
}

type ContributionSetupSession interface {
	AttachContext(*jsonx.Object) error
	Preflight() (SessionResult, error)
	Activate() (SessionResult, error)
}

type SessionResult struct {
	HasDeclaredContributions, HasActiveContributions, HasErrors, OverlayChanged bool
	Diagnostics                                                                 *jsonx.Array
}

type PluginManagerOptions struct {
	HostImport                                       HostImport
	HostCompatTable                                  *jsonx.Object
	ActivationMode                                   string
	MaxActiveServerPlugins, MaxCachedWebAssetPlugins *float64
	Now                                              func() time.Time
	LogError                                         func(string, error)
}
