package upstreams

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/access"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/schemas"
	common "github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type Deps struct {
	Repo             *repo.Repo
	Registry         cp.Registry
	Resolvers        gw.Resolvers
	Now              func() int64
	UUID             func() string
	Log              func(string, error)
	WithUpstreamKind catalog.WithUpstreamKind
}

func (d Deps) now() int64 {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now().UnixMilli()
}

func (d Deps) lease(ctx context.Context, kind string, fn func(context.Context) error) error {
	if d.WithUpstreamKind == nil {
		return fn(ctx)
	}
	return d.WithUpstreamKind(ctx, kind, fn)
}

func (d Deps) RouteDeps() cp.RouteDeps {
	save := func(ctx context.Context, input cp.Change) (*repo.StoredUpstream, error) {
		c := Change{Next: input.Next, ManualModels: input.ManualModels, RuntimeLocation: input.RuntimeLocation, Scheduler: input.Scheduler}
		if input.Previous != nil {
			c.Previous = &repo.StoredUpstream{UpstreamRecord: *input.Previous, Version: input.PreviousVersion, ModelsCache: input.PreviousModelsCache}
		}
		return d.SaveUpstream(ctx, c)
	}
	return cp.RouteDeps{
		Background:         d.Resolvers.Background,
		SaveStoredUpstream: save,
		FullUpstreamActionError: func(subject *j.Object, id string) (int, string) {
			user := &repo.User{}
			user.ID, _ = j.ReadSafeInteger(subject.Field("id"))
			user.IsAdmin, _ = subject.Bool("isAdmin")
			status, msg, err := access.FullUpstreamActionError(context.Background(), d.Repo, user, id)
			if err != nil {
				return 500, err.Error()
			}
			return status, msg
		},
		SaveUpstream: func(ctx context.Context, input cp.Change) (*shared.UpstreamRecord, error) {
			saved, err := save(ctx, input)
			if err != nil {
				return nil, err
			}
			return &saved.UpstreamRecord, nil
		},
	}
}

// Register installs the fixed paths. RegisterUpstreams in routes installs the
// registry-dependent POST validator and dispatches per-kind actions.
func Register(m *routing.Mux, d Deps) {
	m.Auth("GET", "/api/models", routing.Query(schemas.ModelsQuery, d.ControlPlaneModels))
	m.Auth("GET", "/api/upstreams", d.listUpstreams)
	m.Admin("GET", "/api/upstreams/blueprint", d.getUpstreamBlueprint)
	m.Auth("POST", "/api/upstreams/reorder", routing.JSON(schemas.ReorderUpstreamsBody, d.reorderUpstreams))
	m.Auth("GET", "/api/upstreams/:id", d.getUpstream)
	m.Auth("PATCH", "/api/upstreams/:id", routing.JSON(schemas.UpdateUpstreamBody, d.updateUpstream))
	m.Auth("POST", "/api/upstreams/:id/list-models", d.FetchSavedModels)
	m.Auth("GET", "/api/upstream-options", routing.Query(schemas.UpstreamOptionsQuery, d.listUpstreamOptions))
	m.Admin("DELETE", "/api/upstreams/:id", d.deleteUpstream)
}

func (d Deps) loadKnownProxyIDs(ctx context.Context) (map[string]bool, error) {
	items, err := d.Repo.Proxies.List(ctx)
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(items))
	for _, p := range items {
		known[p.ID] = true
	}
	return known, nil
}

func pruneDeletedProxyEntries(entries *j.Array, known map[string]bool) *j.Array {
	out := j.NewArray()
	for _, v := range entries.All() {
		id, _ := v.(*j.Object).String("id")
		if shared.IsDirectFallbackID(id) || known[id] {
			out.Append(v)
		}
	}
	return out
}

type projection struct {
	full, includeQuota bool
	manual             repo.ManualModelValues
	count              *int64
	proxies            map[string]bool
}

func (d Deps) response(ctx context.Context, u *repo.StoredUpstream, p projection) (*j.Object, error) {
	reg, _ := d.Registry.Find(u.Kind)
	record := StoredRecord(u)
	var extra *j.Object
	if reg != nil && reg.ProjectResponse != nil {
		var err error
		extra, err = reg.ProjectResponse(ctx, record, p.includeQuota)
		if err != nil {
			return nil, err
		}
	}
	if reg == nil || reg.ValidateManualModels == nil {
		p.manual = nil
	}
	serialize := SerializeUpstreamRedacted
	if p.full {
		serialize = SerializeUpstreamFull
	}
	out, err := serialize(d.Registry, record, p.manual)
	if err != nil {
		return nil, err
	}
	entries, _ := out.Array("proxy_fallback_list")
	out.Set("proxy_fallback_list", pruneDeletedProxyEntries(entries, p.proxies))
	cache, err := ModelsCacheStatus(d.Registry, u, p.count)
	if err != nil {
		return nil, err
	}
	out.Set("modelsCache", cache)
	out.Assign(extra)
	return out, nil
}

