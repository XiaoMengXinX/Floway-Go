package transfer

import (
	"cmp"
	"context"
	"net/http"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/collation"
	common "github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/upstreams"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
)

func clearTables(ctx context.Context, db *repo.Repo, performance bool) error {
	stores := []func(context.Context) error{
		db.APIKeys.DeleteAll, db.Usage.DeleteAll, db.WebSearchUsage.DeleteAll,
		db.UpstreamMetrics.DeleteAll, db.Upstreams.DeleteAll, db.Proxies.DeleteAll,
		db.OpenAIResponsesSnapshots.DeleteAll, db.OpenAIResponsesItems.DeleteAll,
		db.UserPreferences.DeleteAll, db.ClientSettings.DeleteAll, db.AccessRecords.DeleteAll,
		db.Groups.DeleteAll,
	}
	if performance {
		stores = append(stores, db.Performance.DeleteAll)
	}
	tasks := make([]func() error, len(stores))
	for i, remove := range stores {
		tasks[i] = func() error { return remove(ctx) }
	}
	return common.Parallel(tasks...)
}

// Each repository commits independently. Later errors leave preceding writes intact.
func (d Deps) restore(r *http.Request, data *Data, previous []*repo.APIKey, merge bool) error {
	ctx, db := r.Context(), d.Repo
	ordered, err := d.prepareUpstreams(ctx, data.Upstreams, merge)
	if err != nil {
		return err
	}
	mode := "replace"
	if merge {
		mode = "merge"
	}
	if err := db.RestoreUsers(ctx, repo.UsersRestoreInput{Mode: mode, Users: data.Users, ExternalIdentities: data.ExternalIdentities, Passkeys: data.Passkeys}); err != nil {
		return err
	}
	for _, p := range data.UserPreferences {
		if err := db.UserPreferences.Save(ctx, p.UserID, p.Preferences); err != nil {
			return err
		}
	}
	if err := db.Groups.Restore(ctx, data.Groups); err != nil {
		return err
	}
	for _, a := range data.AccessRecords {
		if _, err := db.AccessRecords.Save(ctx, a); err != nil {
			return err
		}
	}
	for _, p := range data.Proxies {
		if err := db.Proxies.Save(ctx, p); err != nil {
			return err
		}
	}
	retention := map[string]bool{}
	for _, k := range previous {
		retention[k.ID] = k.DumpRetentionSeconds != nil
	}
	for _, k := range data.APIKeys {
		if err := db.APIKeys.Save(ctx, k); err != nil {
			return err
		}
		if retention[k.ID] && k.DumpRetentionSeconds == nil {
			d.NotifyDisabled(ctx, k.ID, "merge-mode retention disable")
		}
	}
	for _, u := range data.Usage {
		if err := db.Usage.Set(ctx, u); err != nil {
			return err
		}
	}
	for _, s := range data.SearchUsage {
		if err := db.WebSearchUsage.Set(ctx, s); err != nil {
			return err
		}
	}
	for _, m := range data.UpstreamMetrics {
		if err := db.UpstreamMetrics.Set(ctx, m); err != nil {
			return err
		}
	}
	if err := d.restoreUpstreams(r, ordered); err != nil {
		return err
	}
	for _, p := range data.Performance {
		if err := db.Performance.Set(ctx, *p); err != nil {
			return err
		}
	}
	if err := db.SiteSettings.Save(ctx, data.SiteSettings); err != nil {
		return err
	}
	if err := db.SingleSignOn.Save(ctx, data.SingleSignOn); err != nil {
		return err
	}
	for _, s := range data.ClientSettings {
		if err := db.ClientSettings.Save(ctx, s.Scope, s.ScopeID, s.Settings); err != nil {
			return err
		}
	}
	return db.WebSearchConfig.Save(ctx, data.SearchConfig)
}

func normalizeUpstreamOrder(items []Upstream) []Upstream {
	out := slices.Clone(items)
	slices.SortStableFunc(out, func(a, b Upstream) int {
		x, y := a.Record, b.Record
		if n := cmp.Compare(x.SortOrder, y.SortOrder); n != 0 {
			return n
		}
		if n := collation.Compare(x.CreatedAt, y.CreatedAt); n != 0 {
			return n
		}
		return collation.Compare(x.ID, y.ID)
	})
	for i := range out {
		out[i].Record.SortOrder = float64(i)
	}
	return out
}

func (d Deps) prepareUpstreams(ctx context.Context, items []Upstream, merge bool) ([]Upstream, error) {
	if merge {
		existing, err := d.Repo.Upstreams.List(ctx)
		if err != nil {
			return nil, err
		}
		replaced := map[string]bool{}
		for _, u := range items {
			replaced[u.Record.ID] = true
		}
		var retained []Upstream
		for _, u := range existing {
			if !replaced[u.ID] {
				retained = append(retained, Upstream{Record: u.UpstreamRecord})
			}
		}
		items = append(retained, items...)
	}
	return normalizeUpstreamOrder(items), nil
}

func (d Deps) restoreUpstreams(r *http.Request, ordered []Upstream) error {
	ctx := r.Context()
	schedule, err := d.Resolvers.BackgroundSchedulerFromContext(r)
	if err != nil {
		return err
	}
	writer := upstreams.Deps{Repo: d.Repo, Registry: d.Registry, Resolvers: d.Resolvers, Now: d.Now, WithUpstreamKind: d.WithUpstreamKind, WithModelPlugins: d.WithModelPlugins, Log: d.Log}
	return byKind(ctx, len(ordered), func(i int) string { return ordered[i].Record.Kind }, d.WithUpstreamKind, func(ctx context.Context, i int) error {
		u := &ordered[i]
		prev, err := d.Repo.Upstreams.GetByID(ctx, u.Record.ID)
		if err != nil {
			return err
		}
		location := gw.GetRuntimeLocation()
		_, err = writer.SaveUpstream(ctx, upstreams.Change{Previous: prev, Next: &u.Record, ManualModels: u.ManualModels, RawManualModels: u.RawManualModels, Scheduler: schedule, RuntimeLocation: &location})
		return err
	})
}
