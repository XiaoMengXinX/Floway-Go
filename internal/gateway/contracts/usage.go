package contracts

import (
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
)

// Values of the upstream dimension in usage statistics.
const (
	UsageUpstreamDimensionPrefix       = "upstream:"
	UsageWithoutUpstreamDimensionValue = "none"
)

// TokenUsageUnattributedUserID stands for usage that belongs to no user.
const TokenUsageUnattributedUserID = 0

// UsageUpstreamDimensionValue returns the dimension value for the id of an
// upstream, or for none if it is nil.
func UsageUpstreamDimensionValue(upstream *string) string {
	if upstream == nil {
		return UsageWithoutUpstreamDimensionValue
	}
	return UsageUpstreamDimensionPrefix + *upstream
}

// UsageUpstreamFromDimensionValue is the inverse of
// [UsageUpstreamDimensionValue].
func UsageUpstreamFromDimensionValue(value string) (*string, error) {
	if value == UsageWithoutUpstreamDimensionValue {
		return nil, nil
	}
	upstream, ok := strings.CutPrefix(value, UsageUpstreamDimensionPrefix)
	if !ok {
		return nil, jsonx.TypeErrorf("Invalid Usage upstream dimension value: %s", value)
	}
	return &upstream, nil
}

// TokenUsage counts the tokens of a request. The counts do not overlap; nil ones
// are unknown.
type TokenUsage struct {
	Input             *float64
	InputCacheRead    *float64
	InputCacheWrite   *float64
	InputCacheWrite1h *float64
	InputImage        *float64
	Output            *float64
	OutputImage       *float64
	Tier              *string // the service tier
}

// UsageQuantities maps billing metrics to decimal quantities.
type UsageQuantities = *jsonx.Object

type tokenCount struct {
	key    string
	metric pricing.BillingMetric
	count  *float64
}

// byMetric lists the counts in the order in which they are reported.
func (u TokenUsage) byMetric() []tokenCount {
	return []tokenCount{
		{"input", "input_tokens", u.Input},
		{"input_cache_read", "input_cache_read_tokens", u.InputCacheRead},
		{"input_cache_write", "input_cache_write_tokens", u.InputCacheWrite},
		{"input_cache_write_1h", "input_cache_write_1h_tokens", u.InputCacheWrite1h},
		{"input_image", "input_image_tokens", u.InputImage},
		{"output", "output_tokens", u.Output},
		{"output_image", "output_image_tokens", u.OutputImage},
	}
}

var inputTokenMetrics = []pricing.BillingMetric{
	"input_tokens", "input_cache_read_tokens", "input_cache_write_tokens", "input_cache_write_1h_tokens",
	"input_image_tokens", "input_audio_tokens",
}

// Quantities returns the known counts as quantities.
func (u TokenUsage) Quantities() (UsageQuantities, error) {
	quantities := jsonx.NewObject()
	for _, tokens := range u.byMetric() {
		if tokens.count == nil {
			continue
		}
		quantity, err := pricing.ParseDecimalString(jsonx.FormatFloat(*tokens.count), "token usage "+tokens.key)
		if err != nil {
			return nil, err
		}
		quantities.Set(tokens.metric, quantity)
	}
	return quantities, nil
}

// UsageMetricRecord is a quantity and the price of one unit.
type UsageMetricRecord struct {
	Metric    pricing.BillingMetric
	Quantity  jsonx.Value // decimal string, validated by MetricRows
	UnitPrice *string     // nil if unknown
}

// UsageRecord is the usage of a model with one key in one UTC hour.
type UsageRecord struct {
	KeyID           string
	Model           string
	Upstream        *string
	Hour            string
	PricingSelector pricing.Selector
	Requests        int64
	Metrics         []UsageMetricRecord
}

// NewUsageMetrics combines quantities with prices, which may be nil.
func NewUsageMetrics(quantities UsageQuantities, rates pricing.PriceVector) []UsageMetricRecord {
	metrics := []UsageMetricRecord{}
	for _, metric := range pricing.BillingMetrics {
		quantity := quantities.Field(metric)
		if quantity == jsonx.Undefined {
			continue
		}
		record := UsageMetricRecord{Metric: metric, Quantity: quantity}
		if rate, ok := rates.String(metric); ok {
			record.UnitPrice = &rate
		}
		metrics = append(metrics, record)
	}
	return metrics
}

