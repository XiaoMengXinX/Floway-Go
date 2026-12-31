package server

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/hosts"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
	"golang.org/x/net/http/httpguts"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

type HTTPServer struct {
	fetch                  gwruntime.Handler
	hostname               string
	log                    func(string)
	KeepAliveTimeout       time.Duration
	KeepAliveTimeoutBuffer time.Duration
	HeadersTimeout         time.Duration
	RequestTimeout         time.Duration
	started                time.Time
	mu                     sync.Mutex
	listener               net.Listener
	closed                 bool
	connections            map[net.Conn]bool
}

func NewHTTPServer(fetch gwruntime.Handler, hostname string) *HTTPServer {
	return &HTTPServer{
		fetch: fetch, hostname: hostname,
		KeepAliveTimeout:       5 * time.Second,
		KeepAliveTimeoutBuffer: time.Second,
		HeadersTimeout:         time.Minute, RequestTimeout: 5 * time.Minute,
		connections: make(map[net.Conn]bool),
		log:         func(msg string) { fmt.Fprintln(os.Stderr, msg) },
	}
}

func (s *HTTPServer) Serve(l net.Listener) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		l.Close()
		return http.ErrServerClosed
	}
	s.listener = l
	s.started = time.Now()
	s.mu.Unlock()
	defer l.Close()
	for {
		conn, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return http.ErrServerClosed
			}
			return err
		}
		go s.ServeConn(conn)
	}
}

func (s *HTTPServer) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for conn, active := range s.connections {
		if !active {
			conn.Close()
			delete(s.connections, conn)
		}
	}
	if s.listener != nil {
		return s.listener.Close()
	}
	return nil
}

func (s *HTTPServer) ServeConn(conn net.Conn) {
	defer conn.Close()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.connections[conn] = false
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.connections, conn); s.mu.Unlock() }()
	r := bufio.NewReader(conn)
	for first := true; ; first = false {
		if !first && r.Buffered() == 0 {
			conn.SetReadDeadline(time.Now().Add(s.KeepAliveTimeout + s.KeepAliveTimeoutBuffer))
			if _, err := r.Peek(1); err != nil {
				return
			}
		}
		if !s.serveRequest(conn, r) {
			return
		}
	}
}

func (s *HTTPServer) activate(conn net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.connections[conn]; !ok {
		return false
	}
	s.connections[conn] = true
	return true
}

func (s *HTTPServer) deactivate(conn net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.connections[conn]; ok {
		s.connections[conn] = false
	}
}

const checkInterval = 30 * time.Second

func (s *HTTPServer) requestDeadline(start time.Time, duration time.Duration) time.Time {
	if duration == 0 {
		return time.Time{}
	}
	epoch := s.started
	if epoch.IsZero() {
		epoch = start
	}
	elapsed := start.Add(duration).Sub(epoch)
	return epoch.Add((elapsed/checkInterval + 1) * checkInterval)
}

func parserError(conn net.Conn, status int) {
	fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\nConnection: close\r\n\r\n", status, http.StatusText(status))
}

func parserStatus(err error) int {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return 408
	}
	if errors.Is(err, bufio.ErrBufferFull) {
		return 431
	}
	return 400
}

var badRequest = errors.New("Bad Request")

func readLine(r *bufio.Reader) (string, error) {
	// Keep the wire limit independent of the connection's read buffer.
	const maxLine = 32 << 10
	b, err := r.ReadSlice('\n')
	if err == bufio.ErrBufferFull {
		var line []byte
		for err == bufio.ErrBufferFull {
			if len(line)+len(b) >= maxLine {
				return "", bufio.ErrBufferFull
			}
			line = append(line, b...)
			b, err = r.ReadSlice('\n')
		}
		if len(line)+len(b) > maxLine {
			return "", bufio.ErrBufferFull
		}
		b = append(line, b...)
	}
	if err != nil {
		if len(b) > 0 && err == io.EOF {
			return "", io.ErrUnexpectedEOF
		}
		return "", err
	}
	if len(b) < 2 || b[len(b)-2] != '\r' {
		return "", badRequest
	}
	return string(b[:len(b)-2]), nil
}

