// Package bodysource defines replayable request bodies and local source errors.
package bodysource

import (
	"context"
	"io"
)

// Replayable is a request body of known length that can be sent more than once.
// Every Open returns an independent stream positioned at the start; the caller
// closes it. ctx bounds the lifetime of the returned stream, not just the call.
type Replayable interface {
	ContentLength() int64
	Open(ctx context.Context) (io.ReadCloser, error)
}

// Error reports that a request body could not be produced locally, as opposed
// to a failure of the connection it was being written to.
type Error struct {
	Message string
	Cause   error
}

func (e *Error) Error() string     { return e.Message }
func (e *Error) Unwrap() error     { return e.Cause }
func (e *Error) ErrorName() string { return "HttpBodySourceError" }
