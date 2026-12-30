package httpx

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// connPool holds the reusable connections of a client by origin. An HTTP/1.1
// connection is in the pool only while idle, an HTTP/2 connection as long as it
// is open.
type connPool struct {
	mu    sync.Mutex
	http1 map[string][]*http1Conn
	http2 map[string][]*http2Conn
	// connecting has a channel for every https origin that a connection is being
	// opened to. While it is not known whether the server speaks HTTP/2, other
	// requests wait for that connection instead of opening their own.
	connecting map[string]chan struct{}
	onlyHTTP1  map[string]bool // https origins known not to
}

func newConnPool() *connPool {
	return &connPool{
		http1: map[string][]*http1Conn{}, http2: map[string][]*http2Conn{},
		connecting: map[string]chan struct{}{}, onlyHTTP1: map[string]bool{},
	}
}

// take returns a connection that is ready for a request, or none.
func (p *connPool) take(origin string) (*http1Conn, *http2Conn) {
	for {
		p.mu.Lock()
		for _, conn := range p.http2[origin] {
			if conn.reserve() {
				p.mu.Unlock()
				return nil, conn
			}
		}
		idle := p.http1[origin]
		if len(idle) == 0 {
			p.mu.Unlock()
			return nil, nil
		}
		conn := idle[len(idle)-1]
		p.removeLocked(conn)
		p.mu.Unlock()
		if conn.wake() {
			return conn, nil
		}
		conn.raw.Close()
	}
}

// beginConnect returns nil if the caller may open a connection to an https
// origin, and has to call endConnect afterwards. Otherwise the caller waits for
// the channel and starts over.
func (p *connPool) beginConnect(origin string) <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.onlyHTTP1[origin] {
		return nil
	}
	if wait := p.connecting[origin]; wait != nil {
		return wait
	}
	p.connecting[origin] = make(chan struct{})
	return nil
}

// endConnect takes over the connection, if there is one, and lets others go on.
func (p *connPool) endConnect(origin string, http1 *http1Conn, http2 *http2Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if http2 != nil {
		p.http2[origin] = append(p.http2[origin], http2)
	} else if http1 != nil {
		p.onlyHTTP1[origin] = true
	}
	if wait := p.connecting[origin]; wait != nil {
		close(wait)
		delete(p.connecting, origin)
	}
}

// remove reports whether conn was in the pool.
func (p *connPool) remove(conn *http1Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.removeLocked(conn)
}

func (p *connPool) removeLocked(conn *http1Conn) bool { return removeConn(p.http1, conn.origin, conn) }

func (p *connPool) removeHTTP2(conn *http2Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	removeConn(p.http2, conn.origin, conn)
}

func removeConn[C comparable](conns map[string][]C, origin string, conn C) bool {
	at := slices.Index(conns[origin], conn)
	if at < 0 {
		return false
	}
	if conns[origin] = slices.Delete(conns[origin], at, at+1); len(conns[origin]) == 0 {
		delete(conns, origin)
	}
	return true
}

func (p *connPool) closeIdle() {
	p.mu.Lock()
	var http1 []*http1Conn
	for origin, conns := range p.http1 {
		http1 = append(http1, conns...)
		delete(p.http1, origin)
	}
	var http2 []*http2Conn
	for _, conns := range p.http2 {
		http2 = append(http2, conns...)
	}
	p.mu.Unlock()
	for _, conn := range http1 {
		conn.raw.Close()
	}
	for _, conn := range http2 {
		conn.closeIdle()
	}
}

// http1Conn is a persistent HTTP/1.1 connection, used by one exchange at a time.
type http1Conn struct {
	pool        *connPool
	origin      string
	conn        net.Conn // plaintext
	raw         net.Conn // the TCP connection below conn
	src         *buffered
	idleTimeout time.Duration
	watched     chan bool
}

func newHTTP1Conn(pool *connPool, origin string, conn, raw net.Conn, idleTimeout time.Duration) *http1Conn {
	return &http1Conn{
		pool: pool, origin: origin, conn: conn, raw: raw,
		src: &buffered{r: conn}, idleTimeout: idleTimeout, watched: make(chan bool, 1),
	}
}

// park makes an idle connection available to other requests until it times out
// or the server closes it.
func (c *http1Conn) park() {
	_ = c.conn.SetReadDeadline(time.Now().Add(c.idleTimeout))
	c.pool.mu.Lock()
	c.pool.http1[c.origin] = append(c.pool.http1[c.origin], c)
	c.pool.mu.Unlock()
	go func() {
		var unexpected [1]byte
		n, err := c.conn.Read(unexpected[:])
		if c.pool.remove(c) {
			c.raw.Close()
		}
		c.watched <- n == 0 && errors.Is(err, os.ErrDeadlineExceeded)
	}()
}

