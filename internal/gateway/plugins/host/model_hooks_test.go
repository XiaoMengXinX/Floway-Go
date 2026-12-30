package host

import (
	"context"
	"errors"
	"testing"
	"time"

	models "github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type hookStore struct {
	*repo.UpstreamStore
	record *repo.StoredUpstream
}

func (s hookStore) GetByID(context.Context, string) (*repo.StoredUpstream, error) {
	return s.record, nil
}

func (s hookStore) ListEnabledModelsCacheRows(context.Context) ([]*repo.EnabledUpstreamModelsCache, error) {
	return []*repo.EnabledUpstreamModelsCache{{ID: s.record.ID, Kind: s.record.Kind}}, nil
}

func TestNullishModelHookResult(t *testing.T) {
	r := testRealm(t)
	for _, value := range []string{"null", "undefined"} {
		fn, err := r.run(t.Context(), "evaluate", "() => "+value)
		if err != nil {
			t.Fatal(err)
		}
		for _, mode := range []string{"local-manual", "remote", "hybrid"} {
			t.Run(value+"/"+mode, func(t *testing.T) {
				rt := object("pipelines", object(), "catalogMode", mode, "requiresNetworkForModels", &Function{fn.(*Reference)})
				reg, err := Registration(object("kind", "test", "runtime", rt))
				if err != nil {
					t.Fatal(err)
				}
				got, err := reg.Runtime.ModelsNeedNetwork(&shared.UpstreamRecord{Kind: "test"})
				if err != nil || got != (mode != "local-manual") {
					t.Fatalf("network = %v, err = %v", got, err)
				}
			})
		}
	}
}

func TestModelHookErrors(t *testing.T) {
	ctx := t.Context()
	r := testRealm(t)
	fn, err := r.run(ctx, "evaluate", "(() => { let n = 0; return () => { if (++n % 2) return true; throw new Error('network hook') } })()")
	if err != nil {
		t.Fatal(err)
	}
	kind := "throwing-hook"
	reg, err := Registration(object("kind", kind, "runtime", object("pipelines", object(), "requiresNetworkForModels", &Function{fn.(*Reference)})))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.Registry.SetPluginOverlay(kind, []*core.Registration{reg.Runtime}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { core.Registry.ClearPluginOverlay(kind) })
	u := &repo.StoredUpstream{UpstreamRecord: shared.UpstreamRecord{ID: "id", Kind: kind, Enabled: true}}
	var message string
	var failure error
	ref := models.Refresher{Upstreams: hookStore{record: u}, Now: time.Now, Log: func(msg string, err error) { message, failure = msg, err }}
	check := func(want string) {
		t.Helper()
		var ex *Exception
		if message != want || !errors.As(failure, &ex) || ex.Message != "network hook" {
			t.Fatalf("log = %q, %v", message, failure)
		}
	}
	err = ref.ScheduleUpstreamModelsRefresh(ctx, u, nil, func(wait func() *models.RefreshResult) {
		if wait() != nil {
			t.Fatal("unexpected result")
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	check("[models-refresh] background refresh failed for id")
	if err := ref.RefreshAllUpstreamModels(ctx, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	check("[models-refresh] scheduled refresh failed for id")
	if _, err := core.RequiresNetworkForModels(&u.UpstreamRecord); err != nil {
		t.Fatal(err)
	}
	err = ref.ScheduleUpstreamModelsRefresh(ctx, u, nil, func(func() *models.RefreshResult) {
		t.Fatal("scheduled after a failed network check")
	}, nil)
	if err == nil || err.Error() != "network hook" {
		t.Fatalf("schedule check: %v", err)
	}
	if _, err := ref.ListDueModelsRefresh(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ref.ListDueModelsRefresh(ctx, nil, nil); err == nil || err.Error() != "network hook" {
		t.Fatalf("due check: %v", err)
	}
}

func TestInvalidSerializerResult(t *testing.T) {
	r := testRealm(t)
	for _, value := range []string{"null", "undefined"} {
		fn, err := r.run(t.Context(), "evaluate", "() => "+value)
		if err != nil {
			t.Fatal(err)
		}
		f := &Function{fn.(*Reference)}
		reg, err := Registration(object("kind", "test", "runtime", object("pipelines", object()), "serializeBlueprint", f, "serializeRedacted", f, "serializeFull", f))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := reg.SerializeRedacted(object(), nil, nil); err == nil {
			t.Errorf("accepted redacted record %s", value)
		}
		if _, err := reg.SerializeFull(object(), nil, nil); err == nil {
			t.Errorf("accepted full record %s", value)
		}
		if _, err := core.CallHook(reg.SerializeBlueprint, object()); err == nil {
			t.Errorf("accepted blueprint %s", value)
		}
	}
}

func TestBridgeSerializationFailure(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct {
		expr string
		call func(context.Context, any, any, ...any) (any, error)
	}{
		{"() => 1n", CallSync},
		{"async () => { throw 1n }", Call},
	} {
		fn, err := r.run(t.Context(), "evaluate", tc.expr)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		_, err = tc.call(ctx, &Function{fn.(*Reference)}, nil)
		cancel()
		var ex *Exception
		if !errors.As(err, &ex) || ex.Name != "TypeError" {
			t.Errorf("%s: expected serialization error, got %v", tc.expr, err)
		}
	}
}
