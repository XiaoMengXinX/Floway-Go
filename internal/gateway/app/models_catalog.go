package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/models"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type ModelsCatalogPluginDriver struct {
	contributionDefaults
	registry *models.Registry
}

func NewModelsCatalogPluginDriver(registry *models.Registry) *ModelsCatalogPluginDriver {
	return &ModelsCatalogPluginDriver{registry: registry}
}

func (*ModelsCatalogPluginDriver) Type() string { return "modelsCatalog" }

func declaredModelsCatalog(manifest *jsonx.Object) *jsonx.Object {
	contributions, _ := manifest.Object("contributions")
	catalog, _ := contributions.Object("modelsCatalog")
	return catalog
}

func (*ModelsCatalogPluginDriver) ResolveMatchingPluginIDs(_ context.Context, entries []plugins.ManifestEntry, _ plugins.Repository, requirements plugins.Requirements) ([]string, error) {
	ids := []string{}
	if requirements != nil {
		wanted := requirements["modelsCatalog"]
		if len(wanted) == 0 {
			return ids, nil
		}
		if !slices.Contains(wanted, "*") {
			return nil, fmt.Errorf("Unsupported modelsCatalog lease requirement: %s", strings.Join(wanted, ", "))
		}
	}
	for _, e := range entries {
		if declaredModelsCatalog(e.Manifest) != nil {
			ids = append(ids, e.ID)
		}
	}
	return ids, nil
}

func (d *ModelsCatalogPluginDriver) Deactivate(id string) (bool, error) {
	return d.registry.Replace(id, nil), nil
}

func (d *ModelsCatalogPluginDriver) CreateSetupSession(id string, manifest *jsonx.Object) (plugins.ContributionSetupSession, error) {
	return &modelsCatalogSession{registry: d.registry, plugin: id, declared: declaredModelsCatalog(manifest)}, nil
}

type modelsCatalogSession struct {
	registry               *models.Registry
	plugin                 string
	declared               *jsonx.Object
	mu                     sync.Mutex
	transforms, formatters [][]any
	setup                  *jsonx.Object
}

func (s *modelsCatalogSession) AttachContext(setup *jsonx.Object) error {
	s.setup = setup
	setup.Set("registerModelsTransform", host.SetupCallback(sessionCallback(s, func(s *modelsCatalogSession, args []any) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.transforms = append(s.transforms, args)
	})))
	setup.Set("registerModelsFormatter", host.SetupCallback(sessionCallback(s, func(s *modelsCatalogSession, args []any) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.formatters = append(s.formatters, args)
	})))
	return nil
}

func (s *modelsCatalogSession) Preflight() (plugins.SessionResult, error) { return s.stage(false) }
func (s *modelsCatalogSession) Activate() (plugins.SessionResult, error)  { return s.stage(true) }

func (s *modelsCatalogSession) stage(activate bool) (plugins.SessionResult, error) {
	s.mu.Lock()
	transforms, formatters := s.transforms, s.formatters
	s.mu.Unlock()
	diagnostics := jsonx.NewArray()
	report := func(message, id string) {
		item := jsonx.NewObject(jsonx.M("side", "server"), jsonx.M("severity", "error"), jsonx.M("code", setupThrow), jsonx.M("message", message))
		if id != "" {
			item.Set("detail", id)
		}
		diagnostics.Append(item)
	}
	var hooks []models.Hook
	for _, group := range []struct {
		kind, method string
		calls        [][]any
	}{
		{"transform", "registerModelsTransform", transforms},
		{"formatter", "registerModelsFormatter", formatters},
	} {
		declared, _ := s.declared.Array(group.kind + "s")
		orders := map[string]float64{}
		for _, v := range declared.All() {
			entry := v.(*jsonx.Object)
			id, _ := entry.String("id")
			order, _ := entry.Number("order")
			orders[id] = order.Float64()
		}
		seen := map[string]bool{}
		for _, args := range group.calls {
			var id string
			var handler any
			if len(args) > 0 {
				id, _ = args[0].(string)
			}
			if len(args) > 1 {
				handler = args[1]
			}
			order, ok := orders[id]
			switch {
			case id == "":
				report(fmt.Sprintf(`Plugin "%s" called %s() with a non-string or empty id.`, s.plugin, group.method), "")
			case !ok:
				report(fmt.Sprintf(`Plugin "%s" registered models catalog %s "%s" which is not declared in manifest.json contributions.modelsCatalog.%ss.`, s.plugin, group.kind, id, group.kind), id)
			case seen[id]:
				report(fmt.Sprintf(`Plugin "%s" registered duplicate models catalog %s "%s".`, s.plugin, group.kind, id), id)
			default:
				seen[id] = true
				hook := models.Hook{PluginID: s.plugin, ID: id, Order: order, Setup: s.setup}
				if group.kind == "transform" {
					hook.Transform, _ = handler.(*host.Function)
					if hook.Transform == nil {
						report(fmt.Sprintf(`Models catalog transform "%s" must be a function.`, id), id)
						continue
					}
				} else {
					var err error
					hook.Formatter, err = host.ModelsFormatter(handler)
					if err != nil {
						return plugins.SessionResult{}, err
					}
					_, match := hook.Formatter.Field("match").(*host.Function)
					_, format := hook.Formatter.Field("format").(*host.Function)
					if !match || !format {
						report(fmt.Sprintf(`Models catalog formatter "%s" must be an object with match(ctx) and format(entries, ctx) functions.`, id), id)
						continue
					}
				}
				hooks = append(hooks, hook)
			}
		}
		for _, v := range declared.All() {
			id, _ := v.(*jsonx.Object).String("id")
			if !seen[id] {
				report(fmt.Sprintf(`Plugin "%s" declared models catalog %s "%s" in manifest.json but did not register it during setup().`, s.plugin, group.kind, id), id)
			}
		}
	}
	result := plugins.SessionResult{HasDeclaredContributions: s.declared != nil, HasActiveContributions: len(hooks) > 0, HasErrors: diagnostics.Len() > 0, Diagnostics: diagnostics}
	if activate {
		result.OverlayChanged = s.registry.Replace(s.plugin, hooks)
	}
	return result, nil
}
