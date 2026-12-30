package chatgpt_test

import (
	"testing"
	"time"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	g "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt"
)

func TestSourceExpiryTransitions(t *testing.T) {
	for _, tc := range []struct{ zone, local, utc string }{
		{"America/New_York", "2026-03-08T02:30:00", "2026-03-08T07:30:00Z"},
		{"America/New_York", "2026-03-08T03:00:00", "2026-03-08T07:00:00Z"},
		{"Europe/Berlin", "2026-10-25T02:30:00", "2026-10-25T00:30:00Z"},
		{"Europe/Berlin", "2026-10-25T02:30:00+01:00", "2026-10-25T01:30:00Z"},
		{"Australia/Lord_Howe", "2026-10-04T02:15:00", "2026-10-03T15:45:00Z"},
	} {
		loc, err := time.LoadLocation(tc.zone)
		if err != nil {
			t.Fatal(err)
		}
		want, err := time.Parse(time.RFC3339, tc.utc)
		if err != nil {
			t.Fatal(err)
		}
		got, err := g.ParseSourceExpiryIn(tc.local, "expiresAt", loc)
		if err != nil || got != j.Int(want.UnixMilli()) {
			t.Errorf("%s %s: got %v (%v), want %v", tc.zone, tc.local, got, err, want.UnixMilli())
		}
	}
}
