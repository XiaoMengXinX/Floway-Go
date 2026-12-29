package timezone_test

import (
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/timezone"
)

// The expected values come from Intl.DateTimeFormat of Node 26 (tzdata 2026e).
func TestLoad(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, at string
		offset   int // seconds
	}{
		{"UTC", "2026-01-01T00:00:00Z", 0},
		{"utc", "2026-01-01T00:00:00Z", 0},
		{"America/New_York", "2026-11-01T05:59:59Z", -4 * 3600},
		{"america/new_york", "2026-11-01T06:00:00Z", -5 * 3600},
		{"America/Winnipeg", "2027-01-01T00:00:00Z", -5 * 3600}, // new in 2026e
		{"Asia/Calcutta", "2026-01-01T00:00:00Z", 19800},
		{"Asia/Kolkata", "2026-01-01T00:00:00Z", 19800},
		{"US/Pacific", "2040-07-01T00:00:00Z", -7 * 3600},
		{"PST", "2026-07-01T00:00:00Z", -7 * 3600},
		{"SystemV/EST5EDT", "2026-10-31T00:00:00Z", -5 * 3600},
		{"SystemV/EST5EDT", "2026-10-25T05:59:59Z", -4 * 3600},
		{"Etc/GMT+5", "2026-01-01T00:00:00Z", -5 * 3600},
		{"GMT0", "2026-01-01T00:00:00Z", 0},
		{"+05:30", "2026-01-01T00:00:00Z", 19800},
		{"-0800", "2026-01-01T00:00:00Z", -8 * 3600},
		{"\u221208", "2026-01-01T00:00:00Z", -8 * 3600},
		{"+23:59", "2026-01-01T00:00:00Z", 86340},
	} {
		location, err := timezone.Load(test.name)
		if err != nil {
			t.Errorf("%s: %v", test.name, err)
			continue
		}
		at, err := time.Parse(time.RFC3339, test.at)
		if err != nil {
			t.Fatal(err)
		}
		if _, offset := at.In(location).Zone(); offset != test.offset {
			t.Errorf("%s at %s: got offset %d, want %d", test.name, test.at, offset, test.offset)
		}
	}
}

func TestLoadRejects(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"", "Local", "Factory", "Etc/Unknown", "UTC+1", "GMT+5", "+5", "+005", "+24:00", "+05:60", "+05:30:00",
		"+0530 ", " UTC", "UTC\x00", "Bad/Zone", "../UTC", "\u0130stanbul", "Etc/GMT+05",
	} {
		_, err := timezone.Load(name)
		if err == nil {
			t.Errorf("%q: no error", name)
			continue
		}
		if class, want := testvec.ErrorName(err), "Invalid time zone specified: "+name; class != "RangeError" || err.Error() != want {
			t.Errorf("%q: got %s: %v", name, class, err)
		}
	}
}

func TestCanonicalNameIntl(t *testing.T) {
	for _, name := range []string{"Asia/Kolkata", "asia/calcutta", "IST"} {
		if got, ok := timezone.CanonicalName(name); !ok || got != "Asia/Calcutta" {
			t.Errorf("%s: %q, %v", name, got, ok)
		}
	}
}
