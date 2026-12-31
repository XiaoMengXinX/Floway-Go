package app

import (
	"context"
	"net/http"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/models"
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
	ScheduledJobs *ScheduledJobsDriver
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
	jobs := NewScheduledJobsDriver()
	control := NewControlRoutesDriver()
	modelRegistry := &models.Registry{}
	manager := plugins.NewPluginManager([]plugins.PluginContributionDriver{
		driver, &customMetadataDriver{}, NewModelsCatalogPluginDriver(modelRegistry), NewPipelineStagesDriver(plane), jobs, control,
	}, opts)
	var now func() int64
	if options.Now != nil {
		now = func() int64 { return options.Now().UnixMilli() }
	}
	mux, release := controlplane.CreateControlPlaneApp(controlplane.Deps{
		Now: now, ControlRoutes: control,
		Repo: options.Repo, Registry: registry, PluginManager: manager, Resolvers: options.Resolvers,
		Fallback: gwruntime.ControlPlaneAuthMiddleware(options.Repo, routing.NotFound),
	})
	mount := dataplane.MountDataPlaneOptions{ModelsCatalog: modelRegistry, Resolvers: options.Resolvers, Assertions: options.Assertions, Now: options.Now}
	if opts.ActivationMode == "lazy" {
		mount.WithPipelineStages = pipelineStagesLease(manager)
		mount.WithModelsCatalog = func(r *http.Request, run func() error) error {
			_, err := manager.WithPluginLease(r.Context(), plugins.Requirements{"modelsCatalog": {"*"}}, func() (plugins.Repository, plugins.FileStore) {
				b := options.Resolvers.Bindings(r)
				return plugins.FromRepo(b.Repo), b.FileStore
			}, func() (any, error) { return nil, run() })
			return err
		}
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
	return &App{Mux: mux, ScheduledJobs: jobs, PluginManager: manager, release: release}, nil
}