func (d Deps) listUpstreams(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	subject, err := gw.UserFromContext(ctx)
	if err != nil {
		return err
	}
	var records []*repo.StoredUpstream
	var known map[string]bool
	var counts map[string]*int64
	err = common.Parallel(
		func() error { var e error; records, e = d.Repo.Upstreams.List(ctx); return e },
		func() error { var e error; known, e = d.loadKnownProxyIDs(ctx); return e },
		func() error { var e error; counts, e = d.Repo.UpstreamModels.CountActiveByUpstream(ctx, nil); return e })
	if err != nil {
		return err
	}
	ids := make([]string, len(records))
	for i, u := range records {
		ids[i] = u.ID
	}
	permissions, err := access.ResolveUpstreamAccesses(ctx, d.Repo, subject, ids)
	if err != nil {
		return err
	}
	type item struct {
		u     *repo.StoredUpstream
		index int
		group j.Value
	}
	var kinds, visible []string
	byKind := map[string][]item{}
	var group j.Value
	for _, u := range records {
		perm := permissions[u.ID]
		if perm.Edit != ac.EditFull {
			group = nil
		} else if group == nil {
			group = u.ID
		}
		if !perm.View && perm.Edit == ac.EditOff {
			continue
		}
		if byKind[u.Kind] == nil {
			kinds = append(kinds, u.Kind)
		}
		byKind[u.Kind] = append(byKind[u.Kind], item{u, len(visible), group})
		visible = append(visible, u.ID)
	}
	if len(visible) == 0 {
		return gw.WriteJSON(w, r, 200, j.NewArray())
	}
	manual, err := d.Repo.UpstreamModels.ListManualModelsByUpstreams(ctx, visible)
	if err != nil {
		return err
	}
	out := make([]j.Value, len(visible))
	for _, kind := range kinds {
		err = d.lease(ctx, kind, func(ctx context.Context) error {
			var wg sync.WaitGroup
			var once sync.Once
			var firstErr error
			for _, it := range byKind[kind] {
				wg.Go(func() {
					id := it.u.ID
					obj, err := d.response(ctx, it.u, projection{includeQuota: true, manual: manual[id], count: counts[id], proxies: known})
					if err != nil {
						once.Do(func() { firstErr = err })
						return
					}
					obj.Set("editLevel", permissions[id].Edit)
					obj.Set("view", permissions[id].View)
					obj.Set("reorderGroup", it.group)
					out[it.index] = obj
				})
			}
			// Keep the plugin leased until every projection has settled.
			wg.Wait()
			return firstErr
		})
		if err != nil {
			return err
		}
	}
	return gw.WriteJSON(w, r, 200, j.NewArray(out...))
}

func (d Deps) getUpstreamBlueprint(w http.ResponseWriter, r *http.Request) error {
	kind := zodx.QueryValues(r.URL.RawQuery).Field("kind")
	if a, ok := kind.(*j.Array); ok {
		kind = a.At(0)
	}
	key, _ := kind.(string)
	if key == "" {
		return gw.WriteError(w, r, 400, "kind must be one of: "+strings.Join(d.Registry.Kinds(), ", "))
	}
	return d.lease(r.Context(), key, func(context.Context) error {
		if !d.Registry.Has(key) {
			return gw.WriteError(w, r, 400, "kind must be one of: "+strings.Join(d.Registry.Kinds(), ", "))
		}
		out, err := SerializeUpstreamBlueprint(d.Registry, key)
		if err != nil {
			return err
		}
		out.Set("modelsCache", cacheStatus(repo.UpstreamModelsCacheState{}, nil))
		return gw.WriteJSON(w, r, 200, out)
	})
}

const notFound = "Upstream not found"

func (d Deps) withRecord(r *http.Request, edit bool, reads []func() error, fn func(context.Context, *repo.User, *repo.StoredUpstream, access.UpstreamAccess) error) error {
	ctx := r.Context()
	subject, err := gw.UserFromContext(ctx)
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	permissions, err := access.ResolveUpstreamAccesses(ctx, d.Repo, subject, []string{id})
	if err != nil {
		return err
	}
	perm := permissions[id]
	if perm.Edit == ac.EditOff && (edit || !perm.View) {
		return &zodx.RequestError{Status: 404, Message: notFound}
	}
	var u *repo.StoredUpstream
	load := func() error { var e error; u, e = d.Repo.Upstreams.GetByID(ctx, id); return e }
	if len(reads) == 0 {
		err = load()
	} else {
		err = common.Parallel(append(reads, load)...)
	}
	if err != nil {
		return err
	}
	if u == nil {
		return &zodx.RequestError{Status: 404, Message: notFound}
	}
	return d.lease(ctx, u.Kind, func(ctx context.Context) error { return fn(ctx, subject, u, perm) })
}

