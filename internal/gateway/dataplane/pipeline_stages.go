package dataplane

import (
	"cmp"
	"maps"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

type PluginStage struct {
	ID, Anchor string
	Order      int64
	Routes     []string
	Step       pipeline.Stage
}

func (s PluginStage) Matches(route string) bool {
	return len(s.Routes) == 0 || slices.Contains(s.Routes, route)
}

type StageFailure struct {
	Route string
	Err   error
}

type stageSnapshot map[string]common.RoutePluginAnchors

func (d *DataPlane) snapshot(replace string, stages []PluginStage) stageSnapshot {
	all := slices.Clone(stages)
	for id, overlay := range d.overlays {
		if id != replace {
			all = append(all, overlay...)
		}
	}
	return snapshotOf(all)
}

func snapshotOf(all []PluginStage) stageSnapshot {
	slices.SortFunc(all, func(a, b PluginStage) int {
		return cmp.Or(cmp.Compare(a.Order, b.Order), cmp.Compare(a.ID, b.ID))
	})
	out := stageSnapshot{}
	for _, stage := range all {
		routes := stage.Routes
		if len(routes) == 0 {
			routes = httpRouteKeys
		}
		for _, key := range routes {
			a := out[key]
			switch stage.Anchor {
			case "before-read-body":
				a.BeforeReadBody = append(a.BeforeReadBody, stage.Step)
			case "after-parse":
				a.AfterParse = append(a.AfterParse, stage.Step)
			case "after-routing":
				a.AfterRouting = append(a.AfterRouting, stage.Step)
			case "per-attempt":
				a.PerAttempt = append(a.PerAttempt, stage.Step)
			}
			out[key] = a
		}
	}
	return out
}

// Route builders use MustCompose for static graphs. Dynamic stage declarations
// can fail composition before the compiler checks their record contracts.
func (s stageSnapshot) compile(key string, route common.GatewayHTTPRoute) (result common.CompiledGatewayHTTPRoute, err error) {
	defer func() {
		if v := recover(); v != nil {
			e, ok := v.(error)
			if !ok {
				panic(v)
			}
			err = e
		}
	}()
	return compileHTTPRoute(route, s[key])
}

func (d *DataPlane) PreparePluginStages(id string, stages []PluginStage, apply bool) (bool, []StageFailure) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(stages) == 0 {
		return apply && d.clearPluginStages(id), nil
	}
	combined := d.snapshot(id, stages)
	own := snapshotOf(slices.Clone(stages))
	prepared := map[string]common.CompiledGatewayHTTPRoute{}
	var failures []StageFailure
	for _, key := range httpRouteKeys {
		a, ok := own[key]
		if !ok {
			continue
		}
		route := d.graph.HTTPRoutes[key]
		compiled, err := combined.compile(key, route)
		if err == nil && combined[key].Count() != a.Count() {
			_, err = own.compile(key, route)
		}
		if err != nil {
			failures = append(failures, StageFailure{key, err})
		} else {
			prepared[key] = compiled
		}
	}
	if !apply {
		return false, failures
	}
	if len(failures) > 0 {
		return d.clearPluginStages(id), failures
	}
	if slices.EqualFunc(d.overlays[id], stages, func(a, b PluginStage) bool {
		return a.ID == b.ID && a.Anchor == b.Anchor && a.Order == b.Order && a.Step == b.Step && slices.Equal(a.Routes, b.Routes)
	}) {
		return false, nil
	}
	d.clearPluginStages(id)
	d.overlays[id] = stages
	maps.Copy(d.prepared, prepared)
	return true, nil
}

func (d *DataPlane) clearPluginStages(id string) bool {
	previous, ok := d.overlays[id]
	for _, stage := range previous {
		for key := range d.prepared {
			if stage.Matches(key) {
				delete(d.prepared, key)
			}
		}
	}
	delete(d.overlays, id)
	return ok
}

func (d *DataPlane) ClearPluginStages(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.clearPluginStages(id)
}

func (d *DataPlane) CommitPluginStages() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.baseline == nil {
		_, err := d.publish()
		return err
	}
	_, err := d.publishStages()
	return err
}

func (d *DataPlane) publishStages() (*CompiledDataPlane, error) {
	if len(d.overlays) == 0 {
		d.cached.Store(d.baseline)
		return d.baseline, nil
	}
	next := *d.baseline
	next.HTTPRoutes = maps.Clone(d.baseline.HTTPRoutes)
	snapshot := d.snapshot("", nil)
	for _, key := range httpRouteKeys {
		if _, ok := snapshot[key]; !ok {
			continue
		}
		route, ok := d.prepared[key]
		if !ok {
			var err error
			route, err = snapshot.compile(key, d.graph.HTTPRoutes[key])
			if err != nil {
				return nil, err
			}
			d.prepared[key] = route
		}
		next.HTTPRoutes[key] = route
	}
	d.cached.Store(&next)
	return &next, nil
}
