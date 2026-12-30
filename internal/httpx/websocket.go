package httpx

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const outboundFragmentBytes = 256 << 10

// ErrWebSocketClosed reports a send on a connection that is closed or closing.
var ErrWebSocketClosed = errors.New("WebSocket connection is closed")

// Message is a WebSocket message. Data is set for a binary message, Text for
// any other.
type Message struct {
	Binary bool
	Text   string
	Data   []byte
}

// CloseInfo tells how a WebSocket ended.
type CloseInfo struct {
	Code     int
	Reason   string
	WasClean bool
}

// WebSocket is a client connection that exchanges messages. Its methods may be
// called concurrently.
//
// At most one received message is held. While it is unread, nothing more is
// read from the connection: pings remain unanswered and a close or failure of
// the connection goes unnoticed.
//
// The first event that ends the connection determines [WebSocket.CloseInfo];
// later ones are ignored.
type WebSocket struct {
	stream  DuplexStream
	headers []HeaderLine
	frames  frameWriter

	// sendTurn is held by the message being sent. Waiting senders obtain it in
	// order.
	sendTurn chan struct{}
	// closing is cancelled with ErrWebSocketClosed when no more messages can be
	// sent, which is before the final close frame is written.
	closing    context.Context
	beginClose context.CancelCauseFunc
	closed     chan struct{} // closed once the connection has ended

	mu         sync.Mutex
	changed    sync.Cond // a message was delivered or read, or outcome was set
	unread     *Message
	cleanClose bool          // a local close or a reply to a valid close
	controls   int           // outstanding pong and close writes
	outcome    *closeOutcome // set once the connection has ended

	// Owned by the receiving goroutine.
	partial   []byte // of the text message in progress
	validText int    // leading bytes of partial known to be valid UTF-8
}

type closeOutcome struct {
	info CloseInfo
	err  error // reported to the reader; nil for a normal end
}

// ConnectWebSocket performs a WebSocket handshake over stream. ctx covers the
// handshake only. A server that answers with anything but status 101 causes an
// [UpgradeRejectedError].
//
// The end of the connection ends both halves of stream.
func ConnectWebSocket(ctx context.Context, stream DuplexStream, request *UpgradeRequest) (*WebSocket, error) {
	result, err := upgrade(ctx, stream, request, rejection)
	if err != nil {
		return nil, err
	}
	c := &WebSocket{
		stream:   stream,
		headers:  result.lines,
		frames:   newFrameWriter(stream, result.rand),
		sendTurn: make(chan struct{}, 1),
		closed:   make(chan struct{}),
	}
	c.changed.L = &c.mu
	c.closing, c.beginClose = context.WithCancelCause(context.Background())
	go c.receive(result.src)
	return c, nil
}

// ResponseHeaders returns the fields of the handshake response in wire order.
func (c *WebSocket) ResponseHeaders() []HeaderLine { return c.headers }

// Closed returns a channel that is closed when the connection has ended.
func (c *WebSocket) Closed() <-chan struct{} { return c.closed }

// IsOpen reports whether the connection has not ended yet.
func (c *WebSocket) IsOpen() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.outcome == nil
}

// CloseInfo returns how the connection ended, or ok=false while it is open.
func (c *WebSocket) CloseInfo() (info CloseInfo, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.outcome == nil {
		return CloseInfo{}, false
	}
	return c.outcome.info, true
}

// Read returns the next message. After a normal end of the connection, which
// includes one that breaks off between messages, it returns the unread message
// and then io.EOF; after a failure, the error. If ctx is done, Read stops
// waiting without an effect on the connection.
func (c *WebSocket) Read(ctx context.Context) (Message, error) {
	defer context.AfterFunc(ctx, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.changed.Broadcast()
	})()
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		switch {
		case c.unread != nil:
			message := *c.unread
			c.unread = nil
			c.changed.Broadcast()
			return message, nil
		case c.outcome != nil && c.outcome.err != nil:
			return Message{}, c.outcome.err
		case c.outcome != nil:
			return Message{}, io.EOF
		case ctx.Err() != nil:
			return Message{}, AbortReason(ctx)
		}
		c.changed.Wait()
	}
}

