package dataplane

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestModelsLoadErrorBeforeInvalidQuery(t *testing.T) {
	settings := contracts.ResolveClientSettings(nil, nil, nil)
	ctx := gwruntime.WithAuth(t.Context(), gwruntime.AuthVars{
		User: &repo.User{ID: 1}, APIKey: &repo.APIKey{}, ClientSettings: &settings,
	})
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://gw.test/v1/models?provider=", nil)
	r.Header.Set("User-Agent", "pi/1")
	w := httptest.NewRecorder()
	if err := serveModelsRoute(w, r, "models", MountDataPlaneOptions{}); err != nil {
		t.Fatal(err)
	}
	if w.Code != 502 {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	value, err := jsonx.Parse(w.Body.String())
	if err != nil {
		t.Fatal(err)
	}
	detail, _ := value.(*jsonx.Object).Object("error")
	if detail == nil || detail.Field("type") != "internal_error" || detail.Field("message") != "GatewayRuntimeBindings resolver not initialized — call initGatewayRuntimeBindingsResolver() at platform startup" {
		t.Fatalf("body %s", w.Body.String())
	}
}
