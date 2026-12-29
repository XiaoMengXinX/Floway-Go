package monitoring

import (
	"math"
	"net/http"
	"slices"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type edgeTable struct {
	pairs   *j.Array
	indices map[float64]int
}

func (e edgeTable) ref(b contracts.HistogramBucket) *j.Array {
	index, ok := e.indices[b.Lower]
	if !ok {
		index = e.pairs.Len()
		e.indices[b.Lower] = index
		e.pairs.Append(j.NewArray(j.Float(b.Lower), nullableNumber(b.Upper)))
	}
	return j.NewArray(j.Int(int64(index)), j.Float(b.Count))
}

type histogramEdges map[string]edgeTable

func (edges histogramEdges) row(v contracts.PerformanceSliceRecord) *j.Object {
	row := performanceCounts(v.PerformanceCounts)
	ttft, tpot := j.NewArray(), j.NewArray()
	for _, b := range v.Buckets {
		ref := edges[b.Metric].ref(b.HistogramBucket)
		if b.Metric == contracts.TTFTMetric {
			ttft.Append(ref)
		} else {
			tpot.Append(ref)
		}
	}
	row.Set("ttft", ttft)
	row.Set("tpot", tpot)
	return row
}

func (d Deps) performanceSlices(w http.ResponseWriter, r *http.Request, raw *j.Object, q overviewQuery, id *identity) error {
	if math.IsNaN(contracts.MetricsBucketHours(q.Bucket)) {
		return badRequest("Performance queries require fixed-width buckets")
	}
	if raw.Has("cursor") && q.cursor == nil {
		return badRequest("Cursor must be a valid UTC hour")
	}
	scope, plan, err := q.plan(id, d.Now())
	if err != nil {
		return err
	}
	dimension, _ := raw.String("dimension")
	if dimension == "" {
		dimension = q.groupBy
	}
	facets := dimension == q.groupBy
	summary := facets && q.globalSummary(id)
	ctx := r.Context()
	var results, global []contracts.PerformanceQuerySlice
	read := func() error {
		if scope.Start >= scope.End {
			return nil
		}
		var err error
		results, err = d.Repo.Performance.QuerySlices(ctx, repo.PerformanceSlicesQuery{OverviewRange: scope, Dimension: dimension, Filters: q.filters, IncludeFacets: facets, IncludeTotals: facets && !summary})
		return err
	}
	if summary && q.Start < scope.End {
		err = shared.Parallel(read, func() error {
			var err error
			all := repo.OverviewScope{Start: q.Start, End: scope.End, ActorUserID: id.actor.ID, IsAdmin: true}
			global, err = d.Repo.Performance.QuerySlices(ctx, repo.PerformanceSlicesQuery{OverviewRange: repo.OverviewRange{OverviewScope: all}, Dimension: "none"})
			return err
		})
	} else {
		err = read()
	}
	if err != nil {
		return err
	}
	buckets := j.NewArray()
	users, upstreams := map[int64]bool{}, map[string]bool{}
	edges := histogramEdges{contracts.TTFTMetric: {j.NewArray(), map[float64]int{}}, contracts.TPOTMetric: {j.NewArray(), map[float64]int{}}}
	for _, v := range results {
		bucket, err := bucketObject(scope.Bucket, v.FirstHour, v.LastHour)
		if err != nil {
			return err
		}
		rows := make([]j.Value, 0, len(v.Rows))
		for _, rec := range v.Rows {
			switch dimension {
			case "userId":
				u, err := strconv.ParseInt(rec.Group, 10, 64)
				if err != nil {
					return err
				}
				users[u] = true
			case "upstream":
				upstreams[rec.Group] = true
			}
			rows = append(rows, edges.row(rec))
		}
		// Edge IDs follow the repository order even when the display order differs.
		if dimension == "keyId" {
			slices.SortStableFunc(rows, func(a, b j.Value) int {
				return id.compareOwnedKeyGroup(a.(*j.Object).Field("group").(string), b.(*j.Object).Field("group").(string))
			})
		}
		bucket.Set("rows", j.NewArray(rows...))
		if v.Total != nil {
			bucket.Set("total", edges.row(*v.Total))
		}
		vals := v.DimensionValues
		revealFacets(vals, users, upstreams)
		bucket.Set("dimensionValues", j.NewObject(j.M("models", stringArray(vals.Models)), j.M("upstreams", stringArray(vals.Upstreams)),
			j.M("operations", stringArray(vals.Operations)), j.M("runtimeLocations", stringArray(vals.RuntimeLocations)),
			j.M("userIds", shared.IDArray(vals.UserIDs)), j.M("keyIds", stringArray(contracts.SortAPIKeyIDsByName(vals.KeyIDs, id.names)))))
		buckets.Append(bucket)
	}
	out := j.NewObject(j.M("start", scope.Start), j.M("end", scope.End), j.M("cursor", plan.Cursor), j.M("reset", plan.Reset), j.M("buckets", buckets),
		j.M("edges", j.NewObject(j.M(contracts.TTFTMetric, edges[contracts.TTFTMetric].pairs), j.M(contracts.TPOTMetric, edges[contracts.TPOTMetric].pairs))))
	out.Assign(id.monitoringOverviewVisibility(scope.OverviewScope, scope.OwnedKeysOnly))
	out.Assign(id.monitoringIdentityMetadata(users))
	out.Set("upstreams", id.monitoringUpstreamMetadata(upstreams))
	if summary {
		var value j.Value
		if len(global) > 0 && len(global[0].Rows) > 0 {
			value, err = displayGlobalSummary(global[0].Rows[0])
			if err != nil {
				return err
			}
		}
		out.Set("globalSummary", value)
	}
	return gwruntime.WriteJSON(w, r, 200, out)
}
