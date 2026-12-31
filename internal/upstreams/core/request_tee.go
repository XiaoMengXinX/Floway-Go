package core

import (
	"context"
	"errors"
	"io"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
)

const teeBufferBytes = 65536

// requestTee gives the body of a request to the transport, called the wire, and
// to a capture while holding at most one chunk of it. The two sides share one
// stream of source and proceed in step: a chunk is read once both want one.
// When a side leaves, the other goes on alone. Whoever cannot use the shared
// stream reads a copy of its own: a wire that is opened again, and a side that
// was detached before it had read anything.
type requestTee struct {
	source bodysource.Replayable
	ctx    context.Context // of the shared stream, which can outlive the request
	cancel context.CancelCauseFunc

	mu            sync.Mutex
	changed       sync.Cond
	wire, capture teeSide
	wireTaken     bool // the shared stream has been given to a wire
	shared        io.ReadCloser
	filling       bool
	buffer        []byte
	sharedErr     error // how the shared stream ended
}

func newRequestTee(ctx context.Context, source bodysource.Replayable) *requestTee {
	t := &requestTee{source: source}
	t.ctx, t.cancel = context.WithCancelCause(context.WithoutCancel(ctx))
	t.changed.L = &t.mu
	t.wire = teeSide{tee: t, other: &t.capture, joined: true}
	t.capture = teeSide{tee: t, other: &t.wire, joined: true, ctx: context.WithoutCancel(ctx)}
	return t
}

func (t *requestTee) ContentLength() int64 { return t.source.ContentLength() }

// Open returns the wire.
func (t *requestTee) Open(ctx context.Context) (io.ReadCloser, error) {
	t.mu.Lock()
	first := !t.wireTaken && t.capture.joined
	t.wireTaken = true
	if first {
		t.wire.ctx = ctx
	}
	t.mu.Unlock()
	if !first {
		return t.source.Open(ctx)
	}
	wire := &wireBody{teeSide: &t.wire}
	wire.unregister = context.AfterFunc(ctx, func() { t.wire.end(context.Cause(ctx)) })
	return wire, nil
}

// teeSide is one of the two readers. Its fields are guarded by the mutex of the
// tee.
type teeSide struct {
	tee   *requestTee
	other *teeSide
	ctx   context.Context // of an own copy

	joined bool   // takes part in the shared stream
	used   bool   // has been read from
	wants  bool   // a Read is waiting for the shared stream
	rest   []byte // what is left of the shared chunk
	copy   io.ReadCloser
	err    error // the result of every Read once the side has ended
}

func (s *teeSide) Read(p []byte) (int, error) {
	t := s.tee
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	s.wants = true
	defer func() { s.wants = false }()
	for {
		switch {
		case s.err != nil:
			return 0, s.err
		case !s.joined:
			return s.readCopy(p)
		case len(s.rest) > 0:
			n := copy(p, s.rest)
			s.rest = s.rest[n:]
			return n, nil
		case t.sharedErr != nil:
			return 0, t.sharedErr
		case !t.filling && (!s.other.joined || s.other.wants && len(s.other.rest) == 0):
			t.wire.used = t.wire.joined
			t.filling = true
			go t.fill(t.shared)
		}
		t.changed.Wait()
	}
}

// readCopy reads from an independent stream. The mutex is held on entry and
// return only.
func (s *teeSide) readCopy(p []byte) (int, error) {
	t := s.tee
	if s.copy == nil {
		t.mu.Unlock()
		stream, err := t.source.Open(s.ctx)
		t.mu.Lock()
		if err != nil {
			return 0, err
		}
		if s.err != nil {
			stream.Close()
			return 0, s.err
		}
		s.copy = stream
	}
	stream := s.copy
	t.mu.Unlock()
	n, err := stream.Read(p)
	t.mu.Lock()
	if s.err != nil {
		return 0, s.err
	}
	return n, err
}

// end makes every Read return err and gives up all streams that nobody needs
// any more. Only the first end counts.
func (s *teeSide) end(err error) {
	t := s.tee
	t.mu.Lock()
	defer t.mu.Unlock()
	s.endLocked(err)
}

