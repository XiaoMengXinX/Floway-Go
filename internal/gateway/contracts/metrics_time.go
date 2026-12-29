package contracts

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/timezone"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// MetricsHourMS is the resolution of stored metrics, which have a UTC hour such
// as "2026-05-05T20" as key.
const MetricsHourMS = 3600000

const metricsDayMS = 86400000

// HourlyBucket is a bucket width of whole hours.
type HourlyBucket struct {
	Name  string
	Hours int
}

// MetricsHourBucketSizes lists the bucket widths below a day.
var MetricsHourBucketSizes = []HourlyBucket{{"hour", 1}, {"2h", 2}, {"4h", 4}, {"6h", 6}, {"8h", 8}, {"12h", 12}}

// MetricsBucketGranularities lists the named bucket widths. Any number of days,
// such as "3d", is possible too.
var MetricsBucketGranularities = []string{
	"hour", "2h", "4h", "6h", "8h", "12h", "day", "week", "month", "year", "all",
}

func hoursOf(bucket string) (int, bool) {
	for _, size := range MetricsHourBucketSizes {
		if size.Name == bucket {
			return size.Hours, true
		}
	}
	return 0, false
}

// IsMetricsHourlyBucket reports whether bucket is in [MetricsHourBucketSizes].
func IsMetricsHourlyBucket(bucket string) bool {
	_, ok := hoursOf(bucket)
	return ok
}

var multiDay = regexp.MustCompile(`^([1-9][0-9]*)d$`)

func daysOf(bucket string) (int64, bool) {
	match := multiDay.FindStringSubmatch(bucket)
	if match == nil {
		return 0, false
	}
	days, err := strconv.ParseInt(match[1], 10, 64)
	return days, err == nil && days < 1<<53
}

// IsMetricsBucketGranularity reports whether value is a bucket width.
func IsMetricsBucketGranularity(value jsonx.Value) bool {
	bucket, _ := value.(string)
	_, isMultiDay := daysOf(bucket)
	return isMultiDay || slices.Contains(MetricsBucketGranularities, bucket)
}

// MetricsBucketHours returns the width of a bucket, or NaN if it varies.
func MetricsBucketHours(bucket string) float64 {
	if hours, ok := hoursOf(bucket); ok {
		return float64(hours)
	}
	if days, ok := daysOf(bucket); ok {
		return float64(days) * 24
	}
	switch bucket {
	case "day":
		return 24
	case "week":
		return 168
	}
	return zodx.ToNumber(jsonx.Slice(bucket, 0, -1)) * 24
}

// MetricsBucketStart returns the start of the bucket that contains a time. Times
// are in Unix milliseconds. It is NaN if the width is.
func MetricsBucketStart(hourMS, originMS, widthHours float64) float64 {
	width := widthHours * MetricsHourMS
	return originMS + float64(math.Floor((hourMS-originMS)/width)*width)
}

var isoDate = regexp.MustCompile(`^([0-9]{4}|[+-][0-9]{6})(?:-([0-9]{2})(?:-([0-9]{2}))?)?$`)

const (
	invalidTimeValue = "Invalid time value"
	maxDateMS        = 8.64e15
)

// MetricsDayOrdinal returns the number of days from 1970-01-01 to date, or NaN
// if date is not valid. Days up to 31 are valid in every month and may belong to
// the next one.
func MetricsDayOrdinal(date string) float64 {
	match := isoDate.FindStringSubmatch(date)
	if match == nil || match[1] == "-000000" {
		return math.NaN()
	}
	numbers := [3]int{1: 1, 2: 1}
	for i, text := range match[1:] {
		if text != "" {
			numbers[i], _ = strconv.Atoi(text)
		}
	}
	year, month, day := numbers[0], numbers[1], numbers[2]
	if month < 1 || month > 12 || day < 1 || day > 31 {
		return math.NaN()
	}
	ordinal := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC).Unix() / (metricsDayMS / 1000)
	if math.Abs(float64(ordinal)*metricsDayMS) > maxDateMS {
		return math.NaN()
	}
	return float64(ordinal)
}

// isoText is JavaScript's toISOString for a time in Unix milliseconds.
func isoText(ms float64) (string, error) {
	if !(math.Abs(ms) <= maxDateMS) {
		return "", jsonx.RangeErrorf(invalidTimeValue)
	}
	t := time.UnixMilli(int64(ms)).UTC()
	year := fmt.Sprintf("%04d", t.Year())
	if t.Year() < 0 || t.Year() > 9999 {
		year = fmt.Sprintf("%+07d", t.Year())
	}
	return year + t.Format("-01-02T15:04:05.000Z"), nil
}

