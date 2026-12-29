// Package logcapture lets serial scenario tests observe console arguments before formatting.
package logcapture

import "sync"

var mu sync.Mutex
var sink func(string, []any)

// Start installs a process-wide sink and returns its restore function.
func Start(f func(string, []any)) func() {
	mu.Lock()
	defer mu.Unlock()
	previous := sink
	sink = f
	return func() { mu.Lock(); sink = previous; mu.Unlock() }
}

func Active() bool { mu.Lock(); defer mu.Unlock(); return sink != nil }

// Record serializes calls to the sink and reports whether it handled the entry.
func Record(level string, args ...any) bool {
	mu.Lock()
	defer mu.Unlock()
	if sink == nil {
		return false
	}
	sink(level, args)
	return true
}
