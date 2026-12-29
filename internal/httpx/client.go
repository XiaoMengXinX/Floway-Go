package httpx

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

const (
	maxRedirects      = 20
	maxContentCodings = 5
)

// RedirectMode tells [Client.Fetch] what to do with a redirect.
type RedirectMode int

const (
	RedirectFollow RedirectMode = iota
	RedirectManual              // return the 3xx response
	RedirectError               // fail
)

// PreparedBody holds a stream opened by the platform before request validation.
// The transport takes ownership only when it starts sending the body.
type PreparedBody struct {
	length int64
	r      io.Reader
	close  func() error
}

func (b PreparedBody) ContentLength() int64                        { return b.length }
func (b PreparedBody) Open(context.Context) (io.ReadCloser, error) { return b, nil }

func (b PreparedBody) Read(p []byte) (int, error) { return b.r.Read(p) }
func (b PreparedBody) Close() error               { return b.close() }

func NewPreparedBody(length int64, stream io.ReadCloser) PreparedBody {
	return PreparedBody{length, stream, sync.OnceValue(stream.Close)}
}

// FetchInit describes a request for a [Fetcher].
type FetchInit struct {
	// Method defaults to GET.
	Method string
	// Headers are sent in the order of their first appearance, repeated names
	// joined. Host and Sec-Fetch-Mode are always determined by the client, and
	// so is Content-Length except for a body in memory.
	Headers []HeaderLine
	// Body is nil for a request without a body. [TextBody] and [FormBody] imply
	// a content type.
	Body bodysource.Replayable
	// Stream is a body of unknown length that can be sent once, as an
	// alternative to Body. It is always closed.
	Stream   io.ReadCloser
	Redirect RedirectMode
}

// Fetcher sends a request. Any status is a success. ctx covers the whole
// exchange including the response body.
type Fetcher func(ctx context.Context, url string, init FetchInit) (*Response, error)

// ClientOptions configures a [Client].
type ClientOptions struct {
	// RootCAs are the trusted roots; nil means the embedded ones. See
	// [NewTrustStore].
	RootCAs *x509.CertPool
	// Dial opens TCP connections; nil means a plain [net.Dialer].
	Dial DialFunc
}

// Client sends requests like the fetch function of Node.js. It reuses
// connections and is safe for concurrent use.
type Client struct {
	roots    *x509.CertPool
	dial     DialFunc
	timeouts clientTimeouts
	pool     *connPool
}

type clientTimeouts struct {
	connect time.Duration
	headers time.Duration // from the last write of the request to the response head
	body    time.Duration // between two reads of the response body
	idle    time.Duration // how long an unused connection is kept
}

func NewClient(options ClientOptions) *Client {
	timeouts := clientTimeouts{
		connect: 10 * time.Second,
		headers: 300 * time.Second,
		body:    300 * time.Second,
		idle:    4 * time.Second,
	}
	return &Client{
		roots:    options.RootCAs,
		dial:     options.Dial,
		timeouts: timeouts,
		pool:     newConnPool(),
	}
}

// ValidateRequestHeaders checks request headers as [Headers] construction does,
// without sending anything.
func ValidateRequestHeaders(lines []HeaderLine) error {
	_, err := mergeRequestFields(lines)
	return err
}

// ValidateFetchRequest checks a request as constructing one does, without
// opening its body or sending anything.
func ValidateFetchRequest(rawURL string, init FetchInit) error {
	if init.Body != nil {
		if err := checkContentLength(init.Body, "Replayable"); err != nil {
			return err
		}
	}
	_, err := newFetchRequest(rawURL, init, nil)
	return err
}