var hourKey = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}$`)

// ParseMetricsHour returns the start of a UTC hour in Unix milliseconds.
func ParseMetricsHour(hour string) (int64, error) {
	if !hourKey.MatchString(hour) {
		return 0, jsonx.RangeErrorf("Metrics timestamps must be UTC hours")
	}
	t, err := time.Parse("2006-01-02T15", hour)
	if err != nil {
		return 0, jsonx.RangeErrorf("Invalid metrics UTC hour")
	}
	return t.UnixMilli(), nil
}

// MetricsHourKey is the inverse of [ParseMetricsHour].
func MetricsHourKey(ms float64) (string, error) {
	if math.IsNaN(ms) || math.IsInf(ms, 0) || math.Mod(ms, MetricsHourMS) != 0 {
		return "", jsonx.RangeErrorf("Metrics timestamps must align to UTC hours")
	}
	text, err := isoText(ms)
	if err != nil {
		return "", err
	}
	return text[:13], nil
}

// MetricsBucketOptions says how to divide time into buckets.
type MetricsBucketOptions struct {
	Bucket string
	// TimeZone is the name of the zone whose days count. If it is nil,
	// TimezoneOffsetMinutes applies, which is positive west of Greenwich.
	TimeZone              *string
	TimezoneOffsetMinutes float64
	// Start is a UTC hour on the day that buckets of several days are counted
	// from. Other buckets do not need it.
	Start *string
}

// NewMetricsBucket returns a function that maps a UTC hour to the key of its
// bucket: a local hour, date, month or year, or "all".
func NewMetricsBucket(options MetricsBucketOptions) (func(hour string) (string, error), error) {
	if !IsMetricsBucketGranularity(options.Bucket) {
		return nil, jsonx.RangeErrorf("Invalid metrics bucket granularity")
	}
	local, err := localHour(options)
	if err != nil {
		return nil, err
	}
	key := func(string) (string, error) { return "all", nil }
	if options.Bucket != "all" {
		label, err := bucketLabel(options, local)
		if err != nil {
			return nil, err
		}
		key = func(hour string) (string, error) {
			text, err := local(hour)
			if err != nil {
				return "", err
			}
			return label(text)
		}
	}
	return key, nil
}

// localHour returns a function that converts a UTC hour to local time.
func localHour(options MetricsBucketOptions) (func(hour string) (string, error), error) {
	if options.TimeZone == nil {
		return func(hour string) (string, error) {
			ms, err := ParseMetricsHour(hour)
			if err != nil {
				return "", err
			}
			text, err := isoText(float64(ms) - float64(options.TimezoneOffsetMinutes*60000))
			if err != nil {
				return "", err
			}
			return text[:13], nil
		}, nil
	}
	location, err := timezone.Load(*options.TimeZone)
	if err != nil {
		return nil, err
	}
	return func(hour string) (string, error) {
		ms, err := ParseMetricsHour(hour)
		if err != nil {
			return "", err
		}
		t := time.UnixMilli(ms).In(location)
		year := t.Year()
		if year < 1 {
			year = 1 - year // Intl counts years before Christ
		}
		return strconv.Itoa(year) + t.Format("-01-02T15"), nil
	}, nil
}

// bucketLabel returns a function that maps a local hour to its bucket. Years
// below 1000 are shorter than the four digits that positions assume; the result
// is then cut in the same places.
func bucketLabel(options MetricsBucketOptions, local func(string) (string, error)) (func(string) (string, error), error) {
	date := func(text string) string { return text[:10] }
	if hours, ok := hoursOf(options.Bucket); ok {
		return func(text string) (string, error) {
			if hours == 1 {
				return text, nil
			}
			hour := zodx.ToNumber(jsonx.Slice(text, 11, 13))
			bucketHour := math.Floor(hour/float64(hours)) * float64(hours)
			label := jsonx.FormatFloat(bucketHour)
			if pad := 2 - jsonx.UTF16Len(label); pad > 0 {
				label = strings.Repeat("0", pad) + label
			}
			return jsonx.Slice(text, 0, 11) + label, nil
		}, nil
	}
	switch options.Bucket {
	case "day":
		return func(text string) (string, error) { return date(text), nil }, nil
	case "month":
		return func(text string) (string, error) { return text[:7], nil }, nil
	case "year":
		return func(text string) (string, error) { return text[:4], nil }, nil
	case "week":
		const monday = 4 // 1970-01-05
		return func(text string) (string, error) { return periodStart(date(text), monday, 7) }, nil
	}
	if options.Start == nil {
		return nil, jsonx.RangeErrorf("Multi-day metrics buckets require the query start")
	}
	start, err := local(*options.Start)
	if err != nil {
		return nil, err
	}
	days, _ := daysOf(options.Bucket)
	origin := MetricsDayOrdinal(date(start))
	return func(text string) (string, error) { return periodStart(date(text), origin, float64(days)) }, nil
}

// periodStart returns the first day of the period with the given length that
// contains date, if one starts on the day with the ordinal origin.
func periodStart(date string, origin, days float64) (string, error) {
	periods := math.Floor((MetricsDayOrdinal(date) - origin) / days)
	text, err := isoText((origin + float64(periods*days)) * metricsDayMS)
	if err != nil {
		return "", err
	}
	return text[:10], nil
}
