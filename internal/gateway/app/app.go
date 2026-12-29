package app

import (
	"context"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
)

type Options struct {
	Now                  func() time.Time
	Assertions           pipeline.AssertionMode
	Repo                 *repo.Repo
	Resolvers            gwruntime.Resolvers
	PluginManagerOptions plugins.PluginManagerOptions
}

type App struct {
	*routing.Mux
	PluginManager *plugins.PluginManager
	release       func()
}

func (a *App) Close() { a.release() }

func CreateApp(options Options) (*App, error) {
	registry, err := cp.NewRegistry(BuiltinUpstreamRegistrations...)
	if err != nil {
		return nil, err
	}
	plane := dataplane.New()
	driver := NewUpstreamPluginDriver(registry, plane)
	opts := options.PluginManagerOptions
	opts.HostImport = host.ServerImport
	manager := plugins.NewPluginManager([]plugins.PluginContributionDriver{driver}, opts)
	var now func() int64
	if options.Now != nil {
		now = func() int64 { return options.Now().UnixMilli() }
	}
	mux, release := controlplane.CreateControlPlaneApp(controlplane.Deps{
		Now:  now,
		Repo: options.Repo, Registry: registry, PluginManager: manager, Resolvers: options.Resolvers,
		Fallback: gwruntime.ControlPlaneAuthMiddleware(options.Repo, routing.NotFound),
	})
	mount := dataplane.MountDataPlaneOptions{Resolvers: options.Resolvers, Assertions: options.Assertions, Now: options.Now}
	if opts.ActivationMode == "lazy" {
		mount.WithUpstreamKind = func(ctx context.Context, kind string, b *gwruntime.Bindings, run func(context.Context) error) error {
			_, err := manager.WithPluginLease(ctx, plugins.Requirements{"upstreams": {kind}}, func() (plugins.Repository, plugins.FileStore) {
				return plugins.FromRepo(b.Repo), b.FileStore
			}, func() (any, error) { return nil, run(ctx) })
			return err
		}
	}
	if err := plane.MountDataPlane(mux, mount); err != nil {
		release()
		return nil, err
	}
	return &App{Mux: mux, PluginManager: manager, release: release}, nil
}
