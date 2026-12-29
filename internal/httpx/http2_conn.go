package httpx

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// What Node.js announces when it opens a connection.
const (
	http2StreamWindow = 262144
	http2ConnWindow   = 524288
)

var http2Settings = []http2.Setting{
	{ID: http2.SettingEnablePush, Val: 0},
	{ID: http2.SettingInitialWindowSize, Val: http2StreamWindow},
}

const (
	http2DefaultWindow      = 65535
	http2MaxFrame           = 16384 // Node.js never sends larger ones
	http2MaxStreams         = 100   // at the same time, or fewer if the server says so
	http2PingInterval       = time.Minute
	http2MaxResponseHeaders = 65536 // names and values
)

// http2Conn is a client connection shared by concurrent exchanges.
//
// It frames requests itself because the order of fields, the SETTINGS and the
// compression of headers are to be those of Node.js, over which http.Transport
// has no control.
type http2Conn struct {
	pool        *connPool
	origin      string
	conn        net.Conn // plaintext
	raw         net.Conn // the TCP connection below conn
	idleTimeout time.Duration

	// writing is held while frames are written. It is acquired before mu.
	writing sync.Mutex
	out     *bufio.Writer
	framer  *http2.Framer // writes to out; only the read loop reads
	encoder *hpackEncoder
	nextID  uint32

	mu            sync.Mutex
	streams       map[uint32]*http2Stream
	active        int // streams that are reserved or open
	maxStreams    int
	retired       bool // takes no new streams
	refusing      bool // the server has sent GOAWAY
	closed        error
	sendWindow    int64
	initialWindow int64 // of a stream, for sending
	unreported    int64 // bytes received since the last WINDOW_UPDATE
	idle          *time.Timer
	ping          *time.Timer
}

// newHTTP2Conn starts a connection with one stream reserved for the caller. What
// opens the connection is sent together with the first request.
func newHTTP2Conn(pool *connPool, origin string, conn, raw net.Conn, idleTimeout time.Duration) *http2Conn {
	c := &http2Conn{
		pool: pool, origin: origin, conn: conn, raw: raw, idleTimeout: idleTimeout,
		out: bufio.NewWriterSize(conn, 2*http2MaxFrame), encoder: newHPACKEncoder(), nextID: 1,
		streams: map[uint32]*http2Stream{}, active: 1, maxStreams: http2MaxStreams,
		sendWindow: http2DefaultWindow, initialWindow: http2DefaultWindow,
	}
	c.framer = http2.NewFramer(c.out, bufio.NewReaderSize(conn, readBufferBytes))
	c.framer.ReadMetaHeaders = hpack.NewDecoder(defaultHPACKTableBytes, nil)
	// The framer cuts longer lists silently; this leaves enough to notice.
	c.framer.MaxHeaderListSize = 16 * http2MaxResponseHeaders
	_, _ = c.out.WriteString(http2.ClientPreface) // to memory
	_ = c.framer.WriteSettings(http2Settings...)
	_ = c.framer.WriteWindowUpdate(0, http2ConnWindow-http2DefaultWindow)
	c.idle = time.AfterFunc(math.MaxInt64, c.closeIdle)
	c.ping = time.AfterFunc(http2PingInterval, c.sendPing)
	go c.readLoop()
	return c
}

// write runs frames and sends what it has written.
func (c *http2Conn) write(frames func() error) error {
	c.writing.Lock()
	defer c.writing.Unlock()
	if err := frames(); err != nil {
		return err
	}
	return c.out.Flush()
}

func (c *http2Conn) sendPing() {
	if c.write(func() error { return c.framer.WritePing(false, [8]byte{}) }) == nil {
		c.ping.Reset(http2PingInterval)
	}
}

// reserve makes room for one more stream.
func (c *http2Conn) reserve() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed != nil || c.retired || c.active >= c.maxStreams {
		return false
	}
	c.active++
	c.idle.Stop()
	return true
}

