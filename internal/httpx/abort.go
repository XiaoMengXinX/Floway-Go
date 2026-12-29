package httpx

import (
	"context"
	"errors"
)

// AbortError is the reason of a cancellation that did not supply an error of
// its own.
type AbortError struct {
	Name    string
	Message string
	kind    error
}

// NewAbortError returns an AbortError for use as a cancellation cause.
func NewAbortError(message string) *AbortError {
	return &AbortError{Name: "AbortError", Message: message, kind: context.Canceled}
}

func (e *AbortError) Error() string     { return e.Message }
func (e *AbortError) ErrorName() string { return e.Name }

// Unwrap returns context.Canceled or context.DeadlineExceeded.
func (e *AbortError) Unwrap() error { return e.kind }

// AbortReason returns why ctx is done: the cause passed to its cancel function,
// or an [AbortError].
func AbortReason(ctx context.Context) error {
	cause := context.Cause(ctx)
	switch cause {
	case context.Canceled:
		return NewAbortError("This operation was aborted")
	case context.DeadlineExceeded:
		return &AbortError{"TimeoutError", "The operation was aborted due to timeout", cause}
	}
	return cause
}

// RunAbortable returns the result of step, or the abort reason as soon as ctx is
// done. In the latter case it calls teardown, which must not block, and leaves
// step running: closing the resource step is blocked on lets it finish. step
// does not start if ctx is already done.
func RunAbortable[T any](ctx context.Context, teardown func(reason error), step func() (T, error)) (T, error) {
	var none T
	if ctx.Err() != nil {
		reason := AbortReason(ctx)
		teardown(reason)
		return none, reason
	}
	if ctx.Done() == nil {
		return step()
	}
	type outcome struct {
		value T
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		value, err := step()
		done <- outcome{value, err}
	}()
	select {
	case result := <-done:
		return result.value, result.err
	case <-ctx.Done():
		reason := AbortReason(ctx)
		teardown(reason)
		return none, reason
	}
}

var errBodyClosed = errors.New("httpx: read from a closed body")
