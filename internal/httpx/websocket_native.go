package httpx

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// WebSocketConn is a client connection that exchanges messages. [WebSocket]
// documents the behavior.
type WebSocketConn interface {
	ResponseHeaders() []HeaderLine
	Read(ctx context.Context) (Message, error)
	CancelRead(reason error)
	SendText(ctx context.Context, text string) error
	SendTextStream(ctx context.Context, open func(context.Context) (io.ReadCloser, error)) error
	SendBinary(ctx context.Context, data []byte) error
	IsOpen() bool
	CloseInfo() (info CloseInfo, ok bool)
	Closed() <-chan struct{}
	Close(code int, reason string)
	Abort(reason error)
}

// UpgradeFetcher sends a WebSocket upgrade through a runtime that implements
// WebSockets itself.
type UpgradeFetcher func(ctx context.Context, url string, init FetchInit) (*UpgradeResponse, error)

// UpgradeResponse is the response to an upgrade. Socket is set if the server
// has accepted it.
type UpgradeResponse struct {
	*Response
	Socket NativeWebSocket
}

// NativeWebSocket is a WebSocket implemented by the runtime.
type NativeWebSocket interface {
	// Accept is called once, before anything else.
	Accept()
	// Listen registers the receiver of all events. They must be reported one
	// at a time, and not from within a call to another method.
	Listen(events NativeWebSocketEvents) (remove func())
	IsOpen() bool
	Send(message Message) error
	Close(code int, reason string) error
}

// NativeWebSocketEvents are the callbacks of a [NativeWebSocket].
type NativeWebSocketEvents struct {
	// Message receives a string or []byte.
	Message func(data any)
	Close   func(info CloseInfo)
	// Error receives nil if the cause is unknown.
	Error func(err error)
}

// ConnectWebSocketViaFetch opens a WebSocket with the runtime's own
// implementation. Unlike with [ConnectWebSocket], messages are queued without
// limit until they are read.
func ConnectWebSocketViaFetch(ctx context.Context, fetch UpgradeFetcher, url string, headers []HeaderLine, subprotocols []string) (WebSocketConn, error) {
	init := FetchInit{Method: "GET"}
	for _, line := range headers {
		if err := checkReservedUpgradeField(line.Name); err != nil {
			return nil, err
		}
		init.Headers = append(init.Headers, line)
	}
	init.Headers = append(init.Headers, HeaderLine{"Upgrade", "websocket"})
	if len(subprotocols) > 0 {
		init.Headers = append(init.Headers, HeaderLine{"Sec-WebSocket-Protocol", strings.Join(subprotocols, ", ")})
	}
	response, err := fetch(ctx, url, init)
	if err != nil {
		return nil, err
	}
	if response.Status != 101 {
		rejected := &UpgradeRejectedError{Status: response.Status, StatusText: response.StatusText, Headers: response.Headers.Lines()}
		if response.Body != nil {
			defer response.Body.Close()
			rejected.Body = readRejectedContent(response.Body, MaxRejectionBody)
		}
		return nil, rejected
	}
	if response.Socket == nil {
		return nil, &ProtocolError{"WebSocket upgrade response returned 101 without a WebSocket handle", CodeBadStatusLine, "RFC 6455 §4.1", nil}
	}
	response.Socket.Accept()
	return wrapNativeWebSocket(response.Socket, response.Headers.Lines()), nil
}

type nativeConn struct {
	socket  NativeWebSocket
	headers []HeaderLine
	remove  func()
	closed  chan struct{}

	mu      sync.Mutex
	changed sync.Cond // unread or outcome changed
	unread  []Message
	outcome *closeOutcome
}

func wrapNativeWebSocket(socket NativeWebSocket, headers []HeaderLine) *nativeConn {
	c := &nativeConn{socket: socket, headers: headers, closed: make(chan struct{})}
	c.changed.L = &c.mu
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remove = socket.Listen(NativeWebSocketEvents{
		Message: c.receive,
		Close:   func(info CloseInfo) { c.end(info, nil, false) },
		Error: func(err error) {
			if err == nil {
				err = errors.New("WebSocket error")
			}
			c.end(CloseInfo{CloseAbnormal, err.Error(), false}, err, false)
		},
	})
	return c
}

