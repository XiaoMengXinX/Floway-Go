package routes_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routes"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
)

func TestConcurrentActions(t *testing.T) {
	s := cptest.New(&testvec.Case{TB: t, Raw: j.NewObject()})
	var builds atomic.Int64
	reg := &cp.Registration{Kind: "example", CreateRoutes: func(cp.RouteDeps) http.Handler {
		builds.Add(1)
		mux := http.NewServeMux()
		mux.HandleFunc("GET /session", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, gwruntime.SessionIDFromContext(r.Context()))
		})
		return mux
	}}
	lease := func(r *http.Request, kind string, work func() error) error {
		if kind != "example" {
			t.Errorf("leased %q", kind)
		}
		if _, err := s.Registry.SetPluginOverlay("actions", []*cp.Registration{reg}); err != nil {
			return err
		}
		return work()
	}
	t.Cleanup(routes.RegisterUpstreams(s.Mux, routes.UpstreamDeps{Registry: s.Registry, WithLease: lease}, nil))
	var group sync.WaitGroup
	for _, session := range []string{"sess-alice", "sess-bob", "sess-carol", "sess-admin"} {
		group.Go(func() {
			req := httptest.NewRequest("GET", "/api/upstreams/example/session", nil)
			req.Header.Set("X-Floway-Session", session)
			w := httptest.NewRecorder()
			s.Mux.ServeHTTP(w, req)
			if w.Code != 200 || w.Body.String() != session {
				t.Errorf("session %q: %d %q", session, w.Code, w.Body.String())
			}
		})
	}
	group.Wait()
	if n := builds.Load(); n != 1 {
		t.Errorf("created %d action apps, want one", n)
	}
}

func TestCreateLease(t *testing.T) {
	s := cptest.New(&testvec.Case{TB: t, Raw: j.NewObject()})
	var kinds []string
	lease := func(_ *http.Request, kind string, work func() error) error {
		kinds = append(kinds, kind)
		if _, err := s.Registry.SetPluginOverlay("example", []*cp.Registration{{Kind: "extra"}}); err != nil {
			return err
		}
		return work()
	}
	t.Cleanup(routes.RegisterUpstreams(s.Mux, routes.UpstreamDeps{Registry: s.Registry, WithLease: lease}, nil))
	for _, input := range []struct{ body, expected string }{
		{`{"kind":""}`, "kind must be one of: custom, azure, ollama, stub"},
		{`{"kind":" "}`, "kind must be one of: custom, azure, ollama, stub, extra"},
		{`{"kind":"extra"}`, "Invalid input: expected string, received undefined"},
	} {
		req := httptest.NewRequest("POST", "/api/upstreams", strings.NewReader(input.body))
		req.Header.Set("X-Floway-Session", "sess-admin")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.Mux.ServeHTTP(w, req)
		if w.Code != 400 || w.Body.String() != `{"error":"`+input.expected+`"}` {
			t.Errorf("%s: %d %s", input.body, w.Code, w.Body.String())
		}
	}
	if len(kinds) != 2 || kinds[0] != " " || kinds[1] != "extra" {
		t.Errorf("leased kinds %q", kinds)
	}
}
