package repo

import (
	"slices"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestListCatalogConcurrentReplace(t *testing.T) {
	db := openMigrated(t)
	r := New(db, Options{})
	forms := []shared.ModelForm{shared.Unprefixed, shared.Prefixed}
	models := map[string][]string{"p0/": {"a0", "w0", "z0"}, "p1/": {"a1", "w1", "z1"}}
	version := func(prefix string) UpstreamInsertion {
		u := shared.UpstreamRecord{
			ID: "up1", Kind: "custom", Name: "up1", Enabled: true,
			Config: jsonx.NewObject(), OptionOverrides: jsonx.NewObject(),
			ModelPrefix: &shared.ModelPrefixConfig{Prefix: prefix, Addressable: forms, Listed: forms},
		}
		write := &UpstreamModelsWrite{}
		for _, id := range models[prefix] {
			model := jsonx.NewObject(jsonx.M("id", id), jsonx.M("upstreamModelId", id), jsonx.M("kind", "generation"))
			write.Models = append(write.Models, UpstreamModelEntry{AutoModel, model})
		}
		return UpstreamInsertion{Upstream: u, ModelsWrite: write}
	}
	previous, err := r.Upstreams.Insert(t.Context(), version("p0/"))
	if err != nil || previous == nil {
		t.Fatalf("insert: %v, %v", previous, err)
	}
	next := version("p1/")
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		// Queue readers on SQLite's only connection before starting the replacement.
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		read := func() {
			for range 4 {
				c, err := r.UpstreamModels.ListCatalog(ctx, CatalogFilter{})
				if err != nil {
					t.Error(err)
					return
				}
				if len(c.Upstreams) != 1 || c.Upstreams[0].ID != "up1" || c.Upstreams[0].ModelPrefix == nil {
					t.Errorf("unexpected upstreams: %+v", c.Upstreams)
					return
				}
				prefix := c.Upstreams[0].ModelPrefix.Prefix
				var ids []string
				for _, model := range c.ModelsByUpstream["up1"] {
					id, _ := model.(shared.Model).String("id")
					ids = append(ids, id)
				}
				if want, ok := models[prefix]; !ok || !slices.Equal(ids, want) {
					t.Errorf("inconsistent catalog: prefix %q, models %v", prefix, ids)
				}
			}
		}
		for range 8 {
			go read()
		}
		synctest.Wait()
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		updated, err := r.Upstreams.Replace(ctx, UpstreamReplacement{
			Previous: previous, Upstream: next.Upstream, ModelsWrite: next.ModelsWrite,
		})
		if err != nil || updated == nil {
			t.Fatalf("replace: %v, %v", updated, err)
		}
		synctest.Wait()
	})
}
