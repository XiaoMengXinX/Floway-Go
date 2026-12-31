// Package controlplane assembles the management API on the gateway router.
package controlplane

import (
	"context"
	"io"
	"net/http"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/access"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/accounts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/monitoring"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/plugins"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/proxies"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routes"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/settings"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/transfer"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/upstreams"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type PluginManager interface {
	cpplugins.Manager
	ListPluginsWithContribution(context.Context, string, plugins.Repository) (*j.Array, error)
	LazyActivation() bool
	WithPluginLease(context.Context, plugins.Requirements, func() (plugins.Repository, plugins.FileStore), func() (any, error)) (any, error)
}

var _ PluginManager = (*plugins.PluginManager)(nil)

type Deps struct {
	Repo          *repo.Repo
	Registry      cp.Registry
	PluginManager PluginManager
	ControlRoutes cpplugins.ControlRoutes
	Resolvers     gwruntime.Resolvers
	Fallback      gwruntime.Handler

	Now            func() int64
	UUID           func() string
	Random         func([]byte) error
	Token          func() string
	NotifyDisabled func(context.Context, string, string)
	LogSetup       func(string, string)
	LogError       func(error)
	Output         func(string)
	NoColor        bool
}

// CreateControlPlaneApp returns a router ready for data-plane registration.
// Call release when the app closes to unsubscribe from registry changes.
func CreateControlPlaneApp(d Deps) (mux *routing.Mux, release func()) {
	mux = routing.New(routing.Options{
		Repo: d.Repo, Now: d.Now, Fallback: d.Fallback, LogError: d.LogError, Output: d.Output, NoColor: d.NoColor,
	})
	return mux, CreateControlPlaneRoutes(mux, d)
}

// CreateControlPlaneRoutes attaches the control-plane handlers to an existing
// router. Its caller owns the returned registry subscription cleanup.
func CreateControlPlaneRoutes(m *routing.Mux, d Deps) func() {
	var entropy io.Reader
	if d.Random != nil {
		entropy = randomReader(d.Random)
	}
	routes.RegisterAgentSetup(m, routes.SetupDeps{Repo: d.Repo, Now: d.Now, Random: entropy, Log: d.LogSetup})
	accounts.Register(m, accounts.Deps{
		Repo: d.Repo, Resolvers: d.Resolvers, Now: d.Now, UUID: d.UUID, Random: d.Random, Token: d.Token, NotifyDisabled: d.NotifyDisabled,
	})
	settings.Register(m, settings.Deps{Repo: d.Repo, Now: d.Now, UUID: d.UUID})
	cpplugins.Register(m, cpplugins.Deps{ControlRoutes: d.ControlRoutes, Repo: d.Repo, Resolvers: d.Resolvers, PluginManager: d.PluginManager})
	monitoring.Register(m, monitoring.Deps{Repo: d.Repo, Now: d.Now})
	up := upstreams.Deps{
		Repo: d.Repo, Registry: d.Registry, Resolvers: d.Resolvers, Now: d.Now, UUID: d.UUID, WithUpstreamKind: d.withKind,
	}
	if d.PluginManager != nil && d.PluginManager.LazyActivation() {
		up.WithModelPlugins = d.withPlugins
	}
	upstreams.Register(m, up)
	deps := up.RouteDeps()
	if d.PluginManager != nil {
		deps.ListPluginsWithContribution = func(ctx context.Context, kind string) (*j.Array, error) {
			return d.PluginManager.ListPluginsWithContribution(ctx, kind, plugins.FromRepo(d.Repo))
		}
	}
	release := routes.RegisterUpstreams(m, routes.UpstreamDeps{
		Registry: d.Registry, Routes: deps,
		WithLease: func(r *http.Request, kind string, work func() error) error {
			return d.withKind(r.Context(), kind, func(ctx context.Context) error {
				*r = *r.WithContext(ctx)
				return work()
			})
		},
	}, up.CreateUpstream)
	m.Actions = d.bindLeases(m.Actions)
	proxies.Register(m, proxies.Deps{Repo: d.Repo, UUID: d.UUID})
	cpdump.Register(m, cpdump.Deps{Repo: d.Repo, Resolvers: d.Resolvers})
	access.Register(m, access.Deps{Repo: d.Repo})
	transfer.Register(m, transfer.Deps{
		WithModelPlugins: up.WithModelPlugins, EagerPlugins: d.PluginManager != nil && !d.PluginManager.LazyActivation(),
		Repo: d.Repo, Registry: d.Registry, Resolvers: d.Resolvers, Now: d.Now, WithUpstreamKind: d.withKind, NotifyDisabled: d.NotifyDisabled,
	})
	return release
}

type randomReader func([]byte) error

func (read randomReader) Read(p []byte) (int, error) {
	if err := read(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

type leaseKey struct{}

// The auth middleware gives Actions a request copy before dispatching fixed
// routes. Keep a binding resolver available to each plugin lease.
func (d Deps) bindLeases(next routing.Dispatch) routing.Dispatch {
	return func(w http.ResponseWriter, r *http.Request) (bool, error) {
		resolve := func() *gwruntime.Bindings {
			if d.Resolvers.Bindings == nil {
				return nil
			}
			return d.Resolvers.Bindings(r)
		}
		*r = *r.WithContext(context.WithValue(r.Context(), leaseKey{}, resolve))
		return next(w, r)
	}
}

func (d Deps) withKind(ctx context.Context, kind string, work func(context.Context) error) error {
	return d.withPlugins(ctx, plugins.Requirements{"upstreams": {kind}}, work)
}
func (d Deps) withPlugins(ctx context.Context, requirements plugins.Requirements, work func(context.Context) error) error {
	bindings := sync.OnceValue(func() *gwruntime.Bindings {
		resolve, _ := ctx.Value(leaseKey{}).(func() *gwruntime.Bindings)
		if resolve == nil {
			return nil
		}
		return resolve()
	})
	_, err := d.PluginManager.WithPluginLease(ctx, requirements, func() (plugins.Repository, plugins.FileStore) {
		b := bindings()
		return plugins.FromRepo(b.Repo), b.FileStore
	}, func() (any, error) {
		workCtx := ctx
		if b := bindings(); b != nil {
			workCtx = gwruntime.WithBindings(ctx, b)
		}
		return nil, work(workCtx)
	})
	return err
}

func CreateUpstreamBlueprintBase(defaults shared.Options) *j.Object {
	return upstreams.CreateUpstreamBlueprintBase(defaults)
}