// releaseLocked ends the use of a reservation.
func (c *http2Conn) releaseLocked() {
	if c.active--; c.active > 0 || c.closed != nil {
		return
	}
	if !c.retired {
		c.idle.Reset(c.idleTimeout)
		return
	}
	code := http2.ErrCodeInternal
	if c.refusing {
		code = http2.ErrCodeNo
	}
	go func() {
		_ = c.write(func() error { return c.framer.WriteGoAway(0, code, nil) })
		c.close(net.ErrClosed)
	}()
}

func (c *http2Conn) closeIdle() {
	c.mu.Lock()
	unused := c.active == 0
	c.retired = c.retired || unused
	c.mu.Unlock()
	if unused {
		c.close(net.ErrClosed)
	}
}

// close ends the connection; open streams fail with reason.
func (c *http2Conn) close(reason error) {
	c.mu.Lock()
	if c.closed != nil {
		c.mu.Unlock()
		return
	}
	c.closed = reason
	for _, stream := range c.streams {
		stream.failLocked(reason)
	}
	c.mu.Unlock()
	c.idle.Stop()
	c.ping.Stop()
	c.pool.removeHTTP2(c)
	c.raw.Close()
}

func (c *http2Conn) readLoop() {
	for {
		frame, err := c.framer.ReadFrame()
		if err == nil {
			err = c.process(frame)
		}
		if err == nil {
			continue
		}
		if violation, ok := err.(http2.StreamError); ok {
			c.resetStream(violation.StreamID, violation.Code, http2StreamFailure(violation.Code))
			continue
		}
		if violation, ok := err.(http2.ConnectionError); ok {
			_ = c.write(func() error { return c.framer.WriteGoAway(0, http2.ErrCode(violation), nil) })
			err = &SystemError{Name: "Error", Code: "ERR_HTTP2_ERROR", Message: "Protocol error"}
		} else if isEOF(err) || errors.Is(err, io.ErrUnexpectedEOF) {
			err = otherSideClosed()
		} else {
			err = ioError("read", err)
		}
		c.close(err)
		return
	}
}

func (c *http2Conn) process(frame http2.Frame) error {
	switch frame := frame.(type) {
	case *http2.MetaHeadersFrame:
		return c.processHeaders(frame)
	case *http2.DataFrame:
		return c.processData(frame)
	case *http2.SettingsFrame:
		return c.processSettings(frame)
	case *http2.PingFrame:
		if !frame.IsAck() {
			return c.write(func() error { return c.framer.WritePing(true, frame.Data) })
		}
	case *http2.WindowUpdateFrame:
		return c.processWindowUpdate(frame)
	case *http2.RSTStreamFrame:
		c.mu.Lock()
		defer c.mu.Unlock()
		if stream := c.streams[frame.StreamID]; stream != nil {
			stream.resetLocked(frame.ErrCode)
		}
	case *http2.GoAwayFrame:
		return c.processGoAway(frame)
	}
	return nil
}

