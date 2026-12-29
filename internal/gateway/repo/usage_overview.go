package repo

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/collation"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
)

type UsageOverviewQuery struct {
	OverviewRange
	Filters contracts.UsageOverviewFilters
}

var usageAxes = []string{"none", "keyId", "userId", "model", "upstream"}

func (q UsageOverviewQuery) sql() string {
	source := func(table, columns string) string {
		return "SELECT t.hour,t.key_id,t.model,t.upstream,coalesce(k.user_id,?11) AS owner,k.user_id IS ?7 AS owned," +
			columns + " FROM " + table + " t LEFT JOIN api_keys k ON k.id=t.key_id WHERE " + scopedRange("t", q.OwnedKeysOnly) +
			" AND " + visibilitySQL("coalesce(k.user_id,?11)", "t.upstream")
	}
	// Row order gives each metric its position within every group.
	return "WITH " + bucketSettings + ", visible AS (" +
		source("usage", "t.rowid AS seq,t.metric,t.quantity,t.unit_price,NULL AS requests") + " UNION ALL " +
		source("usage_requests", "t.rowid,NULL,NULL,NULL,t.requests") +
		"), scoped AS (SELECT " + q.bucketSQL("hour") + ` AS bucket,hour,key_id,model,
 coalesce(?17||upstream,?18) AS upstream,owner AS user_id,owned,metric,quantity,unit_price,requests,seq
 FROM visible CROSS JOIN settings),
 selected AS (SELECT *,
` + overviewFiltersSQL + ` AS included FROM scoped),
 totals AS (SELECT bucket,grouping,` + usageGroupingCases + ` END AS grp,CAST(sum(requests) AS TEXT) AS total
 FROM selected CROSS JOIN (SELECT value AS grouping FROM json_each(?12))
 WHERE included AND requests IS NOT NULL AND grp IS NOT NULL GROUP BY bucket,grouping,grp)
 SELECT * FROM (SELECT bucket,hour,key_id,model,upstream,CAST(user_id AS TEXT),owned,metric,quantity,unit_price,included,NULL AS total,seq,NULL AS axis,NULL AS grp
 FROM selected UNION ALL SELECT bucket,'','','','','',0,NULL,NULL,NULL,0,total,NULL,grouping,grp FROM totals)
 ORDER BY total IS NOT NULL,seq,axis,grp`
}

type usageOverviewRow struct {
	bucket                            any
	hour, key, model, user            string
	upstream                          string
	included                          bool
	axis, group                       *string
	owned                             bool
	metric, quantity, price, requests *string
}

type usageBucket struct {
	result contracts.UsageOverviewResult
	groups map[string]map[string]*contracts.UsageOverviewRecord
}

func newUsageBucket(hour string) *usageBucket {
	b := &usageBucket{result: contracts.UsageOverviewResult{FirstHour: hour, LastHour: hour, Axes: map[string][]contracts.UsageOverviewRecord{},
		DimensionValues: contracts.UsageDimensionValues{KeyIDs: []string{}, UserIDs: []int64{}, Models: []string{}, Upstreams: []string{}}}, groups: map[string]map[string]*contracts.UsageOverviewRecord{}}
	for _, axis := range usageAxes {
		b.groups[axis] = map[string]*contracts.UsageOverviewRecord{}
	}
	return b
}

