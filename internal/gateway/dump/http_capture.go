package dump

import (
	"bytes"
	"compress/gzip"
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

type compressedBody struct {
	data   []byte
	length int64
}

func (b compressedBody) ContentLength() int64 { return b.length }
func (b compressedBody) Open(ctx context.Context) (io.ReadCloser, error) {
	src, err := httpx.BytesBody(b.data).Open(ctx)
	if err != nil {
		return nil, err
	}
	return httpx.NewGzipReader(src), nil
}

type upload struct {
	finalizing bool // protected by the session mutex
	index      int
	stop       func()
	done       chan struct{}
	body       compressedBody
	failure    *string
}

func (s *HTTPCapture) readUpload(u *upload, src io.ReadCloser) {
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if u.finalizing {
			s.applyUpload(u)
		}
		close(u.done)
	}()
	defer u.stop()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	n, err := io.Copy(gz, src)
	if e := gz.Close(); err == nil {
		err = e
	}
	if err != nil {
		text := errorText(err)
		u.failure = &text
		return
	}
	u.body = compressedBody{buf.Bytes(), n}
}

type HTTPCapture struct {
	mu        sync.Mutex
	exchanges []contracts.DumpWriteExchange
	pending   []*upload
}

func CreateHTTPCapture() *HTTPCapture { return &HTTPCapture{} }

func (s *HTTPCapture) Capture(req core.CaptureRequest) core.CaptureRecorder {
	var stream io.ReadCloser
	if req.Stream != nil {
		stream = req.Stream.Open()
	}
	return s.CaptureRequest(req, stream)
}

// CaptureRequest takes ownership of an already opened request stream.
func (s *HTTPCapture) CaptureRequest(req core.CaptureRequest, stream io.ReadCloser) *Recorder {
	x := contracts.DumpWriteExchange{UpstreamID: req.UpstreamID, URL: req.URL, Method: req.Method,
		Headers: redactHeadersAtRest(req.Headers), Body: httpx.BytesBody(bytes.Clone(req.Bytes))}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := len(s.exchanges)
	s.exchanges = append(s.exchanges, x)
	if stream != nil {
		u := &upload{index: index, done: make(chan struct{}), stop: sync.OnceFunc(func() { stream.Close() })}
		s.pending = append(s.pending, u)
		go s.readUpload(u, stream)
	}
	return &Recorder{session: s, index: index}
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
	for _, u := range pending {
		select {
		case <-u.done:
			s.applyUpload(u)
		default:
			u.finalizing = true
		}
	}
	s.mu.Unlock()
	for _, u := range pending {
		select {
		case <-u.done:
		case <-ctx.Done():
			for _, p := range pending {
				p.stop()
			}
			s.mu.Lock()
			s.pending = append(pending, s.pending...)
			s.mu.Unlock()
			return context.Cause(ctx)
		}
	}
	return nil
}

func (s *HTTPCapture) applyUpload(u *upload) {
	x := &s.exchanges[u.index]
	if u.failure == nil {
		x.Body = u.body
	} else if x.Error == nil {
		x.Error = u.failure
	}
}

type Recorder struct {
	session    *HTTPCapture
	index      int
	data       httpx.BytesBody
	terminated bool
}

func (r *Recorder) RecordResponse(head core.ResponseHead) {
	s := r.session
	s.mu.Lock()
	defer s.mu.Unlock()
	s.exchanges[r.index].Response = &contracts.DumpWriteExchangeResponse{
		Status: head.Status, Headers: redactHeadersAtRest(head.Headers),
		DumpWriteResponse: contracts.DumpWriteResponse{Body: r.data},
	}
}

func (r *Recorder) RecordChunk(chunk []byte) {
	s := r.session
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.terminated || len(chunk) == 0 {
		return
	}
	r.data = append(r.data, chunk...)
	if res := s.exchanges[r.index].Response; res != nil {
		res.Body = r.data
	}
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
