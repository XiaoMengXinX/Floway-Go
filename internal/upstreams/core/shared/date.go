package shared

import (
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/timezone"
)

// ParseDate parses account timestamps and catalog modification times.
func ParseDate(text string) (time.Time, bool) {
	return ParseDateIn(text, time.Local)
}

// ParseDateIn is ParseDate with an explicit location for zone-less dates.
func ParseDateIn(text string, local *time.Location) (time.Time, bool) {
	ms, ok := timezone.ParseDateMS(text, local)
	return time.UnixMilli(ms).UTC(), ok
}