func (b *usageBucket) record(axis, key string) *contracts.UsageOverviewRecord {
	groups := b.groups[axis]
	if groups[key] == nil {
		groups[key] = &contracts.UsageOverviewRecord{Group: key, Metrics: []contracts.UsageQuantity{}}
	}
	return groups[key]
}
func (b *usageBucket) add(row *usageOverviewRow) error {
	if row.requests != nil {
		n, err := safeInteger(*row.requests, "Usage overview requests")
		if err != nil {
			return err
		}
		b.record(*row.axis, *row.group).Requests = n
		return nil
	}
	result := &b.result
	result.FirstHour = min(result.FirstHour, row.hour)
	result.LastHour = max(result.LastHour, row.hour)
	values := &result.DimensionValues
	upstream := row.upstream
	user, err := strconv.ParseFloat(row.user, 64)
	if err != nil {
		return err
	}
	userID := int64(user)
	values.Models = append(values.Models, row.model)
	values.UserIDs = append(values.UserIDs, userID)
	values.Upstreams = append(values.Upstreams, upstream)
	if row.owned {
		values.KeyIDs = append(values.KeyIDs, row.key)
	}
	if !row.included || row.metric == nil {
		return nil
	}
	var cost *string
	if row.price != nil {
		product, err := pricing.MultiplyDecimalStrings(*row.quantity, *row.price)
		if err != nil {
			return err
		}
		cost = &product
	}
	for i, key := range []string{"all", row.key, row.user, row.model, upstream} {
		axis := usageAxes[i]
		if axis == "keyId" && !row.owned {
			continue
		}
		r := b.record(axis, key)
		index := slices.IndexFunc(r.Metrics, func(m contracts.UsageQuantity) bool { return m.Metric == *row.metric })
		if index < 0 {
			r.Metrics = append(r.Metrics, contracts.UsageQuantity{Metric: *row.metric, Quantity: *row.quantity})
		} else {
			m := &r.Metrics[index]
			m.Quantity, err = pricing.AddDecimalStrings(m.Quantity, *row.quantity)
			if err != nil {
				return err
			}
		}
		if cost != nil {
			if r.Cost == nil {
				r.Cost = cost
			} else {
				sum, err := pricing.AddDecimalStrings(*r.Cost, *cost)
				if err != nil {
					return err
				}
				r.Cost = &sum
			}
		}
	}
	return nil
}

func (b *usageBucket) finish() contracts.UsageOverviewResult {
	for axis, groups := range b.groups {
		rows := make([]contracts.UsageOverviewRecord, 0, len(groups))
		for _, record := range groups {
			rows = append(rows, *record)
		}
		slices.SortFunc(rows, func(a, b contracts.UsageOverviewRecord) int {
			if c := collation.Compare(a.Group, b.Group); c != 0 {
				return c
			}
			return cmp.Compare(a.Group, b.Group)
		})
		b.result.Axes[axis] = rows
	}
	v := &b.result.DimensionValues
	v.KeyIDs = sortedUnique(v.KeyIDs, jsonx.Compare)
	v.UserIDs = sortedUnique(v.UserIDs, cmp.Compare[int64])
	v.Models = sortedUnique(v.Models, jsonx.Compare)
	v.Upstreams = sortedUnique(v.Upstreams, jsonx.Compare)
	return b.result
}

func (s *UsageStore) QueryOverview(ctx context.Context, q UsageOverviewQuery) ([]contracts.UsageOverviewResult, error) {
	args, err := q.bucketArgs()
	if err != nil {
		return nil, err
	}
	args = append(args, q.OverviewScope.args()...)
	args = append(args, contracts.TokenUsageUnattributedUserID, jsonArray(usageAxes),
		jsonArray(q.Filters.KeyIDs), jsonArray(q.Filters.UserIDs), jsonArray(q.Filters.Models), jsonArray(q.Filters.Upstreams),
		contracts.UsageUpstreamDimensionPrefix, contracts.UsageWithoutUpstreamDimensionValue)
	// Keep decimal aggregation outside the single connection. Scan already
	// allocates each row, so buffer just its pointer until validation completes.
	rows, err := queryAll(ctx, s.database, func(scan scanFunc) (*usageOverviewRow, error) {
		var r usageOverviewRow
		var seq any
		err := scan(&r.bucket, &r.hour, &r.key, &r.model, &r.upstream, &r.user, &r.owned, &r.metric, &r.quantity, &r.price, &r.included, &r.requests, &seq, &r.axis, &r.group)
		if err == nil && r.metric != nil {
			err = parseStoredMetric(contracts.UsageMetricRecord{Metric: *r.metric, Quantity: *r.quantity, UnitPrice: r.price})
		}
		return &r, err
	}, q.sql(), args...)
	if err != nil {
		return nil, err
	}
	buckets := map[any]*usageBucket{}
	for _, r := range rows {
		if r.bucket == nil {
			return nil, errors.New("Usage overview has an invalid bucket")
		}
		b := buckets[r.bucket]
		if b == nil {
			b = newUsageBucket(r.hour)
			buckets[r.bucket] = b
		}
		if err = b.add(r); err != nil {
			return nil, err
		}
	}
	results := make([]contracts.UsageOverviewResult, 0, len(buckets))
	for _, b := range buckets {
		results = append(results, b.finish())
	}
	slices.SortFunc(results, func(a, b contracts.UsageOverviewResult) int { return collation.Compare(a.FirstHour, b.FirstHour) })
	return results, nil
}
