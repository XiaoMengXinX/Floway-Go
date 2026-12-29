package jsonx

import (
	"errors"
	"fmt"
)

// SyntaxError, TypeError and RangeError carry the class of a JavaScript error
// whose name or message is observable. ErrorName is the class name.
type (
	SyntaxError struct{ Message string }
	TypeError   struct {
		Message string
		Code    string
	}
	RangeError struct{ Message string }
)

func (e *SyntaxError) Error() string { return e.Message }
func (e *TypeError) Error() string   { return e.Message }
func (e *RangeError) Error() string  { return e.Message }

func (e *SyntaxError) ErrorName() string { return "SyntaxError" }
func (e *TypeError) ErrorName() string   { return "TypeError" }
func (e *RangeError) ErrorName() string  { return "RangeError" }

// SyntaxErrorf formats a [SyntaxError].
func SyntaxErrorf(format string, args ...any) error {
	return &SyntaxError{fmt.Sprintf(format, args...)}
}

// TypeErrorf formats a [TypeError].
func TypeErrorf(format string, args ...any) error {
	return &TypeError{Message: fmt.Sprintf(format, args...)}
}

// RangeErrorf formats a [RangeError].
func RangeErrorf(format string, args ...any) error {
	return &RangeError{fmt.Sprintf(format, args...)}
}

// WithCause returns err with a cause for errors.Unwrap, like the cause option of
// a JavaScript error. Message and class remain those of err.
func WithCause(err, cause error) error { return &causedError{err, cause} }

type causedError struct {
	error
	cause error
}

func (e *causedError) Unwrap() error { return e.cause }

func (e *causedError) As(target any) bool { return errors.As(e.error, target) }

func (e *causedError) ErrorName() string {
	if named, ok := e.error.(interface{ ErrorName() string }); ok {
		return named.ErrorName()
	}
	return "Error"
}
