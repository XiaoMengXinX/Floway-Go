package proxy

import (
	"context"
	"io"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

// closeSocketWithResponse makes response own socket: it is closed at the end of
// the body, whatever the reason, and when ctx is done.
func closeSocketWithResponse(ctx context.Context, response *httpx.Response, socket platform.DialedSocket) *httpx.Response {
	if response.Body == nil {
		go socket.Close()
		return response
	}
	body := &socketBody{ReadCloser: response.Body, ctx: ctx}
	// Cancellation still releases the socket, but cannot invalidate a
	// complete response already read by the parser.
	if response.Buffered == httpx.BodyComplete {
		body.ctx = context.WithoutCancel(ctx)
	}
	releaseSocket := sync.OnceFunc(func() {
		if body.ctx.Err() != nil {
			body.abort()
			// A pending read sees the end of the data, not a closed socket.
			socket.CancelRead(httpx.AbortReason(ctx))
		}
		_ = socket.Close()
	})
	owned := *response
	if ctx.Err() != nil {
		body.preAborted = response.Buffered == httpx.BodyUnbuffered
		releaseSocket()
		body.release = releaseSocket
	} else {
		stop := context.AfterFunc(ctx, releaseSocket)
		body.release = func() {
			stop()
			releaseSocket()
		}
	}
	owned.Body = body
	return &owned
}

// socketAbortError is how a destroyed socket reports that it was aborted.
func socketAbortError() error {
	return &httpx.SystemError{Name: "AbortError", Code: "ABORT_ERR", Message: "The operation was aborted"}
}

type socketBody struct {
	io.ReadCloser
	ctx        context.Context
	release    func()
	preAborted bool

	mu          sync.Mutex
	abortErr    error
	pending     int
	failPending bool
}

func (b *socketBody) abort() {
	b.mu.Lock()
	if b.abortErr == nil {
		b.abortErr = socketAbortError()
	}
	if b.pending > 0 {
		b.failPending = true
	}
	b.mu.Unlock()
}

func (b *socketBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	if b.preAborted {
		err := b.abortErr
		b.mu.Unlock()
		return 0, err
	}
	b.pending++
	b.mu.Unlock()
	n, err := b.ReadCloser.Read(p)
	b.mu.Lock()
	b.pending--
	// A buffered body can reach EOF before the cancellation callback runs.
	// Keep framing errors from the transport when the read began after abort.
	if err == io.EOF && b.ctx.Err() != nil {
		err = socketAbortError()
	}
	if err != nil && b.failPending {
		err = b.abortErr
		b.failPending = false
	}
	b.mu.Unlock()
	if err != nil {
		go b.release()
	}
	return n, err
}

func (b *socketBody) Close() error {
	defer b.release()
	return b.ReadCloser.Close()
}

// closeSocketWithWebSocket makes conn own socket.
func closeSocketWithWebSocket(conn *httpx.WebSocket, socket platform.DialedSocket) httpx.WebSocketConn {
	owner := &socketWebSocket{conn, sync.OnceFunc(func() { _ = socket.Close() })}
	go func() {
		<-conn.Closed()
		owner.release()
	}()
	return owner
}

type socketWebSocket struct {
	*httpx.WebSocket
	release func()
}

func (c *socketWebSocket) Close(code int, reason string) {
	defer c.release()
	c.WebSocket.Close(code, reason)
}

func (c *socketWebSocket) Abort(reason error) {
	defer c.release()
	c.WebSocket.Abort(reason)
}
