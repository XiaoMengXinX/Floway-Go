package repo

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// OverviewScope applies to both the aggregates and their filter choices.
type OverviewScope struct {
	ActorUserID      int64
	IsAdmin          bool
	VisibleUserIDs   []int64
	VisibleUpstreams []string
	Start, End       string
}

// OverviewBucket's zero value covers the entire range.
type OverviewBucket struct {
	Origin                string
	Hours                 int64
	Calendar              string
	TimezoneOffsetMinutes float64
}

type OverviewRange struct {
	OverviewScope
	OwnedKeysOnly bool
	Bucket        OverviewBucket
	HourlyBuckets []jsonx.Value
}

func (b OverviewBucket) binds() ([]any, error) {
	if b.Origin != "" || b.Hours != 0 {
		origin, err := contracts.ParseMetricsHour(b.Origin)
		if err != nil {
			return nil, err
		}
		return []any{origin / 1000, b.Hours * 3600, 0}, nil
	}
	return []any{0, 0, b.TimezoneOffsetMinutes * 60}, nil
}

func (b OverviewBucket) Key(hour string) (string, error) {
	if b.Calendar == "" && b.Hours == 0 {
		return "all", nil
	}
	ms, err := contracts.ParseMetricsHour(hour)
	if err != nil {
		return "", err
	}
	if b.Calendar != "" {
		local := math.Trunc(float64(ms) - b.TimezoneOffsetMinutes*60000)
		key, err := contracts.MetricsHourKey(math.Floor(local/contracts.MetricsHourMS) * contracts.MetricsHourMS)
		if err != nil {
			return "", err
		}
		if b.Calendar == "year" {
			return key[:4], nil
		}
		return key[:7], nil
	}
	origin, err := contracts.ParseMetricsHour(b.Origin)
	if err != nil {
		return "", err
	}
	return contracts.MetricsHourKey(contracts.MetricsBucketStart(float64(ms), float64(origin), float64(b.Hours)))
}

func (b OverviewBucket) ID(hour string) (jsonx.Value, error) {
	if b.Hours <= 1 {
		return b.Key(hour)
	}
	ms, err := contracts.ParseMetricsHour(hour)
	if err != nil {
		return nil, err
	}
	origin, err := contracts.ParseMetricsHour(b.Origin)
	if err != nil {
		return nil, err
	}
	return jsonx.Float(math.Floor(float64(ms-origin) / float64(b.Hours*contracts.MetricsHourMS))), nil
}

func (b OverviewBucket) sql(column string) string {
	stamp := "unixepoch(" + column + "||':00:00Z')"
	switch {
	case b.Calendar != "":
		format := "%Y-%m"
		if b.Calendar == "year" {
			format = "%Y"
		}
		return "strftime('" + format + "'," + stamp + "-bucket_offset_seconds,'unixepoch')"
	case b.Hours == 1:
		return column
	case b.Hours > 1:
		return "cast((" + stamp + "-bucket_origin)/bucket_seconds AS INTEGER)"
	default:
		return "'all'"
	}
}

const usageGroupingCases = `CASE grouping
 WHEN 'none' THEN 'all'
 WHEN 'keyId' THEN CASE WHEN owned THEN key_id END
 WHEN 'userId' THEN CAST(user_id AS TEXT)
 WHEN 'model' THEN model
 WHEN 'upstream' THEN upstream`

const overviewFiltersSQL = `
 (json_array_length(?13)=0 OR key_id IN (SELECT value FROM json_each(?13))) AND
 (json_array_length(?14)=0 OR user_id IN (SELECT value FROM json_each(?14))) AND
 (json_array_length(?15)=0 OR model IN (SELECT value FROM json_each(?15))) AND
 (json_array_length(?16)=0 OR upstream IN (SELECT value FROM json_each(?16)))`

const bucketSettings = `settings(bucket_origin,bucket_seconds,bucket_offset_seconds) AS (VALUES(?1,?2,?3))`

func (q OverviewRange) bucketSQL(column string) string {
	expr := q.Bucket.sql(column)
	return "CASE WHEN " + expr + " IN (SELECT value FROM json_each(?4)) THEN " + column + " ELSE " + expr + " END"
}

func (q OverviewRange) bucketArgs() ([]any, error) {
	binds, err := q.Bucket.binds()
	if err != nil {
		return nil, err
	}
	return []any{binds[0], binds[1], binds[2], encodeJSON(jsonx.NewArray(q.HourlyBuckets...))}, nil
}

func (scope OverviewScope) args() []any {
	return []any{scope.Start, scope.End, scope.ActorUserID, scope.IsAdmin, jsonArray(scope.VisibleUserIDs), jsonArray(scope.VisibleUpstreams)}
}

// The first four parameters describe the buckets. The following six are the scope.
func scopedRange(table string, owned bool) string {
	condition := table + ".hour>=?5 AND " + table + ".hour<?6"
	if owned {
		condition += " AND k.user_id=?7"
	}
	return condition
}

func visibilitySQL(user, upstream string) string {
	return "(?8 OR " + user + " IN (SELECT value FROM json_each(?9)) OR " + upstream + " IN (SELECT value FROM json_each(?10)))"
}

func safeInteger(value, label string) (int64, error) {
	if value == "" || strings.Trim(value, "0123456789") != "" {
		return 0, jsonx.TypeErrorf("%s must be a non-negative integer: %s", label, jsonx.Quote(value))
	}
	n, err := strconv.ParseUint(value, 10, 53)
	if err != nil {
		return 0, jsonx.RangeErrorf("%s exceeds the safe integer range: %s", label, value)
	}
	return int64(n), nil
}

func sortedUnique[T comparable](values []T, compare func(T, T) int) []T {
	slices.SortFunc(values, compare)
	return slices.Compact(values)
}