func (d Deps) manualModels(ctx context.Context, u *repo.StoredUpstream) (repo.ManualModelValues, error) {
	if reg, ok := d.Registry.Find(u.Kind); ok && reg.ValidateManualModels != nil {
		return d.Repo.UpstreamModels.ListManualModels(ctx, u.ID)
	}
	return nil, nil
}

func (d Deps) modelCount(ctx context.Context, id string) (*int64, error) {
	counts, err := d.Repo.UpstreamModels.CountActiveByUpstream(ctx, []string{id})
	return counts[id], err
}

func (d Deps) getUpstream(w http.ResponseWriter, r *http.Request) error {
	var known map[string]bool
	var count *int64
	ctx, id := r.Context(), r.PathValue("id")
	reads := []func() error{
		func() error { var err error; known, err = d.loadKnownProxyIDs(ctx); return err },
		func() error { var err error; count, err = d.modelCount(ctx, id); return err },
	}
	return d.withRecord(r, false, reads, func(ctx context.Context, subject *repo.User, u *repo.StoredUpstream, perm access.UpstreamAccess) error {
		var manual repo.ManualModelValues
		var use map[string]modelUse
		err := common.Parallel(
			func() error { var err error; manual, err = d.manualModels(ctx, u); return err },
			func() error {
				var err error
				use, err = d.inspectModelUse(ctx, subject, []*repo.UpstreamMeta{{ID: u.ID, Enabled: u.Enabled}})
				return err
			},
		)
		if err != nil {
			return err
		}
		var cached j.Value
		if use == nil || use[u.ID].allowed {
			cached, err = d.LoadCachedModelsForDashboard(ctx, u)
			if err != nil {
				return err
			}
		}
		full := perm.Edit == ac.EditFull
		out, err := d.response(ctx, u, projection{full: full, includeQuota: perm.View || full, manual: manual, count: count, proxies: known})
		if err != nil {
			return err
		}
		out.Set("cachedModels", cached)
		out.Set("editLevel", perm.Edit)
		out.Set("view", perm.View)
		return gw.WriteJSON(w, r, 200, out)
	})
}

func stringList(a *j.Array) []string {
	items := make([]string, a.Len())
	for i, v := range a.All() {
		items[i] = v.(string)
	}
	return items
}

func sameIDs(a, b []string) bool { return slices.Equal(a, b) }

func (d Deps) reorderUpstreams(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	const conflict = "Upstreams changed since last load. Refresh and try reordering again."
	ctx := r.Context()
	user, err := gw.UserFromContext(ctx)
	if err != nil {
		return err
	}
	items, err := d.Repo.Upstreams.ListMeta(ctx)
	if err != nil {
		return err
	}
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = item.ID
	}
	permissions, err := access.ResolveUpstreamAccesses(ctx, d.Repo, user, ids)
	if err != nil {
		return err
	}
	expected := stringList(body.Field("expectedIds").(*j.Array))
	start := slices.Index(ids, expected[0])
	if start < 0 || permissions[expected[0]].Edit != ac.EditFull {
		return gw.WriteError(w, r, 409, conflict)
	}
	end := start + 1
	for start > 0 && permissions[ids[start-1]].Edit == ac.EditFull {
		start--
	}
	for end < len(ids) && permissions[ids[end]].Edit == ac.EditFull {
		end++
	}
	if !sameIDs(ids[start:end], expected) {
		return gw.WriteError(w, r, 409, "Upstreams changed or cross a Full-access boundary. Refresh before reordering.")
	}
	assignments := make([]repo.UpstreamOrder, len(expected))
	for i, id := range stringList(body.Field("ids").(*j.Array)) {
		assignments[i] = repo.UpstreamOrder{ID: id, SortOrder: items[start+i].SortOrder}
	}
	updated, err := d.Repo.Upstreams.Reorder(ctx, ids, assignments)
	if err != nil {
		return err
	}
	if updated == nil {
		return gw.WriteError(w, r, 409, conflict)
	}
	return gw.WriteJSON(w, r, 200, j.NewObject(j.M("ok", true)))
}

func (d Deps) deleteUpstream(w http.ResponseWriter, r *http.Request) error {
	deleted, err := d.Repo.Upstreams.Delete(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if !deleted {
		return gw.WriteError(w, r, 404, notFound)
	}
	return gw.WriteJSON(w, r, 200, j.NewObject(j.M("ok", true)))
}
