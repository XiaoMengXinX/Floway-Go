package httpx

import (
	"context"
	"io"

	"strconv"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// UpgradeToFrames performs a WebSocket handshake over stream and returns a byte
// stream. Received messages are concatenated regardless of their type; every
// Write is sent as one binary message. ctx covers the handshake and the life of
// the result. Data is received, and pings are answered, whether or not anyone
// reads; what is unread stays in memory.
//
// Closing the write half sends a close frame but leaves the read half usable.
// The end of the read half for any reason ends both halves of stream.
func UpgradeToFrames(ctx context.Context, stream DuplexStream, request *UpgradeRequest) (DuplexStream, error) {
	result, err := upgrade(ctx, stream, request, func(response *upgradeResponse, _ *buffered) error {
		return &ProtocolError{
			"WS upgrade replied " + strconv.Itoa(response.status) + " " + jsonx.Quote(response.reason),
			CodeBadStatusLine, "RFC 6455 §4.1", nil,
		}
	})
	if err != nil {
		return nil, err
	}
	t := &tunnel{stream: stream, frames: frameWriter{w: stream, rand: result.rand}}
	t.changed.L = &t.mu
	t.mu.Lock()
	t.stop = context.AfterFunc(ctx, func() { t.fail(AbortReason(ctx)) })
	t.mu.Unlock()
	go t.receive(result.src)
	return t, nil
}

type tunnel struct {
	stream DuplexStream
	frames frameWriter
	stop   func() bool

	mu       sync.Mutex
	changed  sync.Cond // unread or readErr changed
	unread   [][]byte
	readErr  error // set at the end of the read half
	writeErr error // set at the end of the write half
}

func (t *tunnel) Read(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for len(t.unread) == 0 && t.readErr == nil {
		t.changed.Wait()
	}
	if len(t.unread) == 0 {
		return 0, t.readErr
	}
	n := copy(p, t.unread[0])
	if t.unread[0] = t.unread[0][n:]; len(t.unread[0]) == 0 {
		t.unread = t.unread[1:]
	}
	return n, nil
}

func (t *tunnel) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := t.writeFrame(opBinary, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// writeFrame writes a frame unless the write half has ended.
func (t *tunnel) writeFrame(opcode byte, payload []byte) error {
	t.frames.mu.Lock()
	defer t.frames.mu.Unlock()
	if err := t.writeEnded(); err != nil {
		return err
	}
	if err := t.frames.writeLocked(opcode, payload, true); err != nil {
		// An abort that interrupted the write is what really happened.
		if ended := t.writeEnded(); ended != nil {
			return ended
		}
		return err
	}
	return nil
}

func (t *tunnel) writeEnded() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.writeErr
}

// endRead ends the read half with err, unless it has ended already.
func (t *tunnel) endRead(err error, keepUnread bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.readErr != nil {
		return false
	}
	t.readErr = err
	if !keepUnread {
		t.unread = nil
	}
	t.changed.Broadcast()
	return true
}

func (t *tunnel) endWrite(err error) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.writeErr != nil {
		return false
	}
	t.writeErr = err
	return true
}

// fail ends both halves without a close frame.
func (t *tunnel) fail(reason error) {
	if !t.endRead(reason, false) {
		return
	}
	t.endWrite(reason)
	t.stop()
	t.stream.CancelRead(reason)
	// The abort follows any write in progress, so that it completes.
	go func() {
		t.frames.mu.Lock()
		defer t.frames.mu.Unlock()
		t.stream.AbortWrite(reason)
	}()
}

func (t *tunnel) CancelRead(reason error) {
	if !t.endRead(io.EOF, false) {
		return
	}
	t.stop()
	t.stream.CancelRead(reason)
	if reason == nil {
		// The close frame may have to wait for a write in progress.
		go t.CloseWrite()
	} else {
		t.abortWrite(CloseNormal, "", reason)
	}
}

func (t *tunnel) CloseWrite() {
	if t.endWrite(ErrWebSocketClosed) {
		_ = t.frames.write(opClose, encodeClosePayload(CloseNormal, ""), true)
		t.stream.CloseWrite()
	}
}

func (t *tunnel) AbortWrite(reason error) {
	message := ""
	if reason != nil {
		message = errorString(reason)
	}
	if !t.endWrite(ErrWebSocketClosed) {
		t.stream.AbortWrite(reason)
		return
	}
	go func() {
		// The close frame follows any write in progress.
		t.frames.mu.Lock()
		defer t.frames.mu.Unlock()
		_ = t.frames.writeLocked(opClose, encodeClosePayload(CloseInternalError, message), true)
		t.stream.AbortWrite(reason)
	}()
}

func (t *tunnel) abortWrite(code int, message string, reason error) {
	if !t.endWrite(ErrWebSocketClosed) {
		t.stream.AbortWrite(reason)
		return
	}
	// The close frame follows any write in progress.
	go func() {
		t.frames.mu.Lock()
		defer t.frames.mu.Unlock()
		_ = t.frames.writeLocked(opClose, encodeClosePayload(code, message), true)
		t.stream.AbortWrite(reason)
	}()
}

// errorString formats reason as JavaScript string conversion does.
func errorString(reason error) string {
	if text, ok := reason.(StringReason); ok {
		return string(text)
	}
	name := "Error"
	if named, ok := reason.(interface{ ErrorName() string }); ok {
		name = named.ErrorName()
	}
	return name + ": " + reason.Error()
}

// receive runs until the read half has ended, which always gives up the read
// half of the stream below.
func (t *tunnel) receive(src *buffered) {
	err := pumpFrames(src, t, nil)
	if err != nil && !isEOF(err) {
		t.fail(err)
		return
	}
	if !t.endRead(io.EOF, true) {
		return
	}
	t.stop()
	if err == nil {
		ended := src.err != nil
		// Answer the peer's close frame before giving up the read half.
		answered := t.endWrite(ErrWebSocketClosed)
		if answered {
			_ = t.frames.write(opClose, encodeClosePayload(CloseNormal, ""), true)
		}
		if !ended {
			t.stream.CancelRead(nil)
		}
		if answered {
			t.stream.CloseWrite()
		}
	} else if t.endWrite(ErrWebSocketClosed) {
		t.stream.CloseWrite()
	}
}

func (t *tunnel) ready() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.readErr
}

func (t *tunnel) message(data []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(data) > 0 && t.readErr == nil {
		t.unread = append(t.unread, data)
		t.changed.Broadcast()
	}
}

func (t *tunnel) ping(payload []byte) { _ = t.writeFrame(opPong, payload) }

func (t *tunnel) closeFrame([]byte) {}
