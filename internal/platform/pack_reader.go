package platform

import (
	"context"
	"fmt"
	"io"
	"sync"
)

const maxPackSkip = 65536

// A cursor belongs to one reader or to the parked slot. Its context must
// survive cancellation of a completed virtual read.
type packCursor struct {
	stream   io.ReadCloser
	cancel   context.CancelCauseFunc
	position int64
	buf      [65536]byte
	carry    []byte
	pending  error
}

func (c *packCursor) close(reason error) {
	c.cancel(reason)
	_ = c.stream.Close()
}

func (c *packCursor) fill(key string, target int64) error {
	for len(c.carry) == 0 || c.position < target {
		if len(c.carry) == 0 {
			if c.pending == io.EOF {
				if c.position < target {
					return fmt.Errorf("PackFileStore: underlying pack object truncated while skipping (%s)", key)
				}
				return fmt.Errorf("PackFileStore: underlying pack object truncated before expected end (%s)", key)
			}
			if c.pending != nil {
				return c.pending
			}
			n, err := c.stream.Read(c.buf[:])
			c.carry, c.pending = c.buf[:n], err
		}
		skip := min(int64(len(c.carry)), target-c.position)
		c.carry = c.carry[skip:]
		c.position += skip
	}
	return nil
}

func (s *PackFileStore) park(c *packCursor) {
	s.mu.Lock()
	if s.phase == "readable" && c.position < s.total {
		c, s.parked = s.parked, c
	}
	s.mu.Unlock()
	if c != nil {
		c.close(nil)
	}
}

type packReader struct {
	store *PackFileStore
	key   string
	span  byteRange
	ctx   context.Context

	readMu  sync.Mutex
	mu      sync.Mutex
	stop    func() bool
	done    bool
	opening context.CancelCauseFunc
	cursor  *packCursor
}

func (r *packReader) Close() error {
	r.cancel(context.Canceled)
	return nil
}

func (r *packReader) cancel(reason error) {
	r.mu.Lock()
	r.done = true
	r.stop()
	c, opening := r.cursor, r.opening
	r.cursor, r.opening = nil, nil
	r.mu.Unlock()
	if opening != nil {
		opening(reason)
	}
	if c != nil {
		c.close(reason)
	}
}

func (r *packReader) acquire() (*packCursor, error) {
	r.mu.Lock()
	if r.done {
		r.mu.Unlock()
		return nil, io.EOF
	}
	if r.cursor != nil {
		c := r.cursor
		r.mu.Unlock()
		return c, nil
	}
	s := r.store
	s.mu.Lock()
	c, total := s.parked, s.total
	s.parked = nil
	s.mu.Unlock()
	offset := r.span.offset
	if c != nil && offset >= c.position && offset-c.position <= maxPackSkip {
		r.cursor = c
		r.mu.Unlock()
		return c, nil
	}
	ctx, cancel := context.WithCancelCause(context.WithoutCancel(r.ctx))
	r.opening = cancel
	r.mu.Unlock()
	if c != nil {
		c.close(nil)
	}
	s.mu.Lock()
	readable := s.phase == "readable"
	s.mu.Unlock()
	var stream io.ReadCloser
	var err error
	switch {
	case !readable:
		err = fmt.Errorf("PackFileStore: pack closed before reading (%s)", r.key)
	case offset == 0:
		stream, err = s.base.GetStream(ctx, r.key)
	default:
		stream, err = GetStreamRange(ctx, s.base, r.key, offset, total-offset)
	}
	r.mu.Lock()
	r.opening = nil
	done := r.done
	if !done && err == nil && stream != nil {
		c = &packCursor{stream: stream, cancel: cancel, position: offset}
		r.cursor = c
		r.mu.Unlock()
		return c, nil
	}
	r.mu.Unlock()
	cancel(err)
	if stream != nil {
		_ = stream.Close()
	}
	if done {
		return nil, io.EOF
	}
	if err == nil {
		err = fmt.Errorf("PackFileStore: underlying pack object missing: %s", r.key)
	}
	return nil, err
}

func (r *packReader) Read(p []byte) (int, error) {
	r.readMu.Lock()
	defer r.readMu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	c, err := r.acquire()
	if err == nil {
		err = c.fill(r.key, r.span.offset)
	}
	r.mu.Lock()
	if r.done {
		r.mu.Unlock()
		return 0, io.EOF
	}
	if err != nil {
		r.mu.Unlock()
		r.cancel(err)
		return 0, err
	}
	n := copy(p, c.carry[:min(int64(len(c.carry)), r.span.length)])
	c.carry = c.carry[n:]
	c.position += int64(n)
	r.span.offset = c.position
	r.span.length -= int64(n)
	if r.span.length == 0 {
		r.done = true
		r.stop()
		r.cursor = nil
		r.mu.Unlock()
		r.store.park(c)
	} else {
		r.mu.Unlock()
	}
	return n, nil
}
