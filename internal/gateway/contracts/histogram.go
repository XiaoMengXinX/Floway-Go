package contracts

import (
	"cmp"
	"errors"
	"math"
	"slices"
)

// HistogramBucket counts the values in [Lower, Upper).
type HistogramBucket struct {
	Lower float64
	Upper *float64 // nil if unbounded
	Count float64
}

// PercentileFromBuckets estimates a percentile, given as a fraction. The result
// is nil if the histogram is empty.
func PercentileFromBuckets(buckets []HistogramBucket, percentile float64) (*float64, error) {
	total := 0.0
	for _, bucket := range buckets {
		total += bucket.Count
	}
	if total <= 0 {
		return nil, nil
	}
	// The conversion prevents a fused multiply-add, which rounds differently.
	rank := max(1, min(total, math.Ceil(float64(total*percentile)-1e-9)))
	sorted := slices.Clone(buckets)
	compare := func(a, b HistogramBucket) int {
		if a.Upper == nil && b.Upper == nil {
			return 0
		}
		if a.Upper == nil {
			return 1
		}
		if b.Upper == nil {
			return -1
		}
		if math.IsNaN(*a.Upper) || math.IsNaN(*b.Upper) {
			return 0
		}
		return cmp.Compare(*a.Upper, *b.Upper)
	}
	// NaN compares equal to every bound. Binary insertion preserves the
	// observable comparison order for small histograms with unordered bounds.
	if len(sorted) < 64 && slices.ContainsFunc(sorted, func(b HistogramBucket) bool { return b.Upper != nil && math.IsNaN(*b.Upper) }) {
		for i, b := range sorted {
			lo, hi := 0, i
			for lo < hi {
				mid := (lo + hi) / 2
				if compare(b, sorted[mid]) < 0 {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			copy(sorted[lo+1:i+1], sorted[lo:i])
			sorted[lo] = b
		}
	} else {
		slices.SortStableFunc(sorted, compare)
	}
	seen := 0.0
	for _, bucket := range sorted {
		if seen+bucket.Count >= rank {
			if bucket.Upper == nil {
				return &bucket.Lower, nil
			}
			return new(bucket.Lower + (*bucket.Upper-bucket.Lower)*(rank-seen)/(bucket.Count+1)), nil
		}
		seen += bucket.Count
	}
	return nil, errors.New("Performance percentile rank exceeds the histogram count")
}
