package core

import (
	"context"
	"io"
	"iter"
	"sync"
	"sync/atomic"
)

// chunkReader reads the chunks of a sequence. The sequence gets a context that
// ends with the reader, and has to return soon after that.
type chunkReader struct {
	ctx    context.Context
	cancel context.CancelCauseFunc

	closed  atomic.Bool
	mu      sync.Mutex // guards the fields below; Close waits for a Read
	next    func() ([]byte, error, bool)
	stop    func()
	pending []byte
}

func newChunkReader(ctx context.Context, chunks func(context.Context) iter.Seq2[[]byte, error]) *chunkReader {
	r := &chunkReader{}
	r.ctx, r.cancel = context.WithCancelCause(ctx)
	r.next, r.stop = iter.Pull2(chunks(r.ctx))
	return r
}

// Read returns at most one chunk.
func (r *chunkReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for len(r.pending) == 0 && r.ctx.Err() == nil {
		chunk, err, ok := r.next()
		switch {
		case !ok:
			r.cancel(io.EOF)
		case err != nil:
			r.stop()
			r.cancel(err)
		default:
			r.pending = chunk
		}
	}
	if r.ctx.Err() != nil {
		r.stop()
		if r.closed.Load() {
			return 0, io.EOF
		}
		return 0, context.Cause(r.ctx)
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

func (r *chunkReader) Close() error { return r.CloseWithError(io.EOF) }

func (r *chunkReader) CloseWithError(reason error) error {
	r.closed.Store(true)
	r.cancel(reason)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stop()
	return nil
}
