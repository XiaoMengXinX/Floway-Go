package models

import (
	"cmp"
	"context"
	"slices"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/codex"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type Hook = host.ModelsCatalogHook

// Registry publishes immutable snapshots so activation never waits on plugin calls.
type Registry struct {
	mu    sync.RWMutex
	hooks []Hook
}

func (r *Registry) Replace(plugin string, hooks []Hook) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	next := make([]Hook, 0, len(r.hooks)+len(hooks))
	for _, h := range r.hooks {
		if h.PluginID != plugin {
			next = append(next, h)
		}
	}
	if len(next) == len(r.hooks) && len(hooks) == 0 {
		return false
	}
	next = append(next, hooks...)
	slices.SortFunc(next, func(a, b Hook) int {
		return cmp.Or(cmp.Compare(a.Order, b.Order), jsonx.Compare(a.ID, b.ID))
	})
	r.hooks = next
	return true
}

func registeredHooks(registry []*Registry) []Hook {
	if len(registry) == 0 || registry[0] == nil {
		return nil
	}
	r := registry[0]
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.hooks
}

func catalogEntries(listing catalog.ModelListingCatalog) (*jsonx.Array, error) {
	byID := make(map[string][]jsonx.Value, len(listing.CallerAddressable))
	for _, entry := range listing.CallerAddressable {
		for _, c := range entry.Contributions {
			u := c.Upstream
			upstream := jsonx.NewObject(jsonx.M("id", u.ID), jsonx.M("kind", u.Kind), jsonx.M("name", u.Name), jsonx.M("hue", jsonx.Float(u.Hue)))
			byID[entry.ID] = append(byID[entry.ID], jsonx.NewObject(jsonx.M("upstream", upstream), jsonx.M("model", c.Model)))
		}
	}
	entries := jsonx.NewArray()
	for _, m := range catalog.MergeAliasesIntoModels(listing.AliasInput(true)) {
		model, err := catalog.ToPublicModel(m)
		if err != nil {
			return nil, err
		}
		contributions := jsonx.NewArray()
		if alias, ok := model.Object("aliasedFrom"); ok {
			for _, target := range array(alias, "targets").All() {
				contributions.Append(byID[text(target.(*jsonx.Object), "target_model_id")]...)
			}
		} else {
			contributions.Append(byID[text(model, "id")]...)
		}
		entries.Append(jsonx.NewObject(jsonx.M("model", model), jsonx.M("contributions", contributions)))
	}
	return entries, nil
}

func publicList(entries *jsonx.Array) *jsonx.Object {
	data := jsonx.NewArray()
	for _, v := range entries.All() {
		data.Append(v.(*jsonx.Object).Field("model"))
	}
	idAt := func(i int) any {
		entry := entries.At(i).(*jsonx.Object)
		if id, ok := entry.Get("id"); ok {
			return id
		}
		return object(entry, "model").Field("id")
	}
	var first, last any
	if data.Len() > 0 {
		first, last = idAt(0), idAt(data.Len()-1)
	}
	return jsonx.NewObject(jsonx.M("object", "list"), jsonx.M("has_more", false), jsonx.M("first_id", first), jsonx.M("last_id", last), jsonx.M("data", data))
}

func codexModels(ctx context.Context, ua string, entries *jsonx.Array) (*jsonx.Object, error) {
	settings, err := gwruntime.ClientSettingsFromContext(ctx)
	if err != nil {
		return nil, err
	}
	resolved, err := codex.ResolveCodexCatalog(context.WithoutCancel(ctx), ua)
	if err != nil {
		return nil, err
	}
	models := make([]catalog.AddressableIDEntry, 0, entries.Len())
	for _, item := range entries.All() {
		entry := item.(*jsonx.Object)
		m := object(entry, "model")
		model := catalog.AddressableIDEntry{ID: text(m, "id"), Model: m}
		for _, value := range array(entry, "contributions").All() {
			c := value.(*jsonx.Object)
			u := object(c, "upstream")
			model.Contributions = append(model.Contributions, catalog.ModelContribution{
				Upstream: catalog.CatalogUpstreamMeta{ID: text(u, "id"), Kind: text(u, "kind"), Name: text(u, "name"), Hue: number(u, "hue", 0)},
				Model:    object(c, "model"),
			})
		}
		if !m.Has("aliasedFrom") && text(m, "display_name") == model.ID && (len(model.Contributions) == 0 || !model.Contributions[0].Model.Has("display_name")) {
			model.Model = m.ShallowCopy()
			model.Model.Delete("display_name")
		}
		models = append(models, model)
	}
	caps := resolved.Capabilities
	caps.ClientVersion = resolved.ClientVersion
	return codex.AssembleCodexCatalog(ctx, resolved.Catalog, models, caps, settings.CodexAutoApprovalModels.Value)
}
