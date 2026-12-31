package models

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestCatalogAliasContributions(t *testing.T) {
	entry := func(id string) catalog.AddressableIDEntry {
		m := fixture(`{"kind":"generation","endpoints":{},"limits":{},"opaqueBlobCompatibilityScope":{"bindToUpstream":true}}`)
		m.Set("id", id)
		return catalog.AddressableIDEntry{ID: id, Model: m, Contributions: []catalog.ModelContribution{{Upstream: catalog.CatalogUpstreamMeta{ID: "source-" + id}, Model: m}}}
	}
	a, b, c := entry("a"), entry("b"), entry("c")
	b.Unlisted = true
	listing := catalog.ModelListingCatalog{
		AddressableSurfaces: catalog.AddressableSurfaces{
			CallerAddressable:  []catalog.AddressableIDEntry{a, b},
			GatewayAddressable: []catalog.AddressableIDEntry{a, b, c},
			Aliases:            []*contracts.ModelAlias{{Name: "alias", Kind: "generation", Selection: contracts.FirstAvailable, VisibleInModelsList: true, Targets: []contracts.AliasTarget{{TargetModelID: "c"}, {TargetModelID: "b"}, {TargetModelID: "a"}}}},
		}, RealModels: []catalog.InternalModel{a.Model},
	}
	entries, err := catalogEntries(listing)
	check(t, err)
	if entries.Len() != 2 {
		t.Fatal(entries)
	}
	alias := entries.At(1).(*jsonx.Object)
	sources := array(alias, "contributions")
	if text(object(alias, "model"), "id") != "alias" || sources.Len() != 2 {
		t.Fatal(alias)
	}
	if sources.At(1) != array(entries.At(0).(*jsonx.Object), "contributions").At(0) {
		t.Fatal("alias has a distinct contribution")
	}
	for i, id := range []string{"b", "a"} {
		source := sources.At(i).(*jsonx.Object)
		if text(object(source, "model"), "id") != id || text(object(source, "upstream"), "id") != "source-"+id {
			t.Fatal(source)
		}
	}
}

func TestCatalogGeminiAliasShadowsGenerationModel(t *testing.T) {
	chat := fixture(`{"id":"same","kind":"generation","limits":{},"endpoints":{"openaiResponses":{}}}`)
	embedding := fixture(`{"id":"emb","kind":"embedding","limits":{},"endpoints":{}}`)
	surface := []catalog.AddressableIDEntry{{ID: "same", Model: chat}, {ID: "emb", Model: embedding}}
	listing := catalog.ModelListingCatalog{AddressableSurfaces: catalog.AddressableSurfaces{
		CallerAddressable: surface, GatewayAddressable: surface,
		Aliases: []*contracts.ModelAlias{{Name: "same", Kind: "embedding", VisibleInModelsList: true, Targets: []contracts.AliasTarget{{TargetModelID: "emb"}}}},
	}, RealModels: []catalog.InternalModel{chat, embedding}}
	entries, err := catalogEntries(listing)
	check(t, err)
	if got := loadGeminiModels(entries); got.Len() != 0 {
		t.Fatal(got)
	}
}

func TestCatalogTransformedModels(t *testing.T) {
	m := fixture(`{"id":"sample","display_name":"Sample","kind":"generation","limits":{},"endpoints":{"openaiResponses":{}},"pricing":null,"unlisted":true}`)
	for _, price := range []any{nil, false, jsonx.Int(0), "", jsonx.NewObject()} {
		m.Set("pricing", price)
		_, object := price.(*jsonx.Object)
		if got := toGeminiModel(m); got.Has("pricing") != object {
			t.Errorf("pricing %v: %v", price, got)
		}
	}
	m.Set("pricing", nil)
	settings := contracts.ResolveClientSettings(nil, nil, nil)
	settings.CodexAutoApprovalModels.Value = []string{"sample"}
	ctx := gwruntime.WithAuth(t.Context(), gwruntime.AuthVars{ClientSettings: &settings})
	entries := jsonx.NewArray(jsonx.NewObject(jsonx.M("model", m), jsonx.M("contributions", jsonx.NewArray())))
	result, err := codexModels(ctx, "", entries)
	check(t, err)
	models := array(result, "models")
	if models.Len() != 1 || text(models.At(0).(*jsonx.Object), "auto_review_model_override") != "sample" {
		t.Fatal(result)
	}
}