func (s *teeSide) endLocked(err error) {
	if s.err == nil {
		s.err = err
		s.leave(err)
		if s.copy != nil {
			s.copy.Close()
		}
	}
}

// endUpload preserves a completed source's last chunk and result, even when
// the transport fails before the capture has observed them.
func (t *requestTee) endUpload(reason error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.wire.endLocked(io.EOF)
	if t.sharedErr == nil {
		t.capture.endLocked(reason)
	}
}

// leave ends the participation in the shared stream. The mutex must be held.
func (s *teeSide) leave(reason error) {
	t := s.tee
	s.joined, s.rest = false, nil
	if !s.other.joined {
		t.release(reason)
	}
	t.changed.Broadcast()
}

func (t *requestTee) release(reason error) {
	if reason == io.EOF {
		reason = nil
	}
	t.cancel(reason)
	if t.shared != nil {
		t.shared.Close()
		t.shared = nil
	}
}

// fill reads the next chunk. It runs apart from the readers because either of
// them can leave meanwhile, in which case the other gets the chunk.
func (t *requestTee) fill(stream io.ReadCloser) {
	var n int
	var err error
	if stream == nil {
		t.buffer = make([]byte, teeBufferBytes)
		stream, err = t.source.Open(t.ctx)
		t.mu.Lock()
		if !t.wire.joined && !t.capture.joined {
			t.mu.Unlock()
			if stream != nil {
				stream.Close()
			}
			return
		}
		t.shared = stream
		t.mu.Unlock()
	}
	for n == 0 && err == nil {
		n, err = stream.Read(t.buffer)
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	t.filling = false
	t.sharedErr = err
	for _, side := range []*teeSide{&t.wire, &t.capture} {
		if side.joined {
			side.rest = t.buffer[:n]
		}
	}
	if err != nil || !t.wire.joined && !t.capture.joined {
		t.release(err)
	}
	t.changed.Broadcast()
}

// detachWire lets the capture go on alone. If onlyUnused is set, a wire that has
// been read from stays.
func (t *requestTee) detachWire(onlyUnused bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch wire := &t.wire; {
	case !wire.joined:
	case !wire.used:
		t.wireTaken = true
		wire.leave(nil)
	case !onlyUnused:
		wire.err = io.EOF
		wire.leave(nil)
	}
}

func (s *CaptureStream) detachIfUnopened() {
	t := s.tee
	t.mu.Lock()
	defer t.mu.Unlock()
	if !s.opened {
		t.capture.joined = false
	}
}

// wireBody is the side of the transport.
type wireBody struct {
	*teeSide
	unregister func() bool
}

func (w *wireBody) Close() error {
	w.unregister()
	w.end(io.EOF)
	return nil
}

// CaptureStream is the body of a captured request.
type CaptureStream struct {
	source io.ReadCloser
	tee    *requestTee
	opened bool
}

// NewCaptureStream wraps a standalone upload supplied by a plugin.
func NewCaptureStream(r io.ReadCloser) *CaptureStream { return &CaptureStream{source: r} }

// Open returns the content of the body. It must be called only once.
//
// If it is called before the [Capture] function returns, the body is read
// together with the upload, which then waits for the capture: it has to be read
// without delay until it ends or is closed. The content is complete no matter
// how much of it is uploaded, unless the request is aborted, in which case it
// just ends, or its source fails.
//
// If it is called later, the body is read from its source once more.
func (s *CaptureStream) Open() io.ReadCloser {
	if s.source != nil {
		return s.source
	}
	s.tee.mu.Lock()
	s.opened = true
	s.tee.mu.Unlock()
	return captureBody{&s.tee.capture}
}

var errCaptureClosed = errors.New("the capture has been closed")

type captureBody struct{ *teeSide }

func (c captureBody) Close() error {
	return c.CloseWithError(errCaptureClosed)
}

// CloseWithError cancels the source with reason when the wire has left.
func (c captureBody) CloseWithError(reason error) error {
	if reason == nil {
		reason = io.EOF
	}
	c.end(reason)
	return nil
}
