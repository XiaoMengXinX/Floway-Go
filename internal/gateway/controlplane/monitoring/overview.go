package monitoring

import (
	"net/http"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func (id *identity) dimensions(keys []string, users []int64, models, upstreams []string) *j.Object {
	return j.NewObject(
		j.M("keyIds", stringArray(contracts.SortAPIKeyIDsByName(keys, id.names))), j.M("userIds", shared.IDArray(users)),
		j.M("models", stringArray(models)), j.M("upstreams", stringArray(upstreams)),
	)
}

func (id *identity) usageAxes(groups map[string][]contracts.UsageOverviewRecord) *j.Object {
	axes := j.NewObject()
	slices.SortStableFunc(groups["keyId"], func(a, b contracts.UsageOverviewRecord) int { return id.compareOwnedKeyGroup(a.Group, b.Group) })
	for _, axis := range []string{"none", "keyId", "userId", "model", "upstream"} {
		rows := j.NewArray()
		for _, g := range groups[axis] {
			row := j.NewObject(j.M("group", g.Group))
			appendUsage(row, float64(g.Requests), g.Metrics, g.Cost)
			rows.Append(row)
		}
		axes.Set(axis, rows)
	}
	return axes
}

func (d Deps) tokenUsageOverview(w http.ResponseWriter, r *http.Request, raw *j.Object) error {
	q, err := readUsageOverviewQuery(raw)
	if err != nil {
		return err
	}
	ctx := r.Context()
	now := d.Now()
	id, err := d.loadMonitoringOverviewIdentity(ctx)
	if err != nil {
		return err
	}
	f := q.filters
	if err = id.monitoringIdentityError(f.KeyIDs); err != nil {
		return err
	}
	scope, plan, err := q.plan(id, now)
	if err != nil {
		return err
	}
	var results []contracts.UsageOverviewResult
	if scope.Start < scope.End {
		results, err = d.Repo.Usage.QueryOverview(ctx, repo.UsageOverviewQuery{OverviewRange: scope,
			Filters: contracts.UsageOverviewFilters{KeyIDs: f.KeyIDs, UserIDs: f.UserIDs, Models: f.Models, Upstreams: f.Upstreams}})
		if err != nil {
			return err
		}
	}
	buckets := j.NewArray()
	users, upstreams := map[int64]bool{}, map[string]bool{}
	for _, v := range results {
		bucket, err := bucketObject(scope.Bucket, v.FirstHour, v.LastHour)
		if err != nil {
			return err
		}
		vals := v.DimensionValues
		for _, u := range vals.UserIDs {
			users[u] = true
		}
		for _, s := range vals.Upstreams {
			u, err := contracts.UsageUpstreamFromDimensionValue(s)
			if err != nil {
				return err
			}
			if u != nil {
				upstreams[*u] = true
			}
		}
		bucket.Set("axes", id.usageAxes(v.Axes))
		bucket.Set("dimensionValues", id.dimensions(vals.KeyIDs, vals.UserIDs, vals.Models, vals.Upstreams))
		buckets.Append(bucket)
	}
	out := j.NewObject(j.M("cursor", plan.Cursor), j.M("reset", plan.Reset), j.M("start", scope.Start), j.M("end", scope.End), j.M("buckets", buckets))
	out.Assign(id.monitoringIdentityMetadata(users))
	out.Assign(id.monitoringOverviewVisibility(scope.OverviewScope, scope.OwnedKeysOnly))
	out.Set("upstreams", id.monitoringUpstreamMetadata(upstreams))
	return gwruntime.WriteJSON(w, r, 200, out)
}
