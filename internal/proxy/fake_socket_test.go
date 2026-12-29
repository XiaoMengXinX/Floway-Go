package proxy

import (
	"context"
	"errors"
	"io"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

// event is something the code under test did, named as in the vectors.
type event struct {
	name  string
	value any
}

type recorder struct {
	mu     sync.Mutex
	events []event
}

func (r *recorder) add(name string, value any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event{name, value})
}

// take returns the events since the last call.
func (r *recorder) take() []event {
	r.mu.Lock()
	defer r.mu.Unlock()
	events := r.events
	r.events = nil
	return events
}

// fakeSocket is a connection to a scripted peer. Every Read returns one chunk.
type fakeSocket struct {
	recorder *recorder
	stop     func() bool

	mu        sync.Mutex
	changed   sync.Cond
	chunks    [][]byte
	readErr   error // follows chunks; nil blocks
	readEnded bool  // Read has reported the end, or was given up
	writeErr  error
	closed    bool
}

func newFakeSocket(ctx context.Context, recorder *recorder) *fakeSocket {
	s := &fakeSocket{recorder: recorder}
	s.changed.L = &s.mu
	s.stop = context.AfterFunc(ctx, func() {
		recorder.add("transportAborted", nil)
		reason := httpx.AbortReason(ctx)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.chunks, s.readErr = nil, reason
		if s.writeErr == nil {
			s.writeErr = reason
		}
		s.changed.Broadcast()
	})
	return s
}

func (s *fakeSocket) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.chunks) == 0 && s.readErr == nil {
		s.changed.Wait()
	}
	if len(s.chunks) == 0 {
		s.readEnded = true
		return 0, s.readErr
	}
	n := copy(p, s.chunks[0])
	if s.chunks[0] = s.chunks[0][n:]; len(s.chunks[0]) == 0 {
		s.chunks = s.chunks[1:]
	}
	return n, nil
}

func (s *fakeSocket) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writeErr != nil {
		return 0, s.writeErr
	}
	s.recorder.add("clientWrite", append([]byte{}, p...))
	return len(p), nil
}

func (s *fakeSocket) CancelRead(reason error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.readEnded || (len(s.chunks) == 0 && s.readErr != nil) {
		return
	}
	s.recorder.add("transportReadCancel", reason)
	s.endRead(io.EOF)
}

func (s *fakeSocket) endRead(err error) {
	s.chunks, s.readErr, s.readEnded = nil, err, true
	s.changed.Broadcast()
}

func (s *fakeSocket) CloseWrite()             { s.endWrite("transportWriteClose", nil) }
func (s *fakeSocket) AbortWrite(reason error) { s.endWrite("transportWriteAbort", reason) }

func (s *fakeSocket) endWrite(name string, reason error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writeErr == nil || (s.stopped() && !s.closed && name == "transportWriteAbort") {
		s.recorder.add(name, reason)
	}
	s.writeErr = errors.New("write after end")
}

// stopped reports whether the context of the connection has ended.
func (s *fakeSocket) stopped() bool {
	_, ended := s.writeErr.(*httpx.AbortError)
	return ended
}

func (s *fakeSocket) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	s.recorder.add("socketClose", nil)
	s.stop()
	if s.readErr == nil || s.readErr == io.EOF {
		s.endRead(io.EOF)
	}
	s.writeErr = errors.New("write after end")
	return nil
}

// push delivers a chunk or the end of the stream. It returns false if the
// connection is closed.
func (s *fakeSocket) push(chunk []byte, end error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if s.readEnded {
		return true
	}
	if len(chunk) > 0 {
		s.chunks = append(s.chunks, chunk)
	}
	if end != nil {
		s.readErr = end
	}
	s.changed.Broadcast()
	return true
}

// fakeDial connects to scripted peers.
type fakeDial struct {
	recorder      *recorder
	connectError  error
	startTLSError error

	mu     sync.Mutex
	socket *fakeSocket // the last one
}

type connectEvent struct {
	host string
	port int
	tls  bool
}

func (d *fakeDial) Connect(ctx context.Context, host string, port int, useTLS bool) (platform.DialedSocket, error) {
	d.recorder.add("connect", connectEvent{host, port, useTLS})
	if d.connectError != nil {
		return nil, d.connectError
	}
	socket := newFakeSocket(ctx, d.recorder)
	d.mu.Lock()
	d.socket = socket
	d.mu.Unlock()
	return socket, nil
}

func (d *fakeDial) StartTLS(_ context.Context, transport httpx.DuplexStream, options httpx.TLSOptions) (httpx.DuplexStream, error) {
	d.recorder.add("startTls", options)
	if d.startTLSError != nil {
		return nil, d.startTLSError
	}
	if len(options.Prefix) > 0 {
		if _, err := transport.Write(options.Prefix); err != nil {
			return nil, err
		}
	}
	return transport, nil
}
