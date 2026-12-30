package websearch

import (
	"testing"
	"time"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestResolveWebSearchDateFilterUsesLocalTimezone(t *testing.T) {
	oldLocal := time.Local
	time.Local = time.FixedZone("CST", 8*3600)
	defer func() { time.Local = oldLocal }()

	cases := []struct {
		value string
		want  int64
	}{
		{"2025-06-01T10:00", time.Date(2025, 6, 1, 2, 0, 0, 0, time.UTC).UnixMilli()},
		{"2025-06-01T10:00:00Z", time.Date(2025, 6, 1, 10, 0, 0, 0, time.UTC).UnixMilli()},
		{"2025-06-01", time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC).UnixMilli()},
		{"1/2/2025 3:04:05:06.7", time.Date(2025, 1, 2, 3, 4, 5, 6000000, time.Local).UnixMilli()},
		{"1/2/2025 3::04:05.6", time.Date(2025, 1, 2, 3, 0, 4, 5000000, time.Local).UnixMilli()},
		{"June 1, 2025", time.Date(2025, 5, 31, 16, 0, 0, 0, time.UTC).UnixMilli()},
	}
	for _, tc := range cases {
		filter, err := ResolveWebSearchDateFilter(j.NewObject(j.M("publishedAfter", tc.value)))
		if err != nil {
			t.Fatalf("%s: %v", tc.value, err)
		}
		if filter == nil || filter.AfterMS == nil || *filter.AfterMS != tc.want {
			t.Fatalf("%s: got %+v, want %d", tc.value, filter, tc.want)
		}
	}
}

func TestLocalDateTransitions(t *testing.T) {
	old := time.Local
	defer func() { time.Local = old }()
	for _, tc := range []struct{ zone, value, want string }{
		{"America/New_York", "2024-03-10T02:30:00", "2024-03-10T07:30:00Z"},
		{"Europe/Berlin", "2024-03-31T02:30:00", "2024-03-31T01:30:00Z"},
		{"Europe/Berlin", "2024-10-27T02:30:00", "2024-10-27T00:30:00Z"},
		{"Europe/Berlin", "2024-10-27T03:00:00", "2024-10-27T02:00:00Z"},
	} {
		loc, err := time.LoadLocation(tc.zone)
		if err != nil {
			t.Fatal(err)
		}
		time.Local = loc
		filter, err := ResolveWebSearchDateFilter(j.NewObject(j.M("publishedAfter", tc.value)))
		if err != nil {
			t.Fatal(err)
		}
		if got := time.UnixMilli(*filter.AfterMS).UTC().Format(time.RFC3339); got != tc.want {
			t.Errorf("%s %s: got %s, want %s", tc.zone, tc.value, got, tc.want)
		}
	}
}
