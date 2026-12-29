package controlplane_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
)

func TestSharedRouter(t *testing.T) {
	t.Parallel()
	registry, err := cp.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	db := &repo.Repo{}
	var logs []string
	mux, release := controlplane.CreateControlPlaneApp(controlplane.Deps{
		Repo: db, Registry: registry, PluginManager: plugins.NewPluginManager(nil, plugins.PluginManagerOptions{}),
		Output: func(line string) { logs = append(logs, line) }, NoColor: true, Now: func() int64 { return 0 },
		Fallback: gwruntime.ControlPlaneAuthMiddleware(db, routing.NotFound),
	})
	t.Cleanup(release)
	mux.Public("GET", "/v1/models/:id", func(w http.ResponseWriter, r *http.Request) error {
		_, err := w.Write([]byte(r.PathValue("id")))
		return err
	})
	for _, tc := range []struct {
		method, path string
		status       int
		body         string
	}{
		{"GET", "/api/health", 200, `{"status":"ok","service":"floway"}`},
		{"GET", "/v1/models/a%2Fb", 200, "a/b"},
		{"HEAD", "/v1/models/item", 200, ""},
		{"OPTIONS", "/v1/models/item", 204, ""},
		{"GET", "/unmatched", 401, `{"error":"Unauthorized"}`},
	} {
		logs = nil
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil))
		if w.Code != tc.status || w.Body.String() != tc.body || w.Header().Get("Access-Control-Allow-Origin") != "*" {
			t.Errorf("%s %s: got %d %s %v", tc.method, tc.path, w.Code, w.Body, w.Header())
		}
		if len(logs) != 2 || logs[0] != "<-- "+tc.method+" "+tc.path || !strings.HasSuffix(logs[1], " 0ms") {
			t.Errorf("logs: %q", logs)
		}
	}
	logs = nil
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/api/setup/"+strings.Repeat("a", 43)+"/other", nil))
	if w.Code != 404 || len(logs) != 0 || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("setup status=%d logs=%q headers=%v", w.Code, logs, w.Header())
	}
}
