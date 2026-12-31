package catalog

import (
	"context"
	"maps"

	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type WithModelPlugins func(context.Context, map[string][]string, func(context.Context) error) error

func modelRequirements(reg *core.Registration, u *shared.UpstreamRecord) (map[string][]string, error) {
	if reg == nil || reg.ModelRefreshPluginRequirements == nil {
		return nil, nil
	}
	return reg.ModelRefreshPluginRequirements(u)
}

func (lease WithModelPlugins) withDependencies(ctx context.Context, u *shared.UpstreamRecord, work func(context.Context) error) error {
	if lease == nil {
		return work(ctx)
	}
	reg, _ := core.Registry.Find(u.Kind)
	requirements, err := modelRequirements(reg, u)
	if err != nil {
		return err
	}
	if len(requirements) == 0 {
		return work(ctx)
	}
	return lease(ctx, requirements, work)
}

// Refresh leases the kind and its dependencies together when the registration
// is known. A lazy upstream first needs its own lease to expose its hook.
func (lease WithModelPlugins) Refresh(ctx context.Context, u *shared.UpstreamRecord, withKind WithUpstreamKind, work func(context.Context) error) error {
	reg, ok := core.Registry.Find(u.Kind)
	if !ok && lease != nil {
		return lease(ctx, map[string][]string{"upstreams": {u.Kind}}, func(ctx context.Context) error { return lease.withDependencies(ctx, u, work) })
	}
	requirements, err := modelRequirements(reg, u)
	if err != nil {
		return err
	}
	if lease == nil {
		if withKind == nil {
			return work(ctx)
		}
		return withKind(ctx, u.Kind, work)
	}
	combined := make(map[string][]string, len(requirements)+1)
	maps.Copy(combined, requirements)
	combined["upstreams"] = []string{u.Kind}
	return lease(ctx, combined, work)
}
