package repo

import (
	"context"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type PerformanceOverviewQuery struct {
	OverviewScope
	GroupBy       string
	Filters       contracts.PerformanceOverviewFilters
	BucketForHour func(string) (string, error)
}

type PerformanceSlicesQuery struct {
	OverviewRange
	Dimension                    string
	Filters                      contracts.PerformanceOverviewFilters
	IncludeTotals, IncludeFacets bool
}

var performanceAxes = []string{"series", "none", "keyId", "userId", "model", "upstream", "operation", "runtimeLocation"}
var facetDimensions = []string{"model", "upstream", "operation", "runtimeLocation", "userId", "keyId"}

func performanceHoursSQL(scoped bool) string {
	condition := ""
	if scoped {
		condition = " AND key_id IN (SELECT id FROM api_keys WHERE user_id=?3)"
	}
	return "SELECT DISTINCT hour FROM performance_summary WHERE hour>=?1 AND hour<?2" + condition + " ORDER BY hour"
}

func coordinateSQL(left, right, dimensions string) string {
	var tests []string
	for col := range strings.SplitSeq(dimensions, ",") {
		tests = append(tests, left+"."+col+" IS "+right+"."+col)
	}
	return strings.Join(tests, " AND ")
}

const performanceCubeDimensions = "key_id,user_id,owned,model,upstream,operation,runtime_location"

var groupingSQL = func() string {
	var cases []string
	for _, axis := range performanceAxes[1:] {
		cases = append(cases, "WHEN '"+axis+"' THEN "+overviewGroupSQL(axis))
	}
	return "CASE grouping " + strings.Join(cases, " ") + " END"
}()

const performanceFiltersSQL = overviewFiltersSQL + ` AND
 (json_array_length(?17)=0 OR operation IN (SELECT value FROM json_each(?17))) AND
 (json_array_length(?18)=0 OR runtime_location IN (SELECT value FROM json_each(?18)))`

// Keep each histogram separate from the summary counts until both have been
// aggregated. A summary may have zero, one or many histogram rows.
const summaryAggregateSQL = `SELECT 'summary' AS part, bucket,axis,grp,min(first_hour) AS first_hour,max(last_hour) AS last_hour,
 CAST(sum(requests) AS TEXT) AS requests,CAST(sum(errors_with_output+errors_no_output) AS TEXT) AS errors,
 CAST(sum(ttft_samples_ok+errors_with_output) AS TEXT) AS ttft,CAST(sum(tpot_samples) AS TEXT) AS tpot,
 CAST(sum(neutral) AS TEXT) AS neutral,NULL AS metric,NULL AS lower,NULL AS upper,NULL AS count
 FROM coordinates WHERE grp IS NOT NULL GROUP BY bucket,axis,grp`

const histogramAggregateSQL = `SELECT 'histogram',bucket,axis,grp,NULL,NULL,NULL,NULL,NULL,NULL,NULL,
 metric,lower,upper,CAST(sum(count) AS TEXT)
 FROM histogram_coordinates WHERE grp IS NOT NULL GROUP BY bucket,axis,grp,metric,lower,upper`

var facetRowsSQL = `SELECT 'facet',facet_bucket,grouping,` + groupingSQL + ` AS facet,min(hour),max(hour),
 NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL
 FROM visible CROSS JOIN (SELECT value AS grouping FROM json_each(?19))
 WHERE facet IS NOT NULL GROUP BY facet_bucket,grouping,facet`

// Keep all axes when a subgroup could fail independently of the total.
// For nonnegative integers with safe totals, every subgroup is safe too.
const overviewTotalAxesSQL = `json_each(CASE WHEN EXISTS (
 SELECT 1 FROM cube WHERE requests<0 OR errors_with_output<0 OR errors_no_output<0
 OR ttft_samples_ok<0 OR tpot_samples<0 OR neutral<0
 OR typeof(requests)<>'integer' OR typeof(errors_with_output)<>'integer' OR typeof(errors_no_output)<>'integer'
 OR typeof(ttft_samples_ok)<>'integer' OR typeof(tpot_samples)<>'integer' OR typeof(neutral)<>'integer')
 OR EXISTS (SELECT count(*) FROM cube HAVING sum(requests)>9007199254740991
 OR sum(errors_with_output+errors_no_output)>9007199254740991 OR sum(ttft_samples_ok+errors_with_output)>9007199254740991
 OR sum(tpot_samples)>9007199254740991 OR sum(neutral)>9007199254740991)
 OR EXISTS (SELECT 1 FROM histogram WHERE count<0 OR typeof(count)<>'integer'
 OR typeof(lower) NOT IN ('integer','real') OR typeof(upper) NOT IN ('integer','real','null')
 OR lower NOT BETWEEN -9007199254740991 AND 9007199254740991
 OR upper NOT BETWEEN -9007199254740991 AND 9007199254740991)
 THEN ?11 ELSE '["none"]' END)`

// performanceSQL builds both views from one snapshot. Overview supplies a
// caller-defined map of hours, while slices use the bucket expression directly.
func performanceSQL(scoped bool, sliceBucket string, totalsOnly, hourly bool) string {
	axes := "json_each(?11)"
	if totalsOnly {
		axes = overviewTotalAxesSQL
	}
	bucket := "CASE WHEN axis='series' THEN mapped ELSE 'all' END"
	facetBucket := "'all'"
	mapped := "hours.value"
	hourJoin := " LEFT JOIN hours ON hours.key=t.hour"
	hours := "hours AS MATERIALIZED (SELECT key,value FROM json_each(?4)), "
	missing := ` UNION ALL SELECT 'missing',hour,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL
 FROM filtered WHERE mapped IS NULL GROUP BY hour`
	if sliceBucket != "" {
		bucket = "mapped"
		facetBucket = "mapped"
		mapped = sliceBucket
		hours, hourJoin = "", ""
		missing = ""
	}
	// When each hour maps to itself, the bucket primary key already makes
	// these histogram coordinates unique. The outer sum still combines axes.
	samples := "sum(b.count)"
	grouping := " GROUP BY mapped,f.key_id,user_id,owned,f.model,f.upstream,f.operation,f.runtime_location,b.metric,b.lower,b.upper"
	if hourly {
		samples, grouping = "b.count", ""
	}
	return "WITH " + hours + bucketSettings + `,
 ranged AS (
 SELECT t.*,k.user_id,k.user_id IS ?7 AS owned,` + mapped + ` AS mapped
 FROM performance_summary t LEFT JOIN api_keys k ON k.id=t.key_id CROSS JOIN settings` + hourJoin + `
 WHERE ` + scopedRange("t", scoped) + `),
 visible AS MATERIALIZED (SELECT *,` + facetBucket + ` AS facet_bucket FROM ranged WHERE ` + visibilitySQL("user_id", "upstream") + `),
 axes AS MATERIALIZED (SELECT value AS axis,CASE WHEN value='series' THEN ?12 ELSE value END AS grouping FROM ` + axes + `),
 filtered AS MATERIALIZED (SELECT * FROM visible WHERE ` + performanceFiltersSQL + `),
 cube AS (
 SELECT mapped, ` + performanceCubeDimensions + `, min(hour) AS first_hour,max(hour) AS last_hour,
 sum(requests) AS requests,sum(errors_with_output) AS errors_with_output,sum(errors_no_output) AS errors_no_output,
 sum(ttft_samples_ok) AS ttft_samples_ok,sum(tpot_samples) AS tpot_samples,sum(neutral) AS neutral
 FROM filtered GROUP BY mapped,` + performanceCubeDimensions + `),
 histogram AS (
 SELECT mapped,f.key_id,user_id,owned,f.model,f.upstream,f.operation,f.runtime_location,b.metric,b.lower,b.upper,` + samples + ` AS count
 FROM filtered f JOIN performance_buckets b ON ` + coordinateSQL("f", "b", performanceDimensions) + grouping + `),
 coordinates AS (
 SELECT cube.*, ` + bucket + ` AS bucket,axis,` + groupingSQL + ` AS grp FROM cube CROSS JOIN axes),
 histogram_coordinates AS (
 SELECT histogram.*, ` + bucket + ` AS bucket,axis,` + groupingSQL + ` AS grp FROM histogram CROSS JOIN axes)
 ` + summaryAggregateSQL + " UNION ALL " + histogramAggregateSQL + " UNION ALL " + facetRowsSQL + `
 UNION ALL SELECT 'orphan',NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL
 WHERE EXISTS(SELECT 1 FROM performance_buckets b LEFT JOIN api_keys k ON k.id=b.key_id WHERE ` + scopedRange("b", scoped) + `
 AND NOT EXISTS(SELECT 1 FROM performance_summary s WHERE ` + coordinateSQL("s", "b", performanceDimensions) + `))` + missing +
		" ORDER BY part DESC,bucket,axis,grp,metric,lower"
}

type performanceRow struct {
	part                     string
	bucket                   any
	axis, group, first, last *string
	counts                   [5]*string
	metric                   *string
	lower, upper             *float64
	count                    *string
}

func (s *PerformanceStore) aggregate(ctx context.Context, query string, args []any, scope OverviewScope, axes []string, groupBy string, f contracts.PerformanceOverviewFilters, facets bool) ([]*performanceRow, error) {
	ops := make([]string, len(f.Operations))
	for i, op := range f.Operations {
		ops[i] = string(op)
	}
	var dimensions []string
	if facets {
		dimensions = facetDimensions
	}
	args = append(args, scope.args()...)
	args = append(args, jsonArray(axes), groupBy, jsonArray(f.KeyIDs), jsonArray(f.UserIDs), jsonArray(f.Models), jsonArray(f.Upstreams), jsonArray(ops), jsonArray(f.RuntimeLocations), jsonArray(dimensions))
	return queryAll(ctx, s.database, func(scan scanFunc) (*performanceRow, error) {
		var r performanceRow
		err := scan(&r.part, &r.bucket, &r.axis, &r.group, &r.first, &r.last, &r.counts[0], &r.counts[1], &r.counts[2], &r.counts[3], &r.counts[4], &r.metric, &r.lower, &r.upper, &r.count)
		return &r, err
	}, query, args...)
}

func (s *PerformanceStore) overviewAggregate(ctx context.Context, q PerformanceOverviewQuery, totalsOnly bool) (*performanceResult, error) {
	scoped := q.GroupBy == "keyId"
	args := []any{q.Start, q.End}
	if scoped {
		args = append(args, q.ActorUserID)
	}
	hours, err := queryAll(ctx, s.database, readColumn[string], performanceHoursSQL(scoped), args...)
	if err != nil {
		return nil, err
	}
	mapping := jsonx.NewObject()
	hourly := true
	for {
		for _, hour := range hours {
			if mapping.Has(hour) {
				return nil, errorText("Performance overview did not accept bucket mapping for " + hour)
			}
			key, err := q.BucketForHour(hour)
			if err != nil {
				return nil, err
			}
			hourly = hourly && key == hour
			mapping.Set(hour, key)
		}
		sql := performanceSQL(scoped, "", totalsOnly, hourly)
		rows, err := s.aggregate(ctx, sql, []any{0, 0, 0, encodeJSON(mapping)}, q.OverviewScope, performanceAxes, q.GroupBy, q.Filters, true)
		if err != nil {
			return nil, err
		}
		hours = hours[:0]
		for _, r := range rows {
			if r.part == "missing" {
				hours = append(hours, r.bucket.(string))
			}
		}
		if len(hours) == 0 {
			return assemblePerformance(rows, false)
		}
	}
}