// Fetch implements [Fetcher]. Response bodies are decoded, but unlike with
// [FetchOnStream] Content-Encoding and Content-Length are kept.
//
// Invalid requests fail with a TypeError or RangeError, cancellation with the
// abort reason, and everything else with a [FetchError] that wraps the cause.
func (c *Client) Fetch(ctx context.Context, rawURL string, init FetchInit) (*Response, error) {
	var fields []HeaderLine
	if init.Body != nil {
		if err := checkContentLength(init.Body, "Replayable"); err != nil {
			return nil, err
		}
		if _, prepared := init.Body.(PreparedBody); !prepared && !inMemoryBody(init.Body) {
			var err error
			fields, err = mergeRequestFields(init.Headers)
			if err != nil {
				return nil, err
			}
			stream, err := init.Body.Open(ctx)
			if err != nil {
				return nil, err
			}
			init.Stream = stream
		}
	}
	request, err := newFetchRequest(rawURL, init, fields)
	if err != nil {
		if init.Stream != nil {
			init.Stream.Close()
		}
		return nil, err
	}
	if request.url.Protocol() == "data:" {
		if request.stream != nil {
			defer request.stream.Close()
		}
		if ctx.Err() != nil {
			return nil, AbortReason(ctx)
		}
		response, err := DataURLResponse(request.url)
		if err == nil && request.method == "HEAD" {
			response.Body.Close()
			response.Body = nil
		}
		return response, err
	}
	response, err := c.follow(ctx, request, init.Redirect)
	if err != nil {
		if ctx.Err() != nil {
			return nil, AbortReason(ctx)
		}
		return nil, &FetchError{Message: "fetch failed", Cause: err}
	}
	return response, nil
}

// fetchRequest is a validated request.
type fetchRequest struct {
	url    *weburl.URL
	method string
	fields []HeaderLine // of the caller, merged; values are Latin-1 bytes
	body   bodysource.Replayable
	stream io.ReadCloser
}

func newFetchRequest(rawURL string, init FetchInit, fields []HeaderLine) (*fetchRequest, error) {
	target, err := weburl.Parse(rawURL)
	if err != nil {
		return nil, &FetchError{Message: "Failed to parse URL from " + rawURL, Cause: err}
	}
	if target.Username() != "" || target.Password() != "" {
		return nil, jsonx.TypeErrorf("Request cannot be constructed from a URL that includes credentials: %s", rawURL)
	}
	method, err := normalizeMethod(init.Method)
	if err != nil {
		return nil, err
	}
	if fields == nil && len(init.Headers) != 0 {
		fields, err = mergeRequestFields(init.Headers)
		if err != nil {
			return nil, err
		}
	}
	hasBody := init.Body != nil || init.Stream != nil
	if hasBody && (method == "GET" || method == "HEAD") {
		return nil, jsonx.TypeErrorf("Request with GET/HEAD method cannot have body.")
	}
	contentType := ""
	switch body := init.Body.(type) {
	case TextBody:
		contentType = "text/plain;charset=UTF-8"
	case FormBody:
		contentType = body.ContentType
	}
	if contentType != "" {
		fields = addDefaultField(fields, "content-type", contentType)
	}
	return &fetchRequest{target, method, fields, init.Body, init.Stream}, nil
}

func normalizeMethod(method string) (string, error) {
	if method == "" {
		return "GET", nil
	}
	upper := strings.ToUpper(method)
	switch upper {
	case "DELETE", "GET", "HEAD", "OPTIONS", "POST", "PUT":
		return upper, nil
	case "CONNECT", "TRACE", "TRACK":
		return "", jsonx.TypeErrorf("'%s' HTTP method is unsupported.", method)
	}
	if !isToken(method) {
		return "", jsonx.TypeErrorf("'%s' is not a valid HTTP method.", method)
	}
	return method, nil
}

func mergeRequestFields(lines []HeaderLine) ([]HeaderLine, error) {
	encoded := make([]string, len(lines))
	for i, line := range lines {
		if _, err := toByteString(line.Name); err != nil {
			return nil, err
		}
		value, err := toByteString(line.Value)
		if err != nil {
			return nil, err
		}
		encoded[i] = value
	}
	const whiteSpace = "\t\n\r "
	var fields []HeaderLine
	for i, line := range lines {
		if !isToken(line.Name) {
			return nil, jsonx.TypeErrorf("Headers.append: \"%s\" is an invalid header name.", line.Name)
		}
		if value := strings.Trim(line.Value, whiteSpace); strings.ContainsAny(value, "\x00\r\n") {
			return nil, jsonx.TypeErrorf("Headers.append: \"%s\" is an invalid header value.", value)
		}
		line.Value = strings.Trim(encoded[i], whiteSpace)
		at := fieldIndex(fields, line.Name)
		if at < 0 {
			fields = append(fields, line)
			continue
		}
		separator := ", "
		if strings.EqualFold(line.Name, "cookie") {
			separator = "; "
		}
		fields[at].Value += separator + line.Value
	}
	return fields, nil
}

