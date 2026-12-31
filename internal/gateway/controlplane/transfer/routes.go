package transfer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/schemas"
	common "github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type Deps struct {
	Repo             *repo.Repo
	Registry         cp.Registry
	Resolvers        gw.Resolvers
	Now              func() int64
	WithUpstreamKind catalog.WithUpstreamKind
	WithModelPlugins catalog.WithModelPlugins
	EagerPlugins     bool
	NotifyDisabled   func(context.Context, string, string)
	Log              func(string, error)
}

func Register(m *routing.Mux, d Deps) {
	if d.Now == nil {
		d.Now = func() int64 { return time.Now().UnixMilli() }
	}
	if d.NotifyDisabled == nil {
		d.NotifyDisabled = dump.NotifyDisabledBestEffort
	}
	m.Admin("GET", "/api/export", routing.Query(schemas.ExportQuery, d.exportData))
	m.Admin("POST", "/api/import", routing.JSON(schemas.ImportBody, d.importData))
}

func validateAPIKeyIdentities(records, existing []*repo.APIKey, merge bool) error {
	ids := make(map[string]int, len(records))
	keys, secrets := map[string]string{}, map[string]string{}
	for i, k := range records {
		if prev, ok := ids[k.ID]; ok {
			return fmt.Errorf("duplicate apiKeys id %s at indexes %d and %d", k.ID, prev, i)
		}
		if prev, ok := keys[k.Key]; ok {
			return fmt.Errorf("duplicate apiKeys raw key used by %s and %s", prev, k.ID)
		}
		if prev, ok := secrets[k.ServerSecret]; ok {
			return fmt.Errorf("duplicate apiKeys server secret used by %s and %s", prev, k.ID)
		}
		ids[k.ID], keys[k.Key], secrets[k.ServerSecret] = i, k.ID, k.ID
	}
	if !merge {
		return nil
	}
	clear(keys)
	clear(secrets)
	for _, k := range existing {
		keys[k.Key], secrets[k.ServerSecret] = k.ID, k.ID
	}
	for _, k := range records {
		if id, ok := keys[k.Key]; ok && id != k.ID {
			return fmt.Errorf("apiKeys raw key for %s conflicts with existing api key %s", k.ID, id)
		}
		if id, ok := secrets[k.ServerSecret]; ok && id != k.ID {
			return fmt.Errorf("apiKeys server secret for %s conflicts with existing api key %s", k.ID, id)
		}
	}
	return nil
}

func validateUserEmails(records, existing []*repo.User) error {
	replaced := make(map[int64]bool, len(records))
	for _, u := range records {
		replaced[u.ID] = true
	}
	owners := map[string]int64{}
	add := func(u *repo.User) error {
		if u.DeletedAt != nil || u.Email == nil {
			return nil
		}
		email := j.LowerCase(*u.Email)
		if id, ok := owners[email]; ok {
			return fmt.Errorf("active user emails conflict for ids %s and %s", idText(id), idText(u.ID))
		}
		owners[email] = u.ID
		return nil
	}
	for _, u := range existing {
		if replaced[u.ID] {
			continue
		}
		if err := add(u); err != nil {
			return err
		}
	}
	for _, u := range records {
		if err := add(u); err != nil {
			return err
		}
	}
	return nil
}

func validateGroupNames(records []repo.GroupWithMembers, existing []*repo.Group) error {
	replaced := map[int64]bool{}
	for _, g := range records {
		replaced[g.ID] = true
	}
	names := map[string]int64{}
	for _, g := range existing {
		if !replaced[g.ID] {
			names[repo.GroupNameKey(g.Name)] = g.ID
		}
	}
	for _, g := range records {
		if g.DeletedAt != nil {
			continue
		}
		name := repo.GroupNameKey(g.Name)
		if id, ok := names[name]; ok {
			return fmt.Errorf("active group names conflict for ids %s and %s", idText(id), idText(g.ID))
		}
		names[name] = g.ID
	}
	return nil
}

