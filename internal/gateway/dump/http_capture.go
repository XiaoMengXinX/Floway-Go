package dump

import (
	"bytes"
	"context"
	"io"
	"runtime/debug"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func errorText(err error) string {
	if reason, ok := err.(httpx.StringReason); ok {
		return string(reason)
	}
	if traced, ok := err.(interface{ Stack() string }); ok {
		if stack := traced.Stack(); stack != "" {
			return stack
		}
		return err.Error()
	}
	name := "Error"
	if e, ok := err.(interface{ ErrorName() string }); ok {
		name = e.ErrorName()
	}
	return name + ": " + err.Error() + "\n" + string(debug.Stack())
}

func redactHeadersAtRest(headers pipeline.Headers) []contracts.DumpHeader {
	pairs := make([]contracts.DumpHeader, len(headers))
	for i, h := range headers {
		value := contracts.RedactedHeaderValue
		if !h.IsSecret() {
			raw := h.Reveal()
			var b strings.Builder
			b.Grow(len(raw))
			for j := range len(raw) {
				b.WriteRune(rune(raw[j]))
			}
			value = b.String()
		}
		pairs[i] = contracts.DumpHeader{Name: h.Name, Value: value}
	}
	return pairs
}

type HTTPCapture struct {
	mu        sync.Mutex
	spill     SpillSession
	exchanges []contracts.DumpWriteExchange
	pending   []*Recorder
}

func CreateHTTPCapture() *HTTPCapture { return &HTTPCapture{spill: NewMemorySpillSession()} }

func (s *HTTPCapture) Capture(req core.CaptureRequest) core.CaptureRecorder {
	var stream io.ReadCloser
	if req.Stream != nil {
		stream = req.Stream.Open()
	}
	return s.CaptureRequest(req, stream)
}

// CaptureRequest takes ownership of an already opened request stream.
func (s *HTTPCapture) CaptureRequest(req core.CaptureRequest, stream io.ReadCloser) *Recorder {
	x := contracts.DumpWriteExchange{
		UpstreamID: req.UpstreamID, URL: req.URL, Method: req.Method,
		Headers: redactHeadersAtRest(req.Headers), Body: memoryBlob(nil, ""),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	r := &Recorder{session: s, index: len(s.exchanges), ctx: ctx, cancel: cancel}
	s.exchanges = append(s.exchanges, x)
	s.pending = append(s.pending, r)
	ct := ContentTypeOf(x.Headers)
	if stream != nil || len(req.Bytes) > 0 {
		var data []byte
		if stream == nil {
			data = bytes.Clone(req.Bytes)
		}
		r.requestDone = make(chan struct{})
		go func() {
			defer close(r.requestDone)
			if stream != nil {
				r.request, r.requestErr = s.spill.CaptureBlobStream(ctx, ct, stream)
			} else {
				r.request, r.requestErr = captureSnapshot(ctx, s.spill, ct, data)
			}
		}()
	}
	return r
}

func (s *HTTPCapture) Exchanges() []contracts.DumpWriteExchange {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]contracts.DumpWriteExchange, len(s.exchanges))
	copy(result, s.exchanges)
	for i, x := range result {
		if x.Response != nil {
			r := *x.Response
			result[i].Response = &r
		}
	}
	return result
}

func (s *HTTPCapture) Finalize(ctx context.Context) error {
	s.mu.Lock()
	pending := s.pending
	s.pending = nil
	var tasks sync.WaitGroup
	for _, r := range pending {
		r.finalized = true
		r.terminated = true
		if r.requestDone != nil {
			tasks.Go(func() {
				<-r.requestDone
				s.mu.Lock()
				defer s.mu.Unlock()
				x := &s.exchanges[r.index]
				applyCapture(&x.Body, &x.Error, r.request, r.requestErr)
			})
		}
		if r.response != nil {
			tasks.Go(r.response.finish)
		}
	}
	s.mu.Unlock()
	cancel := func() {
		for _, r := range pending {
			r.cancel()
		}
	}
	stop := context.AfterFunc(ctx, cancel)
	tasks.Wait()
	stop()
	cancel()
	return context.Cause(ctx)
}