// wake prepares a connection just taken from the pool for use, and reports
// whether it is still open.
func (c *http1Conn) wake() bool {
	_ = c.conn.SetReadDeadline(time.Unix(1, 0))
	healthy := <-c.watched
	return healthy && c.conn.SetReadDeadline(time.Time{}) == nil
}

// exchange is the state of one request and response. Cancelling its context
// aborts it at any point.
type exchange struct {
	ctx      context.Context
	cancel   context.CancelCauseFunc
	timeouts clientTimeouts

	headTimer *time.Timer
	gotHead   atomic.Bool
}

func newExchange(ctx context.Context, timeouts clientTimeouts) *exchange {
	x := &exchange{timeouts: timeouts}
	x.ctx, x.cancel = context.WithCancelCause(ctx)
	x.headTimer = time.AfterFunc(timeouts.headers, func() {
		if !x.gotHead.Load() {
			x.cancel(&SystemError{Name: "HeadersTimeoutError", Code: "UND_ERR_HEADERS_TIMEOUT", Message: "Headers Timeout Error"})
		}
	})
	return x
}

// progress postpones the header timeout while the request is being sent.
func (x *exchange) progress() {
	if !x.gotHead.Load() {
		x.headTimer.Reset(x.timeouts.headers)
	}
}

func (x *exchange) headReceived() {
	x.gotHead.Store(true)
	x.headTimer.Stop()
}

// fail aborts the exchange and returns the error to report for it, which is the
// reason of an earlier abort rather than the I/O error that it caused.
func (x *exchange) fail(err error) error {
	x.cancel(err)
	x.headTimer.Stop()
	return context.Cause(x.ctx)
}

// open returns the request body, or nil if there is none.
func (r *fetchRequest) open(ctx context.Context) (io.ReadCloser, error) {
	switch {
	case r.stream != nil:
		return r.stream, nil
	case r.body == nil:
		return nil, nil
	}
	return r.body.Open(ctx)
}

func (x *exchange) http1(conn *http1Conn, request *fetchRequest) (*wireResponse, error) {
	stop := context.AfterFunc(x.ctx, func() { conn.raw.Close() })
	writer := &http1Writer{x: x, conn: conn.conn, done: make(chan struct{})}
	go writer.run(request)

	head, err := readFetchHead(conn.src)
	if err != nil {
		return nil, x.fail(err)
	}
	x.headReceived()
	body := &http1Body{x: x, conn: conn, writer: writer, stop: stop, keepAlive: head.keepAlive && !request.closesConnection()}
	response := &wireResponse{head.status, head.reason, head.lines, body}
	if request.method == "HEAD" || hasNullBody(head.status) {
		body.framed = bytes.NewReader(nil)
		body.finish(io.EOF)
		return response, nil
	}
	var lasts bool
	if body.framed, lasts, err = head.body(conn.src); err != nil {
		return nil, x.fail(err)
	}
	body.keepAlive = body.keepAlive && !lasts
	if length, ok := body.framed.(*fetchLengthReader); ok && length.remaining == 0 {
		body.finish(io.EOF)
	}
	return response, nil
}

// http1Writer sends a request while the response is awaited: a server may
// answer before it has read all of it.
type http1Writer struct {
	x    *exchange
	conn net.Conn
	// lastWrite marks a final write that cannot be followed by a blocking read.
	lastWrite atomic.Bool
	done      chan struct{}
	err       error // valid once done is closed
}

func (w *http1Writer) run(request *fetchRequest) {
	defer close(w.done)
	if w.err = w.send(request); w.err != nil {
		if _, ok := errors.AsType[*net.OpError](w.err); ok {
			// The connection is broken. Reading may still find a response that
			// arrived before, and otherwise fails as well.
			return
		}
		w.x.cancel(w.err)
	}
}

func (w *http1Writer) send(request *fetchRequest) error {
	body, err := request.open(w.x.ctx)
	if err != nil {
		return err
	}
	length, known := request.contentLength()
	if body != nil {
		defer body.Close()
		defer context.AfterFunc(w.x.ctx, func() { body.Close() })()
	}
	head := []byte(request.method + " " + request.target() + " HTTP/1.1\r\n")
	head = appendField(head, "host", request.url.Host())
	if request.closesConnection() {
		head = appendField(head, "connection", "close")
	} else {
		head = appendField(head, "connection", "keep-alive")
	}
	for _, field := range request.wireFields() {
		head = appendField(head, field.Name, field.Value)
	}
	if !known {
		head = appendField(head, "transfer-encoding", "chunked")
	} else if length > 0 || request.expectsPayload() {
		head = appendField(head, "content-length", strconv.FormatInt(length, 10))
	}
	head = append(head, crlf...)

	w.lastWrite.Store(known && length == 0 && (body == nil || request.inMemory()))
	if err := w.write(head); err != nil {
		return err
	}
	switch {
	case !known:
		return w.sendChunked(body)
	case body != nil:
		source := &exactReader{ReadCloser: body, remaining: length}
		err := copyBody(&lengthWriter{w, source, request.inMemory()}, source)
		if err != nil && err == source.mismatch {
			return &SystemError{Name: "RequestContentLengthMismatchError", Code: "UND_ERR_REQ_CONTENT_LENGTH_MISMATCH", Message: "Request body length does not match content-length header"}
		}
		return err
	}
	return nil
}

