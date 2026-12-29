// Package app connects the gateway's routes, plugin manager and built-in upstreams.
package app

import (
	"context"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
)

type UpstreamPluginDriver struct {
	registry cp.Registry
	plane    *dataplane.DataPlane
}

func NewUpstreamPluginDriver(registry cp.Registry, plane *dataplane.DataPlane) *UpstreamPluginDriver {
	return &UpstreamPluginDriver{registry, plane}
}

func (*UpstreamPluginDriver) Type() string { return "upstreams" }

func declaredKinds(manifest *jsonx.Object) []string {
	contributions, _ := manifest.Object("contributions")
	upstreams, _ := contributions.Array("upstreams")
	kinds := make([]string, 0, upstreams.Len())
	for _, item := range upstreams.All() {
		kind, _ := item.(*jsonx.Object).String("kind")
		kinds = append(kinds, kind)
	}
	return kinds
}

func (*UpstreamPluginDriver) InspectUsage(ctx context.Context, entries []plugins.ManifestEntry, db plugins.Repository) (map[string]*jsonx.Array, error) {
	refs := make(map[string]*jsonx.Array, len(entries))
	owners := map[string][]*jsonx.Array{}
	for _, entry := range entries {
		list := jsonx.NewArray()
		refs[entry.ID] = list
		for _, kind := range declaredKinds(entry.Manifest) {
			if !core.Registry.IsBuiltin(kind) {
				owners[kind] = append(owners[kind], list)
			}
		}
	}
	if len(owners) == 0 {
		return refs, nil
	}
	rows, err := db.Upstreams.ListMeta(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		lists := owners[row.Kind]
		if len(lists) == 0 {
			continue
		}
		ref := jsonx.NewObject(jsonx.M("contributionType", "upstream"), jsonx.M("contributionId", row.Kind), jsonx.M("resourceId", row.ID), jsonx.M("resourceName", row.Name))
		for _, list := range lists {
			list.Append(ref)
		}
	}
	return refs, nil
}

func (*UpstreamPluginDriver) ValidateUpdate(manifest *jsonx.Object, usage *jsonx.Array) (plugins.UpdateValidationResult, error) {
	declared := declaredKinds(manifest)
	removed := jsonx.NewArray()
	var kinds []string
	for _, item := range usage.All() {
		ref := item.(*jsonx.Object)
		if ref.Field("contributionType") != "upstream" {
			continue
		}
		kind, _ := ref.String("contributionId")
		if slices.Contains(declared, kind) {
			continue
		}
		removed.Append(ref)
		if !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	if removed.Len() == 0 {
		return plugins.UpdateValidationResult{OK: true}, nil
	}
	return plugins.UpdateValidationResult{Error: "Update removes upstream kind(s) still in use: " + strings.Join(kinds, ", "), InUse: removed}, nil
}

func (*UpstreamPluginDriver) ResolveMatchingPluginIDs(ctx context.Context, entries []plugins.ManifestEntry, db plugins.Repository, requirements plugins.Requirements) ([]string, error) {
	needed := map[string]bool{}
	if requirements == nil {
		rows, err := db.Upstreams.ListMeta(ctx)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			needed[row.Kind] = true
		}
	} else {
		for _, kind := range requirements["upstreams"] {
			needed[kind] = true
		}
	}
	ids := []string{}
	if len(needed) == 0 {
		return ids, nil
	}
	for _, entry := range entries {
		for _, kind := range declaredKinds(entry.Manifest) {
			if needed[kind] {
				ids = append(ids, entry.ID)
				break
			}
		}
	}
	return ids, nil
}

func (d *UpstreamPluginDriver) CreateSetupSession(id string, manifest *jsonx.Object) (plugins.ContributionSetupSession, error) {
	return &setupSession{registry: d.registry, id: id, manifest: manifest}, nil
}

func (d *UpstreamPluginDriver) Deactivate(id string) (bool, error) {
	changed, err := core.Registry.ClearPluginOverlay(id)
	if err != nil {
		return false, err
	}
	control, err := d.registry.ClearPluginOverlay(id)
	return changed || control, err
}

func (d *UpstreamPluginDriver) CommitChanges() error {
	_, err := d.plane.RebuildCompiledDataPlane()
	return err
}

var _ plugins.PluginContributionDriver = (*UpstreamPluginDriver)(nil)
