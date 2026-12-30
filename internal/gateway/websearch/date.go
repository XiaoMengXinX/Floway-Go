package websearch

import (
	"fmt"
	"time"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/timezone"
)

type DateFilter struct {
	Range             string
	AfterMS, BeforeMS *int64
}

func ResolveWebSearchDateFilter(request *j.Object) (*DateFilter, error) {
	after, err := parseISODateMS(request, "publishedAfter")
	if err != nil {
		return nil, err
	}
	before, err := parseISODateMS(request, "publishedBefore")
	if err != nil {
		return nil, err
	}
	if after != nil && before != nil && *after > *before {
		return nil, j.RangeErrorf("publishedAfter must not be later than publishedBefore.")
	}
	if after != nil || before != nil {
		return &DateFilter{AfterMS: after, BeforeMS: before}, nil
	}
	n, ok := request.Number("recencyDays")
	if !ok {
		return nil, nil
	}
	period := "year"
	switch d := n.Float64(); {
	case d <= 1:
		period = "day"
	case d <= 7:
		period = "week"
	case d <= 30:
		period = "month"
	}
	return &DateFilter{Range: period}, nil
}

func parseISODateMS(request *j.Object, field string) (*int64, error) {
	raw, ok := request.String(field)
	if !ok {
		return nil, nil
	}
	ms, ok := timezone.ParseDateMS(j.Trim(raw), time.Local)
	if !ok {
		return nil, j.RangeErrorf("%s must be a valid ISO 8601 date-time string: '%s'.", field, raw)
	}
	return &ms, nil
}

func formatISOUTCWholeSeconds(ms int64) string {
	t := time.UnixMilli(ms).UTC()
	year := fmt.Sprintf("%04d", t.Year())
	if t.Year() < 0 || t.Year() > 9999 {
		year = fmt.Sprintf("%+07d", t.Year())
	}
	return year + t.Format("-01-02T15:04:05Z")
}
