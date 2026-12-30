package monitoring

import (
	"cmp"
	"slices"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/collation"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
)

func BuildKeyToUserMap(keys []*repo.APIKey) *j.Object {
	owners := j.NewInsertionOrderedObject()
	for _, k := range keys {
		owners.Set(k.ID, j.Int(k.UserID))
	}
	return owners
}

func usageUserIDForKey(id string, owners *j.Object) int64 {
	n, ok := owners.Number(id)
	if !ok {
		return contracts.TokenUsageUnattributedUserID
	}
	return int64(n.Float64())
}

func recordCostUSD(record contracts.UsageRecord) (*string, error) {
	var cost *string
	total := "0"
	for _, m := range record.Metrics {
		if m.UnitPrice == nil {
			continue
		}
		amount, err := pricing.MultiplyDecimalStrings(m.Quantity, *m.UnitPrice)
		if err != nil {
			return nil, err
		}
		total, err = pricing.AddDecimalStrings(total, amount)
		if err != nil {
			return nil, err
		}
		cost = &total
	}
	return cost, nil
}

type coordinates struct {
	key        string
	user       int64
	hour, item string
}

func coordinate(key, hour, item string, owners *j.Object) coordinates {
	if owners == nil {
		return coordinates{key: key, hour: hour, item: item}
	}
	return coordinates{user: usageUserIDForKey(key, owners), hour: hour, item: item}
}

func (c coordinates) owner(byUser bool) j.Member {
	if byUser {
		return j.M("userId", j.Int(c.user))
	}
	return j.M("keyId", c.key)
}

type usageGroup struct {
	coordinates
	requests float64
	metrics  []contracts.UsageQuantity
	cost     *string
}

func (g *usageGroup) accumulate(r contracts.UsageRecord) error {
	g.requests += float64(r.Requests)
	cost, err := recordCostUSD(r)
	if err != nil {
		return err
	}
	if cost != nil {
		total := "0"
		if g.cost != nil {
			total = *g.cost
		}
		*cost, err = pricing.AddDecimalStrings(total, *cost)
		if err != nil {
			return err
		}
		g.cost = cost
	}
	for _, metric := range r.Metrics {
		i := slices.IndexFunc(g.metrics, func(m contracts.UsageQuantity) bool { return m.Metric == metric.Metric })
		if i < 0 {
			quantity, ok := metric.Quantity.(string)
			if !ok {
				return j.TypeErrorf("usage metric %s quantity must be a decimal string", metric.Metric)
			}
			g.metrics = append(g.metrics, contracts.UsageQuantity{Metric: metric.Metric, Quantity: quantity})
		} else {
			g.metrics[i].Quantity, err = pricing.AddDecimalStrings(g.metrics[i].Quantity, metric.Quantity)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func appendUsage(o *j.Object, requests float64, metrics []contracts.UsageQuantity, cost *string) {
	a := j.NewArray()
	for _, m := range metrics {
		a.Append(j.NewObject(j.M("metric", m.Metric), j.M("quantity", m.Quantity)))
	}
	o.Set("requests", j.Float(requests))
	o.Set("metrics", a)
	var amount j.Value
	if cost != nil {
		amount = *cost
	}
	o.Set("cost", amount)
}

func sortedUsage(groups []*usageGroup, byUser, search bool) *j.Array {
	slices.SortStableFunc(groups, func(a, b *usageGroup) int {
		return cmp.Or(collation.Compare(a.hour, b.hour), cmp.Compare(a.user, b.user), collation.Compare(a.key, b.key), collation.Compare(a.item, b.item))
	})
	out := j.NewArray()
	for _, g := range groups {
		if search {
			out.Append(j.NewObject(j.M("backend", g.item), g.owner(byUser), j.M("hour", g.hour), j.M("requests", j.Float(g.requests))))
		} else {
			row := j.NewObject(g.owner(byUser), j.M("model", g.item), j.M("hour", g.hour))
			appendUsage(row, g.requests, g.metrics, g.cost)
			out.Append(row)
		}
	}
	return out
}

func aggregateUsage(records []contracts.UsageRecord, owners *j.Object) (*j.Array, error) {
	index := make(map[string]*usageGroup)
	var groups []*usageGroup
	for _, r := range records {
		c := coordinate(r.KeyID, r.Hour, r.Model, owners)
		id := c.key
		if owners != nil {
			id = strconv.FormatInt(c.user, 10)
		}
		// Embedded NULs intentionally share a group when the joined keys coincide.
		key := id + "\x00" + r.Model + "\x00" + r.Hour
		g := index[key]
		if g == nil {
			g = &usageGroup{coordinates: c}
			index[key] = g
			groups = append(groups, g)
		}
		if err := g.accumulate(r); err != nil {
			return nil, err
		}
	}
	return sortedUsage(groups, owners != nil, false), nil
}

func AggregateUsageForDisplay(records []contracts.UsageRecord) (*j.Array, error) {
	return aggregateUsage(records, nil)
}

func AggregateUsageByUserForDisplay(records []contracts.UsageRecord, owners *j.Object) (*j.Array, error) {
	return aggregateUsage(records, owners)
}

func aggregateSearch(records []contracts.WebSearchUsageRecord, owners *j.Object) *j.Array {
	index := make(map[coordinates]*usageGroup)
	var groups []*usageGroup
	for _, r := range records {
		c := coordinate(r.KeyID, r.Hour, string(r.Backend), owners)
		g := index[c]
		if g == nil {
			g = &usageGroup{coordinates: c}
			index[c] = g
			groups = append(groups, g)
		}
		g.requests += float64(r.Requests)
	}
	return sortedUsage(groups, owners != nil, true)
}

func AggregateWebSearchUsageByKey(records []contracts.WebSearchUsageRecord) *j.Array {
	return aggregateSearch(records, nil)
}

func AggregateWebSearchUsageByUser(records []contracts.WebSearchUsageRecord, owners *j.Object) *j.Array {
	return aggregateSearch(records, owners)
}
