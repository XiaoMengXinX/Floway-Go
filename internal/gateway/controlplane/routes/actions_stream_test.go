package routes

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
)

type failingStreamAction struct{ http.Handler }

func (a failingStreamAction) PrepareAction(*http.Request) (int, http.Header, func(http.ResponseWriter) error, error) {
	return 200, nil, func(w http.ResponseWriter) error {
		_, _ = w.Write([]byte("A"))
		return errors.New("boom")
	}, nil
}

func TestActionStreamFailure(t *testing.T) {
	registry, err := cp.NewRegistry(&cp.Registration{Kind: "demo", CreateRoutes: func(cp.RouteDeps) http.Handler {
		mux := http.NewServeMux()
		mux.Handle("GET /pick", failingStreamAction{})
		return mux
	}})
	if err != nil {
		t.Fatal(err)
	}
	dispatch, closeRoutes := (UpstreamDeps{Registry: registry}).dynamicActions()
	defer closeRoutes()
	w := httptest.NewRecorder()
	defer func() {
		if v := recover(); v != http.ErrAbortHandler || w.Code != 200 || w.Body.String() != "A" {
			t.Fatalf("panic = %v, response = %d %q", v, w.Code, w.Body.String())
		}
	}()
	dispatch(w, httptest.NewRequest("GET", "/api/upstreams/demo/pick", nil))
}