func validMethod(method string) bool {
	switch method {
	case "DELETE", "GET", "HEAD", "POST", "PUT", "CONNECT", "OPTIONS", "TRACE", "COPY", "LOCK", "MKCOL", "MOVE", "PROPFIND", "PROPPATCH", "SEARCH", "UNLOCK", "BIND", "REBIND", "UNBIND", "ACL", "REPORT", "MKACTIVITY", "CHECKOUT", "MERGE", "M-SEARCH", "NOTIFY", "SUBSCRIBE", "UNSUBSCRIBE", "PATCH", "PURGE", "MKCALENDAR", "LINK", "UNLINK", "SOURCE", "QUERY", "DESCRIBE", "ANNOUNCE", "SETUP", "PLAY", "PAUSE", "TEARDOWN", "GET_PARAMETER", "SET_PARAMETER", "REDIRECT", "RECORD", "FLUSH":
		return true
	}
	return false
}

var absoluteTarget = regexp.MustCompile("^[A-Za-z]+://")

func readRequestHead(r *bufio.Reader) (*http.Request, error) {
	var line string
	for line == "" {
		b, err := r.Peek(1)
		if err != nil {
			return nil, err
		}
		if b[0] != '\r' && (b[0] < 'A' || b[0] > 'Z') {
			return nil, badRequest
		}
		line, err = readLine(r)
		if err != nil {
			return nil, err
		}
	}
	method, rest, _ := strings.Cut(line, " ")
	target, version, ok := strings.Cut(rest, " ")
	if !ok && method == "GET" {
		version = "HTTP/0.9"
	}
	if !validMethod(method) || target == "" || method != "CONNECT" && target[0] != '/' && target != "*" && !absoluteTarget.MatchString(target) {
		return nil, badRequest
	}
	for i := range len(target) {
		if target[i] < 33 || target[i] >= 127 {
			return nil, badRequest
		}
	}
	switch version {
	case "HTTP/1.0", "HTTP/1.1", "HTTP/0.9", "HTTP/2.0", "RTSP/1.0":
	default:
		return nil, badRequest
	}
	req := &http.Request{Method: method, RequestURI: target, Proto: version, Header: make(http.Header), Body: http.NoBody}
	req.ProtoMajor, req.ProtoMinor, _ = http.ParseHTTPVersion(version)
	size := len(target)
	for count := 0; ; count++ {
		line, err := readLine(r)
		if err == io.EOF {
			return nil, io.ErrUnexpectedEOF
		}
		if err != nil {
			return nil, err
		}
		if line == "" {
			break
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok || !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(value) {
			return nil, badRequest
		}
		value = strings.Trim(value, " \t")
		size += len(name) + len(value)
		if count >= 1000 || size >= 16384 {
			return nil, bufio.ErrBufferFull
		}
		for i := 0; i < len(value); i++ {
			if value[i] >= 0x80 {
				value, _ = charmap.ISO8859_1.NewDecoder().String(value)
				break
			}
		}
		h := req.Header
		switch strings.ToLower(name) {
		case "content-length":
			if h.Values(name) != nil || value == "" || strings.Trim(value, "0123456789") != "" {
				return nil, badRequest
			}
			n, e := strconv.ParseUint(value, 10, 64)
			if e != nil {
				return nil, badRequest
			}
			req.ContentLength = int64(n)
		case "host":
			if h.Values(name) == nil {
				req.Host = value
			}
		}
		if h.Values(name) == nil || strings.EqualFold(name, "set-cookie") {
			h.Add(name, value)
		} else {
			sep := ", "
			if strings.EqualFold(name, "cookie") {
				sep = "; "
			}
			h.Set(name, h.Get(name)+sep+value)
		}
	}
	if te := req.Header.Values("Transfer-Encoding"); te != nil {
		tokens := strings.Split(strings.ToLower(te[0]), ",")
		if req.Header.Values("Content-Length") != nil || strings.TrimSpace(tokens[len(tokens)-1]) != "chunked" {
			return nil, badRequest
		}
		req.TransferEncoding = []string{"chunked"}
		req.ContentLength = -1
	}
	req.Close = version != "HTTP/1.1" && !httpguts.HeaderValuesContainsToken(req.Header.Values("Connection"), "keep-alive") || httpguts.HeaderValuesContainsToken(req.Header.Values("Connection"), "close")
	return req, nil
}

var (
	fastHost   = regexp.MustCompile(`^[a-z0-9._-]+(?::(?:[1-5]\d{3,4}|[6-9]\d{3}))?$`)
	fastTarget = regexp.MustCompile(`^/[!#$&-;=?-\[\]_a-z~]*$`)
	dotSegment = regexp.MustCompile(`/\.\.?(?:[/?#]|$)`)
	hostPort   = regexp.MustCompile(`:\d+$`)
)

type requestURLKey struct{}

func requestURL(host, target string) (string, error) {
	absolute := strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://")
	raw := target
	if !absolute {
		if host == "" {
			return "", errors.New("Missing host header")
		}
		raw = "http://" + host + target
		if fastHost.MatchString(host) {
			if target == "" {
				return raw + "/", nil
			}
			if target[0] != '/' {
				return "", errors.New("Invalid URL")
			}
			if fastTarget.MatchString(target) && !dotSegment.MatchString(target) {
				return raw, nil
			}
		}
	}
	path, _, _ := strings.Cut(target, "?")
	if strings.Contains(path, "\\") {
		return "", errors.New("Backslash in request path")
	}
	u, err := weburl.Parse(raw)
	if err != nil {
		if absolute {
			return "", errors.New("Invalid absolute URL")
		}
		return "", errors.New("Invalid URL")
	}
	if !absolute && !fastHost.MatchString(host) && len(u.Hostname()) != len(host) && u.Hostname() != strings.ToLower(hostPort.ReplaceAllString(host, "")) {
		return "", errors.New("Invalid host header")
	}
	return u.String(), nil
}

func parseIncomingURL(href string) *url.URL {
	u, err := url.Parse(href)
	if err == nil {
		return u
	}
	// A malformed percent escape is still a valid WHATWG path.
	scheme, rest, _ := strings.Cut(href, "://")
	host, rest, _ := strings.Cut(rest, "/")
	rest, fragment, _ := strings.Cut(rest, "#")
	path, query, _ := strings.Cut(rest, "?")
	return &url.URL{Scheme: scheme, Host: host, Path: "/" + path, RawPath: "/" + path, RawQuery: query, Fragment: fragment}
}

type incomingBody struct {
	incomingReader
	conn        net.Conn
	mu          sync.Mutex
	closed      atomic.Bool
	closeOnce   sync.Once
	used        bool
	interrupted bool
	cancel      context.CancelCauseFunc
}

type incomingReader struct {
	src      *bufio.Reader
	chunked  io.Reader
	left     uint64
	err      error
	complete bool
	done     func()
}

func (b *incomingReader) finished() {
	if b.complete {
		return
	}
	b.complete = true
	b.done()
}

func (b *incomingBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed.Load() {
		return 0, http.ErrBodyReadAfterClose
	}
	n, err := b.incomingReader.Read(p)
	if b.err != nil && b.closed.Load() {
		b.interrupted = true
	} else if b.err != nil {
		b.cancel(httpx.StringReason("Error: aborted"))
	}
	return n, err
}

func (b *incomingReader) Read(p []byte) (int, error) {
	if b.complete {
		return 0, io.EOF
	}
	if b.err != nil {
		return 0, b.err
	}
	var n int
	var err error
	if b.chunked == nil {
		n, err = b.src.Read(p[:min(uint64(len(p)), b.left)])
		b.left -= uint64(n)
		if b.left == 0 {
			b.finished()
			return n, nil
		}
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
	} else {
		n, err = b.chunked.Read(p)
		if err == io.EOF {
			for {
				line, e := readLine(b.src)
				if e != nil {
					err = io.ErrUnexpectedEOF
					break
				}
				if line == "" {
					b.finished()
					return n, io.EOF
				}
				if !strings.Contains(line, ":") {
					err = badRequest
					break
				}
			}
		}
	}
	if err != nil {
		b.err = err
	}
	return n, err
}

func (b *incomingBody) Close() error {
	b.closeOnce.Do(func() {
		b.closed.Store(true)
		// Return exclusive access to the server before it inspects or drains the body.
		if !b.mu.TryLock() {
			b.conn.SetReadDeadline(time.Now())
			b.mu.Lock()
		}
		b.mu.Unlock()
	})
	return nil
}
func (b *incomingBody) text() (string, error) {
	if b.used {
		return "", jsonx.TypeErrorf("Body is unusable")
	}
	b.used = true
	data, err := io.ReadAll(b)
	if err != nil {
		return "", err
	}
	text, _ := unicode.UTF8.NewDecoder().Bytes(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	return string(text), nil
}

func (s *HTTPServer) serveRequest(conn net.Conn, r *bufio.Reader) bool {
	start := time.Now()
	conn.SetReadDeadline(s.requestDeadline(start, s.HeadersTimeout))
	req, err := readRequestHead(r)
	if err != nil {
		if err != io.EOF {
			parserError(conn, parserStatus(err))
		}
		return false
	}
	if !s.activate(conn) {
		return false
	}
	defer s.deactivate(conn)
	if req.Method == "CONNECT" {
		return false
	}
	conn.SetReadDeadline(s.requestDeadline(start, s.RequestTimeout))
	upgrade := shouldUpgradeNodeHTTPRequest(req)
	host := req.Host
	if host == "" {
		host = s.hostname
		if upgrade {
			host = "localhost"
		}
	}
	href, urlErr := requestURL(host, req.RequestURI)
	ctx, cancel := context.WithCancelCause(context.WithValue(context.Background(), requestURLKey{}, href))
	defer cancel(nil)
	req = req.WithContext(ctx)
	req.URL = parseIncomingURL(href)
	if peer := conn.RemoteAddr(); peer != nil {
		req.RemoteAddr = peer.String()
	}
	w := newNodeResponse(conn, req, s)
	if !upgrade && req.Proto == "HTTP/1.1" && req.Header.Values("Host") == nil {
		w.objectHeaders([]httpx.HeaderLine{{Name: "Connection", Value: "close"}})
		w.WriteHeader(400)
		w.finish()
		return false
	}
	var watch chan struct{}
	var malformed bool
	body := &incomingBody{conn: conn, cancel: cancel, incomingReader: incomingReader{src: r, left: uint64(req.ContentLength)}}
	body.done = func() {
		conn.SetReadDeadline(time.Time{})
		if r.Buffered() > 0 {
			if !upgrade {
				data, _ := r.Peek(r.Buffered())
				data = bytes.TrimLeft(data, "\r\n")
				method, _, ok := bytes.Cut(data, []byte(" "))
				malformed = req.Close || ok && !validMethod(string(method)) || !ok && bytes.Contains(data, []byte("\r\n"))
			}
			return
		}
		watch = make(chan struct{})
		go func(method string) {
			defer close(watch)
			if _, err := r.Peek(1); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
				cancel(hosts.HTTPDisconnectReason(method))
			}
		}(req.Method)
	}
	stopWatch := func() {
		if watch != nil {
			conn.SetReadDeadline(time.Now())
			<-watch
			conn.SetReadDeadline(time.Time{})
			watch = nil
		}
	}
	defer stopWatch()
	if len(req.TransferEncoding) > 0 {
		body.chunked = httputil.NewChunkedReader(r)
	} else if body.left == 0 {
		body.finished()
	}
	if req.Method != "GET" && req.Method != "HEAD" {
		req.Body = body
	}
	if expect := req.Header.Get("Expect"); expect != "" && req.Proto == "HTTP/1.1" {
		if strings.EqualFold(expect, "100-continue") {
			io.WriteString(conn, "HTTP/1.1 100 Continue\r\n\r\n")
		} else {
			w.WriteHeader(417)
		}
	}
	if upgrade && !body.complete {
		if _, err := io.Copy(io.Discard, body); err != nil {
			parserError(conn, parserStatus(err))
			return false
		}
	}
	if urlErr != nil {
		w.WriteHeader(400)
	} else if w.status == 0 {
		err = callFetch(s.fetch, w, req)
	}
	body.Close()
	if body.interrupted {
		w.close = true
	} else if body.err != nil || malformed {
		if !w.sent {
			parserError(conn, parserStatus(body.err))
		}
		return false
	}
	if ctx.Err() != nil && w.status == 0 && !w.hasBody {
		return false
	}
	if upgrade {
		stopWatch()
		s.serveUpgrade(w, r, err)
		return false
	}
	if err != nil {
		if errors.Is(err, http.ErrAbortHandler) {
			return false
		}
		if w.sent {
			s.log("error: Error: " + err.Error())
			return false
		}
		w = newNodeResponse(conn, req, s)
		status := 500
		if named, ok := err.(interface{ ErrorName() string }); ok && named.ErrorName() == "TimeoutError" {
			status = 504
		}
		w.WriteHeader(status)
	}
	if err = w.finish(); err != nil {
		if !w.sent {
			s.log("error: Error: " + err.Error())
			msg := "Error: " + err.Error()
			fmt.Fprintf(conn, "HTTP/1.1 500 Internal Server Error\r\nContent-Type: text/plain\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(msg), msg)
		}
		return false
	}
	if w.close || body.interrupted {
		return false
	}
	if !body.complete {
		conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, e := io.Copy(io.Discard, io.LimitReader(&body.incomingReader, 64<<20+1))
		if e != nil || n > 64<<20 {
			return false
		}
	}
	return true
}

func callFetch(fetch gwruntime.Handler, w http.ResponseWriter, r *http.Request) (err error) {
	defer func() {
		if v := recover(); v != nil {
			var ok bool
			err, ok = v.(error)
			if !ok {
				err = fmt.Errorf("%v", v)
			}
		}
	}()
	return fetch(w, r)
}
