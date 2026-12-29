package httpx

import (
	"errors"
	"io"
)

// DuplexStream is a reliable byte stream whose two halves end independently.
//
// One goroutine may read while another writes, and the other methods may be
// called at any time, in particular to unblock those two. They never report the
// outcome of tearing down, may be repeated, and apart from CloseWrite do not
// block. The function that is given a stream does not own it: whoever dialed it
// closes it once the function has failed or its result is finished.
type DuplexStream interface {
	io.Reader
	io.Writer
	// CancelRead gives up the read half. A blocked and every later Read returns
	// io.EOF. reason is nil if the reader simply needs no more data.
	CancelRead(reason error)
	// CloseWrite ends the write half after everything written so far.
	CloseWrite()
	// AbortWrite ends the write half at once and fails a blocked Write.
	AbortWrite(reason error)
}

// readBufferBytes is the size of a single read from a transport.
const readBufferBytes = 32 << 10

// buffered reads a stream through a buffer whose unread part, buf, can be
// inspected.
type buffered struct {
	r       io.Reader
	buf     []byte
	storage []byte
	err     error
}

// more appends the result of one read to buf, or fails.
func (b *buffered) more() error { return b.moreWithRoom(0) }

// moreWithRoom is more with room bytes reserved beyond the buffered data when
// the buffer must grow. A head reader uses it to read a whole transport chunk,
// so bytes over its limit are seen together with a trailing terminator.
func (b *buffered) moreWithRoom(room int) error {
	if len(b.buf) == 0 {
		if cap(b.storage) > 4*readBufferBytes {
			b.storage = nil // do not keep the space of one large head or frame
		}
		b.buf = b.storage[:0]
	}
	free := cap(b.buf) - len(b.buf)
	if free < readBufferBytes/2 || room > 0 && free < room {
		capacity := max(readBufferBytes, 2*len(b.buf))
		if room > 0 {
			capacity = max(capacity, len(b.buf)+room)
		}
		b.storage = make([]byte, 0, capacity)
		b.buf = append(b.storage, b.buf...)
	}
	return b.fill()
}

func (b *buffered) fill() error {
	for b.err == nil {
		n, err := b.r.Read(b.buf[len(b.buf):cap(b.buf)])
		b.buf, b.err = b.buf[:len(b.buf)+n], err
		if n > 0 {
			return nil
		}
	}
	return b.err
}

func (b *buffered) discard(n int) { b.buf = b.buf[n:] }

// Read returns buffered bytes first.
func (b *buffered) Read(p []byte) (int, error) {
	if len(b.buf) > 0 {
		n := copy(p, b.buf)
		b.discard(n)
		return n, nil
	}
	if b.err != nil {
		return 0, b.err
	}
	n, err := b.r.Read(p)
	b.err = err
	return n, err
}

func isEOF(err error) bool { return errors.Is(err, io.EOF) }
