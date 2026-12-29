package server

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestScheduledMaintenance(t *testing.T) {
	testvec.RunFile(t, "testdata/vectors/startScheduledMaintenance.json", testvec.Options{}, func(c *testvec.Case) {
		var callbacks []func()
		timers, stderr := j.NewArray(), j.NewArray()
		register := func(kind string) func(time.Duration, func()) {
			return func(d time.Duration, f func()) {
				callbacks = append(callbacks, f)
				// Go timers do not keep main alive.
				timers.Append(j.NewObject(j.M("timer", kind), j.M("delayMs", d.Milliseconds()), j.M("unref", true)))
			}
		}
		runs := 0
		startScheduledMaintenance(func() error {
			runs++
			if runs == 2 {
				return errors.New("fail")
			}
			return nil
		}, register("setTimeout"), register("setInterval"), func(msg string, err error) { stderr.Append(j.NewArray(msg, testvec.ErrorName(err)+": "+err.Error())) })
		c.Diff("runsBeforeAnyTimer", c.Raw.Field("runsBeforeAnyTimer"), runs)
		c.Diff("timers", c.Raw.Field("timers"), timers)
		callbacks[0]()
		callbacks[1]()
		callbacks[1]()
		c.Diff("runs", c.Raw.Field("runs"), runs)
		c.Diff("stderr", c.Raw.Field("stderr"), stderr)
	})
}

func TestMaintenanceOverlaps(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		runs := make(chan time.Duration, 3)
		release := make(chan struct{})
		StartScheduledMaintenance(func() error {
			runs <- time.Since(start)
			<-release
			return nil
		})
		defer close(release)
		for _, want := range []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute} {
			if got := <-runs; got != want {
				t.Fatalf("sweep at %s, want %s", got, want)
			}
		}
	})
}
