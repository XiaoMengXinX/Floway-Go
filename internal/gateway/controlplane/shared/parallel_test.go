package shared

import (
	"errors"
	"testing"
	"testing/synctest"
)

func TestParallelReturnsFirstFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		blocked := make(chan struct{})
		defer close(blocked)
		want := errors.New("failed")
		result := make(chan error, 1)
		go func() { result <- Parallel(func() error { <-blocked; return nil }, func() error { return want }) }()
		synctest.Wait()
		select {
		case err := <-result:
			if err != want {
				t.Fatal(err)
			}
		default:
			t.Fatal("waiting for blocked sibling")
		}
	})
}
