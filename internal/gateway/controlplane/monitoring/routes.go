// Package monitoring serves usage, performance and upstream metrics.
package monitoring

import (
	"net/http"
	"time"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/access"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/schemas"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type Deps struct {
	Repo *repo.Repo
	Now  func() int64
}

func Register(m *routing.Mux, d Deps) {
	if d.Now == nil {
		d.Now = func() int64 { return time.Now().UnixMilli() }
	}
	m.Auth("GET", "/api/token-usage", routing.Query(schemas.TokenUsageQuery, d.tokenUsage))
	m.Auth("GET", "/api/search-usage", routing.Query(schemas.WebSearchUsageQuery, d.webSearchUsage))
	m.Auth("GET", "/api/token-usage/overview", routing.Query(schemas.TokenUsageOverviewQuery, d.tokenUsageOverview))
	m.Auth("GET", "/api/performance/overview", routing.Query(schemas.PerformanceQuery, d.performanceOverview))
	m.Auth("GET", "/api/upstream-metrics", routing.Query(schemas.UpstreamMetricsQuery, d.upstreamMetrics))
}

func viewUpstream(id string) ac.AccessCheck {
	return ac.AccessCheck{Target: ac.AccessScope{Kind: ac.UpstreamScope, UpstreamID: id}, Requirement: ac.AccessRequirement{Permission: ac.UpstreamView}}
}

func (d Deps) upstreamMetrics(w http.ResponseWriter, r *http.Request, q *j.Object) error {
	ctx := r.Context()
	user, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return err
	}
	id, _ := q.String("upstream_id")
	allowed, err := access.CheckMany(ctx, d.Repo, user, []ac.AccessCheck{viewUpstream(id)})
	if err != nil {
		return err
	}
	var upstream *repo.StoredUpstream
	if allowed[0] {
		upstream, err = d.Repo.Upstreams.GetByID(ctx, id)
		if err != nil {
			return err
		}
	}
	if upstream == nil {
		return gwruntime.WriteError(w, r, 404, "Upstream not found")
	}
	start, _ := q.Number("start")
	end, _ := q.Number("end")
	step, _ := q.Number("step")
	records, err := d.Repo.UpstreamMetrics.Query(ctx, id, start.Float64(), end.Float64(), step.Float64())
	if err != nil {
		return err
	}
	out := j.NewArray()
	for _, v := range records {
		out.Append(j.NewObject(j.M("upstreamId", v.UpstreamID), j.M("name", v.Name), j.M("timestamp", j.Float(v.Timestamp)), j.M("value", j.Float(v.Value)), j.M("labels", v.Labels)))
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("records", out), j.M("start", start), j.M("end", end), j.M("step", step)))
}