// MetricRows returns Metrics after checking that every metric occurs once and
// that the decimals are canonical and not negative.
func (r *UsageRecord) MetricRows() ([]UsageMetricRecord, error) {
	seen := map[pricing.BillingMetric]bool{}
	for _, row := range r.Metrics {
		if seen[row.Metric] {
			return nil, fmt.Errorf("Duplicate usage metric: %s", row.Metric)
		}
		seen[row.Metric] = true
		label := "usage metric " + row.Metric
		if err := requireCanonical(row.Quantity, label+" quantity"); err != nil {
			return nil, err
		}
		if row.UnitPrice != nil {
			if err := requireCanonical(*row.UnitPrice, label+" unit price"); err != nil {
				return nil, err
			}
		}
	}
	return r.Metrics, nil
}

func requireCanonical(decimal jsonx.Value, label string) error {
	canonical, err := pricing.ParseNonNegativeDecimalString(decimal, label)
	if err != nil {
		return err
	}
	if canonical != decimal {
		return jsonx.TypeErrorf("%s must be canonical: %s", label, jsonx.Quote(decimal.(string)))
	}
	return nil
}

// SumInputTokenQuantities returns the number of input tokens, or nil if no kind
// of them is known.
func SumInputTokenQuantities(quantities UsageQuantities) (*float64, error) {
	var sum *float64
	for _, metric := range inputTokenMetrics {
		tokens, err := quantityOf(quantities, metric)
		if err != nil {
			return nil, err
		}
		if tokens == nil {
			continue
		}
		if sum == nil {
			sum = new(float64)
		}
		*sum += *tokens
	}
	return sum, nil
}

// OutputTokenQuantity returns the number of output tokens, or nil if unknown.
func OutputTokenQuantity(quantities UsageQuantities) (*float64, error) {
	return quantityOf(quantities, "output_tokens")
}

func quantityOf(quantities UsageQuantities, metric pricing.BillingMetric) (*float64, error) {
	quantity := quantities.Field(metric)
	if quantity == jsonx.Undefined {
		return nil, nil
	}
	number, err := pricing.DecimalStringToFloat(quantity)
	if err != nil {
		return nil, err
	}
	return &number, nil
}

// MergeUsageQuantities adds up quantities. Metrics keep the order in which they
// first occur when each entry is read in billing order. A quantity that occurs once is not
// validated.
func MergeUsageQuantities(entries ...UsageQuantities) (UsageQuantities, error) {
	merged := jsonx.NewObject()
	for _, entry := range entries {
		for _, metric := range pricing.BillingMetrics {
			quantity := entry.Field(metric)
			if quantity == jsonx.Undefined {
				continue
			}
			if sum := merged.Field(metric); sum != jsonx.Undefined {
				var err error
				if quantity, err = pricing.AddDecimalStrings(sum, quantity); err != nil {
					return nil, err
				}
			}
			merged.Set(metric, quantity)
		}
	}
	return merged, nil
}

// UsageQuantity is a quantity of a metric.
type UsageQuantity struct {
	Metric   pricing.BillingMetric
	Quantity string
}

// UsageOverviewRecord sums up the usage of a group. Cost is nil if a price is
// unknown.
type UsageOverviewRecord struct {
	Group    string
	Requests int64
	Metrics  []UsageQuantity
	Cost     *string
}

// UsageOverviewFilters restricts usage. Nil fields do not.
type UsageOverviewFilters struct {
	KeyIDs    []string
	UserIDs   []int64
	Models    []string
	Upstreams []string
}

// UsageDimensionValues lists the values that can be filtered by.
type UsageDimensionValues struct {
	KeyIDs    []string
	UserIDs   []int64
	Models    []string
	Upstreams []string
}

// UsageOverviewResult sums up a range of hours by axis: "keyId", "userId",
// "model", "upstream" and "none".
type UsageOverviewResult struct {
	FirstHour       string
	LastHour        string
	Axes            map[string][]UsageOverviewRecord
	DimensionValues UsageDimensionValues
}

// WebSearchUsageRecord counts requests to a search service.
type WebSearchUsageRecord struct {
	Backend  WebSearchBackendName
	KeyID    string
	Action   string // "search" or "fetch_page"
	Hour     string
	Requests int64
}
