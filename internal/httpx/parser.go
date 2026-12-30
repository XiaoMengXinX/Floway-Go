package httpx

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const (
	maxHeadBytes = 65536
	maxHeadLines = 100
)

// RawResponse is a response as received, before content decoding.
type RawResponse struct {
	Status     int
	StatusText string
	// Lines are the fields in wire order. A Transfer-Encoding that has been
	// decoded is removed.
	Lines []HeaderLine
	Body  io.ReadCloser
}

// Response is a response in the form of the Fetch standard.
type Response struct {
	Status     int
	StatusText string
	Headers    *Headers
	// Body is nil if the status does not allow one, such as 204. Otherwise the
	// caller must close it.
	Body io.ReadCloser
	// Buffered reports whether the parser read body bytes along with the head.
	Buffered BodyBuffer
	// URL and Redirected are set by [Client.Fetch] only.
	URL        string
	Redirected bool
}

type BodyBuffer uint8

const (
	BodyUnbuffered BodyBuffer = iota
	BodyPrefix
	BodyComplete
)

// ParseResponse reads the final response from stream, skipping interim ones.
// ctx covers the head only. The body reads from stream on demand, and gives up
// its read half once it is complete, broken or closed.
func ParseResponse(ctx context.Context, stream DuplexStream) (*RawResponse, error) {
	return RunAbortable(ctx, stream.CancelRead, func() (*RawResponse, error) {
		return parseResponse(stream)
	})
}