func (c *WebSocket) finishLocked(result *closeOutcome) {
	c.beginClose(ErrWebSocketClosed)
	c.outcome = result
	if result.err != nil {
		c.unread = nil
	}
	c.changed.Broadcast()
}

// end reports whether this call settled the connection's outcome.
func (c *WebSocket) end(info CloseInfo, err error, readEnded bool) bool {
	c.mu.Lock()
	if c.outcome != nil {
		c.mu.Unlock()
		return false
	}
	// At EOF, CloseWrite may wait for the outstanding close frame to drain.
	if readEnded && c.closing.Err() != nil {
		close(c.closed)
	} else {
		defer close(c.closed)
	}
	c.controls = 0
	c.finishLocked(&closeOutcome{info, err})
	c.mu.Unlock()
	if !readEnded {
		c.stream.CancelRead(err)
	}
	c.endWrite(err)
	return true
}

func (c *WebSocket) endWrite(err error) {
	if err == nil {
		c.stream.CloseWrite()
	} else {
		c.stream.AbortWrite(err)
	}
}

func (c *WebSocket) closeWithFrame(code int, reason string, info CloseInfo, err error) {
	c.writeControl(opClose, encodeClosePayload(code, reason), &closeOutcome{info, err})
}

// The first completed close settles the reader. Controls already queued behind
// it still reach the transport before the write half ends.
func (c *WebSocket) writeControl(opcode byte, payload []byte, result *closeOutcome) {
	c.mu.Lock()
	if c.outcome != nil {
		c.mu.Unlock()
		return
	}
	if result != nil {
		if result.err == nil {
			if c.cleanClose {
				c.mu.Unlock()
				<-c.closed
				return
			}
			c.cleanClose = true
		}
		c.beginClose(ErrWebSocketClosed)
	}
	c.controls++
	c.mu.Unlock()

	c.frames.lock()
	defer c.frames.unlock()
	c.mu.Lock()
	if c.controls == 0 {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()
	_ = c.frames.writeLocked(opcode, payload, true)

	c.mu.Lock()
	if c.controls == 0 {
		c.mu.Unlock()
		return
	}
	c.controls--
	finish := result != nil && c.outcome == nil
	if finish {
		c.finishLocked(result)
	}
	outcome, drained := c.outcome, c.controls == 0
	c.mu.Unlock()
	if finish {
		c.stream.CancelRead(result.err)
		defer close(c.closed)
	}
	if drained && outcome != nil {
		c.endWrite(outcome.err)
	}
}

// Close sends a close frame and ends the connection without waiting for the
// answer. The frame carries as much of reason as fits.
func (c *WebSocket) Close(code int, reason string) {
	c.closeWithFrame(code, reason, CloseInfo{code, reason, true}, nil)
}

// Abort ends the connection without a close frame. A nil reason stands for a
// generic error.
func (c *WebSocket) Abort(reason error) {
	if reason == nil {
		reason = errors.New("WebSocket aborted")
	}
	if !c.end(CloseInfo{CloseInternalError, reason.Error(), false}, reason, false) {
		// EOF or CancelRead may have settled the outcome while writes still drain.
		c.stream.AbortWrite(reason)
	}
}

// CancelRead ends the connection because its messages are no longer wanted.
// reason is nil unless the reader has failed.
func (c *WebSocket) CancelRead(reason error) {
	info := CloseInfo{CloseNormal, "", true}
	if reason != nil {
		info = CloseInfo{CloseInternalError, reason.Error(), false}
	}
	c.mu.Lock()
	c.unread = nil
	if c.outcome != nil {
		c.mu.Unlock()
		return
	}
	sendFrame := c.closing.Err() == nil
	c.controls = 0
	c.finishLocked(&closeOutcome{info, reason})
	close(c.closed)
	c.mu.Unlock()
	c.stream.CancelRead(reason)
	go func() {
		if sendFrame {
			_ = c.frames.write(opClose, encodeClosePayload(info.Code, info.Reason), true)
		}
		c.endWrite(reason)
	}()
}

// receive runs until the connection ends. Every way to end it gives up the read
// half of the stream, which makes a blocked read return.
func (c *WebSocket) receive(src *buffered) {
	err := pumpFrames(src, c, c.text)
	switch {
	case err == nil:
		return
	case isEOF(err):
		c.end(CloseInfo{CloseAbnormal, "unexpected EOF", false}, nil, true)
		return
	}
	message := err.Error()
	if invalid, ok := err.(*invalidTextError); ok {
		c.closeWithFrame(closeInvalidPayload, "invalid UTF-8", CloseInfo{closeInvalidPayload, message, false}, invalid.error)
		return
	}
	violation, ok := err.(*ProtocolError)
	if !ok {
		c.end(CloseInfo{CloseAbnormal, message, false}, err, false)
		return
	}
	switch violation.Code {
	case CodeEOF:
		c.end(CloseInfo{closeProtocolError, message, false}, err, false)
	case CodeWSMessageTooLarge:
		c.closeWithFrame(closeMessageTooLarge, message, CloseInfo{closeMessageTooLarge, message, false}, err)
	default:
		c.closeWithFrame(closeProtocolError, message, CloseInfo{closeProtocolError, message, false}, err)
	}
}

// ready implements backpressure: it waits until the last message has been read.
func (c *WebSocket) ready() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.unread != nil && c.outcome == nil {
		c.changed.Wait()
	}
	if c.outcome != nil {
		return ErrWebSocketClosed
	}
	return nil
}

