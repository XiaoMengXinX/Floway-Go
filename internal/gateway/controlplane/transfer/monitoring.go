package transfer

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type monitoringParser struct{ ctx context.Context }

var searchUsageHourPattern = regexp.MustCompile("^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}$")

const invalidUsageField = "record has invalid usage fields"

var usageFieldsSchema = z.Object(
	z.F("keyId", z.String().Min(1)), z.F("model", z.String().Min(1)), z.F("upstream", z.String().Nullable()),
	z.F("hour", z.String().Regex(searchUsageHourPattern)), z.F("requests", nonNegativeSafeInteger(invalidUsageField)),
)

func parseMetric(v j.Value) (r contracts.UsageMetricRecord, err error) {
	o, err := parseRecord(v, "metrics must contain objects")
	if err != nil {
		return r, err
	}
	r.Metric, _ = o.String("metric")
	if !slices.Contains(pricing.BillingMetrics, r.Metric) {
		text := "undefined"
		if raw := o.Field("metric"); raw != j.Undefined {
			encoded, err := j.Encode(raw)
			if err != nil {
				return r, err
			}
			text = string(encoded)
		}
		return r, fmt.Errorf("unknown usage metric: %s", text)
	}
	r.Quantity, err = pricing.ParseNonNegativeDecimalString(o.Field("quantity"), "metric quantity")
	if err != nil {
		return r, err
	}
	if price := o.Field("unitPrice"); price != nil {
		unit, err := pricing.ParseNonNegativeDecimalString(price, "metric unitPrice")
		if err != nil {
			return r, err
		}
		r.UnitPrice = &unit
	}
	return r, nil
}

func parseMetrics(v j.Value) ([]contracts.UsageMetricRecord, error) {
	a, ok := v.(*j.Array)
	if !ok {
		return nil, errors.New("metrics must be an array")
	}
	seen := map[string]bool{}
	return sequentialArray(a, func(v j.Value) (contracts.UsageMetricRecord, error) {
		r, err := parseMetric(v)
		if err != nil {
			return r, err
		}
		if seen[r.Metric] {
			return r, fmt.Errorf("duplicate usage metric: %s", r.Metric)
		}
		seen[r.Metric] = true
		return r, nil
	}, nil)
}

func (m monitoringParser) usage(v j.Value) (r contracts.UsageRecord, err error) {
	raw, err := parseRecord(v, "record must be an object")
	if err != nil {
		return r, err
	}
	o, err := parseValue(m.ctx, usageFieldsSchema, raw)
	if err != nil {
		return r, errors.New(invalidUsageField)
	}
	r.KeyID, r.Model, r.Hour = o.Field("keyId").(string), o.Field("model").(string), o.Field("hour").(string)
	r.Requests = integer(o, "requests")
	r.Upstream = optionalString(o.Field("upstream"))
	if r.Upstream != nil && isLegacyUpstreamIdentity(*r.Upstream) {
		return r, errors.New("upstream" + legacyIDError)
	}
	selector, ok := raw.Object("pricingSelector")
	if !ok {
		return r, errors.New("pricingSelector must be an object")
	}
	r.PricingSelector, err = pricing.CanonicalSelector(selector)
	if err != nil {
		return r, fmt.Errorf("invalid pricingSelector: %w", err)
	}
	r.Metrics, err = parseMetrics(raw.Field("metrics"))
	return r, err
}

const searchHourError = "hour must be a valid UTC hour (YYYY-MM-DDTHH)"

var searchUsageSchema = z.Object(
	z.F("backend", z.Custom(contracts.IsWebSearchBackendName, "invalid backend")),
	z.F("keyId", nonEmptyWithError("keyId must be a non-empty string")),
	z.F("action", z.Enum("search", "fetch_page").Message("action must be \"search\" or \"fetch_page\"")),
	z.F("hour", z.String().Message(searchHourError).Regex(searchUsageHourPattern, searchHourError)),
	z.F("requests", nonNegativeSafeInteger("requests must be a non-negative safe integer")),
)

func (m monitoringParser) searchUsage(v j.Value) (r contracts.WebSearchUsageRecord, err error) {
	raw, err := objectIncludingArray(v, "record must be an object")
	if err != nil {
		return r, err
	}
	o, err := parseValue(m.ctx, searchUsageSchema, raw)
	if err != nil {
		return r, err
	}
	r.Backend = contracts.WebSearchBackendName(o.Field("backend").(string))
	r.KeyID, r.Action, r.Hour = o.Field("keyId").(string), o.Field("action").(string), o.Field("hour").(string)
	r.Requests = integer(o, "requests")
	return r, nil
}

var upstreamMetricWireSchema = z.StrictObject(
	z.F("upstreamId", z.String().Min(1)), z.F("name", z.Unknown()), z.F("labels", z.Unknown()),
	z.F("timestamp", z.Number().Int().NonNegative()), z.F("value", z.Number()),
)

func (m monitoringParser) upstreamMetric(v j.Value) (r contracts.UpstreamMetricRecord, err error) {
	o, err := parseValue(m.ctx, upstreamMetricWireSchema, v)
	if err != nil {
		return r, err
	}
	r.UpstreamID = o.Field("upstreamId").(string)
	r.Timestamp, r.Value = number(o, "timestamp"), number(o, "value")
	r.MetricIdentity, err = shared.NormalizeMetricIdentity(o.Field("name"), o.Field("labels"))
	return r, err
}

