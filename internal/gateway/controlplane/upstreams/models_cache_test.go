package upstreams_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	up "github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/upstreams"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestGetUpstreamModelCacheByCatalog(t *testing.T) {
	const custom = "up_custom"
	for _, tc := range []struct {
		name, id, update string
		count, cached    int
		remote           bool
	}{
		{"configured manual with stale automatic models", custom, "config_json=json_set(config_json, '$.modelsFetch.enabled', json('false'))", 3, 0, false},
		{"local manual without a timestamp", "up_azure", "models_cache_fetched_at=NULL", 1, 0, false},
		{"remote with stored automatic models", custom, "models_cache_fetched_at=100", 3, 4, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := cptest.New(&testvec.Case{TB: t, Raw: j.NewObject()})
			_, err := s.DB.Exec(`UPDATE upstreams SET `+tc.update+`, models_cache_error_message='stored error',
				models_cache_error_at=200, models_cache_failure_count=2 WHERE id=?`, tc.id)
			if err != nil {
				t.Fatal(err)
			}
			up.Register(s.Mux, dependencies(s))
			r := httptest.NewRequest(http.MethodGet, "/api/upstreams/"+tc.id, nil)
			r.Header.Set("X-Floway-Session", "sess-admin")
			w := httptest.NewRecorder()
			s.Mux.ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("status=%d, body=%s", w.Code, w.Body)
			}
			value, err := j.Parse(w.Body.String())
			if err != nil {
				t.Fatal(err)
			}
			out := value.(*j.Object)
			var at, last j.Value
			if tc.remote {
				at = j.Int(100)
				last = j.NewObject(j.M("message", "stored error"), j.M("at", j.Int(200)))
			}
			wantCache := j.NewObject(j.M("fetchedAt", at), j.M("lastError", last), j.M("modelCount", j.Int(int64(tc.count))))
			if got := out.Field("modelsCache"); !j.Equal(got, wantCache) {
				t.Errorf("modelsCache: got %v, want %v", got, wantCache)
			}
			if got, ok := out.Array("cachedModels"); !ok || got.Len() != tc.cached {
				t.Errorf("cachedModels: got %v, want an array with %d entries", out.Field("cachedModels"), tc.cached)
			}
		})
	}
}