func (c *WebSocket) deliver(message Message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.outcome == nil {
		c.unread = &message
		c.changed.Broadcast()
	}
}

// invalidTextError marks an encoding error, for which there is a close code of
// its own.
type invalidTextError struct{ error }

func (c *WebSocket) text(piece []byte, last bool) error {
	c.partial = append(c.partial, piece...)
	unchecked := c.partial[c.validText:]
	if !last {
		unchecked = unchecked[:len(unchecked)-incompleteTail(unchecked)]
	}
	if !utf8.Valid(unchecked) {
		_, cause := jsonx.DecodeUTF8(unchecked)
		return &invalidTextError{&ProtocolError{
			Message: "WS frame: text message contains invalid UTF-8",
			Code:    CodeBadHeaders,
			RFC:     "RFC 6455 §8.1",
			Cause:   cause,
		}}
	}
	c.validText += len(unchecked)
	if last {
		c.deliver(Message{Text: string(bytes.TrimPrefix(c.partial, []byte("\uFEFF")))})
		c.partial, c.validText = nil, 0
	}
	return nil
}

// incompleteTail returns the length of a UTF-8 sequence at the end of data that
// more bytes could complete.
func incompleteTail(data []byte) int {
	for n := 1; n < utf8.UTFMax && n <= len(data); n++ {
		if tail := data[len(data)-n:]; utf8.RuneStart(tail[0]) {
			if utf8.FullRune(tail) {
				return 0
			}
			return n
		}
	}
	return 0
}

func (c *WebSocket) message(data []byte) { c.deliver(Message{Binary: true, Data: data}) }

func (c *WebSocket) ping(payload []byte) {
	c.writeControl(opPong, payload, nil)
}

func (c *WebSocket) closeFrame(payload []byte) {
	code, reason, err := parseClosePayload(payload)
	if err != nil {
		c.closeWithFrame(code, err.Error(), CloseInfo{code, err.Error(), false}, err)
		return
	}
	c.closeWithFrame(CloseNormal, "", CloseInfo{code, reason, true}, nil)
}

