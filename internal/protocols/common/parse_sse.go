package common

import (
	"context"
	"io"
	"iter"
	"sync"
)

type sseReadBuffer [32 << 10]byte

var sseReadBuffers = sync.Pool{New: func() any { return new(sseReadBuffer) }}

// ParseSSEStream reads body as an event stream and closes it when iteration
// ends. A read error ends the sequence; an incomplete last block is then
// dropped, whereas at a regular end it is still delivered.
//
// If the consumer stops early and Close fails, the iterator panics with
// that error because it can no longer yield.
//
// Cancelling ctx closes body at once and ends the sequence without an error,
// after any frames that are already parsed. Close must therefore unblock a
// pending Read, as it does for HTTP bodies.
func ParseSSEStream(ctx context.Context, body io.ReadCloser) iter.Seq2[SSEFrame, error] {
	return func(yield func(SSEFrame, error) bool) {
		closeBody := sync.OnceValue(body.Close)
		defer closeBody()
		stop := context.AfterFunc(ctx, func() { closeBody() })
		defer stop()

		emit := func(frame SSEFrame) bool { return yield(frame, nil) }
		var parser sseParser
		buffer := sseReadBuffers.Get().(*sseReadBuffer)
		defer sseReadBuffers.Put(buffer)
		for ctx.Err() == nil {
			n, err := body.Read(buffer[:])
			if ctx.Err() != nil {
				return
			}
			if !parser.feed(buffer[:n], emit) {
				if stop() && ctx.Err() == nil {
					if closeErr := closeBody(); closeErr != nil {
						panic(closeErr)
					}
				}
				return
			}
			if err == nil {
				continue
			}
			if ctx.Err() == nil {
				if err == io.EOF {
					stop()
					parser.finish(emit)
				} else {
					yield(SSEFrame{}, err)
				}
			}
			return
		}
	}
}