// toByteString encodes text as Latin-1.
func toByteString(text string) (string, error) {
	if !strings.ContainsFunc(text, func(r rune) bool { return r >= utf8.RuneSelf }) {
		return text, nil
	}
	units := jsonx.UTF16Units(text)
	encoded := make([]byte, len(units))
	for i, unit := range units {
		if unit > 0xFF {
			return "", jsonx.TypeErrorf("Cannot convert argument to a ByteString because the character at index %d has a value of %d which is greater than 255.", i, unit)
		}
		encoded[i] = byte(unit)
	}
	return string(encoded), nil
}

func fieldIndex(fields []HeaderLine, name string) int {
	return slices.IndexFunc(fields, func(field HeaderLine) bool { return strings.EqualFold(field.Name, name) })
}

func addDefaultField(fields []HeaderLine, name, value string) []HeaderLine {
	if fieldIndex(fields, name) >= 0 {
		return fields
	}
	return append(fields, HeaderLine{name, value})
}

func removeFields(fields []HeaderLine, names ...string) []HeaderLine {
	return slices.DeleteFunc(slices.Clone(fields), func(field HeaderLine) bool {
		return slices.Contains(names, strings.ToLower(field.Name))
	})
}

// checkFields rejects fields that are valid for the Fetch standard but that
// Node.js refuses to send.
func (r *fetchRequest) checkFields() error {
	for _, field := range r.fields {
		name := strings.ToLower(field.Name)
		_, found := forbiddenFieldByte(field.Value)
		switch name {
		case "transfer-encoding", "keep-alive", "upgrade":
			found = true
		case "content-length":
			_, valid := parseDecimalPrefix(field.Value)
			found = !valid
		case "expect":
			return errors.New("expect header not supported")
		}
		if found {
			return fmt.Errorf("invalid %s header", field.Name)
		}
	}
	return nil
}

// wireFields returns the fields to send, except Host, Connection and the ones
// that frame the body.
func (r *fetchRequest) wireFields() []HeaderLine {
	fields := removeFields(r.fields, "host", "connection", "content-length")
	fields = addDefaultField(fields, "accept", "*/*")
	fields = addDefaultField(fields, "accept-language", "*")
	fields = addDefaultField(fields, "sec-fetch-mode", "cors")
	fields[fieldIndex(fields, "sec-fetch-mode")] = HeaderLine{"sec-fetch-mode", "cors"}
	fields = addDefaultField(fields, "user-agent", "node")
	switch {
	case fieldIndex(fields, "range") >= 0:
		return addDefaultField(fields, "accept-encoding", "identity")
	case r.isHTTPS():
		return addDefaultField(fields, "accept-encoding", "br, gzip, deflate, zstd")
	}
	return addDefaultField(fields, "accept-encoding", "gzip, deflate")
}

// inMemory reports whether the body is not a stream for Node.js.
func (r *fetchRequest) inMemory() bool { return inMemoryBody(r.body) }
func inMemoryBody(body bodysource.Replayable) bool {
	switch body.(type) {
	case BytesBody, TextBody, FormBody:
		return true
	}
	return false
}

// contentLength returns the length to announce, unless the body is of unknown
// length. That of a body in memory can be overridden by the caller.
func (r *fetchRequest) contentLength() (length int64, known bool) {
	if r.stream != nil && r.body == nil {
		return 0, false
	}
	if r.body == nil {
		return 0, true
	}
	if at := fieldIndex(r.fields, "content-length"); at >= 0 && r.inMemory() {
		return parseDecimalPrefix(r.fields[at].Value)
	}
	return r.body.ContentLength(), true
}

// parseDecimalPrefix returns the number that text starts with.
func parseDecimalPrefix(text string) (n int64, ok bool) {
	digits := len(text) - len(strings.TrimLeft(text, "0123456789"))
	n, err := strconv.ParseInt(text[:digits], 10, 64)
	return n, err == nil
}

// closesConnection reports whether an HTTP/1.1 connection is given up after
// this request.
func (r *fetchRequest) closesConnection() bool {
	return r.method == "HEAD" || slices.Contains(listTokens(lineValues(r.fields, "connection")), "close")
}

// expectsPayload reports whether the length of an empty body is sent.
func (r *fetchRequest) expectsPayload() bool {
	switch r.method {
	case "POST", "PUT", "PATCH", "QUERY", "PROPFIND", "PROPPATCH":
		return true
	}
	return false
}

