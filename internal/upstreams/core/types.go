package core

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// HTTPRequest is a request to an upstream.
type HTTPRequest struct {
	URL     string
	Method  string
	Headers pipeline.Headers
	Body    common.HTTPRequestBody
}

// ResponseHead is a response without its body.
type ResponseHead struct {
	Status  int
	Headers pipeline.Headers
}

func responseHead(status int, lines []httpx.HeaderLine) ResponseHead {
	return ResponseHead{Status: status, Headers: headersFromLines(lines)}
}

func headersFromLines(lines []httpx.HeaderLine) pipeline.Headers {
	headers := make(pipeline.Headers, len(lines))
	for i, line := range lines {
		headers[i] = pipeline.Plain(line.Name, line.Value)
	}
	return headers
}

// contentType returns the first plain content type, or nil if absent.
func (h ResponseHead) contentType() (*string, error) {
	value, ok, err := h.Headers.Get("content-type")
	if !ok {
		return nil, err
	}
	return &value, nil
}

func (h ResponseHead) successful() bool { return h.Status >= 200 && h.Status < 300 }

// FailureKind classifies failures.
type FailureKind string

const (
	FailureAborted   FailureKind = "aborted"   // the client has left
	FailureTransport FailureKind = "transport" // unreachable, or a broken contract
	FailureProtocol  FailureKind = "protocol"  // an error of the protocol
	FailureRaw       FailureKind = "raw"       // any other error response
)

// TransportFailure is an exchange that did not complete. Kind is FailureAborted
// or FailureTransport.
type TransportFailure struct {
	Kind FailureKind
	// Cause is what broke the connection or the reason of the abort, which is nil
	// if there is none.
	Cause error
}

func (e *TransportFailure) Error() string {
	if e.Cause == nil {
		return "request " + string(e.Kind)
	}
	return e.Cause.Error()
}

func (e *TransportFailure) Unwrap() error { return e.Cause }

// AbortedFailure returns the failure of an exchange that ctx has ended. If ctx is
// still active, the reason is fallback, which may be nil.
func AbortedFailure(ctx context.Context, fallback error) *TransportFailure {
	if ctx.Err() != nil {
		fallback = httpx.AbortReason(ctx)
	}
	return &TransportFailure{Kind: FailureAborted, Cause: fallback}
}

// ContractError is a response that violates the protocol of the upstream.
type ContractError struct {
	Message     string
	Status      int
	ContentType *string // nil if there is none
	BodySnippet string
	Headers     pipeline.Headers // nil if not known
	Cause       error
}

func (e *ContractError) Error() string     { return e.Message }
func (e *ContractError) Unwrap() error     { return e.Cause }
func (e *ContractError) ErrorName() string { return "UpstreamContractError" }

// Capture records the exchanges with upstreams. It is called before a request is
// sent and must not block.
type Capture func(CaptureRequest) CaptureRecorder

// CaptureRequest is a request as handed to [Capture]. Headers can be secret.
type CaptureRequest struct {
	UpstreamID string
	URL        string
	Method     string // "WS" for a message sent over a WebSocket
	Headers    pipeline.Headers
	// Bytes is a body in memory and Stream any other one. Both are nil if the
	// request has no body.
	Bytes  []byte
	Stream *CaptureStream
}

// CaptureRecorder receives what happens to a captured request. RecordResponse
// and RecordChunk may be called before exactly one of Finish, Cancel and Fail.
type CaptureRecorder interface {
	RecordResponse(ResponseHead)
	// RecordChunk must not modify or retain chunk.
	RecordChunk(chunk []byte)
	Finish()
	Cancel(reason error) // reason may be nil
	Fail(err error)
}

// discardRecorder is used if nothing captures the exchange.
type discardRecorder struct{}

func (discardRecorder) RecordResponse(ResponseHead) {}
func (discardRecorder) RecordChunk([]byte)          {}
func (discardRecorder) Finish()                     {}
func (discardRecorder) Cancel(error)                {}
func (discardRecorder) Fail(error)                  {}
