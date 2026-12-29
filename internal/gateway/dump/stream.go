package dump

import (
	"context"
	"io"
	"iter"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const streamChunkSize = 64 << 10

func BytesToStream(data []byte) io.ReadCloser {
	return IterableToStream(func(yield func([]byte, error) bool) {
		for len(data) > 0 {
			n := min(len(data), streamChunkSize)
			if !yield(data[:n], nil) {
				return
			}
			data = data[n:]
		}
	})
}

func ChunksToStream(chunks [][]byte) io.ReadCloser {
	return IterableToStream(func(yield func([]byte, error) bool) {
		for _, chunk := range chunks {
			if len(chunk) > 0 && !yield(chunk, nil) {
				return
			}
		}
	})
}

func JSONToStream(v jsonx.Value) io.ReadCloser { return IterableToStream(jsonx.EncodeChunks(v)) }

type pullStream struct {
	mu      sync.Mutex
	next    func() ([]byte, error, bool)
	stop    func()
	pending []byte
	cleanup func()
}

func IterableToStream(source iter.Seq2[[]byte, error]) io.ReadCloser {
	next, stop := iter.Pull2(source)
	return &pullStream{next: next, stop: stop}
}

func (r *pullStream) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	for len(r.pending) == 0 {
		b, err, ok := r.next()
		if err != nil || !ok {
			r.stop()
			if r.cleanup != nil {
				r.cleanup()
			}
			if !ok {
				err = io.EOF
			}
			return 0, err
		}
		r.pending = b
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

func (r *pullStream) Close() error {
	// Interrupt a blocked source before waiting for the iterator.
	if r.cleanup != nil {
		r.cleanup()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stop()
	r.pending = nil
	return nil
}

func ReadChunks(stream io.ReadCloser) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		defer stream.Close()
		for {
			b := make([]byte, streamChunkSize)
			n, err := stream.Read(b)
			if n > 0 && !yield(b[:n], nil) {
				return
			}
			if err != nil {
				if err != io.EOF {
					yield(nil, err)
				}
				return
			}
		}
	}
}

func ReadStreamBytes(stream io.ReadCloser) ([]byte, error) {
	defer stream.Close()
	return io.ReadAll(stream)
}

// output suspends the renderer on every write until the consumer asks for more.
type output struct {
	ctx     context.Context
	yield   func([]byte, error) bool
	err     error
	stopped bool
}

func render(write func(*output), cleanup func()) io.ReadCloser {
	return renderContext(context.Background(), write, cleanup)
}

func renderContext(parent context.Context, write func(*output), cleanup func()) io.ReadCloser {
	ctx, cancel := context.WithCancel(parent)
	source := func(yield func([]byte, error) bool) {
		out := &output{ctx: ctx, yield: yield}
		write(out)
		if out.err != nil && !out.stopped {
			yield(nil, out.err)
		}
	}
	next, stop := iter.Pull2(source)
	return &pullStream{next: next, stop: stop, cleanup: sync.OnceFunc(func() {
		cancel()
		if cleanup != nil {
			cleanup()
		}
	})}
}

func (o *output) Write(p []byte) (int, error) {
	if o.err == nil {
		o.err = context.Cause(o.ctx)
	}
	if o.err != nil {
		return 0, o.err
	}
	total := len(p)
	for len(p) > 0 {
		n := min(len(p), streamChunkSize)
		if !o.yield(p[:n], nil) {
			o.stopped = true
			o.err = io.ErrClosedPipe
			return total - len(p), o.err
		}
		p = p[n:]
	}
	return total, nil
}

func (o *output) text(s string) { _, _ = o.Write([]byte(s)) }
func (o *output) json(v any) {
	if o.err != nil {
		return
	}
	for b, err := range jsonx.EncodeChunks(v) {
		if err != nil {
			o.err = err
			return
		}
		if _, err = o.Write(b); err != nil {
			return
		}
	}
}
func (o *output) copy(r io.Reader) {
	if o.err == nil {
		_, o.err = io.Copy(o, r)
	}
}