// target returns the path and query to request.
func (r *fetchRequest) target() string { return r.url.Pathname() + r.url.Search() }

func (r *fetchRequest) isHTTPS() bool { return r.url.Protocol() == "https:" }

func (r *fetchRequest) validateForSend() error {
	if !r.isHTTPS() && r.url.Protocol() != "http:" {
		return errors.New("unknown scheme")
	}
	return r.checkFields()
}

// follow sends request and the requests it is redirected to.
func (c *Client) follow(ctx context.Context, request *fetchRequest, mode RedirectMode) (*Response, error) {
	for redirects := 0; ; redirects++ {
		if err := request.validateForSend(); err != nil {
			if request.stream != nil {
				request.stream.Close()
			}
			return nil, err
		}
		wire, err := c.send(ctx, request)
		if err != nil {
			return nil, err
		}
		location := lineValues(wire.lines, "location")
		if !isRedirect(wire.status) || mode == RedirectManual || mode == RedirectFollow && len(location) == 0 {
			response, err := wire.response(ctx, request.method)
			if err != nil {
				wire.body.Close()
				return nil, err
			}
			response.URL, response.Redirected = strings.TrimSuffix(request.url.String(), request.url.Hash()), redirects > 0
			return response, nil
		}
		wire.body.Close()
		if mode == RedirectError {
			return nil, errors.New("unexpected redirect")
		}
		if redirects == maxRedirects {
			return nil, errors.New("redirect count exceeded")
		}
		if request, err = request.redirected(wire.status, location[0]); err != nil {
			return nil, err
		}
	}
}

func isRedirect(status int) bool {
	switch status {
	case 301, 302, 303, 307, 308:
		return true
	}
	return false
}

// redirected returns the request that follows a redirect to location.
func (r *fetchRequest) redirected(status int, location string) (*fetchRequest, error) {
	encoded, err := toByteString(location)
	if err != nil {
		return nil, err
	}
	target, err := r.url.Resolve(decodeUTF8Lossy([]byte(encoded)))
	if err != nil {
		return nil, err
	}
	// Node.js streams every body that is not held in memory, and does not
	// replay streams.
	streamed := r.stream != nil || r.body != nil && !r.inMemory()
	if status != http.StatusSeeOther && streamed {
		return nil, errors.New("request body cannot be replayed for a redirect")
	}
	next := *r
	next.url = target
	if (status == 301 || status == 302) && r.method == "POST" ||
		status == http.StatusSeeOther && r.method != "GET" && r.method != "HEAD" {
		next.method, next.body, next.stream = "GET", nil, nil
		next.fields = removeFields(next.fields, "content-encoding", "content-language", "content-location", "content-type", "content-length")
	}
	if target.Origin() != r.url.Origin() {
		next.fields = removeFields(next.fields, "authorization", "proxy-authorization", "cookie")
	}
	return &next, nil
}

// wireResponse is a response before content decoding.
type wireResponse struct {
	status int
	reason string
	lines  []HeaderLine
	body   io.ReadCloser
}

func (w *wireResponse) response(ctx context.Context, method string) (*Response, error) {
	response := &Response{Status: w.status, StatusText: w.reason, Headers: NewHeaders(w.lines)}
	if hasNullBody(w.status) || w.status == 205 {
		w.body.Close()
		return response, nil
	}
	body := w.body
	if codings, ok := response.Headers.Get("content-encoding"); ok && method != "HEAD" {
		chain, err := fetchDecoders(codings)
		if err != nil {
			return nil, err
		}
		for _, decoder := range chain {
			if body, err = decoder.Decode(body); err != nil {
				return nil, err
			}
		}
	}
	response.Body = &fetchBody{body, ctx}
	return response, nil
}

// fetchDecoders returns the decoders for a Content-Encoding in the order of
// application, or none if any coding is unknown.
func fetchDecoders(value string) ([]*ContentDecoder, error) {
	codings := strings.Split(strings.ToLower(value), ",")
	if len(codings) > maxContentCodings {
		return nil, fmt.Errorf("too many content-encodings in response: %d, maximum allowed is %d", len(codings), maxContentCodings)
	}
	var chain []*ContentDecoder
	for _, coding := range slices.Backward(codings) {
		decoder := fetchContentDecoders.find(strings.TrimSpace(coding))
		if decoder == nil {
			return nil, nil
		}
		chain = append(chain, decoder)
	}
	return chain, nil
}

