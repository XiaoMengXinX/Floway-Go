package repo

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/collation"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type performanceCoordinate struct {
	bucket      any
	axis, group string
}

type performanceGroup struct {
	performanceCoordinate
	contracts.PerformanceSliceRecord
}

type performanceResult struct {
	groups []*performanceGroup
	slices map[any]*contracts.PerformanceQuerySlice
}

func (result *performanceResult) slice(bucket any) *contracts.PerformanceQuerySlice {
	s := result.slices[bucket]
	if s == nil {
		s = &contracts.PerformanceQuerySlice{Rows: []contracts.PerformanceSliceRecord{}, DimensionValues: contracts.PerformanceDimensionValues{
			KeyIDs: []string{}, UserIDs: []int64{}, Models: []string{}, Upstreams: []string{}, Operations: []contracts.PerformanceOperation{}, RuntimeLocations: []string{},
		}}
		result.slices[bucket] = s
	}
	return s
}

func safeCount(value string) (int64, error) {
	n, err := strconv.ParseUint(value, 10, 53)
	if err != nil {
		return 0, jsonx.RangeErrorf("Performance count exceeds the safe integer range")
	}
	return int64(n), nil
}

func (r performanceRow) summary(slicesMode bool) (contracts.PerformanceCounts, error) {
	out := contracts.PerformanceCounts{Group: *r.group}
	labels := [...]string{
		"Performance overview requests", "Performance overview errors",
		"Performance overview TTFT samples", "Performance overview TPOT samples",
		"Performance overview neutral requests",
	}
	for i, dest := range []*int64{&out.Requests, &out.Errors, &out.TTFTSamples, &out.TPOTSamples, &out.Neutral} {
		var err error
		if slicesMode {
			*dest, err = safeCount(*r.counts[i])
		} else {
			label := labels[i]
			if r.counts[i] == nil {
				return out, jsonx.TypeErrorf("%s must be a non-negative integer: null", label)
			}
			*dest, err = safeInteger(*r.counts[i], label)
		}
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

func addFacet(values *contracts.PerformanceDimensionValues, axis, value string) error {
	switch axis {
	case "keyId":
		values.KeyIDs = append(values.KeyIDs, value)
	case "userId":
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return err
		}
		values.UserIDs = append(values.UserIDs, n)
	case "model":
		values.Models = append(values.Models, value)
	case "upstream":
		values.Upstreams = append(values.Upstreams, value)
	case "runtimeLocation":
		values.RuntimeLocations = append(values.RuntimeLocations, value)
	case "operation":
		op, err := contracts.ParsePerformanceOperation(value)
		if err != nil {
			return err
		}
		values.Operations = append(values.Operations, op)
	default:
		return errors.New("Performance slice has an invalid facet")
	}
	return nil
}

func assemblePerformance(rows []*performanceRow, slicesMode bool) (*performanceResult, error) {
	result := &performanceResult{slices: map[any]*contracts.PerformanceQuerySlice{}}
	index := map[performanceCoordinate]*performanceGroup{}
	type boundary struct {
		metric string
		lower  float64
	}
	bounds := map[boundary]float64{}
	var orphan, conflict, facetError error
	for _, r := range rows {
		switch r.part {
		case "orphan":
			orphan = errors.New("performance_buckets row has no matching summary")
			if slicesMode {
				return nil, orphan
			}
			continue
		case "missing":
			return nil, errors.New("Performance overview bucket map is incomplete")
		}
		if r.axis == nil || r.group == nil || r.bucket == nil {
			if r.part == "facet" {
				return nil, jsonx.TypeErrorf("Stored Performance overview returned an invalid facet row")
			}
			return nil, jsonx.TypeErrorf("Stored Performance overview returned an invalid aggregate coordinate")
		}
		key := performanceCoordinate{r.bucket, *r.axis, *r.group}
		slice := result.slice(r.bucket)
		if r.first != nil {
			if slice.FirstHour == "" || *r.first < slice.FirstHour {
				slice.FirstHour = *r.first
			}
			slice.LastHour = max(slice.LastHour, *r.last)
		}
		switch r.part {
		case "summary":
			counts, err := r.summary(slicesMode)
			if err != nil {
				return nil, err
			}
			group := &performanceGroup{key, contracts.PerformanceSliceRecord{PerformanceCounts: counts, Buckets: []contracts.PerformanceBucketRow{}}}
			index[key] = group
			result.groups = append(result.groups, group)
		case "histogram":
			group := index[key]
			if group == nil {
				return nil, errors.New("Performance histogram has no summary")
			}
			edge := boundary{*r.metric, *r.lower}
			upper := upperBound(r.upper)
			if prev, ok := bounds[edge]; ok && prev != upper {
				conflict = errors.New("performance_buckets rows disagree on histogram bounds")
			}
			bounds[edge] = upper
			var count float64
			var err error
			if slicesMode {
				n, e := safeCount(*r.count)
				count, err = float64(n), e
			} else {
				count, err = strconv.ParseFloat(*r.count, 64)
			}
			if err != nil {
				return nil, err
			}
			group.Buckets = append(group.Buckets, contracts.PerformanceBucketRow{Metric: *r.metric, HistogramBucket: contracts.HistogramBucket{Lower: *r.lower, Upper: r.upper, Count: count}})
		case "facet":
			if facetError == nil {
				facetError = addFacet(&slice.DimensionValues, key.axis, key.group)
			}
		}
	}
	if slicesMode {
		return result, cmp.Or(conflict, facetError)
	}
	return result, cmp.Or(facetError, conflict, orphan)
}

func upperBound(upper *float64) float64 {
	if upper == nil {
		return math.Inf(1)
	}
	return *upper
}

// The SQL overview ranks integral samples by whole percentages.
func percentiles(buckets []contracts.HistogramBucket) (p50, p95, p99 *float64) {
	slices.SortStableFunc(buckets, func(a, b contracts.HistogramBucket) int { return cmp.Compare(upperBound(a.Upper), upperBound(b.Upper)) })
	var total int64
	for _, b := range buckets {
		total += int64(b.Count)
	}
	if total == 0 {
		return nil, nil, nil
	}
	at := func(p int64) *float64 {
		rank := (total*p + 99) / 100
		var seen int64
		for _, b := range buckets {
			if seen+int64(b.Count) >= rank {
				if b.Upper == nil {
					return new(b.Lower)
				}
				return new(b.Lower + (*b.Upper-b.Lower)*float64(rank-seen)/(b.Count+1))
			}
			seen += int64(b.Count)
		}
		return nil
	}
	return at(50), at(95), at(99)
}

func (g *performanceGroup) display() contracts.PerformanceDisplayRecord {
	record := contracts.PerformanceDisplayRecord{Bucket: g.bucket.(string), PerformanceCounts: g.PerformanceCounts}
	var ttft, tpot []contracts.HistogramBucket
	for _, b := range g.Buckets {
		switch b.Metric {
		case contracts.TTFTMetric:
			ttft = append(ttft, b.HistogramBucket)
		case contracts.TPOTMetric:
			tpot = append(tpot, b.HistogramBucket)
		}
	}
	record.TTFTMSP50, record.TTFTMSP95, record.TTFTMSP99 = percentiles(ttft)
	record.TPOTUSP50, record.TPOTUSP95, record.TPOTUSP99 = percentiles(tpot)
	return record
}

// QueryOverviewTotals returns the none axis with the same validation as QueryOverview.
func (s *PerformanceStore) QueryOverviewTotals(ctx context.Context, q PerformanceOverviewQuery) ([]contracts.PerformanceDisplayRecord, error) {
	aggregate, err := s.overviewAggregate(ctx, q, true)
	if err != nil {
		return nil, err
	}
	totals := []contracts.PerformanceDisplayRecord{}
	for _, g := range aggregate.groups {
		if g.axis == "none" {
			totals = append(totals, g.display())
		}
	}
	return totals, nil
}

func (s *PerformanceStore) QueryOverview(ctx context.Context, q PerformanceOverviewQuery) (*contracts.PerformanceOverviewResult, error) {
	aggregate, err := s.overviewAggregate(ctx, q, false)
	if err != nil {
		return nil, err
	}
	values := aggregate.slice("all").DimensionValues
	slices.SortFunc(values.Models, jsonx.Compare)
	slices.SortFunc(values.Upstreams, jsonx.Compare)
	slices.SortFunc(values.RuntimeLocations, jsonx.Compare)
	slices.SortFunc(values.KeyIDs, jsonx.Compare)
	slices.Sort(values.UserIDs)
	slices.Sort(values.Operations)
	axes := map[string][]contracts.PerformanceDisplayRecord{}
	sizes := make(map[string]int)
	for _, g := range aggregate.groups {
		sizes[g.axis]++
	}
	for _, axis := range performanceAxes {
		axes[axis] = make([]contracts.PerformanceDisplayRecord, 0, sizes[axis])
	}
	for _, g := range aggregate.groups {
		axes[g.axis] = append(axes[g.axis], g.display())
	}
	for _, records := range axes {
		slices.SortStableFunc(records, func(a, b contracts.PerformanceDisplayRecord) int {
			if c := collation.Compare(a.Bucket, b.Bucket); c != 0 {
				return c
			}
			return collation.Compare(a.Group, b.Group)
		})
	}
	series := axes["series"]
	delete(axes, "series")
	return &contracts.PerformanceOverviewResult{Series: series, Axes: axes, DimensionValues: values}, nil
}

func (s *PerformanceStore) QuerySlices(ctx context.Context, q PerformanceSlicesQuery) ([]contracts.PerformanceQuerySlice, error) {
	args, err := q.bucketArgs()
	if err != nil {
		return nil, err
	}
	axes := []string{q.Dimension}
	if q.IncludeTotals {
		axes = append(axes, "none")
	}
	sql := performanceSQL(q.OwnedKeysOnly, q.bucketSQL("t.hour"), false, q.Bucket.Hours == 1 && q.Bucket.Calendar == "")
	rows, err := s.aggregate(ctx, sql, args, q.OverviewScope, axes, q.Dimension, q.Filters, q.IncludeFacets)
	if err != nil {
		return nil, err
	}
	aggregate, err := assemblePerformance(rows, true)
	if err != nil {
		return nil, err
	}
	for _, g := range aggregate.groups {
		slice := aggregate.slice(g.bucket)
		if g.axis == q.Dimension {
			slice.Rows = append(slice.Rows, g.PerformanceSliceRecord)
		} else {
			slice.Total = &g.PerformanceSliceRecord
		}
	}
	out := make([]contracts.PerformanceQuerySlice, 0, len(aggregate.slices))
	for _, slice := range aggregate.slices {
		out = append(out, *slice)
	}
	slices.SortFunc(out, func(a, b contracts.PerformanceQuerySlice) int { return collation.Compare(a.FirstHour, b.FirstHour) })
	return out, nil
}
