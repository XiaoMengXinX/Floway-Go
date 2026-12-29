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

func TestModelsValidatesQueryBeforeBindings(t *testing.T) {
	calls := 0
	resolvers := gwruntime.Resolvers{Bindings: func(*http.Request) *gwruntime.Bindings {
		calls++
		return &gwruntime.Bindings{}
	}}
	settings := contracts.ResolveClientSettings(nil, nil, nil)
	ctx := gwruntime.WithAuth(t.Context(), gwruntime.AuthVars{
		User: &repo.User{ID: 1}, APIKey: &repo.APIKey{}, ClientSettings: &settings,
	})
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://gw.test/v1/models?provider=", nil)
	r.Header.Set("User-Agent", "pi/1")
	w := httptest.NewRecorder()
	if err := serveModelsRoute(w, r, "models", resolvers); err != nil {
		t.Fatal(err)
	}
	if w.Code != 400 || calls != 0 {
		t.Fatalf("status %d resolver calls %d body %s", w.Code, calls, w.Body.String())
	}
	value, err := jsonx.Parse(w.Body.String())
	if err != nil {
		t.Fatal(err)
	}
	detail, _ := value.(*jsonx.Object).Object("error")
	if detail == nil || detail.Field("type") != "invalid_request_error" || detail.Field("message") != "Invalid provider identifier" {
		t.Fatalf("body %s", w.Body.String())
	}
}