func (c *nativeConn) receive(data any) {
	message, err := newMessage(data)
	if err != nil {
		c.Abort(err)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.outcome == nil {
		c.unread = append(c.unread, message)
		c.changed.Broadcast()
	}
}

func newMessage(data any) (Message, error) {
	switch data := data.(type) {
	case string:
		return Message{Text: data}, nil
	case []byte:
		return Message{Binary: true, Data: data}, nil
	}
	return Message{}, jsonx.TypeErrorf("Unsupported WebSocket message data: %s", typeOf(data))
}

// typeOf is JavaScript's typeof for everything that is not a string.
func typeOf(value any) string {
	switch value {
	case nil:
		return "object"
	case jsonx.Undefined:
		return "undefined"
	}
	switch value.(type) {
	case bool:
		return "boolean"
	case jsonx.Number, float64, int:
		return "number"
	}
	return "object"
}

// end sets the outcome of the connection, unless it has one.
func (c *nativeConn) end(info CloseInfo, err error, discard bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if discard {
		c.unread = nil
	}
	if c.outcome != nil {
		return false
	}
	if err != nil {
		c.unread = nil
	}
	c.outcome = &closeOutcome{info, err}

	c.remove()
	close(c.closed)
	c.changed.Broadcast()
	return true
}

func (c *nativeConn) closeSocket(info CloseInfo, err error, discard bool) {
	if !c.end(info, err, discard) {
		return
	}
	code := info.Code
	if code != CloseNormal && (code < 3000 || code > 4999) {
		code = CloseNormal
	}
	// A socket that is closed already may refuse; nothing depends on it.
	_ = c.socket.Close(code, strings.TrimPrefix(truncateUTF8(info.Reason, maxControlPayload-2), "\uFEFF"))
}

func (c *nativeConn) ResponseHeaders() []HeaderLine { return c.headers }

func (c *nativeConn) Closed() <-chan struct{} { return c.closed }

func (c *nativeConn) IsOpen() bool {
	_, over := c.CloseInfo()
	return !over && c.socket.IsOpen()
}

func (c *nativeConn) CloseInfo() (info CloseInfo, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.outcome == nil {
		return CloseInfo{}, false
	}
	return c.outcome.info, true
}

func (c *nativeConn) Read(ctx context.Context) (Message, error) {
	defer context.AfterFunc(ctx, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.changed.Broadcast()
	})()
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.unread) == 0 {
		switch {
		case c.outcome != nil && c.outcome.err != nil:
			return Message{}, c.outcome.err
		case c.outcome != nil:
			return Message{}, io.EOF
		case ctx.Err() != nil:
			return Message{}, AbortReason(ctx)
		}
		c.changed.Wait()
	}
	message := c.unread[0]
	c.unread = c.unread[1:]
	return message, nil
}

func (c *nativeConn) Close(code int, reason string) {
	c.closeSocket(CloseInfo{code, reason, true}, nil, false)
}

func (c *nativeConn) Abort(reason error) {
	if reason == nil {
		reason = errors.New("WebSocket aborted")
	}
	c.closeSocket(CloseInfo{CloseInternalError, reason.Error(), false}, reason, false)
}

func (c *nativeConn) CancelRead(reason error) {
	if reason == nil {
		c.closeSocket(CloseInfo{CloseNormal, "", true}, nil, true)
	} else {
		c.closeSocket(CloseInfo{CloseInternalError, reason.Error(), false}, reason, true)
	}
}

func (c *nativeConn) send(ctx context.Context, message Message) error {
	if ctx.Err() != nil {
		return AbortReason(ctx)
	}
	if !c.IsOpen() {
		return ErrWebSocketClosed
	}
	return c.socket.Send(message)
}

func (c *nativeConn) SendText(ctx context.Context, text string) error {
	return c.send(ctx, Message{Text: text})
}

func (c *nativeConn) SendBinary(ctx context.Context, data []byte) error {
	return c.send(ctx, Message{Binary: true, Data: data})
}

func (c *nativeConn) SendTextStream(ctx context.Context, open func(context.Context) (io.ReadCloser, error)) error {
	if ctx.Err() != nil {
		return AbortReason(ctx)
	}
	if !c.IsOpen() {
		return ErrWebSocketClosed
	}
	text, err := readText(ctx, open)
	if err != nil {
		return err
	}
	return c.send(ctx, Message{Text: text})
}

// readText returns the content of a stream, which is closed when ctx is done.
func readText(ctx context.Context, open func(context.Context) (io.ReadCloser, error)) (string, error) {
	source, err := open(ctx)
	if err != nil {
		return "", err
	}
	defer source.Close()
	defer context.AfterFunc(ctx, func() { source.Close() })()
	data, err := io.ReadAll(source)
	if ctx.Err() != nil {
		return "", AbortReason(ctx)
	}
	if err != nil {
		return "", err
	}
	return decodeUTF8Lossy(data), nil
}
