package proxy

import (
	"io"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

// relay is the read half of a stream whose data a goroutine produces, one chunk
// ahead of the reader.
type relay struct {
	mu      sync.Mutex
	changed sync.Cond
	chunk   []byte // the unread part of the last put
	dropped bool   // the end of the stream interrupted the last put
	err     error  // follows chunk
}

func newRelay() *relay {
	r := &relay{}
	r.changed.L = &r.mu
	return r
}

// put hands over chunk and waits until it has been read completely. It returns
// false if the reader gave up before that.
func (r *relay) put(chunk []byte) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(chunk) == 0 {
		return true
	}
	if r.err != nil {
		return false
	}
	r.chunk, r.dropped = chunk, false
	r.changed.Broadcast()
	for len(r.chunk) > 0 {
		r.changed.Wait()
	}
	return !r.dropped
}

// end makes Read return err, without what is unread. It returns false if the
// stream has ended before.
func (r *relay) end(err error) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return false
	}
	r.err = err
	r.dropped = len(r.chunk) > 0
	r.chunk = nil
	r.changed.Broadcast()
	return true
}

func (r *relay) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for len(r.chunk) == 0 && r.err == nil {
		r.changed.Wait()
	}
	if len(r.chunk) == 0 {
		return 0, r.err
	}
	n := copy(p, r.chunk)
	if r.chunk = r.chunk[n:]; len(r.chunk) == 0 {
		r.changed.Broadcast()
	}
	return n, nil
}

// socketRelay is a stream through a proxy that sends the plain data of the
// target after its own answer. The write half is that of the socket.
//
// Giving up the read half does not reach the socket: it stays open until the
// next chunk arrives, which then has nowhere to go.
type socketRelay struct {
	*relay
	socket platform.DialedSocket
}

var _ httpx.DuplexStream = (*socketRelay)(nil)

func newSocketRelay(socket platform.DialedSocket) *socketRelay {
	return &socketRelay{newRelay(), socket}
}

// forward relays what is received until the end. Any failure, including that
// the data is no longer wanted, closes the socket.
func (s *socketRelay) forward() {
	buf := make([]byte, readBufferBytes)
	for {
		n, err := s.socket.Read(buf)
		if n > 0 && !s.put(buf[:n]) {
			break
		}
		if err != nil {
			if s.end(err) && err == io.EOF {
				return
			}
			break
		}
	}
	_ = s.socket.Close()
}

func (s *socketRelay) Write(p []byte) (int, error) {
	n, err := s.socket.Write(p)
	if err != nil {
		// A CONNECT refusal can close the socket before TLS writes its ClientHello.
		s.mu.Lock()
		defer s.mu.Unlock()
		if refusal, ok := s.err.(*DialError); ok {
			return n, refusal
		}
	}
	return n, err
}

func (s *socketRelay) CancelRead(error)        { s.end(io.EOF) }
func (s *socketRelay) CloseWrite()             { s.socket.CloseWrite() }
func (s *socketRelay) AbortWrite(reason error) { s.socket.AbortWrite(reason) }
