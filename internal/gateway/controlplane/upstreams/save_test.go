package upstreams_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	up "github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/upstreams"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func TestRouteSaveUsesOriginalVersion(t *testing.T) {
	s := cptest.New(&testvec.Case{TB: t, Raw: j.NewObject(j.M("random", j.NewArray("0100000000000000", "0200000000000000")))})
	ctx := t.Context()
	row, err := s.Repo.Upstreams.GetByID(ctx, "up_stub")
	if err != nil {
		t.Fatal(err)
	}
	deps := dependencies(s).RouteDeps()
	result := make(chan error, 2)
	for _, name := range []string{"first", "second"} {
		go func() {
			next := row.UpstreamRecord
			next.Name = name
			_, err := deps.SaveUpstream(ctx, cp.Change{Previous: &row.UpstreamRecord, PreviousVersion: row.Version, PreviousModelsCache: row.ModelsCache, Next: &next, Scheduler: s.Schedule})
			result <- err
		}()
	}
	first, second := <-result, <-result
	if second == nil {
		first, second = second, first
	}
	var conflict *zodx.RequestError
	if first != nil || !errors.As(second, &conflict) || conflict.Status != 409 || conflict.Message != "Upstream up_stub changed concurrently" {
		t.Fatalf("expected one save and one conflict, got %v and %v", first, second)
	}
}

func TestBackgroundRefreshOutlivesRequest(t *testing.T) {
	s := cptest.New(&testvec.Case{TB: t, Raw: j.NewObject(j.M("random", j.NewArray("0100000000000000")))})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	row, err := s.Repo.Upstreams.GetByID(ctx, "up_stub")
	if err != nil {
		t.Fatal(err)
	}
	d := dependencies(s)
	start := make(chan struct{})
	var wait func()
	var refreshed bool
	d.WithUpstreamKind = func(bg context.Context, kind string, run func(context.Context) error) error {
		<-start
		refreshed = kind == row.Kind && bg.Err() == nil
		return nil
	}
	next := row.UpstreamRecord
	next.OptionOverrides = j.NewObject(j.M("stripPromptCacheKey", true))
	_, err = d.RouteDeps().SaveUpstream(ctx, cp.Change{Previous: &row.UpstreamRecord, PreviousVersion: row.Version, PreviousModelsCache: row.ModelsCache, Next: &next, Scheduler: func(work func()) { wait = work }})
	cancel()
	close(start)
	if err != nil {
		t.Fatal(err)
	}
	if wait == nil {
		t.Fatal("refresh was not scheduled")
	}
	wait()
	if !refreshed {
		t.Fatal("background lease did not survive request cancellation")
	}
}

func TestListModelsExcludesAliasRead(t *testing.T) {
	s := cptest.New(&testvec.Case{TB: t, Raw: j.NewObject(j.M("faults", j.NewObject(j.M("modelAliases.list", "unexpected alias read"))))})
	ctx := gw.WithAuth(t.Context(), gw.AuthVars{User: &repo.User{ID: 1, IsAdmin: true}})
	r := httptest.NewRequestWithContext(ctx, "GET", "/api/models?aliases=false", nil)
	w := httptest.NewRecorder()
	err := dependencies(s).ControlPlaneModels(w, r, j.NewObject(j.M("aliases", "false")))
	if err != nil || w.Code != 200 {
		t.Fatalf("listing without aliases: %v, %d %s", err, w.Code, w.Body)
	}
}