func validateProxyFallbackReferences(records []Upstream, proxies []repo.ProxyInput, existing []*repo.Proxy) error {
	known := map[string]bool{}
	for _, p := range existing {
		known[p.ID] = true
	}
	for _, p := range proxies {
		known[p.ID] = true
	}
	for _, u := range records {
		for _, ref := range u.Record.ProxyFallbackList {
			if !known[ref.ID] && !shared.IsDirectFallbackID(ref.ID) {
				return fmt.Errorf("upstream %s references unknown proxy %s", u.Record.ID, ref.ID)
			}
		}
	}
	return nil
}

func (d Deps) importData(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	ctx, db := r.Context(), d.Repo
	merge := body.Field("mode") == "merge"
	data, err := ParseImportData(ctx, body.Field("data"), d.Registry, d.WithUpstreamKind)
	if err != nil {
		if lease, ok := errors.AsType[importLeaseError](err); ok {
			return lease.error
		}
		return gw.WriteError(w, r, 400, err.Error())
	}
	keys, err := db.APIKeys.ListIncludingDeleted(ctx)
	if err != nil {
		return err
	}
	if err = validateAPIKeyIdentities(data.APIKeys, keys, merge); err != nil {
		return gw.WriteError(w, r, 400, "invalid apiKeys: "+err.Error())
	}
	var users []*repo.User
	if merge {
		var identities []*repo.ExternalIdentity
		var passkeys []*repo.Passkey
		if err = common.Parallel(read(ctx, &users, db.Users.ListIncludingDeleted), read(ctx, &identities, db.ExternalIdentities.ListAll), read(ctx, &passkeys, db.Passkeys.ListAll)); err != nil {
			return err
		}
		if err = data.validateExternalIdentityMerge(users, identities); err != nil {
			return gw.WriteError(w, r, 400, "invalid externalIdentities: "+err.Error())
		}
		if err = data.validatePasskeyMerge(passkeys); err != nil {
			return gw.WriteError(w, r, 400, "invalid passkeys: "+err.Error())
		}
	}
	if err = validateUserEmails(data.Users, users); err != nil {
		return gw.WriteError(w, r, 400, "invalid users: "+err.Error())
	}
	var groups []*repo.Group
	if merge {
		groups, err = db.Groups.List(ctx)
		if err != nil {
			return err
		}
	}
	if err = validateGroupNames(data.Groups, groups); err != nil {
		return gw.WriteError(w, r, 400, "invalid groups: "+err.Error())
	}
	var proxies []*repo.Proxy
	if merge {
		proxies, err = db.Proxies.List(ctx)
		if err != nil {
			return err
		}
	}
	if err = validateProxyFallbackReferences(data.Upstreams, data.Proxies, proxies); err != nil {
		return gw.WriteError(w, r, 400, "invalid upstreams: "+err.Error())
	}
	if !merge {
		for _, k := range keys {
			d.NotifyDisabled(ctx, k.ID, "replace-mode import")
		}
		if err = clearTables(ctx, db, data.PerformanceIncluded); err != nil {
			return err
		}
		keys = nil
	}
	if err = d.restore(r, data, keys, merge); err != nil {
		return err
	}
	return gw.WriteJSON(w, r, 200, j.NewObject(j.M("ok", true), j.M("imported", data.counts())))
}

func (d *Data) counts() *j.Object {
	count := func(name string, n int) j.Member { return j.M(name, j.Int(int64(n))) }
	return j.NewObject(count("users", len(d.Users)), count("externalIdentities", len(d.ExternalIdentities)), count("passkeys", len(d.Passkeys)), count("userPreferences", len(d.UserPreferences)), count("groups", len(d.Groups)),
		count("accessRecords", len(d.AccessRecords)), count("apiKeys", len(d.APIKeys)), count("upstreams", len(d.Upstreams)),
		count("proxies", len(d.Proxies)), count("usage", len(d.Usage)), count("searchUsage", len(d.SearchUsage)),
		count("upstreamMetrics", len(d.UpstreamMetrics)), count("performance", len(d.Performance)))
}
