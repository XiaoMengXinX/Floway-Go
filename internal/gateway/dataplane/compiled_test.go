package dataplane

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type publicHandlers map[string]gwruntime.Handler

func (h publicHandlers) Public(method, path string, handler gwruntime.Handler) {
	h[method+" "+path] = handler
}

func testGraph(status int) Pipelines {
	p := upstreamForTest(core.OpenAIResponses, core.UpstreamOpenAIResponsesRequest)
	routes := make(map[string]common.GatewayHTTPRoute)
	for _, key := range httpRouteKeys {
		routes[key] = common.DefineHTTPRoute(p, func(common.HostError) pipeline.Record {
			return common.JSONErrorHTTPResponse(status, key, nil)
		})
	}
	return Pipelines{p, p, p, p, p, p, p, routes}
}

func TestCompiledPublication(t *testing.T) {
	plane := NewDataPlane(testGraph(418))
	handlers := publicHandlers{}
	if err := plane.MountDataPlane(handlers, MountDataPlaneOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, route := range contracts.PublicDataPlaneRoutes {
		for _, path := range route.Paths {
			if handlers[route.Method+" "+path] == nil {
				t.Errorf("missing %s %s", route.Method, path)
			}
		}
	}
	initial, err := plane.GetCompiledDataPlane()
	if err != nil {
		t.Fatal(err)
	}
	first := handlers["POST /v1/responses"]
	alias := handlers["POST /azure-api.codex/responses"]
	check := func(handler gwruntime.Handler, status int) {
		t.Helper()
		out := httptest.NewRecorder()
		if err := handler(out, httptest.NewRequest(http.MethodPost, "/v1/responses", nil)); err != nil {
			t.Fatal(err)
		}
		if out.Code != status || out.Body.String() != `"openaiResponses"` {
			t.Fatalf("status %d body %q", out.Code, out.Body.String())
		}
	}
	check(first, 418)
	plane.graph = testGraph(409)
	delete(plane.graph.HTTPRoutes, "geminiDecisions")
	if _, err := plane.RebuildCompiledDataPlane(); err == nil {
		t.Fatal("incomplete route graph compiled")
	}
	if current, _ := plane.GetCompiledDataPlane(); current != initial {
		t.Fatal("failed rebuild replaced snapshot")
	}
	check(alias, 418)
	plane.graph = testGraph(409)
	if next, err := plane.RebuildCompiledDataPlane(); err != nil || next == initial {
		t.Fatalf("rebuild: %v", err)
	}
	check(first, 409)
	check(alias, 409)
	plane.ResetCompiledDataPlaneForTesting()
	check(first, 409)
}

func TestMountChecksGraphBeforeRegistration(t *testing.T) {
	plane := NewDataPlane(testGraph(400))
	plane.graph.OpenAIResponsesWebSocket = nil
	handlers := publicHandlers{}
	if err := plane.MountDataPlane(handlers, MountDataPlaneOptions{}); err == nil || len(handlers) != 0 {
		t.Fatalf("mount error %v, handlers %d", err, len(handlers))
	}
}
