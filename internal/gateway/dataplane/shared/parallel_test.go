package shared

import (
	"errors"
	"testing"
	"testing/synctest"
)

func TestRunBothFailureOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		early := errors.New("early")
		release := make(chan struct{})
		defer close(release)
		started := make(chan struct{})
		got := RunBoth(func() error {
			close(started)
			<-release
			return errors.New("late")
		}, func() error {
			<-started
			return early
		})
		if got != early {
			t.Fatal(got)
		}
	})
}
