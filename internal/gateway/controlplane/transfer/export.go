package transfer

import (
	"context"
	"net/http"
	"time"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/schemas"
	common "github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/upstreams"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func read[T any](ctx context.Context, target *T, load func(context.Context) (T, error)) func() error {
	return func() error {
		value, err := load(ctx)
		*target = value
		return err
	}
}

func (d Deps) exportData(w http.ResponseWriter, r *http.Request, q *j.Object) error {
	ctx, db := r.Context(), d.Repo
	members, err := db.Groups.ListMemberships(ctx)
	if err != nil {
		return err
	}
	data := Data{PerformanceIncluded: q.Field("include_performance") == "1"}
	var groups []*repo.Group
	var records []*ac.AccessRecord
	var proxies []*repo.Proxy
	var stored []*repo.StoredUpstream
	tasks := []func() error{
		read(ctx, &data.Users, db.Users.ListIncludingDeleted), read(ctx, &data.ExternalIdentities, db.ExternalIdentities.ListAll),
		read(ctx, &data.Passkeys, db.Passkeys.ListAll), read(ctx, &data.UserPreferences, db.UserPreferences.ListAll),
		read(ctx, &groups, db.Groups.ListIncludingDeleted), read(ctx, &records, db.AccessRecords.List),
		read(ctx, &data.APIKeys, db.APIKeys.ListIncludingDeleted), read(ctx, &data.Usage, db.Usage.ListAll),
		read(ctx, &data.SearchUsage, db.WebSearchUsage.ListAll), read(ctx, &data.UpstreamMetrics, db.UpstreamMetrics.ListAll),
	}
	if data.PerformanceIncluded {
		tasks = append(tasks, read(ctx, &data.Performance, db.Performance.ListAll))
	}
	tasks = append(tasks, read(ctx, &data.SearchConfig, db.WebSearchConfig.Get), read(ctx, &stored, db.Upstreams.List), read(ctx, &proxies, db.Proxies.List), read(ctx, &data.SiteSettings, db.SiteSettings.Get),
		read(ctx, &data.SingleSignOn, db.SingleSignOn.Get), read(ctx, &data.ClientSettings, db.ClientSettings.ListAll))
	if err = common.Parallel(tasks...); err != nil {
		return err
	}
	for _, g := range groups {
		data.Groups = append(data.Groups, repo.GroupWithMembers{Group: *g, MemberIDs: members[g.ID]})
	}
	for _, a := range records {
		data.AccessRecords = append(data.AccessRecords, a.AccessRecordInput)
	}
	for _, p := range proxies {
		data.Proxies = append(data.Proxies, repo.ProxyInput{ID: p.ID, Name: p.Name, URL: p.URL, DialTimeoutSeconds: p.DialTimeoutSeconds})
	}
	ids := make([]string, len(stored))
	for i, u := range stored {
		ids[i] = u.ID
	}
	manual, err := db.UpstreamModels.ListManualModelsByUpstreams(ctx, ids)
	if err != nil {
		return err
	}
	rows := make([]j.Value, len(stored))
	err = byKind(ctx, len(stored), func(i int) string { return stored[i].Kind }, d.WithUpstreamKind, func(_ context.Context, i int) error {
		u := stored[i]
		row, err := upstreams.SerializeUpstreamForExport(d.Registry, upstreams.StoredRecord(u), manual[u.ID])
		rows[i] = row
		return err
	})
	if err != nil {
		return err
	}
	at := time.UnixMilli(d.Now()).UTC().Format("2006-01-02T15:04:05.000Z")
	data.SearchConfig, err = websearch.ParseWebSearchConfigStrict(data.SearchConfig.Object())
	if err != nil {
		return err
	}
	return gw.WriteJSON(w, r, 200, j.NewObject(j.M("version", j.Int(schemas.ExportVersion)), j.M("exportedAt", at), j.M("data", data.wire(j.NewArray(rows...)))))
}