const malformedPerformance = "record fields are missing or malformed"
const malformedBucket = "bucket metric/lower/upper/count fields are missing or malformed"

var performanceMetrics = []string{contracts.TTFTMetric, contracts.TPOTMetric}
var performanceInteger = nonNegativeSafeInteger(malformedPerformance)
var performanceFieldsSchema = z.Object(
	z.F("hour", z.String().Regex(searchUsageHourPattern)), z.F("keyId", z.String().Min(1)), z.F("model", z.String().Min(1)),
	z.F("upstream", z.String().Min(1)), z.F("runtimeLocation", z.String().Min(1)),
	z.F("requests", performanceInteger), z.F("ttftSamplesOk", performanceInteger),
	z.F("errorsWithOutput", performanceInteger), z.F("errorsNoOutput", performanceInteger),
	z.F("neutral", performanceInteger), z.F("tpotSamples", performanceInteger),
	z.F("ttftMsSum", performanceInteger), z.F("tpotUsSum", performanceInteger), z.F("buckets", z.Unknown()),
)

func performanceBucket(v j.Value) (b contracts.PerformanceBucketRow, err error) {
	o, err := objectIncludingArray(v, "bucket is not an object")
	if err != nil {
		return b, err
	}
	b.Metric, _ = o.String("metric")
	lower, lok := j.ReadSafeInteger(o.Field("lower"))
	count, cok := j.ReadSafeInteger(o.Field("count"))
	if !slices.Contains(performanceMetrics, b.Metric) || !lok || lower < 0 || !cok || count < 0 {
		return b, errors.New(malformedBucket)
	}
	b.Lower, b.Count = float64(lower), float64(count)
	if upper := o.Field("upper"); upper != nil {
		n, ok := j.ReadSafeInteger(upper)
		if !ok || n <= lower {
			return b, errors.New(malformedBucket)
		}
		f := float64(n)
		b.Upper = &f
	}
	return b, nil
}

func performanceBuckets(a *j.Array, ttft, tpot int64) ([]contracts.PerformanceBucketRow, error) {
	type key struct {
		metric string
		lower  float64
	}
	seen := map[key]bool{}
	totals := map[string]float64{}
	buckets, err := sequentialArray(a, func(v j.Value) (contracts.PerformanceBucketRow, error) {
		b, err := performanceBucket(v)
		if err != nil {
			return b, err
		}
		k := key{b.Metric, b.Lower}
		if seen[k] {
			return b, fmt.Errorf("duplicate bucket entry for {metric: %s, lower: %s}", b.Metric, j.FormatFloat(b.Lower))
		}
		seen[k] = true
		totals[b.Metric] += b.Count
		return b, nil
	}, nil)
	if err != nil {
		return nil, err
	}
	if n := totals[contracts.TTFTMetric]; n != float64(ttft) {
		return nil, fmt.Errorf("ttft_ms bucket sum (%s) must equal ttftSamplesOk + errorsWithOutput (%d)", j.FormatFloat(n), ttft)
	}
	if n := totals[contracts.TPOTMetric]; n != float64(tpot) {
		return nil, fmt.Errorf("tpot_us bucket sum (%s) must equal tpotSamples (%d)", j.FormatFloat(n), tpot)
	}
	return buckets, nil
}

func (m monitoringParser) performance(v j.Value) (*contracts.PerformanceMetricsRecord, error) {
	raw, err := objectIncludingArray(v, "record is not an object")
	if err != nil {
		return nil, err
	}
	op, err := contracts.ParsePerformanceOperation(raw.Field("operation"))
	if err != nil {
		return nil, errors.New(malformedPerformance)
	}
	o, err := parseValue(m.ctx, performanceFieldsSchema, raw)
	if err != nil {
		return nil, errors.New(malformedPerformance)
	}
	buckets, ok := o.Array("buckets")
	if !ok || isLegacyUpstreamIdentity(o.Field("upstream").(string)) {
		return nil, errors.New(malformedPerformance)
	}
	r := &contracts.PerformanceMetricsRecord{
		Requests: integer(o, "requests"), TTFTSamplesOK: integer(o, "ttftSamplesOk"),
		ErrorsWithOutput: integer(o, "errorsWithOutput"), ErrorsNoOutput: integer(o, "errorsNoOutput"),
		Neutral: integer(o, "neutral"), TPOTSamples: integer(o, "tpotSamples"),
		TTFTMSSum: number(o, "ttftMsSum"), TPOTUSSum: number(o, "tpotUsSum"),
	}
	r.Hour, r.KeyID, r.Model = o.Field("hour").(string), o.Field("keyId").(string), o.Field("model").(string)
	r.Upstream, r.RuntimeLocation, r.Operation = o.Field("upstream").(string), o.Field("runtimeLocation").(string), op
	ttft := r.TTFTSamplesOK + r.ErrorsWithOutput
	if ttft+r.ErrorsNoOutput+r.Neutral != r.Requests {
		return nil, errors.New("ttftSamplesOk + errorsWithOutput + errorsNoOutput + neutral must equal requests")
	}
	if r.TPOTSamples > ttft {
		return nil, errors.New("tpotSamples must not exceed ttftSamplesOk + errorsWithOutput")
	}
	r.Buckets, err = performanceBuckets(buckets, ttft, r.TPOTSamples)
	return r, err
}
