package upstreams

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestMergeConfigPatchArgument(t *testing.T) {
	fetched := int64(100)
	record := StoredRecord(&repo.StoredUpstream{UpstreamRecord: shared.UpstreamRecord{Config: j.NewObject(j.M("region", "east"))}, Version: 7, ModelsCache: repo.UpstreamModelsCacheState{FetchedAt: &fetched}})
	cache, _ := record.StoredFields().Object("modelsCache")
	if record.StoredFields().Field("version") != int64(7) || cache.Field("fetchedAt") != fetched {
		t.Fatalf("metadata: %v", record.StoredFields())
	}
	reg := &cp.Registration{MergeConfigPatch: func(existing, patch any) (any, error) { return existing, nil }}
	for plugin, want := range map[bool]any{true: record, false: record.Config} {
		got, err := mergeConfigPatch(reg, record, plugin, j.NewObject())
		if err != nil || got != want {
			t.Errorf("plugin=%v got %T, %v", plugin, got, err)
		}
	}
}
func TestRenameSkipsModelNetworkCheck(t *testing.T) {
	reg := &core.Registration{Kind: "rename-test", CatalogMode: shared.RemoteCatalog, RequiresNetworkForModels: func(*shared.UpstreamRecord) bool { t.Fatal("unexpected network check"); return false }}
	if _, err := core.Registry.SetPluginOverlay(reg.Kind, []*core.Registration{reg}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { core.Registry.ClearPluginOverlay(reg.Kind) })
	prev := &repo.StoredUpstream{UpstreamRecord: shared.UpstreamRecord{Kind: reg.Kind, Enabled: true, Name: "old"}}
	next := prev.UpstreamRecord
	next.Name = "new"
	plan, err := (Deps{}).planReplaceModelsWrite(t.Context(), Change{Previous: prev, Next: &next})
	if err != nil || plan.refresh || plan.write != nil {
		t.Fatalf("plan: %+v, %v", plan, err)
	}
}
