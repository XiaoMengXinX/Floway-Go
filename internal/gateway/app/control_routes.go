package app

import (
	"context"

	"net/http"
	"slices"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type controlEntry struct {
	policy string
	app    host.ControlRoutes
}

type ControlRoutesDriver struct {
	contributionDefaults
	mu     sync.RWMutex
	active map[string]controlEntry
}

func NewControlRoutesDriver() *ControlRoutesDriver {
	return &ControlRoutesDriver{active: map[string]controlEntry{}}
}

func (*ControlRoutesDriver) Type() string { return "controlRoutes" }

func declaredControlRoutes(manifest *j.Object) *j.Object {
	contributions, _ := manifest.Object("contributions")
	routes, _ := contributions.Object("controlRoutes")
	return routes
}

func (*ControlRoutesDriver) ResolveMatchingPluginIDs(_ context.Context, entries []plugins.ManifestEntry, _ plugins.Repository, requirements plugins.Requirements) ([]string, error) {
	var ids []string
	for _, entry := range entries {
		if slices.Contains(requirements["controlRoutes"], entry.ID) && declaredControlRoutes(entry.Manifest) != nil {
			ids = append(ids, entry.ID)
		}
	}
	return ids, nil
}

func (d *ControlRoutesDriver) LookupControlRoutes(id string) (string, func(*http.Request, *j.Object) (http.Handler, error)) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	entry, ok := d.active[id]
	if !ok {
		return "", nil
	}
	return entry.policy, entry.app.Prepare
}

func (d *ControlRoutesDriver) Deactivate(id string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, had := d.active[id]
	delete(d.active, id)
	return had, nil
}

func (d *ControlRoutesDriver) CreateSetupSession(id string, manifest *j.Object) (plugins.ContributionSetupSession, error) {
	return &controlSession{driver: d, id: id, routes: declaredControlRoutes(manifest)}, nil
}

type controlSession struct {
	driver *ControlRoutesDriver
	id     string
	routes *j.Object
	mu     sync.Mutex
	app    *host.ControlRoutes
}

func (s *controlSession) AttachContext(setup *j.Object) error {
	setup.Set("registerControlRoutes", host.ControlRoutesCallback(s.id, s.routes != nil, sessionCallback(s, func(s *controlSession, app host.ControlRoutes) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.app = &app
	})))
	return nil
}

func (s *controlSession) Preflight() (plugins.SessionResult, error) { return s.stage(false), nil }
func (s *controlSession) Activate() (plugins.SessionResult, error)  { return s.stage(true), nil }

func (s *controlSession) stage(activate bool) plugins.SessionResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := plugins.SessionResult{HasDeclaredContributions: s.routes != nil, HasActiveContributions: s.app != nil, Diagnostics: j.NewArray()}
	if s.routes != nil && s.app == nil {
		result.HasErrors = true
		message := `Plugin "` + s.id + `" declared contributions.controlRoutes in manifest.json but did not call registerControlRoutes() during setup().`
		result.Diagnostics.Append(j.NewObject(j.M("side", "server"), j.M("severity", "error"), j.M("code", setupThrow), j.M("message", message), j.M("detail", "controlRoutes")))
	}
	if activate {
		if s.app == nil {
			result.OverlayChanged, _ = s.driver.Deactivate(s.id)
		} else {
			policy, _ := s.routes.String("auth")
			s.driver.mu.Lock()
			entry := controlEntry{policy, *s.app}
			result.OverlayChanged = s.driver.active[s.id] != entry
			s.driver.active[s.id] = entry
			s.driver.mu.Unlock()
		}
	}
	return result
}
