package server

import (
	"fmt"
	"os"
	"time"
)

const (
	startupDelay        = 30 * time.Second
	maintenanceInterval = time.Minute
)

func StartScheduledMaintenance(runMaintenance func() error) {
	startScheduledMaintenance(runMaintenance, func(delay time.Duration, run func()) {
		time.AfterFunc(delay, run)
	}, repeatMaintenance, func(prefix string, err error) { fmt.Fprintln(os.Stderr, prefix, err) })
}

func repeatMaintenance(interval time.Duration, run func()) {
	time.AfterFunc(interval, func() {
		repeatMaintenance(interval, run)
		run()
	})
}

func startScheduledMaintenance(run func() error, after, every func(time.Duration, func()), logError func(string, error)) {
	sweep := func() {
		if err := run(); err != nil {
			logError("[scheduled-maintenance] sweep failed:", err)
		}
	}
	after(startupDelay, sweep)
	every(maintenanceInterval, sweep)
}
