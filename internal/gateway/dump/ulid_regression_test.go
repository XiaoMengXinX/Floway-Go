package dump

import (
	"math"
	"testing"
	"time"
)

func TestULIDNaNPoisonFallsBackToCurrentTime(t *testing.T) {
	t.Parallel()
	g := ulidGenerator{lastTimestamp: -1, lastGenerated: -1, random: func(p []byte) {
		for i := range p {
			p[i] = 0xff
		}
	}}
	before := time.Now().UnixMilli()
	first, err := g.next(math.NaN())
	if err != nil || len(first) != 26 {
		t.Fatalf("first = %q, %v", first, err)
	}
	if !math.IsNaN(g.lastTimestamp) {
		t.Fatalf("lastTimestamp = %v, want NaN", g.lastTimestamp)
	}
	second, err := g.next(5)
	if err != nil || len(second) != 26 {
		t.Fatalf("second = %q, %v", second, err)
	}
	after := time.Now().UnixMilli()
	firstTime := decodeULIDTime(t, first)
	if firstTime < before || firstTime > after {
		t.Fatalf("time = %d, want within %d..%d", firstTime, before, after)
	}
	if !math.IsNaN(g.lastTimestamp) {
		t.Fatalf("lastTimestamp after second = %v, want NaN", g.lastTimestamp)
	}
}

func TestULIDNaNThenInfinityStaysPoisoned(t *testing.T) {
	t.Parallel()
	g := ulidGenerator{lastTimestamp: -1, lastGenerated: -1, random: func(p []byte) {
		for i := range p {
			p[i] = 0xff
		}
	}}
	before := time.Now().UnixMilli()
	for _, now := range []float64{math.NaN(), math.Inf(1), 1.5, 0} {
		id, err := g.next(now)
		if err != nil || len(id) != 26 {
			t.Fatalf("next(%v) = %q, %v", now, id, err)
		}
		if got := decodeULIDTime(t, id); got < before || got > time.Now().UnixMilli() {
			t.Errorf("next(%v) time = %d, want within %d..%d", now, got, before, time.Now().UnixMilli())
		}
		if !math.IsNaN(g.lastTimestamp) {
			t.Fatalf("lastTimestamp after next(%v) = %v, want NaN", now, g.lastTimestamp)
		}
	}
}

func decodeULIDTime(t *testing.T, id string) int64 {
	t.Helper()
	var value int64
	for _, c := range id[:10] {
		index := -1
		for i, a := range alphabet {
			if rune(a) == c {
				index = i
				break
			}
		}
		if index < 0 {
			t.Fatalf("bad ULID %q", id)
		}
		value = value<<5 | int64(index)
	}
	return value
}
