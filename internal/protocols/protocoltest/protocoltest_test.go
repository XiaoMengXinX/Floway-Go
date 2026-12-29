package protocoltest

import (
	"io"
	"testing"
)

// The body of a cancelled stream is closed from another goroutine than reads it.
func TestBodyCloseDuringRead(t *testing.T) {
	t.Parallel()
	for range 100 {
		body := &Body{scenario: &Scenario{Context: t.Context()}, err: io.EOF, closed: make(chan struct{})}
		done := make(chan struct{})
		go func() {
			defer close(done)
			body.Read(make([]byte, 1))
		}()
		body.Close()
		<-done
		if ended := body.ended.Load(); !ended && !body.cancelled {
			t.Fatal("a body that did not end was not cancelled")
		}
	}
}