// writeFrame writes a frame unless a close frame has been or is to be sent.
func (c *WebSocket) writeFrame(opcode byte, payload []byte, fin bool) error {
	select {
	case c.frames.turn <- struct{}{}:
		defer c.frames.unlock()
	case <-c.closing.Done():
		return ErrWebSocketClosed
	}
	if c.closing.Err() != nil {
		return ErrWebSocketClosed
	}
	return c.frames.writeLocked(opcode, payload, fin)
}

// send runs step when all earlier messages have been sent. A step that fails
// after it has written a part of its message ends the connection, because the
// peer would take the next message for the rest of it.
func (c *WebSocket) send(ctx context.Context, step func(message *outboundMessage) error) error {
	select {
	case c.sendTurn <- struct{}{}:
	case <-ctx.Done():
		return AbortReason(ctx)
	case <-c.closing.Done():
		return ErrWebSocketClosed
	}
	defer func() { <-c.sendTurn }()
	if ctx.Err() != nil {
		return AbortReason(ctx)
	}
	if c.closing.Err() != nil {
		return ErrWebSocketClosed
	}
	message := &outboundMessage{c: c, opcode: opText}
	err := step(message)
	if err != nil && err != ErrWebSocketClosed && message.started {
		c.Abort(err)
	}
	return err
}

type outboundMessage struct {
	c       *WebSocket
	opcode  byte
	started bool
}

func (m *outboundMessage) write(fragment []byte, last bool) error {
	m.started = true
	opcode := m.opcode
	m.opcode = opContinuation
	return m.c.writeFrame(opcode, fragment, last)
}

// SendBinary sends a message as a single frame. ctx is only considered before
// the message is started.
func (c *WebSocket) SendBinary(ctx context.Context, data []byte) error {
	return c.send(ctx, func(message *outboundMessage) error {
		message.opcode = opBinary
		return message.write(data, true)
	})
}

// SendText sends a message, in fragments if it is long. If ctx is done before
// the last fragment is written, the connection is aborted.
func (c *WebSocket) SendText(ctx context.Context, text string) error {
	return c.send(ctx, func(message *outboundMessage) error {
		text := jsonx.ToWellFormed(text)
		for len(text) > outboundFragmentBytes {
			fragment := cutUTF8(text, outboundFragmentBytes)
			text = text[len(fragment):]
			if err := message.write([]byte(fragment), false); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return AbortReason(ctx)
			}
		}
		return message.write([]byte(text), true)
	})
}

// SendTextStream sends the UTF-8 text that open returns as one message, holding
// only a fragment of it in memory. open is called when all earlier messages have
// been sent; its context ends when ctx does and when the connection is closed.
// A source that fails before the first fragment is written leaves the connection
// usable.
func (c *WebSocket) SendTextStream(ctx context.Context, open func(context.Context) (io.ReadCloser, error)) error {
	return c.send(ctx, func(message *outboundMessage) error {
		ctx, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		defer context.AfterFunc(c.closing, func() { cancel(ErrWebSocketClosed) })()
		source, err := open(ctx)
		if err != nil {
			return err
		}
		defer source.Close()
		defer context.AfterFunc(ctx, func() { source.Close() })()
		err = message.copy(ctx, source)
		if err != nil && ctx.Err() != nil {
			return AbortReason(ctx)
		}
		return err
	})
}

// copy sends source in fragments of equal size. One more byte than fits is read
// ahead, so that the last fragment can be marked.
func (m *outboundMessage) copy(ctx context.Context, source io.Reader) error {
	var pending bytes.Buffer
	for {
		_, err := pending.ReadFrom(io.LimitReader(source, int64(outboundFragmentBytes+1-pending.Len())))
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return AbortReason(ctx)
		}
		if pending.Len() <= outboundFragmentBytes {
			return m.write(pending.Bytes(), true)
		}
		if err := m.write(pending.Next(outboundFragmentBytes), false); err != nil {
			return err
		}
	}
}
