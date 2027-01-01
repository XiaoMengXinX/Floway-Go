package repo

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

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

// Aggregate one dimension at a time so SQLite sorts only the rows of that
// dimension. Materialize the filtered requests once for all five scans.
var usageTotalsSQL = func() string {
	var parts []string
	for _, axis := range usageAxes {
		parts = append(parts, `SELECT bucket,'`+axis+`' AS grouping,`+overviewGroupSQL(axis)+` AS grp,CAST(sum(requests) AS TEXT) AS total
 FROM request_rows WHERE grp IS NOT NULL GROUP BY bucket,grp`)
	}
	return strings.Join(parts, " UNION ALL ")
}()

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
 coalesce(?12||upstream,?17) AS upstream,owner AS user_id,owned,metric,quantity,unit_price,requests,seq
 FROM visible CROSS JOIN settings),
 selected AS (SELECT *,
` + overviewFiltersSQL + ` AS included FROM scoped),
 request_rows AS MATERIALIZED (SELECT bucket,key_id,owned,user_id,model,upstream,requests FROM selected WHERE included AND requests IS NOT NULL),
 totals AS (` + usageTotalsSQL + `)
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
	result                  contracts.UsageOverviewResult
	groups                  map[string]map[string]*contracts.UsageOverviewRecord
	keys, models, upstreams map[string]struct{}
	users                   map[int64]struct{}
}

func newUsageBucket(hour string) *usageBucket {
	b := &usageBucket{
		result:    contracts.UsageOverviewResult{FirstHour: hour, LastHour: hour, Axes: map[string][]contracts.UsageOverviewRecord{}},
		groups:    map[string]map[string]*contracts.UsageOverviewRecord{},
		keys:      map[string]struct{}{},
		models:    map[string]struct{}{},
		upstreams: map[string]struct{}{},
		users:     map[int64]struct{}{},
	}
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

type usageCostTerm struct {
	metric, quantity, price string // An empty price denotes NULL. Stored decimals are canonical.
}

type usageCostCount struct {
	first, count int
}

type usageCostTerms map[usageCostTerm]usageCostCount

func (terms usageCostTerms) collect(row *usageOverviewRow) {
	key := usageCostTerm{metric: *row.metric, quantity: *row.quantity}
	if row.price != nil {
		key.price = *row.price
	}
	entry := terms[key]
	if entry.count == 0 {
		entry.first = len(terms)
	}
	entry.count++
	terms[key] = entry
}

// Only extreme products expose the order of decimal additions. A sum over
// the digit limit is valid until it becomes an operand of the next addition.
func (terms usageCostTerms) sum(r *contracts.UsageOverviewRecord) error {
	keys := slices.SortedFunc(maps.Keys(terms), func(a, b usageCostTerm) int {
		return cmp.Or(cmp.Compare(a.metric, b.metric), cmp.Compare(a.quantity, b.quantity), cmp.Compare(a.price, b.price))
	})
	type page struct {
		first int
		keys  []usageCostTerm
	}
	var pages []page
	for len(keys) > 0 {
		n := 1
		first := terms[keys[0]].first
		for n < len(keys) && n < 64 && keys[n].metric == keys[0].metric {
			first = min(first, terms[keys[n]].first)
			n++
		}
		pages = append(pages, page{first, keys[:n]})
		keys = keys[n:]
	}
	slices.SortFunc(pages, func(a, b page) int { return cmp.Compare(a.first, b.first) })
	for _, p := range pages {
		for _, term := range p.keys {
			if term.price == "" {
				continue
			}
			quantity := term.quantity
			if count := terms[term].count; count > 1 {
				var err error
				quantity, err = pricing.MultiplyDecimalStrings(quantity, strconv.Itoa(count))
				if err != nil {
					return err
				}
			}
			cost, err := pricing.MultiplyDecimalStrings(quantity, term.price)
			if err != nil {
				return err
			}
			if err := addUsageCost(r, cost); err != nil {
				return err
			}
		}
	}
	return nil
}

// The first visible facet orders buckets when more than one total is invalid.
func (b *usageBucket) firstFacet() (string, string) {
	axis, values := "keyId", b.keys
	if len(values) == 0 {
		axis, values = "model", b.models
	}
	var first string
	found := false
	for v := range values {
		if !found || v < first {
			first, found = v, true
		}
	}
	return axis, first
}

func finishUsageBuckets(buckets map[any]*usageBucket, costs map[*contracts.UsageOverviewRecord]usageCostTerms, requestErrors map[any]error) error {
	ordered := slices.SortedFunc(maps.Keys(buckets), func(a, b any) int {
		x, u := buckets[a].firstFacet()
		y, v := buckets[b].firstFacet()
		if c := cmp.Or(cmp.Compare(x, y), cmp.Compare(u, v)); c != 0 {
			return c
		}
		// SQLite orders numeric bucket IDs before hourly text overrides.
		idA, textA := a.(string)
		idB, textB := b.(string)
		if textA != textB {
			if textA {
				return 1
			}
			return -1
		}
		if textA {
			return cmp.Compare(idA, idB)
		}
		return cmp.Compare(buckets[a].result.FirstHour, buckets[b].result.FirstHour)
	})
	for _, id := range ordered {
		if costs != nil {
			b := buckets[id]
			for _, axis := range slices.Sorted(maps.Keys(b.groups)) {
				for _, key := range slices.Sorted(maps.Keys(b.groups[axis])) {
					r := b.groups[axis][key]
					if err := costs[r].sum(r); err != nil {
						return err
					}
				}
			}
		}
		if err := requestErrors[id]; err != nil {
			return err
		}
	}
	return nil
}

func addUsageCost(r *contracts.UsageOverviewRecord, cost string) error {
	if r.Cost == nil {
		r.Cost = new(cost)
		return nil
	}
	total, err := pricing.AddDecimalStrings(*r.Cost, cost)
	if err != nil {
		return err
	}
	*r.Cost = total
	return nil
}

func (b *usageBucket) add(row *usageOverviewRow, terms map[*contracts.UsageOverviewRecord]usageCostTerms) error {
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

	upstream := row.upstream
	user, err := strconv.ParseFloat(row.user, 64)
	if err != nil {
		return err
	}
	b.models[row.model] = struct{}{}
	b.users[int64(user)] = struct{}{}
	b.upstreams[upstream] = struct{}{}
	if row.owned {
		b.keys[row.key] = struct{}{}
	}
	if !row.included || row.metric == nil {
		return nil
	}
	var cost string
	if row.price != nil && terms == nil {
		cost, err = pricing.MultiplyDecimalStrings(*row.quantity, *row.price)
		if err != nil {
			return err
		}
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
		if terms != nil {
			if terms[r] == nil {
				terms[r] = make(usageCostTerms)
			}
			terms[r].collect(row)
		} else if row.price != nil {
			if err := addUsageCost(r, cost); err != nil {
				return err
			}
		}
	}
	return nil
}

func sortedDimension[T comparable](set map[T]struct{}, compare func(T, T) int) []T {
	values := make([]T, 0, len(set))
	for value := range set {
		values = append(values, value)
	}
	slices.SortFunc(values, compare)
	return values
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
			// Groups that compare equal list those with metrics before request-only ones.
			if requestOnly := len(a.Metrics) == 0; requestOnly != (len(b.Metrics) == 0) {
				if requestOnly {
					return 1
				}
				return -1
			}
			return cmp.Compare(a.Group, b.Group)
		})
		b.result.Axes[axis] = rows
	}
	v := &b.result.DimensionValues
	v.KeyIDs = sortedDimension(b.keys, jsonx.Compare)
	v.UserIDs = sortedDimension(b.users, cmp.Compare[int64])
	v.Models = sortedDimension(b.models, jsonx.Compare)
	v.Upstreams = sortedDimension(b.upstreams, jsonx.Compare)
	return b.result
}

