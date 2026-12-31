package core

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// Registration describes a kind of upstream. Functions may be nil where noted.
type Registration struct {
	Kind           string
	DefaultOptions shared.Options
	// OptionDefaultsForRecord, if set, replaces DefaultOptions.
	OptionDefaultsForRecord func(upstream *shared.UpstreamRecord) shared.Options
	CatalogMode             shared.UpstreamCatalogMode
	// RequiresNetworkForModels, if set, overrides what follows from CatalogMode.
	RequiresNetworkForModels       func(upstream *shared.UpstreamRecord) bool
	ModelRefreshPluginRequirements func(*shared.UpstreamRecord) (map[string][]string, error)
	// SameRemoteConnection reports whether two versions of an upstream refer to
	// the same remote service. If nil, they never do.
	SameRemoteConnection func(previous, next *shared.UpstreamRecord) (bool, error)
	// Pipelines holds the supported operations.
	Pipelines map[ProtocolOp]*pipeline.Pipeline
	// GetModels returns the models that the upstream offers.
	GetModels func(ctx context.Context, upstream *shared.UpstreamRecord, request ModelsRequest) ([]shared.Model, error)
	// ProjectManualModels returns the models configured by hand without any
	// network access. It may be nil.
	ProjectManualModels func(upstream *shared.UpstreamRecord, manual []shared.ModelConfig) ([]shared.Model, error)
	// RunScheduledTask is called periodically. It may be nil.
	RunScheduledTask func(ctx context.Context, upstream *shared.UpstreamRecord, task ScheduledTask) error
}

// UpstreamKind implements [shared.Registration].
func (r *Registration) UpstreamKind() string { return r.Kind }

// ModelsRequest holds the services and arguments of [Registration].GetModels.
type ModelsRequest struct {
	Fetcher      httpx.Fetcher
	Repo         *RuntimeRepo
	ManualModels []shared.ModelConfig
}

// Registry holds the kinds of upstreams of the process.
var Registry = shared.NewLayeredRegistry[*Registration]("Upstream", "upstreamRegistry")

// RequiresNetworkForModels reports whether listing the models of an upstream,
// whose kind must be registered, needs the network.
func RequiresNetworkForModels(upstream *shared.UpstreamRecord) (bool, error) {
	registration, err := Registry.Get(upstream.Kind)
	if err != nil {
		return false, err
	}
	return registration.ModelsNeedNetwork(upstream)
}

// HookFailure carries a plugin exception through a single-result driver callback.
type HookFailure struct{ Err error }

// CallHook preserves programming panics and returns plugin exceptions to the caller.
func CallHook[A, R any](hook func(A) R, arg A) (result R, err error) {
	defer func() {
		if v := recover(); v != nil {
			failure, ok := v.(HookFailure)
			if !ok {
				panic(v)
			}
			err = failure.Err
		}
	}()
	return hook(arg), nil
}

func (registration *Registration) ModelsNeedNetwork(upstream *shared.UpstreamRecord) (bool, error) {
	if registration.RequiresNetworkForModels != nil {
		return CallHook(registration.RequiresNetworkForModels, upstream)
	}
	return registration.CatalogMode != shared.LocalManualCatalog, nil
}