func (c *http2Conn) processSettings(frame *http2.SettingsFrame) error {
	if frame.IsAck() {
		return nil
	}
	return c.write(func() error {
		c.mu.Lock()
		defer c.mu.Unlock()
		err := frame.ForeachSetting(func(setting http2.Setting) error {
			if err := setting.Valid(); err != nil {
				return err
			}
			switch setting.ID {
			case http2.SettingHeaderTableSize:
				c.encoder.setMaxSize(setting.Val)
			case http2.SettingMaxConcurrentStreams:
				c.maxStreams = int(min(setting.Val, http2MaxStreams))
			case http2.SettingInitialWindowSize:
				change := int64(setting.Val) - c.initialWindow
				c.initialWindow = int64(setting.Val)
				for _, stream := range c.streams {
					stream.sendWindow += change
					stream.changed.Broadcast()
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		return c.framer.WriteSettingsAck()
	})
}

func (c *http2Conn) processWindowUpdate(frame *http2.WindowUpdateFrame) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	increment := int64(frame.Increment)
	if frame.StreamID == 0 {
		if c.sendWindow += increment; c.sendWindow > math.MaxInt32 {
			return http2.ConnectionError(http2.ErrCodeFlowControl)
		}
		for _, stream := range c.streams {
			stream.changed.Broadcast()
		}
		return nil
	}
	if stream := c.streams[frame.StreamID]; stream != nil {
		if stream.sendWindow += increment; stream.sendWindow > math.MaxInt32 {
			return http2.StreamError{StreamID: frame.StreamID, Code: http2.ErrCodeFlowControl}
		}
		stream.changed.Broadcast()
	}
	return nil
}

func (c *http2Conn) processGoAway(frame *http2.GoAwayFrame) error {
	if frame.ErrCode != http2.ErrCodeNo {
		c.close(&SystemError{
			Name: "Error", Code: "ERR_HTTP2_SESSION_ERROR",
			Message: "Session closed with error code " + strconv.Itoa(int(frame.ErrCode)),
		})
		return nil
	}
	c.mu.Lock()
	c.active++ // keeps the connection open until the answer is written
	c.retired, c.refusing = true, true
	for id, stream := range c.streams {
		if id > frame.LastStreamID {
			stream.failLocked(&notProcessedError{&SystemError{
				Name: "InformationalError", Code: "UND_ERR_INFO",
				Message: `HTTP/2: "GOAWAY" frame received with code 0`,
			}})
		}
	}
	c.mu.Unlock()
	err := c.write(func() error { return c.framer.WriteGoAway(0, http2.ErrCodeNo, nil) })
	c.mu.Lock()
	c.active--
	unused := c.active == 0
	c.mu.Unlock()
	if unused {
		c.close(net.ErrClosed)
	}
	return err
}

func (c *http2Conn) processHeaders(frame *http2.MetaHeadersFrame) error {
	size := 0
	var lines []HeaderLine
	for _, field := range frame.Fields {
		size += len(field.Name) + len(field.Value)
		if !field.IsPseudo() {
			lines = append(lines, HeaderLine{field.Name, decodeLatin1(field.Value)})
		}
	}
	if frame.Truncated || size > http2MaxResponseHeaders {
		return http2.ConnectionError(http2.ErrCodeProtocol)
	}
	c.mu.Lock()
	stream := c.streams[frame.StreamID]
	if stream == nil || stream.ended {
		c.mu.Unlock()
		return nil
	}
	var err error
	if stream.head == nil {
		status, parseErr := strconv.Atoi(frame.PseudoValue("status"))
		if parseErr != nil {
			err = http2.StreamError{StreamID: frame.StreamID, Code: http2.ErrCodeProtocol}
		} else if status >= 200 {
			stream.setHeadLocked(status, lines)
		}
	} // what follows the head are trailers
	if err == nil && frame.StreamEnded() {
		err = stream.endLocked()
	}
	c.mu.Unlock()
	return err
}

func (c *http2Conn) processData(frame *http2.DataFrame) error {
	received := int64(frame.Length)
	c.mu.Lock()
	report := int64(0)
	if c.unreported += received; c.unreported >= http2ConnWindow/2 {
		report, c.unreported = c.unreported, 0
	}
	var err error
	if stream := c.streams[frame.StreamID]; stream != nil && !stream.ended {
		if stream.recvWindow -= received; stream.recvWindow < 0 {
			err = http2.StreamError{StreamID: frame.StreamID, Code: http2.ErrCodeFlowControl}
		} else {
			stream.received.Write(frame.Data())
			stream.total += int64(len(frame.Data()))
			// Padding is consumed at once.
			stream.unreported += received - int64(len(frame.Data()))
			stream.changed.Broadcast()
			if frame.StreamEnded() {
				err = stream.endLocked()
			}
		}
	}
	c.mu.Unlock()
	if report > 0 {
		if err := c.write(func() error { return c.framer.WriteWindowUpdate(0, uint32(report)) }); err != nil {
			return err
		}
	}
	return err
}

// resetStream aborts a stream from this side.
func (c *http2Conn) resetStream(id uint32, code http2.ErrCode, reason error) {
	c.mu.Lock()
	if stream := c.streams[id]; stream != nil {
		stream.failLocked(reason)
	}
	c.mu.Unlock()
	_ = c.write(func() error { return c.framer.WriteRSTStream(id, code) })
}

// notProcessedError marks a failure after which a request without a body is
// sent once more.
type notProcessedError struct{ error }

func http2StreamFailure(code http2.ErrCode) error {
	name, ok := map[http2.ErrCode]string{
		http2.ErrCodeProtocol: "PROTOCOL_ERROR", http2.ErrCodeInternal: "INTERNAL_ERROR", http2.ErrCodeFlowControl: "FLOW_CONTROL_ERROR",
		http2.ErrCodeSettingsTimeout: "SETTINGS_TIMEOUT", http2.ErrCodeStreamClosed: "STREAM_CLOSED", http2.ErrCodeFrameSize: "FRAME_SIZE_ERROR",
		http2.ErrCodeRefusedStream: "REFUSED_STREAM", http2.ErrCodeCompression: "COMPRESSION_ERROR", http2.ErrCodeConnect: "CONNECT_ERROR",
		http2.ErrCodeEnhanceYourCalm: "ENHANCE_YOUR_CALM", http2.ErrCodeInadequateSecurity: "INADEQUATE_SECURITY", http2.ErrCodeHTTP11Required: "HTTP_1_1_REQUIRED",
	}[code]
	message := "Stream closed with error code NGHTTP2_" + name
	if !ok {
		message = "Stream closed with error code " + strconv.Itoa(int(code))
	}
	return &SystemError{Name: "Error", Code: "ERR_HTTP2_STREAM_ERROR", Message: message}
}

// http2Stream is one exchange. Its fields are guarded by the mu of conn.
type http2Stream struct {
	conn    *http2Conn
	x       *exchange
	id      uint32    // 0 until the request head is written
	isHead  bool      // the method is HEAD
	changed sync.Cond // anything below has changed

	head       *wireResponse
	received   bytes.Buffer
	total      int64 // bytes of content received
	length     int64 // Content-Length of the response, or -1
	ended      bool  // received everything
	recvWindow int64
	unreported int64 // bytes read since the last WINDOW_UPDATE
	sendWindow int64
	sent       bool // the request is complete, or its rest is not wanted
	released   bool
	err        error
}

func (s *http2Stream) setHeadLocked(status int, lines []HeaderLine) {
	s.head = &wireResponse{status: status, lines: lines, body: &http2Body{stream: s}}
	if lengths := lineValues(lines, "content-length"); len(lengths) > 0 && !s.isHead && !hasNullBody(status) {
		if length, err := strconv.ParseInt(lengths[0], 10, 64); err == nil {
			s.length = length
		}
	}
	s.changed.Broadcast()
}

// endLocked is called when the server has finished its side.
func (s *http2Stream) endLocked() error {
	if s.length >= 0 && s.total != s.length {
		err := &SystemError{
			Name: "ResponseContentLengthMismatchError", Code: "UND_ERR_RES_CONTENT_LENGTH_MISMATCH",
			Message: "Response body length does not match content-length header",
		}
		s.failLocked(err)
		return http2.StreamError{StreamID: s.id, Code: http2.ErrCodeProtocol}
	}
	s.ended = true
	s.finishLocked()
	s.changed.Broadcast()
	return nil
}

// resetLocked is called when the server gives up the stream.
func (s *http2Stream) resetLocked(code http2.ErrCode) {
	s.sent = true
	switch {
	case s.ended:
		s.finishLocked()
	case s.head != nil && (code == http2.ErrCodeNo || code == http2.ErrCodeCancel):
		_ = s.endLocked() // the stream is closed already
	case s.head != nil:
		s.failLocked(http2StreamFailure(code))
	case code == http2.ErrCodeRefusedStream:
		s.failLocked(&notProcessedError{http2StreamFailure(code)})
	case code == http2.ErrCodeNo:
		s.failLocked(&SystemError{Name: "InformationalError", Code: "UND_ERR_INFO", Message: "HTTP/2: stream half-closed (remote)"})
	case code == http2.ErrCodeCancel:
		s.failLocked(&SystemError{Name: "InformationalError", Code: "UND_ERR_INFO", Message: "HTTP/2: stream closed before the response was complete"})
	default:
		s.failLocked(http2StreamFailure(code))
	}
	s.changed.Broadcast()
}

func (s *http2Stream) failLocked(reason error) {
	if s.err == nil && !s.ended {
		s.err = reason
	}
	s.sent, s.ended = true, true
	s.finishLocked()
	s.changed.Broadcast()
}

// finishLocked makes room for another stream once both sides are finished.
func (s *http2Stream) finishLocked() {
	if s.released || !s.ended || !s.sent {
		return
	}
	s.released = true
	if s.isHead {
		s.conn.retired = true // Node.js gives up the connection as well
	}
	delete(s.conn.streams, s.id)
	s.conn.releaseLocked()
	// Ending the exchange runs functions that need the lock.
	go s.x.cancel(nil)
}

// abort gives up the stream because the exchange was cancelled.
func (s *http2Stream) abort(reason error) {
	c := s.conn
	c.mu.Lock()
	open, id := !s.released, s.id
	if open {
		s.failLocked(reason)
	}
	c.mu.Unlock()
	if open && id != 0 {
		_ = c.write(func() error { return c.framer.WriteRSTStream(id, http2.ErrCodeCancel) })
	}
}

// http2 performs the exchange on a connection with a stream reserved for it.
func (x *exchange) http2(conn *http2Conn, request *fetchRequest) (*wireResponse, error) {
	s := &http2Stream{conn: conn, x: x, isHead: request.method == "HEAD", length: -1, recvWindow: http2StreamWindow}
	s.changed.L = &conn.mu
	context.AfterFunc(x.ctx, func() { s.abort(context.Cause(x.ctx)) })
	go func() {
		if err := s.send(request); err != nil {
			x.cancel(err)
		}
	}()
	conn.mu.Lock()
	defer conn.mu.Unlock()
	for s.head == nil && s.err == nil {
		s.changed.Wait()
	}
	if s.head == nil {
		x.headTimer.Stop()
		return nil, s.err
	}
	x.headReceived()
	return s.head, nil
}

func (s *http2Stream) send(request *fetchRequest) error {
	c := s.conn
	fields := []HeaderLine{
		{":authority", request.url.Host()}, {":method", request.method}, {":path", request.target()}, {":scheme", "https"},
	}
	for _, field := range request.wireFields() {
		fields = append(fields, HeaderLine{strings.ToLower(field.Name), field.Value})
	}
	length, known := request.contentLength()
	if known && (length > 0 || request.expectsPayload()) {
		fields = append(fields, HeaderLine{"content-length", strconv.FormatInt(length, 10)})
	}
	body, err := request.open(s.x.ctx)
	if err != nil {
		return err
	}
	if body != nil {
		defer body.Close()
		defer context.AfterFunc(s.x.ctx, func() { body.Close() })()
	}
	if known && length == 0 && request.expectsPayload() {
		body = nil
	}
	err = c.write(func() error {
		if !s.open() {
			return nil
		}
		return s.writeHead(c.encoder.encode(fields), body == nil)
	})
	s.x.progress()
	if err != nil {
		return s.connectionFailure(err)
	}
	if body != nil {
		err = s.sendBody(body, request.inMemory())
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s.sent = true
	s.finishLocked()
	return err
}

// open gives the stream its ID, unless it or the connection has ended.
func (s *http2Stream) open() bool {
	c := s.conn
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed != nil {
		s.failLocked(c.closed)
	}
	if s.released {
		return false
	}
	s.id = c.nextID
	c.nextID += 2
	s.sendWindow = c.initialWindow
	c.streams[s.id] = s
	return true
}

// connectionFailure ends the connection after a failed write, and returns nil
// because that reports the error to every stream.
func (s *http2Stream) connectionFailure(err error) error {
	s.conn.close(ioError("write", err))
	return nil
}

func (s *http2Stream) writeHead(block []byte, endStream bool) error {
	first := block[:min(len(block), http2MaxFrame)]
	block = block[len(first):]
	err := s.conn.framer.WriteHeaders(http2.HeadersFrameParam{
		StreamID: s.id, BlockFragment: first, EndStream: endStream, EndHeaders: len(block) == 0,
	})
	for err == nil && len(block) > 0 {
		next := block[:min(len(block), http2MaxFrame)]
		block = block[len(next):]
		err = s.conn.framer.WriteContinuation(s.id, len(block) == 0, next)
	}
	return err
}

// sendBody sends body in frames. The last one of a body in memory ends the
// stream; the end of any other is only known afterwards and gets its own.
func (s *http2Stream) sendBody(body io.Reader, inMemory bool) error {
	if inMemory {
		data, err := io.ReadAll(body)
		if err != nil {
			return err
		}
		return s.sendData(data, true)
	}
	buf := make([]byte, bodyWriteChunkBytes)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if err := s.sendData(buf[:n], false); err != nil {
				return err
			}
		}
		if err == io.EOF {
			return s.sendData(nil, true)
		}
		if err != nil {
			return err
		}
	}
}

func (s *http2Stream) sendData(data []byte, last bool) error {
	for {
		n, wanted := s.takeWindow(len(data))
		if !wanted {
			return nil
		}
		end := last && n == len(data)
		if err := s.conn.write(func() error { return s.conn.framer.WriteData(s.id, end, data[:n]) }); err != nil {
			return s.connectionFailure(err)
		}
		s.x.progress()
		if data = data[n:]; len(data) == 0 {
			return nil
		}
	}
}

// takeWindow waits until some of n bytes may be sent. The body is no longer
// wanted if the stream has been given up.
func (s *http2Stream) takeWindow(n int) (allowed int, wanted bool) {
	c := s.conn
	c.mu.Lock()
	defer c.mu.Unlock()
	for !s.sent && n > 0 && min(s.sendWindow, c.sendWindow) <= 0 {
		s.changed.Wait()
	}
	if s.sent {
		return 0, false
	}
	allowed = int(min(int64(n), http2MaxFrame, max(0, s.sendWindow), max(0, c.sendWindow)))
	s.sendWindow -= int64(allowed)
	c.sendWindow -= int64(allowed)
	return allowed, true
}

// http2Body reads the content of a stream.
type http2Body struct {
	stream *http2Stream
	timer  *time.Timer
	closed bool // guarded by the mu of the connection
}

func (b *http2Body) Read(p []byte) (int, error) {
	s, c := b.stream, b.stream.conn
	defer s.x.limitBodyRead(&b.timer)()
	c.mu.Lock()
	for s.received.Len() == 0 && !s.ended && !b.closed && len(p) > 0 {
		s.changed.Wait()
	}
	if b.closed || s.received.Len() == 0 {
		defer c.mu.Unlock()
		switch {
		case b.closed:
			return 0, errBodyClosed
		case s.err != nil:
			return 0, s.err
		case len(p) == 0:
			return 0, nil
		}
		return 0, io.EOF
	}
	n, _ := s.received.Read(p)
	report := int64(0)
	if s.unreported += int64(n); s.unreported >= http2StreamWindow/2 && !s.ended {
		report, s.unreported = s.unreported, 0
		s.recvWindow += report
	}
	c.mu.Unlock()
	if report > 0 {
		// A failure shows in the read loop.
		_ = c.write(func() error { return c.framer.WriteWindowUpdate(s.id, uint32(report)) })
	}
	return n, nil
}

func (b *http2Body) Close() error {
	s := b.stream
	s.conn.mu.Lock()
	b.closed = true
	s.changed.Broadcast()
	ended := s.ended
	s.conn.mu.Unlock()
	if !ended {
		s.x.cancel(errBodyClosed)
	}
	return nil
}