func parseResponse(stream DuplexStream) (*RawResponse, error) {
	src := &buffered{r: stream}
	head, err := readFinalHead(src)
	if err != nil {
		return nil, err
	}
	framing, err := head.framing()
	if err != nil {
		return nil, err
	}
	lines := head.lines
	if framing.chunked {
		lines = slices.DeleteFunc(lines, func(line HeaderLine) bool {
			return strings.EqualFold(line.Name, "transfer-encoding")
		})
	}
	body := &streamBody{stream: stream}
	if len(src.buf) > 0 {
		body.buffered = BodyPrefix
	}
	if extra := int64(len(src.buf)) - framing.length; framing.hasLength && extra > 0 {
		err := trailingBytesError(extra, " in head")
		body.cancelSource(nil)
		body.framed = failingReader{err}
	} else {
		if framing.hasLength && int64(len(src.buf)) == framing.length {
			body.buffered = BodyComplete
			body.cancelSource(nil)
		}
		body.framed = framing.reader(src)
	}
	return &RawResponse{head.status, head.reason, lines, body}, nil
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

// streamBody releases the read half of stream as soon as the body has ended. A
// body that breaks off leaves that to Close.
type streamBody struct {
	buffered       BodyBuffer
	stream         DuplexStream
	framed         io.Reader
	closed         atomic.Bool
	sourceCanceled atomic.Bool
}

func (b *streamBody) Read(p []byte) (int, error) {
	if b.closed.Load() {
		return 0, errBodyClosed
	}
	n, err := b.framed.Read(p)
	if err != nil && b.closed.Load() {
		return n, errBodyClosed
	}
	if err == io.EOF {
		if _, untilEOF := b.framed.(*buffered); untilEOF {
			b.sourceCanceled.Store(true)
		} else {
			b.cancelSource(nil)
		}
	} else if violation, ok := err.(*ProtocolError); ok {
		switch violation.Code {
		case CodeTrailingBodyBytes:
			b.cancelSource(nil)
		case CodeEOF:
			// The transport has already ended, so Close has no read half to
			// give up.
			b.sourceCanceled.Store(true)
		}
	}
	return n, err
}

// cancelSource gives up the read half unless that has already happened or the
// transport has ended on its own.
func (b *streamBody) cancelSource(reason error) {
	if b.sourceCanceled.Swap(true) {
		return
	}
	b.stream.CancelRead(reason)
}

// cancel gives up the read half with reason, reporting whether this is the
// first time.
func (b *streamBody) cancel(reason error) bool {
	if b.closed.Swap(true) {
		return false
	}
	b.cancelSource(reason)
	return true
}

func (b *streamBody) Close() error {
	b.cancel(nil)
	return nil
}

type responseHead struct {
	status int
	reason string
	lines  []HeaderLine
}

func readFinalHead(src *buffered) (*responseHead, error) {
	for {
		head, err := readResponseHead(src)
		if err != nil || head.status < 100 || head.status > 199 {
			return head, err
		}
	}
}

func readResponseHead(src *buffered) (*responseHead, error) {
	lines, err := headSection{
		context:  "response headers",
		maxBytes: maxHeadBytes,
		eof:      "unexpected EOF before headers; got %d bytes",
		overflow: "HTTP/1.1 response headers exceeded %d bytes without a terminator",
	}.read(src)
	if err != nil {
		return nil, err
	}
	statusLine, lines := lines[0], lines[1:]
	if !strings.HasPrefix(statusLine, "HTTP/") {
		return nil, &ProtocolError{"status line does not begin with HTTP/: " + jsonx.Quote(statusLine), CodeBadStatusLine, "RFC 9112 §4", nil}
	}
	status, reason, ok := ParseStatusLine(statusLine)
	if !ok {
		return nil, &ProtocolError{"bad status line: " + jsonx.Quote(statusLine), CodeBadStatusLine, "RFC 9112 §4", nil}
	}
	if len(lines) > maxHeadLines {
		return nil, &ProtocolError{
			Message: fmt.Sprintf("HTTP/1.1 response has %d header lines (max %d)", len(lines), maxHeadLines),
			Code:    CodeTooManyHeaders,
		}
	}
	head := &responseHead{
		status: status,
		reason: strings.TrimRight(reason, " \t"),
		lines:  make([]HeaderLine, 0, len(lines)),
	}
	for _, line := range lines {
		field, err := parseHeaderLine(line)
		if err != nil {
			return nil, err
		}
		head.lines = append(head.lines, field)
	}
	return head, nil
}

func parseHeaderLine(line string) (HeaderLine, error) {
	if line[0] == ' ' || line[0] == '\t' {
		return HeaderLine{}, &ProtocolError{"obs-fold not supported (RFC 9112 §5.2)", CodeObsFold, "RFC 9112 §5.2", nil}
	}
	name, value, ok := strings.Cut(line, ":")
	if !ok {
		return HeaderLine{}, &ProtocolError{"header line missing colon: " + jsonx.Quote(line), CodeBadHeaders, "RFC 9112 §5", nil}
	}
	if !isToken(name) {
		return HeaderLine{}, &ProtocolError{"invalid header name: " + jsonx.Quote(name), CodeBadHeaders, "RFC 9110 §5.1", nil}
	}
	if c, found := forbiddenFieldByte(value); found {
		return HeaderLine{}, &ProtocolError{
			fmt.Sprintf("invalid control byte 0x%02x in header value for %s", c, jsonx.Quote(name)), CodeBadHeaders, "RFC 9110 §5.5", nil,
		}
	}
	return HeaderLine{name, trimOWS(value)}, nil
}

// values returns the values of a field in wire order.
func (h *responseHead) values(name string) []string { return lineValues(h.lines, name) }

func lineValues(lines []HeaderLine, name string) []string {
	var values []string
	for _, line := range lines {
		if strings.EqualFold(line.Name, name) {
			values = append(values, line.Value)
		}
	}
	return values
}

// listTokens splits comma-separated field values into lowercase tokens.
func listTokens(values []string) []string {
	var tokens []string
	for token := range strings.SplitSeq(strings.Join(values, ","), ",") {
		if token = strings.ToLower(jsonx.Trim(token)); token != "" {
			tokens = append(tokens, token)
		}
	}
	return tokens
}

// framing tells how the end of a body is found: chunked coding, a length, or
// else the end of the connection.
type framing struct {
	chunked   bool
	hasLength bool
	length    int64
	declared  string // the Content-Length text
}

func (h *responseHead) framing() (framing, error) {
	encodings, lengths := h.values("transfer-encoding"), h.values("content-length")
	if len(encodings) > 0 && len(lengths) > 0 {
		return framing{}, &ProtocolError{"HTTP/1.1 response has both Transfer-Encoding and Content-Length", CodeCLAndTE, "RFC 9112 §6.3", nil}
	}
	if len(lengths) > 1 {
		return framing{}, &ProtocolError{fmt.Sprintf("HTTP/1.1 response has %d Content-Length headers", len(lengths)), CodeMultipleCL, "RFC 9112 §6.3", nil}
	}
	if tokens := listTokens(encodings); len(tokens) > 0 {
		if tokens[len(tokens)-1] != "chunked" {
			return framing{}, &ProtocolError{"HTTP/1.1 response has Transfer-Encoding without chunked: " + strings.Join(tokens, ","), CodeTENotChunked, "RFC 9112 §6.1", nil}
		}
		if slices.Index(tokens, "chunked") != len(tokens)-1 {
			return framing{}, &ProtocolError{"HTTP/1.1 response has chunked listed more than once in Transfer-Encoding", CodeTEDoubleChunked, "RFC 9112 §6.1", nil}
		}
		return framing{chunked: true}, nil
	}
	if len(lengths) == 0 {
		return framing{}, nil
	}
	length, ok := parseContentLength(lengths[0])
	if !ok {
		return framing{}, &ProtocolError{"HTTP/1.1 response has malformed Content-Length: " + jsonx.Quote(lengths[0]), CodeBadCL, "RFC 9112 §6.2", nil}
	}
	return framing{hasLength: true, length: length, declared: lengths[0]}, nil
}

// reader returns the body that follows in src.
func (f framing) reader(src *buffered) io.Reader {
	switch {
	case f.chunked:
		return &chunkedReader{src: src}
	case f.hasLength:
		return &lengthReader{src: src, framing: f, headBytes: int64(len(src.buf))}
	}
	return src
}

// lengthReader delivers the body bytes received together with the end of the
// body, then reports the bytes beyond the boundary as an error.
type lengthReader struct {
	src *buffered
	framing
	headBytes int64 // body bytes left over from the head read
	chunks    int   // transport chunks read so far
	consumed  int64
	err       error
}

func (r *lengthReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	remaining := r.length - r.consumed
	if remaining == 0 {
		return 0, io.EOF
	}
	if len(r.src.buf) == 0 {
		if err := r.src.more(); isEOF(err) {
			r.err = &ProtocolError{Message: fmt.Sprintf("upstream EOF after %d/%s body bytes", r.consumed, r.declared), Code: CodeEOF}
			return 0, r.err
		} else if err != nil {
			r.err = err
			return 0, err
		}
		r.chunks++
		// When the head left body bytes, a prefix in the first chunk read for
		// the body that crosses the boundary is not delivered, however small
		// the caller's reads are.
		if r.chunks == 1 && r.headBytes > 0 && int64(len(r.src.buf)) > remaining {
			r.err = trailingBytesError(int64(len(r.src.buf))-remaining, "")
			return 0, r.err
		}
	}
	n, err := r.src.Read(p[:min(int64(len(p)), remaining)])
	r.consumed += int64(n)
	if r.consumed == r.length {
		if extra := int64(len(r.src.buf)); extra > 0 {
			r.err = trailingBytesError(extra, "")
			return n, r.err
		}
		r.err = io.EOF
		return n, r.err
	}
	return n, err
}

func trailingBytesError(extra int64, where string) error {
	return &ProtocolError{
		Message: fmt.Sprintf("trailing bytes after Content-Length boundary (%d extra%s)", extra, where),
		Code:    CodeTrailingBodyBytes,
	}
}

func hasNullBody(status int) bool { return status == 204 || status == 304 }

// ToResponse converts raw to a [Response], decoding its content. decoders take
// precedence over the built-in ones.
func (raw *RawResponse) ToResponse(decoders ContentDecoders) (*Response, error) {
	if raw.Status < 200 || raw.Status > 599 {
		return nil, &ProtocolError{
			"status " + strconv.Itoa(raw.Status) + " is outside the Web Response constructible range 200..599",
			CodeBadStatusLine, "WHATWG Fetch §response-class", nil,
		}
	}
	if hasNullBody(raw.Status) {
		raw.Body.Close()
		if err := checkStatusText(raw.StatusText); err != nil {
			return nil, err
		}
		headers, err := validatedHeaders(raw.Lines)
		if err != nil {
			return nil, err
		}
		return &Response{Status: raw.Status, StatusText: raw.StatusText, Headers: headers}, nil
	}
	headers, err := validatedHeaders(raw.Lines)
	if err != nil {
		return nil, err
	}
	response := &Response{Status: raw.Status, StatusText: raw.StatusText, Headers: headers}
	body, err := decodeContent(raw.Body, response.Headers, decoders)
	if err != nil {
		return nil, err
	}
	if src, ok := raw.Body.(*streamBody); ok {
		response.Buffered = src.buffered
	}
	response.Body = body
	if err := checkStatusText(raw.StatusText); err != nil {
		return nil, err
	}
	if raw.Status == 205 {
		return nil, jsonx.TypeErrorf("Response constructor: Invalid response status code 205")
	}
	return response, nil
}

// checkStatusText converts text as a ByteString, then rejects the control
// bytes that a reason-phrase must not contain.
func checkStatusText(text string) error {
	if _, err := toByteString(text); err != nil {
		return err
	}
	if _, found := forbiddenFieldByte(text); found {
		return jsonx.TypeErrorf("Invalid statusText")
	}
	return nil
}

// validatedHeaders converts the header lines as a Headers constructor does.
func validatedHeaders(lines []HeaderLine) (*Headers, error) {
	const whiteSpace = "\t\n\r "
	normalized := make([]HeaderLine, len(lines))
	for i, line := range lines {
		if _, err := toByteString(line.Name); err != nil {
			return nil, err
		}
		if _, err := toByteString(line.Value); err != nil {
			return nil, err
		}
		if !isToken(line.Name) {
			return nil, jsonx.TypeErrorf("Headers.append: \"%s\" is an invalid header name.", line.Name)
		}
		trimmed := strings.Trim(line.Value, whiteSpace)
		if strings.ContainsAny(trimmed, "\x00\r\n") {
			return nil, jsonx.TypeErrorf("Headers.append: \"%s\" is an invalid header value.", trimmed)
		}
		normalized[i] = HeaderLine{line.Name, trimmed}
	}
	return NewHeaders(normalized), nil
}
