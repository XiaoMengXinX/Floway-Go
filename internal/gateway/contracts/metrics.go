package contracts

import (
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// PerformanceOperation is a kind of request whose performance is measured.
type PerformanceOperation string

var performanceOperations = []PerformanceOperation{
	"chat", "text_completion", "embeddings", "image_generation", "image_edit", "rerank", "audio_speech", "audio_transcription", "decision",
}

// ParsePerformanceOperation returns value as an operation, or a TypeError.
func ParsePerformanceOperation(value jsonx.Value) (PerformanceOperation, error) {
	operation, ok := oneOf(value, performanceOperations)
	if !ok {
		return "", jsonx.TypeErrorf("Invalid performance operation: %s", encodeJSON(value))
	}
	return operation, nil
}

// HourOf returns the key of the UTC hour that contains t.
func HourOf(t time.Time) string { return t.UTC().Format("2006-01-02T15") }

// MeteredModelIdentity is the model that usage is charged to.
type MeteredModelIdentity struct {
	Model    string
	Upstream string
	Pricing  *pricing.ModelPricing // nil if there are no prices
}

// PerformanceMetricsContext is what performance is measured by.
type PerformanceMetricsContext struct {
	KeyID           string
	Model           string
	Upstream        string
	Operation       PerformanceOperation
	RuntimeLocation string
}

// PerformanceDimensions is a context in one UTC hour.
type PerformanceDimensions struct {
	PerformanceMetricsContext
	Hour string
}

// PerformanceSample is the measurement of one request.
type PerformanceSample struct {
	PerformanceDimensions
	TTFTMS  float64  // time to first token
	TPOTUS  *float64 // time per output token, if known
	Success bool
}

// Metrics that have a histogram.
const (
	TTFTMetric = "ttft_ms"
	TPOTMetric = "tpot_us"
)

// PerformanceBucketRow is a histogram bucket of a metric.
type PerformanceBucketRow struct {
	Metric string // TTFTMetric or TPOTMetric
	HistogramBucket
}

// PerformanceMetricsRecord sums up requests. TTFTSamplesOK, ErrorsWithOutput,
// ErrorsNoOutput and Neutral add up to Requests; TPOTSamples counts some of the
// first two.
type PerformanceMetricsRecord struct {
	PerformanceDimensions
	Requests         int64
	TTFTSamplesOK    int64
	ErrorsWithOutput int64
	ErrorsNoOutput   int64
	Neutral          int64
	TPOTSamples      int64
	TTFTMSSum        float64
	TPOTUSSum        float64
	Buckets          []PerformanceBucketRow
}

// PerformanceCounts sums up the requests of a group.
type PerformanceCounts struct {
	Group       string
	Requests    int64
	Errors      int64
	TTFTSamples int64
	TPOTSamples int64
	Neutral     int64
}

// PerformanceDisplayRecord is a group in a bucket of time with percentiles, which
// are nil without samples.
type PerformanceDisplayRecord struct {
	Bucket string
	PerformanceCounts
	TTFTMSP50, TTFTMSP95, TTFTMSP99 *float64
	TPOTUSP50, TPOTUSP95, TPOTUSP99 *float64
}

// PerformanceSliceRecord is a group with its histograms.
type PerformanceSliceRecord struct {
	PerformanceCounts
	Buckets []PerformanceBucketRow
}

// PerformanceOverviewFilters restricts requests. Nil fields do not.
type PerformanceOverviewFilters struct {
	KeyIDs           []string
	UserIDs          []int64
	Models           []string
	Upstreams        []string
	Operations       []PerformanceOperation
	RuntimeLocations []string
}

// PerformanceDimensionValues lists the values that can be filtered by.
type PerformanceDimensionValues struct {
	Models           []string
	Upstreams        []string
	Operations       []PerformanceOperation
	RuntimeLocations []string
	UserIDs          []int64
	KeyIDs           []string
}

// PerformanceOverviewResult holds a time series and totals by axis: "none",
// "keyId", "userId", "model", "upstream", "operation" and "runtimeLocation".
type PerformanceOverviewResult struct {
	Series          []PerformanceDisplayRecord
	Axes            map[string][]PerformanceDisplayRecord
	DimensionValues PerformanceDimensionValues
}

// PerformanceQuerySlice sums up a range of hours.
type PerformanceQuerySlice struct {
	FirstHour       string
	LastHour        string
	Rows            []PerformanceSliceRecord
	Total           *PerformanceSliceRecord // may be nil
	DimensionValues PerformanceDimensionValues
}

// UpstreamMetricRecord is a stored sample of a metric that an upstream reports.
type UpstreamMetricRecord struct {
	UpstreamID string
	shared.MetricSample
}
