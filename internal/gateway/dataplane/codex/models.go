package codex

import (
	"context"
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	dataplane "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/upstreammeta"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func matchCatalog(index *jsonx.Object, id string) CatalogModel {
	id = lower(id)
	for {
		split := strings.LastIndexAny(id, "/:")
		leaf := id[split+1:]
		if m := object(index, leaf); m != nil {
			return m
		}
		if m := object(BundledModelBySlug, leaf); m != nil {
			return m
		}
		if split < 0 {
			return nil
		}
		id = id[:split]
	}
}

func chatSources(items []catalog.ModelContribution) ([]ModelSource, error) {
	var sources []ModelSource
	for _, item := range items {
		m := item.Model
		if !shared.SupportsTextChat(m) {
			continue
		}
		flag, err := upstreammeta.ReadChatGPTSupportsDisabledReasoning(item.Upstream.Kind, m.Field("upstreamData"))
		if err != nil {
			return nil, err
		}
		sources = append(sources, ModelSource{
			UpstreamModelID: text(m, "upstreamModelId"), Endpoints: object(m, "endpoints"),
			Options: object(m, "options"), Generation: object(m, "generation"), SupportsDisabledReasoning: flag,
			PersistentEffort: object(object(m, "options"), "openaiResponsesPersistentEffort"),
		})
	}
	return sources, nil
}

func commonModelID(sources []ModelSource) string {
	if len(sources) == 0 {
		return ""
	}
	id := sources[0].UpstreamModelID
	for _, s := range sources[1:] {
		if s.UpstreamModelID != id {
			return ""
		}
	}
	return id
}

func AssembleCodexCatalog(ctx context.Context, c Catalog, addressable []catalog.AddressableIDEntry, caps Capabilities, approval []string) (Catalog, error) {
	index, err := indexModels(c)
	if err != nil {
		return nil, err
	}
	tiers := map[string]*jsonx.Object{}
	for _, v := range array(c, "models").All() {
		m := v.(CatalogModel)
		serviceTiers, ok := m.Array("service_tiers")
		if !ok && m.Has("service_tiers") {
			return nil, jsonx.TypeErrorf("model.service_tiers is not iterable")
		}
		for _, item := range serviceTiers.All() {
			if item == nil {
				return nil, jsonx.TypeErrorf("Cannot read properties of null (reading 'id')")
			}
			tier, ok := item.(*jsonx.Object)
			if !ok {
				continue
			}
			id := text(tier, "id")
			if tiers[id] == nil {
				tiers[id] = tier
			}
		}
	}
	models := jsonx.NewArray()
	var slugs []string
	for _, e := range addressable {
		if e.Unlisted || !shared.SupportsTextChat(e.Model) {
			continue
		}
		sources, err := chatSources(e.Contributions)
		if err != nil {
			return nil, err
		}
		base := matchCatalog(index, text(e.Model, "id"))
		if base == nil {
			if id := commonModelID(sources); id != "" {
				base = matchCatalog(index, id)
			}
		}
		model, err := SynthesizeCatalogEntry(e.Model, base, caps, tiers, sources)
		if err != nil {
			return nil, err
		}
		if array(model, "input_modalities").Len() == 0 {
			continue
		}
		models.Append(model)
		slugs = append(slugs, text(model, "slug"))
	}
	slug, ok, err := contracts.SelectCodexAutoApprovalModel(ctx, slugs, approval)
	if err != nil {
		return nil, err
	}
	var override jsonx.Value
	if ok {
		override = slug
	}
	for _, v := range models.All() {
		v.(CatalogModel).Set("auto_review_model_override", override)
	}
	return jsonx.NewObject(jsonx.M("models", models)), nil
}

func mergedEntries(listing catalog.ModelListingCatalog) ([]catalog.AddressableIDEntry, error) {
	merged := catalog.MergeAliasesIntoModels(listing.AliasInput(true))
	byID := make(map[string]catalog.AddressableIDEntry, len(listing.CallerAddressable))
	for _, e := range listing.CallerAddressable {
		byID[e.ID] = e
	}
	entries := make([]catalog.AddressableIDEntry, 0, len(merged))
	for _, m := range merged {
		id := text(m, "id")
		if alias := object(m, "aliasedFrom"); alias != nil {
			entry := catalog.AddressableIDEntry{ID: id, Model: m}
			for _, t := range array(alias, "targets").All() {
				target := byID[text(t.(*jsonx.Object), "target_model_id")]
				entry.Contributions = append(entry.Contributions, target.Contributions...)
			}
			entries = append(entries, entry)
		} else {
			entry, ok := byID[id]
			if !ok || entry.Unlisted {
				return nil, fmt.Errorf("Codex catalog model %s has no listed addressable entry", id)
			}
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

func LoadCodexCatalog(ctx context.Context, subject catalog.Subject, ua string, ids []string, reader catalog.Reader, approval []string) (Catalog, error) {
	// A version fetch can finish and populate the cache after a listing failure.
	var resolved *Resolution
	var listing catalog.ModelListingCatalog
	err := dataplane.RunBoth(func() error {
		var err error
		resolved, err = ResolveCodexCatalog(ctx, ua)
		return err
	}, func() error {
		var err error
		listing, err = reader.LoadModelListingCatalog(ctx, subject, ids)
		return err
	})
	if err != nil {
		return nil, err
	}
	entries, err := mergedEntries(listing)
	if err != nil {
		return nil, err
	}
	caps := resolved.Capabilities
	caps.ClientVersion = resolved.ClientVersion
	return AssembleCodexCatalog(ctx, resolved.Catalog, entries, caps, approval)
}
