package httpx

import (
	"reflect"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
)

// ProtocolErrorCode classifies a [ProtocolError].
type ProtocolErrorCode string

const (
	CodeBadStatusLine              ProtocolErrorCode = "BAD_STATUS_LINE"
	CodeBadHeaders                 ProtocolErrorCode = "BAD_HEADERS"
	CodeObsFold                    ProtocolErrorCode = "OBS_FOLD"
	CodeCLAndTE                    ProtocolErrorCode = "CL_AND_TE"
	CodeMultipleCL                 ProtocolErrorCode = "MULTIPLE_CL"
	CodeBadCL                      ProtocolErrorCode = "BAD_CL"
	CodeTENotChunked               ProtocolErrorCode = "TE_NOT_CHUNKED"
	CodeTEDoubleChunked            ProtocolErrorCode = "TE_DOUBLE_CHUNKED"
	CodeChunkBadSize               ProtocolErrorCode = "CHUNK_BAD_SIZE"
	CodeChunkTooLong               ProtocolErrorCode = "CHUNK_TOO_LONG"
	CodeTrailersTooLong            ProtocolErrorCode = "TRAILERS_TOO_LONG"
	CodeTooManyHeaders             ProtocolErrorCode = "TOO_MANY_HEADERS"
	CodeHeaderBufferOverflow       ProtocolErrorCode = "HEADER_BUFFER_OVERFLOW"
	CodeUnsupportedContentEncoding ProtocolErrorCode = "UNSUPPORTED_CONTENT_ENCODING"
	CodeWSMessageTooLarge          ProtocolErrorCode = "WS_MESSAGE_TOO_LARGE"
	CodeEOF                        ProtocolErrorCode = "EOF"
	CodeTrailingBodyBytes          ProtocolErrorCode = "TRAILING_BODY_BYTES"
	CodeHeadRequestRejected        ProtocolErrorCode = "HEAD_REQUEST_REJECTED"
)

// StringReason is a non-Error abort reason. Its string conversion is its text.
type StringReason string

func (r StringReason) Error() string { return string(r) }

// ProtocolError reports a violation of HTTP or WebSocket framing by the peer or
// by the caller's request. RFC names the violated section, if any.
type ProtocolError struct {
	Message string
	Code    ProtocolErrorCode
	RFC     string
	Cause   error
}

func (e *ProtocolError) Error() string     { return e.Message }
func (e *ProtocolError) Unwrap() error     { return e.Cause }
func (e *ProtocolError) ErrorName() string { return "HttpProtocolError" }

// UpgradeRejectedError is the HTTP response a server gave instead of accepting
// a WebSocket upgrade. Body is cut at [MaxRejectionBody] and not decoded.
type UpgradeRejectedError struct {
	Status     int
	StatusText string
	Headers    []HeaderLine
	Body       []byte
}

func (e *UpgradeRejectedError) Error() string {
	message := "WebSocket upgrade rejected with HTTP " + strconv.Itoa(e.Status)
	if e.StatusText != "" {
		message += " " + e.StatusText
	}
	return message
}

func (e *UpgradeRejectedError) ErrorName() string { return "WebSocketUpgradeRejectedError" }

// FindBodySourceError returns the first *bodysource.Error in err's tree, or nil.
// It means that the gateway's own request body could not be produced, so that
// trying another upstream cannot help.
func FindBodySourceError(err error) *bodysource.Error {
	seen := make(map[error]bool)
	var visit func(error) *bodysource.Error
	visit = func(err error) *bodysource.Error {
		if err == nil {
			return nil
		}
		if reflect.ValueOf(err).Comparable() {
			if seen[err] {
				return nil
			}
			seen[err] = true
		}
		switch e := err.(type) {
		case *bodysource.Error:
			return e
		case interface{ Unwrap() error }:
			return visit(e.Unwrap())
		case interface{ Unwrap() []error }:
			for _, child := range e.Unwrap() {
				if found := visit(child); found != nil {
					return found
				}
			}
		}
		return nil
	}
	return visit(err)
}

// TransportFailure is implemented by errors that can tell whether they are a
// network failure for which another upstream may be tried.
type TransportFailure interface {
	error
	TransportFailure() bool
}

// TransportError marks a network failure.
type TransportError struct {
	Message string
	Cause   error
}

// NewTransportError wraps cause under its own message.
func NewTransportError(cause error) *TransportError {
	if cause == nil {
		return &TransportError{Message: "null"}
	}
	return &TransportError{Message: cause.Error(), Cause: cause}
}

func (e *TransportError) Error() string          { return e.Message }
func (e *TransportError) Unwrap() error          { return e.Cause }
func (e *TransportError) ErrorName() string      { return "HttpTransportError" }
func (e *TransportError) TransportFailure() bool { return true }

// AggregateError collects the failures of several attempts.
type AggregateError struct {
	Message string
	Errors  []error
	Cause   error
}

func (e *AggregateError) Error() string     { return e.Message }
func (e *AggregateError) ErrorName() string { return "AggregateError" }

// Unwrap lists the cause before the individual errors.
func (e *AggregateError) Unwrap() []error {
	if e.Cause == nil {
		return e.Errors
	}
	return append([]error{e.Cause}, e.Errors...)
}

// IsFailoverTransportError reports whether another upstream may be tried after
// err. Only err itself counts, not the errors it wraps: an error that merely
// has a transport failure among its causes is not one.
func IsFailoverTransportError(err error) bool {
	return FindBodySourceError(err) == nil && isTransportFailure(err)
}

func isTransportFailure(err error) bool {
	switch err := err.(type) {
	case *AggregateError:
		for _, member := range err.Errors {
			if !isTransportFailure(member) {
				return false
			}
		}
		return len(err.Errors) > 0
	case TransportFailure:
		return err.TransportFailure()
	}
	return false
}

// FetchError is a TypeError of the Fetch or Compression Streams standard. Its
// message is generic, or even empty; Code and Cause tell what happened.
type FetchError struct {
	Message string
	Code    string
	Cause   error
}

func (e *FetchError) Error() string     { return e.Message }
func (e *FetchError) Unwrap() error     { return e.Cause }
func (e *FetchError) ErrorName() string { return "TypeError" }

// SystemError is a failure with a stable code, reported by the operating system
// (ECONNREFUSED) or by the fetch implementation (UND_ERR_SOCKET).
type SystemError struct {
	Name    string
	Code    string
	Message string
	Cause   error
}

func (e *SystemError) Error() string     { return e.Message }
func (e *SystemError) Unwrap() error     { return e.Cause }
func (e *SystemError) ErrorName() string { return e.Name }
