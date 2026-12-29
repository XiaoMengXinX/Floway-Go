package monitoring

import (
	"math"
	"slices"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/timezone"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type MonitoringOverviewWindow struct {
	Start, End, Bucket    string
	TimeZone              *string
	TimezoneOffsetMinutes float64
}

func badRequest(message string) error { return &zodx.RequestError{Status: 400, Message: message} }

func ReadMonitoringOverviewWindow(q *j.Object) (MonitoringOverviewWindow, error) {
	var w MonitoringOverviewWindow
	w.Start, _ = q.String("start")
	w.End, _ = q.String("end")
	if w.Start == "" || w.End == "" {
		return w, badRequest(rangeRequired)
	}
	if readCursor(w.Start) == "" || readCursor(w.End) == "" {
		return w, badRequest("start and end must be valid UTC hours (e.g. 2026-03-09T00)")
	}
	if w.Start >= w.End {
		return w, badRequest("end must be later than start")
	}
	raw, _ := q.String("timezone_offset_minutes")
	w.TimezoneOffsetMinutes = zodx.ToNumber(raw)
	if math.IsNaN(w.TimezoneOffsetMinutes) || math.Abs(w.TimezoneOffsetMinutes) > 1440 {
		return w, badRequest("timezone_offset_minutes must be between -1440 and 1440")
	}
	if name, ok := q.String("timezone"); ok {
		zone, ok := timezone.CanonicalName(name)
		if !ok {
			return w, badRequest("timezone must be an IANA time zone")
		}
		w.TimeZone = &zone
	}
	w.Bucket, _ = q.String("bucket")
	if w.Bucket == "" {
		w.Bucket = "hour"
	}
	return w, nil
}

func ShiftMonitoringHour(hour string, count float64) (string, error) {
	ms, err := contracts.ParseMetricsHour(hour)
	if err != nil {
		return "", err
	}
	return contracts.MetricsHourKey(float64(ms) + count*contracts.MetricsHourMS)
}

type SlicePlan struct {
	ScanStart, WindowEnd, Cursor string
	Reset                        bool
	HourlyBuckets                []j.Value
}

func PlanMonitoringSlices(start, end, nowHour string, previous *string, bucket repo.OverviewBucket) (SlicePlan, error) {
	var plan SlicePlan
	resumeFrom, err := ShiftMonitoringHour(nowHour, -1)
	if err != nil {
		return plan, err
	}
	next, err := ShiftMonitoringHour(nowHour, 1)
	if err != nil {
		return plan, err
	}
	plan.WindowEnd = max(start, min(end, next))
	plan.Cursor = min(plan.WindowEnd, resumeFrom)
	plan.Reset = previous == nil || *previous > plan.Cursor
	plan.ScanStart = start
	hours := []string{resumeFrom, nowHour}
	if !plan.Reset {
		plan.ScanStart = max(start, *previous)
		hours = append(hours, plan.ScanStart)
	}
	for _, h := range hours {
		if h < plan.ScanStart || h >= plan.WindowEnd {
			continue
		}
		id, err := bucket.ID(h)
		if err != nil {
			return plan, err
		}
		if !slices.Contains(plan.HourlyBuckets, id) {
			plan.HourlyBuckets = append(plan.HourlyBuckets, id)
		}
	}
	return plan, nil
}

func readCursor(value string) string {
	if _, err := contracts.ParseMetricsHour(value); err != nil {
		return ""
	}
	return value
}

type overviewQuery struct {
	MonitoringOverviewWindow
	groupBy string
	cursor  *string
	filters contracts.PerformanceOverviewFilters
}

func filterValues[T comparable](q *j.Object, key string, convert func(string) T) []T {
	list, _ := q.Array("filter_" + key)
	var values []T
	seen := make(map[T]bool, list.Len())
	for _, v := range list.All() {
		value := convert(v.(string))
		if !seen[value] {
			seen[value] = true
			values = append(values, value)
		}
	}
	return values
}

func stringFilter(q *j.Object, key string) []string {
	return filterValues(q, key, func(s string) string { return s })
}

func readUsageOverviewQuery(q *j.Object) (overviewQuery, error) {
	window, err := ReadMonitoringOverviewWindow(q)
	if err != nil {
		return overviewQuery{}, err
	}
	group, _ := q.String("group_by")
	if group == "" {
		group = "model"
	}
	query := overviewQuery{MonitoringOverviewWindow: window, groupBy: group}
	if raw, ok := q.String("cursor"); ok && readCursor(raw) != "" {
		query.cursor = &raw
	}
	query.filters = contracts.PerformanceOverviewFilters{
		KeyIDs: stringFilter(q, "key_id"), Models: stringFilter(q, "model"), Upstreams: stringFilter(q, "upstream"),
		UserIDs: filterValues(q, "user_id", func(s string) int64 { return int64(zodx.ToNumber(s)) }),
	}
	return query, nil
}

func readPerformanceQuery(q *j.Object) (overviewQuery, error) {
	query, err := readUsageOverviewQuery(q)
	if err != nil {
		return query, err
	}
	query.filters.Operations = filterValues(q, "operation", func(s string) contracts.PerformanceOperation { return contracts.PerformanceOperation(s) })
	query.filters.RuntimeLocations = stringFilter(q, "runtime_location")
	return query, nil
}

func (q overviewQuery) plan(id *identity, now int64) (repo.OverviewRange, SlicePlan, error) {
	scope := repo.OverviewRange{OwnedKeysOnly: q.groupBy == "keyId"}
	switch q.Bucket {
	case "all":
	case "year", "month":
		scope.Bucket = repo.OverviewBucket{Calendar: q.Bucket, TimezoneOffsetMinutes: q.TimezoneOffsetMinutes}
	default:
		scope.Bucket = repo.OverviewBucket{Origin: q.Start, Hours: int64(contracts.MetricsBucketHours(q.Bucket))}
	}
	plan, err := PlanMonitoringSlices(q.Start, q.End, contracts.HourOf(time.UnixMilli(now)), q.cursor, scope.Bucket)
	if err != nil {
		return scope, plan, err
	}
	scope.OverviewScope = id.scope(plan.ScanStart, plan.WindowEnd)
	scope.HourlyBuckets = plan.HourlyBuckets
	return scope, plan, nil
}

func bucketObject(bucket repo.OverviewBucket, first, last string) (*j.Object, error) {
	key, err := bucket.Key(first)
	if err != nil {
		return nil, err
	}
	end, err := ShiftMonitoringHour(last, 1)
	if err != nil {
		return nil, err
	}
	return j.NewObject(j.M("bucket", key), j.M("start", first), j.M("end", end)), nil
}
