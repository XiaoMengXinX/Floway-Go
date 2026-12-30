package custom

import (
	"testing"
	"time"
)

func TestParseCreatedAtUsesLocalTimezone(t *testing.T) {
	oldLocal := time.Local
	time.Local = time.FixedZone("CST", 8*3600)
	defer func() { time.Local = oldLocal }()

	cases := []struct {
		value string
		want  int64
	}{
		{"2025-06-01T10:00:00", time.Date(2025, 6, 1, 2, 0, 0, 0, time.UTC).Unix()},
		{"2025-06-01T10:00:00Z", time.Date(2025, 6, 1, 10, 0, 0, 0, time.UTC).Unix()},
		{"2025-06-01", time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC).Unix()},
		{"1/2/2025 3:04:05:06.7", time.Date(2025, 1, 2, 3, 4, 5, 0, time.Local).Unix()},
		{"June 1, 2025", time.Date(2025, 5, 31, 16, 0, 0, 0, time.UTC).Unix()},
	}
	for _, tc := range cases {
		got, ok := parseCreatedAt(tc.value)
		if !ok || got != tc.want {
			t.Fatalf("%q: got %d, %v; want %d", tc.value, got, ok, tc.want)
		}
	}
}

func TestLocalDateTransitions(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Local
	time.Local = loc
	defer func() { time.Local = old }()
	for input, want := range map[string]int64{"2024-03-10T02:30:00": 1710055800, "2024-11-03T01:30:00": 1730611800} {
		if got, ok := parseCreatedAt(input); !ok || got != want {
			t.Fatal(input, got, ok)
		}
	}
}
