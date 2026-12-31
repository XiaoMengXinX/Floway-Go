package core

import (
	"context"
	"errors"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// OperationResponse is a successful response in the format of an operation. Body
// is a stream of events, whose failed items are [*common.StreamError] values, or
// a value; see [ProtocolOp].
type OperationResponse struct {
	Head ResponseHead
	Body any
}

// CarriedResources implements [pipeline.Carrier].
func (r OperationResponse) CarriedResources() []pipeline.Resource {
	if pipeline.IsResource(r.Body) {
		return []pipeline.Resource{r.Body.(pipeline.Resource)}
	}
	return nil
}

// OperationResult is an [OperationResponse] or an [*OperationError].
type OperationResult = pipeline.Result[OperationResponse]

// OperationError is an unsuccessful response or the lack of one. Kind says which
// of the other fields apply.
type OperationError struct {
	Kind FailureKind
	// Head is always set for FailureProtocol and FailureRaw, never for
	// FailureAborted, and for FailureTransport if a head was received.
	Head     *ResponseHead
	Protocol jsonx.Value             // FailureProtocol: the error in the format of the operation, an object
	Body     common.BufferedHTTPBody // FailureRaw
	// Cause is the error of a FailureTransport or the reason of a FailureAborted,
	// which is nil if there is none.
	Cause error
}

func (e *OperationError) Error() string {
	switch {
	case e.Cause != nil:
		return e.Cause.Error()
	case e.Head != nil:
		return "upstream returned status " + jsonx.Int(int64(e.Head.Status)).String()
	}
	return "request " + string(e.Kind)
}

func (e *OperationError) Unwrap() error { return e.Cause }

// OperationErrorOf returns the error of a result, or nil if it is successful.
func OperationErrorOf(result OperationResult) *OperationError {
	var failure *OperationError
	errors.As(result.Err, &failure)
	return failure
}

// OperationResponseHead returns the HTTP head, if the upstream sent one.
func OperationResponseHead(result OperationResult) *ResponseHead {
	if result.OK() {
		return &result.Value.Head
	}
	return OperationErrorOf(result).Head
}

// QuotaResponseHead selects decoded responses and provider-specific quota errors.
func QuotaResponseHead(result OperationResult, statuses ...int) *ResponseHead {
	head := OperationResponseHead(result)
	if result.OK() || head != nil && slices.Contains(statuses, head.Status) {
		return head
	}
	return nil
}

// OperationOK returns a successful result.
func OperationOK(head ResponseHead, body any) OperationResult {
	return pipeline.OkCarrying(OperationResponse{head, body})
}

// IsUnauthorized reports whether the upstream has answered with status 401.
func IsUnauthorized(result OperationResult) bool {
	failure := OperationErrorOf(result)
	return failure != nil && (failure.Kind == FailureProtocol || failure.Kind == FailureRaw) && failure.Head.Status == 401
}

// OperationErrorFrom converts a failed exchange. head is nil if the exchange
// failed before the head of the response was received.
func OperationErrorFrom(failure *TransportFailure, head *ResponseHead) *OperationError {
	if failure.Kind == FailureAborted {
		head = nil
	}
	return &OperationError{Kind: failure.Kind, Head: head, Cause: failure.Cause}
}

// ProtocolErrorResult returns an error in the format of the operation.
func ProtocolErrorResult(status int, body jsonx.Value, headers pipeline.Headers) OperationResult {
	return failed(&OperationError{Kind: FailureProtocol, Head: &ResponseHead{status, headers}, Protocol: body})
}

// RawErrorResult returns an error response in another format.
func RawErrorResult(head ResponseHead, body common.BufferedHTTPBody) OperationResult {
	return failed(&OperationError{Kind: FailureRaw, Head: &head, Body: body})
}

// TransportErrorResult returns the failure of an exchange. head may be nil.
func TransportErrorResult(err error, head *ResponseHead) OperationResult {
	return failed(&OperationError{Kind: FailureTransport, Head: head, Cause: err})
}

// AbortedErrorResult returns the failure of [AbortedFailure].
func AbortedErrorResult(ctx context.Context, fallback error) OperationResult {
	return failed(OperationErrorFrom(AbortedFailure(ctx, fallback), nil))
}

func failed(err *OperationError) OperationResult { return pipeline.Err[OperationResponse](err) }
