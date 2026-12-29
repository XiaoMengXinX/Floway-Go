package repo

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestStoredModelValues(t *testing.T) {
	db := openMigrated(t)
	r := New(db, Options{})
	reviewUpstream(t, r, "u")
	ctx := t.Context()
	s := r.UpstreamModels
	for _, raw := range []string{"[]", `{"id":"m"}`, "false"} {
		t.Run(raw, func(t *testing.T) {
			_, err := db.Exec(`INSERT OR REPLACE INTO upstream_models(upstream_id,model_id,upstream_model_id,kind,source,disabled,model_json) VALUES('u','m','m','generation','auto',0,?)`, raw)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Exec(`INSERT OR REPLACE INTO upstream_manual_models(upstream_id,position,upstream_model_id,public_model_id,kind,config_json) VALUES('u',0,'m','m','generation',?)`, raw)
			if err != nil {
				t.Fatal(err)
			}
			want, err := jsonx.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			check := func(v jsonx.Value) {
				t.Helper()
				if !jsonx.Equal(v, want) {
					t.Fatalf("got %#v, want %s", v, raw)
				}
			}
			value, err := s.GetByKey(ctx, "u", "m", shared.Generation)
			if err != nil {
				t.Fatal(err)
			}
			check(value)
			entries, err := s.ListByUpstream(ctx, "u", AutoModel)
			if err != nil {
				t.Fatal(err)
			}
			check(entries[0].Model)
			matches, err := s.Resolve(ctx, ModelResolution{ModelIDs: []string{"m"}})
			if err != nil {
				t.Fatal(err)
			}
			check(matches[0].Model)
			catalog, err := s.ListCatalog(ctx, CatalogFilter{})
			if err != nil {
				t.Fatal(err)
			}
			check(catalog.ModelsByUpstream["u"][0])
			manual, err := s.ListManualModels(ctx, "u")
			if err != nil {
				t.Fatal(err)
			}
			check(manual[0])
			byID, err := s.ListManualModelsByUpstreams(ctx, []string{"u"})
			if err != nil {
				t.Fatal(err)
			}
			check(byID["u"][0])
		})
	}
}