func (s *UsageStore) QueryOverview(ctx context.Context, q UsageOverviewQuery) ([]contracts.UsageOverviewResult, error) {
	args, err := q.bucketArgs()
	if err != nil {
		return nil, err
	}
	args = append(args, q.OverviewScope.args()...)
	args = append(args, contracts.TokenUsageUnattributedUserID, contracts.UsageUpstreamDimensionPrefix,
		jsonArray(q.Filters.KeyIDs), jsonArray(q.Filters.UserIDs), jsonArray(q.Filters.Models), jsonArray(q.Filters.Upstreams),
		contracts.UsageWithoutUpstreamDimensionValue)
	// Keep decimal aggregation outside the single connection. Scan already
	// allocates each row, so buffer just its pointer until validation completes.
	maxInteger, maxScale := 0, 0
	rows, err := queryAll(ctx, s.database, func(scan scanFunc) (*usageOverviewRow, error) {
		var r usageOverviewRow
		var seq any
		err := scan(&r.bucket, &r.hour, &r.key, &r.model, &r.upstream, &r.user, &r.owned, &r.metric, &r.quantity, &r.price, &r.included, &r.requests, &seq, &r.axis, &r.group)
		if err == nil && r.metric != nil {
			err = parseStoredMetric(contracts.UsageMetricRecord{Metric: *r.metric, Quantity: *r.quantity, UnitPrice: r.price})
			if r.included && r.price != nil {
				q, fracQ, _ := strings.Cut(*r.quantity, ".")
				p, fracP, _ := strings.Cut(*r.price, ".")
				maxInteger = max(maxInteger, len(q)+len(p))
				maxScale = max(maxScale, len(fracQ)+len(fracP))
			}
		}
		return &r, err
	}, q.sql(), args...)
	if err != nil {
		return nil, err
	}
	// Summing N nonnegative products adds at most the number of digits in N.
	// Only wider sums can hit pricing's operand limit and expose term order.
	var terms map[*contracts.UsageOverviewRecord]usageCostTerms
	if maxInteger+maxScale+len(strconv.Itoa(len(rows))) > 1000 {
		terms = make(map[*contracts.UsageOverviewRecord]usageCostTerms)
	}
	buckets := map[any]*usageBucket{}
	var requestErrors map[any]error
	for _, r := range rows {
		if r.bucket == nil {
			return nil, errors.New("Usage overview has an invalid bucket")
		}
		b := buckets[r.bucket]
		if b == nil {
			b = newUsageBucket(r.hour)
			buckets[r.bucket] = b
		}
		if err := b.add(r, terms); err != nil {
			if r.requests == nil {
				return nil, err
			}
			// SQL orders totals by axis and group. Keep the first error per
			// bucket until its costs have been checked in facet order.
			if requestErrors == nil {
				requestErrors = make(map[any]error)
			}
			if requestErrors[r.bucket] == nil {
				requestErrors[r.bucket] = err
			}
		}
	}
	if terms != nil || requestErrors != nil {
		if err := finishUsageBuckets(buckets, terms, requestErrors); err != nil {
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