func TestPatchReadsAndRefreshOrder(t *testing.T) {
	for _, tc := range []struct {
		id, body      string
		failManual    bool
		reads, status int
		refresh       bool
	}{
		{"up_azure", "{\"manual_models\":[]}", true, 1, 500, false},
		{"up_custom", "{}", false, 2, 200, false},
		{"up_stub", "{\"option_overrides\":{\"stripPromptCacheKey\":true}}", false, 0, 200, true},
	} {
		t.Run(tc.id+tc.body, func(t *testing.T) {
			s := cptest.New(&testvec.Case{TB: t, Raw: j.NewObject()})
			d := dependencies(s)
			reads := 0
			scheduled := false
			scheduledAtCount := false
			d.Repo = repo.New(s.DB, repo.Options{Before: func(ctx context.Context, op string) error {
				switch op {
				case "upstreamModels.listManualModelsByUpstreams":
					reads++
					if tc.failManual {
						return errors.New("manual read failed")
					}
				case "upstreamModels.countActiveByUpstream":
					scheduledAtCount = scheduled
				}
				return nil
			}})
			d.Resolvers.Background = func(*http.Request) platform.BackgroundScheduler {
				return func(wait func()) { scheduled = true; wait() }
			}
			d.WithUpstreamKind = func(ctx context.Context, kind string, run func(context.Context) error) error {
				if ctx.Done() == nil {
					return nil
				}
				return run(ctx)
			}
			up.Register(s.Mux, d)
			r := httptest.NewRequestWithContext(t.Context(), "PATCH", "/api/upstreams/"+tc.id, strings.NewReader(tc.body))
			r.Header.Set("X-Floway-Session", "sess-admin")
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			s.Mux.ServeHTTP(w, r)
			if w.Code != tc.status || reads != tc.reads || scheduledAtCount != tc.refresh {
				t.Fatalf("status=%d reads=%d scheduledAtCount=%v body=%s", w.Code, reads, scheduledAtCount, w.Body.String())
			}
		})
	}
}

func TestGetUpstreamPermissionFailureDoesNotWaitForManualModels(t *testing.T) {
	s := cptest.New(&testvec.Case{TB: t, Raw: j.NewObject()})
	d := dependencies(s)
	release := make(chan struct{})
	done := make(chan struct{})
	d.Repo = repo.New(s.DB, repo.Options{Before: func(ctx context.Context, op string) error {
		if op == "upstreamModels.listManualModelsByUpstreams" {
			defer close(done)
			select {
			case <-release:
				return errors.New("manual read released")
			case <-time.After(5 * time.Second):
				return errors.New("permission check waited for manual models")
			}
		}
		return nil
	}})
	var failure error
	d.WithUpstreamKind = func(ctx context.Context, kind string, run func(context.Context) error) error {
		// Initial access has succeeded. Only the Model.Use query should fail.
		if _, err := s.DB.Exec("ALTER TABLE group_members RENAME TO hidden_members"); err != nil {
			t.Fatal(err)
		}
		failure = run(ctx)
		return failure
	}
	up.Register(s.Mux, d)
	r := httptest.NewRequest("GET", "/api/upstreams/up_custom", nil)
	r.Header.Set("X-Floway-Session", "sess-alice")
	w := httptest.NewRecorder()
	s.Mux.ServeHTTP(w, r)
	close(release)
	if w.Code != 500 || failure == nil || !strings.Contains(failure.Error(), "group_members") {
		t.Fatalf("status=%d error=%v", w.Code, failure)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("manual models were never requested")
	}
}

func TestEagerRefreshRequirements(t *testing.T) {
	s := cptest.New(&testvec.Case{TB: t, Raw: j.NewObject(j.M("random", j.NewArray("0100000000000000")))})
	ctx := gw.WithAuth(t.Context(), gw.AuthVars{User: &repo.User{ID: 1, IsAdmin: true}})
	d := dependencies(s)
	reg, err := core.Registry.Get("stub")
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("requirements failed")
	reg.ModelRefreshPluginRequirements = func(*shared.UpstreamRecord) (map[string][]string, error) { return nil, failure }
	reg.GetModels = func(context.Context, *shared.UpstreamRecord, core.ModelsRequest) ([]shared.Model, error) {
		t.Error("getModels called after requirements failed")
		return nil, nil
	}
	r := httptest.NewRequestWithContext(ctx, "POST", "/api/upstreams/up_stub/list-models", nil)
	r.SetPathValue("id", "up_stub")
	if err := d.FetchSavedModels(httptest.NewRecorder(), r); err != failure {
		t.Fatalf("manual refresh: %v", err)
	}
	row, err := s.Repo.Upstreams.GetByID(ctx, "up_stub")
	if err != nil {
		t.Fatal(err)
	}
	var logged error
	d.Log = func(_ string, err error) { logged = err }
	next := row.UpstreamRecord
	next.OptionOverrides = j.NewObject(j.M("stripPromptCacheKey", true))
	_, err = d.RouteDeps().SaveUpstream(ctx, cp.Change{Previous: &row.UpstreamRecord, PreviousVersion: row.Version, PreviousModelsCache: row.ModelsCache, Next: &next, Scheduler: func(wait func()) { wait() }})
	if err != nil || logged != failure {
		t.Fatalf("save: %v, background refresh: %v", err, logged)
	}
}