func (w *http1Writer) write(p []byte) error {
	_, err := w.conn.Write(p)
	w.x.progress()
	return err
}

// lengthWriter recognizes the last write of a body.
type lengthWriter struct {
	w        *http1Writer
	source   *exactReader
	inMemory bool
}

func (l *lengthWriter) Write(p []byte) (int, error) {
	if l.source.remaining == 0 && (l.inMemory || l.source.eof) {
		l.w.lastWrite.Store(true)
	}
	return len(p), l.w.write(p)
}

func (w *http1Writer) sendChunked(body io.Reader) error {
	buf := make([]byte, bodyWriteChunkBytes)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			chunk := strconv.AppendInt(nil, int64(n), 16)
			chunk = append(append(append(chunk, crlf...), buf[:n]...), crlf...)
			if err := w.write(chunk); err != nil {
				return err
			}
		}
		if err == io.EOF {
			w.lastWrite.Store(true)
			return w.write([]byte("0\r\n\r\n"))
		}
		if err != nil {
			return err
		}
	}
}

// http1Body returns the connection to the pool when it has been read to the
// end, and otherwise closes it.
type http1Body struct {
	x         *exchange
	conn      *http1Conn
	writer    *http1Writer
	stop      func() bool
	framed    io.Reader
	keepAlive bool

	timer  *time.Timer
	mu     sync.Mutex
	err    error // set once the exchange is over
	closed atomic.Bool
}

func (b *http1Body) Read(p []byte) (int, error) {
	if b.closed.Load() {
		return 0, errBodyClosed
	}
	if err := b.ended(); err != nil {
		return 0, err
	}
	defer b.x.limitBodyRead(&b.timer)()
	n, err := b.framed.Read(p)
	if err != nil {
		err = b.finish(err)
	}
	return n, err
}

func (b *http1Body) ended() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.err
}

// finish ends the exchange and returns the error that Read reports.
func (b *http1Body) finish(err error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err != nil {
		return b.err
	}
	reusable := err == io.EOF && b.keepAlive && len(b.conn.src.buf) == 0
	if reusable {
		select {
		case <-b.writer.done:
			reusable = b.writer.err == nil
		default:
			// A streaming upload can still be waiting on its source after the
			// last byte. Never delay a complete response to reuse that socket.
			if !b.writer.lastWrite.Load() {
				reusable = false
			} else {
				_ = b.conn.conn.SetWriteDeadline(time.Now().Add(b.conn.idleTimeout))
				<-b.writer.done
				reusable = b.writer.err == nil && b.conn.conn.SetWriteDeadline(time.Time{}) == nil
			}
		}
	}
	if reusable && b.stop() {
		b.err = io.EOF
		b.x.cancel(nil)
		b.conn.park()
		return b.err
	}
	if err == io.EOF {
		b.err = io.EOF
		b.x.cancel(nil)
	} else {
		b.err = b.x.fail(err)
	}
	return b.err
}

func (b *http1Body) Close() error {
	b.closed.Store(true)
	// Cancelling first unblocks a concurrent Read. It has no effect on a
	// connection that is back in the pool.
	b.x.cancel(errBodyClosed)
	b.finish(errBodyClosed)
	return nil
}

// limitBodyRead aborts the exchange unless the returned function is called
// before the body timeout.
func (x *exchange) limitBodyRead(timer **time.Timer) (stop func() bool) {
	if *timer == nil {
		*timer = time.AfterFunc(x.timeouts.body, func() {
			x.cancel(&SystemError{Name: "BodyTimeoutError", Code: "UND_ERR_BODY_TIMEOUT", Message: "Body Timeout Error"})
		})
	} else {
		(*timer).Reset(x.timeouts.body)
	}
	return (*timer).Stop
}

// handshakeTLS closes conn if it fails.
func handshakeTLS(ctx context.Context, conn net.Conn, options TLSOptions) (*tls.Conn, error) {
	config, err := options.config()
	if err == nil {
		tlsConn := tls.Client(conn, config)
		if err = tlsConn.HandshakeContext(ctx); err == nil {
			return tlsConn, nil
		}
	}
	conn.Close()
	if ctx.Err() != nil {
		return nil, AbortReason(ctx)
	}
	return nil, err
}