func applyCapture(dst *contracts.DumpBlobBody, failure **string, body contracts.DumpBlobBody, err error) {
	if err == nil {
		*dst = body
	} else if *failure == nil {
		msg := errorText(err)
		*failure = &msg
	}
}

type Recorder struct {
	session     *HTTPCapture
	index       int
	ctx         context.Context
	cancel      context.CancelFunc
	requestDone chan struct{}
	request     contracts.DumpBlobBody
	requestErr  error
	terminated  bool
	finalized   bool
	response    *responseCapture
}

type responseCapture struct {
	session  *HTTPCapture
	ctx      context.Context
	cancel   context.CancelFunc
	response *contracts.DumpWriteExchangeResponse
	writer   SpillWriter
	queue    [][]byte
	running  bool
	writes   sync.WaitGroup
	err      error
}

func (r *Recorder) RecordResponse(head core.ResponseHead) {
	s := r.session
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.finalized {
		return
	}
	if prev := r.response; prev != nil {
		// A replacement head supersedes the previous writer, even during an upload.
		prev.cancel()
		prev.queue = nil
		go func() {
			prev.writes.Wait()
			prev.writer.Abort()
		}()
	}
	ctx, cancel := context.WithCancel(r.ctx)
	headers := redactHeadersAtRest(head.Headers)
	s.exchanges[r.index].Response = &contracts.DumpWriteExchangeResponse{
		Status: head.Status, Headers: headers, DumpWriteResponse: contracts.DumpWriteResponse{Body: memoryBlob(nil, "")},
	}
	r.response = &responseCapture{
		session: s, ctx: ctx, cancel: cancel, response: s.exchanges[r.index].Response,
		writer: snapshotWriter(s.spill, ContentTypeOf(headers)),
	}
}

func (r *Recorder) RecordChunk(chunk []byte) {
	s := r.session
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.response == nil || r.terminated || len(chunk) == 0 {
		return
	}
	worker := r.response
	if worker.err != nil {
		return
	}
	worker.queue = append(worker.queue, bytes.Clone(chunk))
	if !worker.running {
		worker.running = true
		worker.writes.Go(worker.drain)
	}
}

// A recorder can become idle without being finalized when its caller disconnects.
func (r *responseCapture) drain() {
	s := r.session
	for {
		s.mu.Lock()
		chunks := r.queue
		r.queue = nil
		if len(chunks) == 0 {
			r.running = false
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		for i, chunk := range chunks {
			chunks[i] = nil
			if err := r.writer.Write(r.ctx, chunk); err != nil {
				s.mu.Lock()
				r.err = err
				r.queue = nil
				r.running = false
				s.mu.Unlock()
				return
			}
		}
	}
}

func (r *responseCapture) finish() {
	r.writes.Wait()
	err := r.err
	s := r.session
	var body contracts.DumpBlobBody
	if err == nil {
		body, err = r.writer.Finish(r.ctx)
	}
	if err != nil {
		r.writer.Abort()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res := r.response
	applyCapture(&res.Body, &res.Error, body, err)
}

func (r *Recorder) terminate(finish bool, reason any, record bool) error {
	s := r.session
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.terminated {
		return nil
	}
	r.terminated = true
	x := &s.exchanges[r.index]
	if finish {
		if x.Response != nil {
			x.Response.Complete = true
		}
	} else if record {
		var text string
		if e, ok := reason.(error); ok {
			text = errorText(e)
		} else {
			var err error
			text, err = common.ToString(reason)
			if err != nil {
				return err
			}
		}
		if x.Response != nil {
			x.Response.Error = &text
		} else {
			x.Error = &text
		}
	}
	return nil
}
func (r *Recorder) Finish() { r.terminate(true, nil, false) }
func (r *Recorder) Cancel(reason error) {
	if reason == nil {
		r.CancelValue(jsonx.Undefined)
	} else {
		r.CancelValue(reason)
	}
}
func (r *Recorder) Fail(err error) { r.FailValue(err) }
func (r *Recorder) CancelValue(reason any) error {
	return r.terminate(false, reason, reason != jsonx.Undefined)
}
func (r *Recorder) FailValue(reason any) error { return r.terminate(false, reason, true) }
