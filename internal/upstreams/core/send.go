package core

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

// SendOptions are the means to send a request. Capture and Store may be nil.
type SendOptions struct {
	Fetcher httpx.Fetcher
	Capture Capture
	Store   jsonx.BlobStore // for bodies that refer to stored blobs
}

// SendResult is the outcome of [SendHTTP]: a response with any status, or a
// failure.
type SendResult struct {
	Failure *TransportFailure

	Head ResponseHead
	// Body is nil if the response has none.
	Body io.ReadCloser
	// Recorder has got the head. The caller reports the chunks of the body and
	// how it ended.
	Recorder CaptureRecorder

	// DialStartedAt is when the request was sent, or zero if it was not.
	DialStartedAt time.Time
}

// SendHTTP performs an exchange, which ends with ctx, up to the head of the
// response. An error means that the request cannot be sent because of the
// gateway.
func SendHTTP(ctx context.Context, upstreamID string, request HTTPRequest, options SendOptions) (SendResult, error) {
	if ctx.Err() != nil {
		return SendResult{Failure: AbortedFailure(ctx, nil)}, nil
	}
	body, headers, err := SerializeRequestBody(request.Body, request.Headers, options.Store)
	if err != nil {
		return SendResult{}, err
	}
	captured := beginCapture(ctx, options.Capture, CaptureRequest{
		UpstreamID: upstreamID, URL: request.URL, Method: request.Method, Headers: headers,
	}, body)
	result := SendResult{DialStartedAt: time.Now()}
	response, err := options.Fetcher(ctx, request.URL, httpx.FetchInit{
		Method: request.Method, Headers: wireLines(headers), Body: captured.body,
	})
	if err == nil {
		headers := make(http.Header)
		for _, line := range response.Headers.Lines() {
			headers.Add(line.Name, line.Value)
		}
		result.Head = ResponseHead{Status: response.Status, Headers: pipeline.HeadersFromHTTP(headers)}
		result.Body = response.Body
		result.Recorder = captured.responseStarted(result.Head)
		return result, nil
	}
	if ctx.Err() != nil {
		result.Failure = AbortedFailure(ctx, nil)
		captured.abort(result.Failure.Cause)
		return result, nil
	}
	if sourceErr := httpx.FindBodySourceError(err); sourceErr != nil {
		captured.failBodySource(sourceErr)
		return SendResult{}, sourceErr
	}
	captured.fail(err)
	if !httpx.IsFailoverTransportError(err) {
		return SendResult{}, err
	}
	result.Failure = &TransportFailure{Kind: FailureTransport, Cause: err}
	return result, nil
}

// wireLines reveals secrets.
func wireLines(headers pipeline.Headers) []httpx.HeaderLine {
	lines := make([]httpx.HeaderLine, len(headers))
	for i, header := range headers {
		lines[i] = httpx.HeaderLine{Name: header.Name, Value: header.Reveal()}
	}
	return lines
}
