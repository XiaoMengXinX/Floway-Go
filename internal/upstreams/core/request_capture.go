package core

import (
	"context"
	"io"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
)

// capturedRequest is a request that is about to be sent and may be captured.
// Exactly one of abort, failBodySource, fail, completeWithoutUpload and
// responseStarted follows.
type capturedRequest struct {
	// body is what the transport has to send, nil if there is nothing.
	body     bodysource.Replayable
	recorder CaptureRecorder
	tee      *requestTee // nil unless the body is a captured stream
}

// beginCapture announces a request, whose body is given separately, to capture,
// which may be nil.
func beginCapture(ctx context.Context, capture Capture, request CaptureRequest, body bodysource.Replayable) *capturedRequest {
	if capture == nil {
		return &capturedRequest{body: body, recorder: discardRecorder{}}
	}
	c := &capturedRequest{body: body}
	switch body := body.(type) {
	case nil:
	case httpx.BytesBody:
		request.Bytes = body
	default:
		c.tee = newRequestTee(ctx, body)
		c.body = c.tee
		request.Stream = &CaptureStream{tee: c.tee}
	}
	c.recorder = capture(request)
	if c.tee != nil {
		request.Stream.detachIfUnopened()
	}
	return c
}

func (c *capturedRequest) abort(reason error) {
	c.endUpload(io.EOF)
	c.recorder.Cancel(reason)
}

func (c *capturedRequest) failBodySource(err error) {
	c.endUpload(err)
	c.recorder.Fail(err)
}

func (c *capturedRequest) endUpload(captureErr error) {
	if c.tee != nil {
		c.tee.endUpload(captureErr)
	}
}

func (c *capturedRequest) fail(err error) {
	c.detachWire(false)
	c.recorder.Fail(err)
}

// completeWithoutUpload records an exchange that ended before the body was sent.
func (c *capturedRequest) completeWithoutUpload(head ResponseHead, body []byte) {
	c.detachWire(true)
	c.recorder.RecordResponse(head)
	if len(body) > 0 {
		c.recorder.RecordChunk(body)
	}
	c.recorder.Finish()
}

// responseStarted returns the recorder for the rest of the exchange, during
// which the upload can still be going on.
func (c *capturedRequest) responseStarted(head ResponseHead) CaptureRecorder {
	c.detachWire(true)
	c.recorder.RecordResponse(head)
	if c.tee == nil {
		return c.recorder
	}
	return responseRecorder{c.recorder, c}
}

func (c *capturedRequest) detachWire(onlyUnused bool) {
	if c.tee != nil {
		c.tee.detachWire(onlyUnused)
	}
}

// responseRecorder ends the upload together with the response.
type responseRecorder struct {
	CaptureRecorder
	request *capturedRequest
}

func (r responseRecorder) Finish() {
	r.request.detachWire(false)
	r.CaptureRecorder.Finish()
}

func (r responseRecorder) Cancel(reason error) {
	r.request.detachWire(false)
	r.CaptureRecorder.Cancel(reason)
}

func (r responseRecorder) Fail(err error) {
	r.request.detachWire(false)
	r.CaptureRecorder.Fail(err)
}
