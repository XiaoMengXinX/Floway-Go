// Package timezone resolves time zone names as JavaScript's Intl does, so that
// a name sent by a browser means the same here on every host.
//
// The embedded database is tzdata 2026e with the additional names of ICU.
package timezone

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

//go:embed zones.gz
var zonesGzip []byte

type zoneInfo struct {
	name string
	data []byte
}

// zones maps lower-case names to compiled zones.
var zones = sync.OnceValue(func() map[string]zoneInfo {
	r, err := gzip.NewReader(bytes.NewReader(zonesGzip))
	if err != nil {
		panic("timezone: embedded database: " + err.Error())
	}
	data, err := io.ReadAll(r)
	if err != nil {
		panic("timezone: embedded database: " + err.Error())
	}
	next := func() []byte {
		length, n := binary.Uvarint(data)
		text := data[n : n+int(length)]
		data = data[n+int(length):]
		return text
	}
	byName := map[string]zoneInfo{}
	for len(data) > 0 {
		names, zone := next(), next()
		for name := range strings.FieldsSeq(string(names)) {
			byName[asciiLower(name)] = zoneInfo{name, zone}
		}
	}
	return byName
})

var offsetName = regexp.MustCompile(`^([+\-−])([01][0-9]|2[0-3])(?::?([0-5][0-9]))?$`)

// Load returns the zone called name: an IANA name or alias in any case, or an
// offset such as +05:30, -0800 or +09. The error for an unknown name is the
// RangeError of Intl.DateTimeFormat.
func Load(name string) (*time.Location, error) {
	if match := offsetName.FindStringSubmatch(name); match != nil {
		hours, _ := strconv.Atoi(match[2])
		minutes, _ := strconv.Atoi(match[3]) // 0 if absent
		seconds := (hours*60 + minutes) * 60
		if match[1] != "+" {
			seconds = -seconds
		}
		return time.FixedZone(name, seconds), nil
	}
	zone, ok := zones()[asciiLower(name)]
	if !ok {
		return nil, jsonx.RangeErrorf("Invalid time zone specified: %s", name)
	}
	return time.LoadLocationFromTZData(name, zone.data)
}

// asciiLower leaves other letters alone, so that they never match a name.
func asciiLower(name string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			r += 'a' - 'A'
		}
		return r
	}, name)
}

// CanonicalName resolves a case-insensitive zone name or a numeric UTC offset.
func CanonicalName(name string) (string, bool) {
	if m := offsetName.FindStringSubmatch(name); m != nil {
		if m[3] == "" {
			m[3] = "00"
		}
		if m[1] != "+" {
			m[1] = "-"
		}
		if m[2]+m[3] == "0000" {
			m[1] = "+"
		}
		return m[1] + m[2] + ":" + m[3], true
	}
	info, ok := zones()[asciiLower(name)]
	if !ok {
		return "", false
	}
	if target, ok := links[info.name]; ok {
		return target, true
	}
	return info.name, true
}

// LocalOffset interprets the UTC fields of wall as a local date. JavaScript
// uses the offset before the transition for both skipped and repeated times.
func LocalOffset(wall time.Time, loc *time.Location) int {
	y, m, d := wall.Date()
	h, min, sec := wall.Clock()
	local := time.Date(y, m, d, h, min, sec, wall.Nanosecond(), loc)
	_, offset := local.Zone()
	if start, _ := local.ZoneBounds(); !start.IsZero() {
		_, before := start.Add(-time.Second).Zone()
		if wall.Unix() < start.Unix()+int64(max(before, offset)) {
			return before
		}
	}
	return offset
}
