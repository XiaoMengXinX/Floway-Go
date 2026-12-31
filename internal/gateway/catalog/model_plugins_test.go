package catalog

import (
	"context"
	"reflect"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom"
)

func TestRefreshPluginLeases(t *testing.T) {
	const kind = "test:metadata"
	reg := *custom.Registration
	reg.Kind = kind
	u := &shared.UpstreamRecord{Kind: kind, Config: jsonx.NewObject(jsonx.M("metadataProviders", jsonx.NewArray("a", "Bad!", "b")))}
	defer core.Registry.ClearPluginOverlay("test")
	type requirements = map[string][]string
	var calls []requirements
	depth := 0
	lease := WithModelPlugins(func(ctx context.Context, req requirements, work func(context.Context) error) error {
		calls = append(calls, req)
		depth++
		defer func() { depth-- }()
		if !core.Registry.Has(kind) {
			_, err := core.Registry.SetPluginOverlay("test", []*core.Registration{&reg})
			check(t, err)
		}
		return work(ctx)
	})
	for _, tc := range []struct {
		enabled bool
		want    []requirements
	}{
		{true, []requirements{{"upstreams": {kind}}, {"customModelMetadata": {"a", "b"}}}},
		{true, []requirements{{"upstreams": {kind}, "customModelMetadata": {"a", "b"}}}},
		{false, []requirements{{"upstreams": {kind}}}},
	} {
		calls = nil
		u.Config.(*jsonx.Object).Set("modelsFetch", jsonx.NewObject(jsonx.M("enabled", tc.enabled)))
		check(t, lease.Refresh(t.Context(), u, nil, func(context.Context) error {
			if depth != len(tc.want) {
				t.Errorf("lease depth %d, want %d", depth, len(tc.want))
			}
			return nil
		}))
		if !reflect.DeepEqual(calls, tc.want) {
			t.Fatalf("leases %v, want %v", calls, tc.want)
		}
	}
}

type metadataRefreshStore struct{ *repo.UpstreamStore }

func (metadataRefreshStore) ListEnabledModelsCacheRows(context.Context) ([]*repo.EnabledUpstreamModelsCache, error) {
	return []*repo.EnabledUpstreamModelsCache{{ID: "row", Kind: "test:scheduled", Config: jsonx.NewObject(jsonx.M("metadataProviders", jsonx.NewArray("provider")))}}, nil
}

func (metadataRefreshStore) GetByID(context.Context, string) (*repo.StoredUpstream, error) {
	return nil, nil
}

func TestScheduledMetadataLease(t *testing.T) {
	reg := *custom.Registration
	reg.Kind = "test:scheduled"
	_, err := core.Registry.SetPluginOverlay("test", []*core.Registration{&reg})
	check(t, err)
	defer core.Registry.ClearPluginOverlay("test")
	var steps []string
	withKind := func(ctx context.Context, kind string, work func(context.Context) error) error {
		steps = append(steps, kind)
		err := work(ctx)
		steps = append(steps, "release")
		return err
	}
	r := &Refresher{Upstreams: metadataRefreshStore{}, WithModelPlugins: func(ctx context.Context, req map[string][]string, work func(context.Context) error) error {
		if !reflect.DeepEqual(req, map[string][]string{"customModelMetadata": {"provider"}}) {
			t.Errorf("nested lease %v", req)
		}
		steps = append(steps, "provider")
		return work(ctx)
	}}
	var now int64
	check(t, r.RefreshAllUpstreamModels(t.Context(), nil, withKind, &now))
	if !reflect.DeepEqual(steps, []string{reg.Kind, "provider", "release"}) {
		t.Fatal(steps)
	}
}

func TestLoadedModelRequirements(t *testing.T) {
	const kind = "test:loaded"
	reg := &core.Registration{Kind: kind}
	reg.ModelRefreshPluginRequirements = func(*shared.UpstreamRecord) (map[string][]string, error) {
		return map[string][]string{"upstreams": {"other"}, "customModelMetadata": {"provider"}}, nil
	}
	_, err := core.Registry.SetPluginOverlay("test", []*core.Registration{reg})
	check(t, err)
	defer core.Registry.ClearPluginOverlay("test")
	var leased map[string][]string
	lease := WithModelPlugins(func(ctx context.Context, req map[string][]string, run func(context.Context) error) error {
		leased = req
		return run(ctx)
	})
	check(t, lease.Refresh(t.Context(), &shared.UpstreamRecord{Kind: kind}, nil, func(context.Context) error { return nil }))
	if !reflect.DeepEqual(leased, map[string][]string{"upstreams": {kind}, "customModelMetadata": {"provider"}}) {
		t.Fatal(leased)
	}
}