// fetchBody gives read errors the form the Fetch standard prescribes.
type fetchBody struct {
	io.ReadCloser
	ctx context.Context
}

func (b *fetchBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	switch {
	case err == nil || err == io.EOF || err == errBodyClosed:
		return n, err
	case b.ctx.Err() != nil:
		return n, AbortReason(b.ctx)
	}
	return n, &FetchError{Message: "terminated", Cause: err}
}

// send performs one exchange, or two if the server has not processed a request
// without a body.
func (c *Client) send(ctx context.Context, request *fetchRequest) (*wireResponse, error) {
	response, err := c.sendOnce(ctx, request)
	unprocessed, ok := err.(*notProcessedError)
	if ok && request.body == nil && request.stream == nil {
		response, err = c.sendOnce(ctx, request)
		unprocessed, ok = err.(*notProcessedError)
	}
	if ok {
		err = unprocessed.error
	}
	return response, err
}

func (c *Client) sendOnce(ctx context.Context, request *fetchRequest) (*wireResponse, error) {
	http1, http2, err := c.acquire(ctx, request)
	if err != nil {
		if request.stream != nil {
			request.stream.Close()
		}
		return nil, err
	}
	x := newExchange(ctx, c.timeouts)
	if http2 != nil {
		return x.http2(http2, request)
	}
	return x.http1(http1, request)
}

// acquire returns a connection for a request, which is of one of the two kinds.
func (c *Client) acquire(ctx context.Context, request *fetchRequest) (*http1Conn, *http2Conn, error) {
	origin := request.url.Origin()
	for {
		if ctx.Err() != nil {
			return nil, nil, AbortReason(ctx)
		}
		if http1, http2 := c.pool.take(origin); http1 != nil || http2 != nil {
			return http1, http2, nil
		}
		if !request.isHTTPS() {
			return c.connect(ctx, request)
		}
		wait := c.pool.beginConnect(origin)
		if wait == nil {
			http1, http2, err := c.connect(ctx, request)
			c.pool.endConnect(origin, http1, http2)
			return http1, http2, err
		}
		select {
		case <-wait:
		case <-ctx.Done():
		}
	}
}

// connect opens a connection of the negotiated kind. One for HTTP/2 has a stream
// reserved for the caller.
func (c *Client) connect(ctx context.Context, request *fetchRequest) (*http1Conn, *http2Conn, error) {
	origin := request.url.Origin()
	host := strings.Trim(request.url.Hostname(), "[]")
	port := 80
	if request.isHTTPS() {
		port = 443
	}
	if explicit := request.url.Port(); explicit != "" {
		port, _ = strconv.Atoi(explicit) // validated by the URL parser
	}
	address := net.JoinHostPort(host, strconv.Itoa(port))
	dialCtx, cancel := context.WithTimeoutCause(ctx, c.timeouts.connect, &SystemError{
		Name: "ConnectTimeoutError", Code: "UND_ERR_CONNECT_TIMEOUT",
		Message: fmt.Sprintf("Connect Timeout Error (attempted address: %s, timeout: %dms)", address, c.timeouts.connect.Milliseconds()),
	})
	defer cancel()
	conn, err := DialTCP(dialCtx, c.dial, host, port)
	if err != nil {
		return nil, nil, err
	}
	if !request.isHTTPS() {
		return newHTTP1Conn(c.pool, origin, conn, conn, c.timeouts.idle), nil, nil
	}
	options := TLSOptions{Host: host, ALPN: []string{"http/1.1", "h2"}, RootCAs: c.roots}
	tlsConn, err := handshakeTLS(dialCtx, conn, options)
	if err != nil {
		return nil, nil, err
	}
	if tlsConn.ConnectionState().NegotiatedProtocol != "h2" {
		return newHTTP1Conn(c.pool, origin, tlsConn, conn, c.timeouts.idle), nil, nil
	}
	return nil, newHTTP2Conn(c.pool, origin, tlsConn, conn, c.timeouts.idle), nil
}

// CloseIdleConnections closes the connections that are not in use.
func (c *Client) CloseIdleConnections() { c.pool.closeIdle() }
