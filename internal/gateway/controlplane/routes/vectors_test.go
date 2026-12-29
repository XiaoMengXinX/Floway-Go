package routes_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routes"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestRoutes(t *testing.T) {
	handlers := testvec.Handlers{}
	for _, file := range []string{"actions", "agent-setup", "cors", "errors", "gates", "kinds", "logger", "not-found", "public", "registry", "setupPaths", "validation"} {
		handlers[file] = runRoute
	}
	testvec.RunWith(t, testvec.Options{Markers: cptest.Markers}, handlers)
}

func runRoute(c *testvec.Case) {
	if c.Raw.Field("symbol") == "AGENT_SETUP_ROUTE_PATH" {
		c.Check(routes.AgentSetupRoutePath, nil)
		return
	}
	s := cptest.New(c)
	if c.Raw.Field("builtin") == true {
		registerBuiltins(c, s)
	}
	manager := &scenarioManager{PluginManager: plugins.NewPluginManager(nil, plugins.PluginManagerOptions{}), s: s}
	if fixture, ok := c.Raw.Object("plugins"); ok {
		manager.reports, _ = fixture.Array("listReports")
	}
	c.Cleanup(controlplane.CreateControlPlaneRoutes(s.Mux, controlplane.Deps{
		Repo: s.Repo, Registry: s.Registry, PluginManager: manager, Resolvers: s.Resolvers,
		Now: s.Now, UUID: s.UUID, Random: s.Random, Token: s.Token, NotifyDisabled: s.NotifyDisabled,
		LogSetup: func(msg, details string) { s.Log(msg, details) },
	}))
	s.Run(c)
}

type scenarioManager struct {
	*plugins.PluginManager
	s       *cptest.Scenario
	reports *j.Array
}

func (m *scenarioManager) ListReports(context.Context, plugins.Repository) (*j.Array, error) {
	m.s.Trace("listReports")
	return m.reports, nil
}

func TestLazyLeaseBindings(t *testing.T) {
	s := cptest.New(&testvec.Case{TB: t, Raw: j.NewObject()})
	manager := plugins.NewPluginManager(nil, plugins.PluginManagerOptions{ActivationMode: "lazy"})
	var sessions []string
	rs := s.Resolvers
	rs.Bindings = func(r *http.Request) *gwruntime.Bindings {
		sessions = append(sessions, gwruntime.SessionIDFromContext(r.Context()))
		return s.Bindings
	}
	mux, release := controlplane.CreateControlPlaneApp(controlplane.Deps{
		Repo: s.Repo, Registry: s.Registry, PluginManager: manager, Resolvers: rs, Output: func(string) {},
	})
	t.Cleanup(release)
	for _, tc := range []struct {
		session, method, path, body string
		status                      int
	}{
		{"sess-alice", "GET", "/api/upstreams/stub/whoami", "", 200},
		{"sess-bob", "GET", "/api/upstreams/blueprint?kind=stub", "", 403},
		{"sess-admin", "GET", "/api/upstreams/blueprint?kind=stub", "", 200},
		{"sess-carol", "POST", "/api/upstreams", `{"kind":"stub"}`, 400},
	} {
		req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("X-Floway-Session", tc.session)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Errorf("%s %s: got %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
	if !slices.Equal(sessions, []string{"sess-alice", "sess-admin", "sess-carol"}) {
		t.Errorf("lease sessions: %v", sessions)
	}
}
