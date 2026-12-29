package schemas

import (
	"regexp"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var optionalString = z.String().ExactOptional()
var usageBaseQuery = []z.Field{
	z.F("start", optionalString), z.F("end", optionalString), z.F("key_id", optionalString),
	z.F("include_key_metadata", optionalString), z.F("include_user_metadata", optionalString),
	z.F("view", z.Enum("all-by-user", "self-by-key").Message("view must be 'all-by-user' or 'self-by-key'")),
}
var TokenUsageQuery = z.Object(usageBaseQuery...)
var WebSearchUsageQuery = TokenUsageQuery.Extend(z.F("backend", optionalString))
var ModelsQuery = z.Object(z.F("aliases", z.Enum("true", "false").ExactOptional()), z.F("include_unlisted", z.Enum("true", "false").ExactOptional()))

func filterValues(item z.Schema) *z.Type {
	return z.Union(z.String(), z.Array(z.String())).Transform(func(v j.Value) (j.Value, error) {
		list, ok := v.(*j.Array)
		if !ok {
			list = j.NewArray(v)
		}
		result := j.NewArray()
		for _, value := range list.All() {
			if value != "" {
				result.Append(value)
			}
		}
		return result, nil
	}).Pipe(z.Array(item)).ExactOptional()
}

var filterUserID = z.String().Regex(regexp.MustCompile(`^[1-9]\d*$`), "filter_user_id must be a positive integer")
var filterTokenUsageOverviewUserID = z.Union(z.Literal(strconv.Itoa(contracts.TokenUsageUnattributedUserID)), filterUserID)
var monitoringOverviewQuery = z.Object(
	z.F("start", optionalString), z.F("end", optionalString),
	z.F("bucket", z.Custom(contracts.IsMetricsBucketGranularity, "Invalid bucket granularity").ExactOptional()),
	z.F("timezone", optionalString), z.F("timezone_offset_minutes", optionalString),
	z.F("filter_model", filterValues(z.String())), z.F("filter_upstream", filterValues(z.String())),
	z.F("filter_user_id", filterValues(filterUserID)), z.F("filter_key_id", filterValues(z.String())),
)
var TokenUsageOverviewQuery = monitoringOverviewQuery.Extend(
	z.F("filter_user_id", filterValues(filterTokenUsageOverviewUserID)),
	z.F("format", z.Literal("fixed-buckets")), z.F("group_by", z.Enum("keyId", "userId", "model", "upstream").ExactOptional()),
	z.F("cursor", z.String().Max(13).ExactOptional()),
)
var performanceDimension = z.Enum("keyId", "userId", "model", "upstream", "operation", "runtimeLocation").ExactOptional()
var PerformanceQuery = monitoringOverviewQuery.Extend(
	z.F("group_by", performanceDimension), z.F("format", z.Literal("buckets").ExactOptional()), z.F("dimension", performanceDimension),
	z.F("cursor", z.String().Max(13).ExactOptional()), z.F("filter_operation", filterValues(z.String())), z.F("filter_runtime_location", filterValues(z.String())),
)

func numericQuery(pattern string, schema z.NumberType) *z.Type {
	return z.String().Regex(regexp.MustCompile(pattern)).Transform(func(v j.Value) (j.Value, error) {
		return j.Float(z.ToNumber(v)), nil
	}).Pipe(schema)
}

var metricTime = numericQuery(`^-?\d+$`, z.Number().Int())
var UpstreamMetricsQuery = z.Object(
	z.F("upstream_id", nonemptyString), z.F("start", metricTime), z.F("end", metricTime),
	z.F("step", numericQuery(`^\d+$`, z.Number().Int().Positive())),
).Refine(func(v j.Value) bool {
	o := v.(*j.Object)
	start, end := o.Field("start"), o.Field("end")
	if a, ok := start.(string); ok {
		if b, ok := end.(string); ok {
			return j.Compare(b, a) > 0
		}
	}
	return z.ToNumber(end) > z.ToNumber(start)
}, "Metrics interval end must be later than start")
