package monitoring

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/collation"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func (q overviewQuery) globalSummary(id *identity) bool {
	f := q.filters
	return !id.actor.IsAdmin && q.groupBy != "keyId" && len(f.KeyIDs)+len(f.UserIDs)+len(f.Models)+len(f.Upstreams)+len(f.Operations)+len(f.RuntimeLocations) == 0
}

func (d Deps) performanceOverview(w http.ResponseWriter, r *http.Request, raw *j.Object) error {
	q, err := readPerformanceQuery(raw)
	if err != nil {
		return err
	}
	ctx := r.Context()
	id, err := d.loadMonitoringOverviewIdentity(ctx)
	if err != nil {
		return err
	}
	if err = id.monitoringIdentityError(q.filters.KeyIDs); err != nil {
		return err
	}
	if raw.Field("format") == "buckets" {
		return d.performanceSlices(w, r, raw, q, id)
	}
	bucket, err := contracts.NewMetricsBucket(contracts.MetricsBucketOptions{Bucket: q.Bucket, Start: &q.Start, TimeZone: q.TimeZone, TimezoneOffsetMinutes: q.TimezoneOffsetMinutes})
	if err != nil {
		return err
	}
	query := repo.PerformanceOverviewQuery{OverviewScope: id.scope(q.Start, q.End), GroupBy: q.groupBy, Filters: q.filters, BucketForHour: bucket}
	var result *contracts.PerformanceOverviewResult
	var global []contracts.PerformanceDisplayRecord
	read := func() error {
		var err error
		result, err = d.Repo.Performance.QueryOverview(ctx, query)
		return err
	}
	if q.globalSummary(id) {
		err = shared.Parallel(read, func() error {
			var err error
			global, err = d.Repo.Performance.QueryOverviewTotals(ctx, repo.PerformanceOverviewQuery{
				OverviewScope: repo.OverviewScope{Start: q.Start, End: q.End, IsAdmin: true, ActorUserID: id.actor.ID}, GroupBy: "model", BucketForHour: bucket})
			return err
		})
	} else {
		err = read()
	}
	if err != nil {
		return err
	}
	if global != nil {
		result.Axes["none"] = global
	}
	byKey := func(a, b contracts.PerformanceDisplayRecord) int {
		return cmp.Or(collation.Compare(a.Bucket, b.Bucket), id.compareOwnedKeyGroup(a.Group, b.Group))
	}
	if q.groupBy == "keyId" {
		slices.SortStableFunc(result.Series, byKey)
	}
	slices.SortStableFunc(result.Axes["keyId"], byKey)
	axes := j.NewObject()
	for _, name := range []string{"none", "keyId", "userId", "model", "upstream", "operation", "runtimeLocation"} {
		axes.Set(name, displayRecords(result.Axes[name]))
	}
	v := result.DimensionValues
	dims := id.dimensions(v.KeyIDs, v.UserIDs, v.Models, v.Upstreams)
	dims.Set("operations", stringArray(v.Operations))
	dims.Set("runtimeLocations", stringArray(v.RuntimeLocations))
	out := j.NewObject(j.M("series", displayRecords(result.Series)), j.M("axes", axes), j.M("dimensionValues", dims))
	users, upstreams := map[int64]bool{}, map[string]bool{}
	revealFacets(v, users, upstreams)
	out.Assign(id.monitoringIdentityMetadata(users))
	out.Set("upstreams", id.monitoringUpstreamMetadata(upstreams))
	return gwruntime.WriteJSON(w, r, 200, out)
}

func revealFacets(v contracts.PerformanceDimensionValues, users map[int64]bool, upstreams map[string]bool) {
	for _, id := range v.UserIDs {
		users[id] = true
	}
	for _, id := range v.Upstreams {
		upstreams[id] = true
	}
}

func performanceCounts(c contracts.PerformanceCounts) *j.Object {
	return j.NewObject(j.M("group", c.Group), j.M("requests", j.Int(c.Requests)), j.M("errors", j.Int(c.Errors)),
		j.M("ttftSamples", j.Int(c.TTFTSamples)), j.M("tpotSamples", j.Int(c.TPOTSamples)), j.M("neutral", j.Int(c.Neutral)))
}

func nullableNumber(p *float64) j.Value {
	if p == nil {
		return nil
	}
	return j.Float(*p)
}

var percentileNames = []string{"ttftMsP50", "ttftMsP95", "ttftMsP99", "tpotUsP50", "tpotUsP95", "tpotUsP99"}

func displayRecords(records []contracts.PerformanceDisplayRecord) *j.Array {
	rows := j.NewArray()
	for _, v := range records {
		row := j.NewObject(j.M("bucket", v.Bucket))
		row.Assign(performanceCounts(v.PerformanceCounts))
		for i, p := range []*float64{v.TTFTMSP50, v.TTFTMSP95, v.TTFTMSP99, v.TPOTUSP50, v.TPOTUSP95, v.TPOTUSP99} {
			row.Set(percentileNames[i], nullableNumber(p))
		}
		rows.Append(row)
	}
	return rows
}

func displayGlobalSummary(v contracts.PerformanceSliceRecord) (*j.Object, error) {
	row := performanceCounts(v.PerformanceCounts)
	row.Set("bucket", "all")
	for i, metric := range []string{contracts.TTFTMetric, contracts.TPOTMetric} {
		var buckets []contracts.HistogramBucket
		for _, b := range v.Buckets {
			if b.Metric == metric {
				buckets = append(buckets, b.HistogramBucket)
			}
		}
		for k, p := range []float64{0.5, 0.95, 0.99} {
			value, err := contracts.PercentileFromBuckets(buckets, p)
			if err != nil {
				return nil, err
			}
			row.Set(percentileNames[3*i+k], nullableNumber(value))
		}
	}
	return row, nil
}
