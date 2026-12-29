package dump

import (
	"crypto/rand"
	"fmt"
	"math"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

type ULIDError struct{ Code, Message string }

func (e *ULIDError) ErrorName() string { return "ULIDError" }
func (e *ULIDError) Error() string     { return e.Message + " (" + e.Code + ")" }

type ulidGenerator struct {
	mu            sync.Mutex
	lastTimestamp float64 // the wrapper's monotonic input, which NaN poisons
	lastGenerated float64 // the newest time passed to the monotonic factory
	digits        [16]byte
	random        func([]byte)
}

var generateULID = ulidGenerator{lastTimestamp: -1, lastGenerated: -1, random: func(p []byte) { rand.Read(p) }}

func ULID(now ...float64) (string, error) {
	if len(now) == 0 {
		return generateULID.next(float64(nowMS()))
	}
	return generateULID.next(now[0])
}

func (g *ulidGenerator) next(now float64) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lastTimestamp = jsMax(g.lastTimestamp, now)
	ts := g.lastTimestamp
	if math.IsNaN(ts) {
		ts = float64(nowMS())
	}
	if ts < 0 {
		return "", jsonx.TypeErrorf("Cannot read properties of undefined (reading 'length')")
	}
	// The epoch and millisecond one share the counter.
	if ts > g.lastGenerated {
		g.lastGenerated = ts
		if ts == 0 {
			g.lastGenerated = 1
		}
		g.random(g.digits[:])
		for i := range g.digits {
			g.digits[i] >>= 3
		}
	} else {
		if ts != 0 {
			ts = g.lastGenerated
		}
		for i := range g.digits {
			g.digits[i] = (g.digits[i] + 1) & 31
			if g.digits[i] != 0 {
				break
			}
		}
	}
	if ts > 281474976710655 {
		return "", &ULIDError{"ENC_TIME_SIZE_EXCEED", fmt.Sprintf("Cannot encode a time larger than 281474976710655: %s", jsonx.FormatFloat(ts))}
	}
	if math.Trunc(ts) != ts {
		return "", &ULIDError{"ENC_TIME_MALFORMED", "Time must be an integer: " + jsonx.FormatFloat(ts)}
	}
	var id [26]byte
	t := uint64(ts)
	for i := 9; i >= 0; i-- {
		id[i] = alphabet[t&31]
		t >>= 5
	}
	for i, v := range g.digits {
		id[25-i] = alphabet[v]
	}
	return string(id[:]), nil
}

// jsMax is JavaScript's Math.max for two numbers: NaN in either operand
// poisons the result.
func jsMax(x, y float64) float64 {
	if math.IsNaN(x) || math.IsNaN(y) {
		return math.NaN()
	}
	return math.Max(x, y)
}
