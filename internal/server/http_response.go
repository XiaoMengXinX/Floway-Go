package server

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"golang.org/x/net/http/httpguts"
)

const defaultResponseType = "text/plain; charset=UTF-8"

type nodeResponse struct {
	conn                                    net.Conn
	req                                     *http.Request
	server                                  *HTTPServer
	header                                  http.Header
	object                                  []httpx.HeaderLine
	pairs                                   bool
	status                                  int
	sent, chunked, close, suppress, hasBody bool
	buf                                     bytes.Buffer
	chunk                                   *chunkWriter
	err                                     error
	upgrade                                 *gwruntime.WebSocketHandlers
}

func newNodeResponse(conn net.Conn, r *http.Request, s *HTTPServer) *nodeResponse {
	return &nodeResponse{conn: conn, req: r, server: s, header: make(http.Header), close: r.Close}
}

func (w *nodeResponse) Header() http.Header { return w.header }
func (w *nodeResponse) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *nodeResponse) objectHeaders(lines []httpx.HeaderLine) {
	w.object = lines
	for _, line := range lines {
		w.header.Add(line.Name, line.Value)
	}
}

func (w *nodeResponse) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	w.WriteHeader(200)
	w.hasBody = true
	if shouldUpgradeNodeHTTPRequest(w.req) {
		return len(p), nil
	}
	if !w.sent {
		return w.buf.Write(p)
	}
	if w.err = w.writeChunk(p); w.err != nil {
		return 0, w.err
	}
	return len(p), nil
}

func (w *nodeResponse) ReadFrom(src io.Reader) (int64, error) {
	w.Flush()
	return io.Copy(struct{ io.Writer }{w}, src)
}

func (w *nodeResponse) Flush() {
	if w.sent || w.err != nil || shouldUpgradeNodeHTTPRequest(w.req) {
		return
	}
	w.hasBody = true
	w.err = w.sendHead(true)
}

func (w *nodeResponse) finish() error {
	if !w.sent && w.err == nil {
		w.err = w.sendHead(false)
	}
	if w.err == nil && w.chunked && !w.suppress {
		_, w.err = io.WriteString(w.conn, "0\r\n\r\n")
	}
	return w.err
}

func (w *nodeResponse) writeChunk(p []byte) error {
	if w.suppress || len(p) == 0 {
		return nil
	}
	if !w.chunked {
		_, err := w.conn.Write(p)
		return err
	}
	if w.chunk == nil {
		w.chunk = new(chunkWriter)
	}
	return w.chunk.write(w.conn, p)
}

// TCP can send a whole HTTP chunk with writev. Keep only the framing
// between events, since a caller may reuse its payload after Write.
type chunkWriter struct {
	header [16 + 2]byte
	parts  [3][]byte
	vec    net.Buffers
}

func (c *chunkWriter) write(conn net.Conn, p []byte) error {
	size := strconv.AppendUint(c.header[:0], uint64(len(p)), 16)
	header := append(size, '\r', '\n')
	c.parts = [3][]byte{header, p, header[len(size):]}
	c.vec = c.parts[:]
	_, err := c.vec.WriteTo(conn)
	c.parts[1] = nil
	return err
}

func nodeStatus(status int) string {
	switch status {
	case 418:
		return "I'm a Teapot"
	case 413:
		return "Payload Too Large"
	case 414:
		return "URI Too Long"
	case 416:
		return "Range Not Satisfiable"
	case 422:
		return "Unprocessable Entity"
	}
	if t := http.StatusText(status); t != "" {
		return t
	}
	return "unknown"
}

func headerLines(h http.Header) []httpx.HeaderLine {
	headers := new(httpx.Headers)
	for k, values := range h {
		for _, v := range values {
			headers.Append(k, v)
		}
	}
	var lines, cookies []httpx.HeaderLine
	for _, line := range headers.Lines() {
		if line.Name == "set-cookie" {
			cookies = append(cookies, line)
		} else {
			lines = append(lines, line)
		}
	}
	return append(lines, cookies...)
}

func (w *nodeResponse) sendHead(stream bool) error {
	w.WriteHeader(200)
	modern := w.req.Proto == "HTTP/1.1"
	w.suppress = w.req.Method == "HEAD" || w.status == 204 || w.status == 304 || w.status < 200
	h := w.header
	var head strings.Builder
	fmt.Fprintf(&head, "HTTP/1.1 %d %s\r\n", w.status, nodeStatus(w.status))
	field := func(k, v string) { fmt.Fprintf(&head, "%s: %s\r\n", k, v) }
	lines := w.object
	if lines == nil {
		lines = headerLines(h)
	}
	for _, line := range lines {
		if !httpguts.ValidHeaderFieldName(line.Name) || !httpguts.ValidHeaderFieldValue(line.Value) {
			return fmt.Errorf("Invalid character in header content [%q]", line.Name)
		}
		field(line.Name, line.Value)
	}
	if w.hasBody && h.Values("Content-Type") == nil {
		if w.pairs {
			field("content-type", defaultResponseType)
		} else if w.object == nil && len(h) == 0 {
			field("Content-Type", defaultResponseType)
		}
	}
	hasLength := h.Values("Content-Length") != nil
	hasTE := h.Values("Transfer-Encoding") != nil
	known := w.hasBody && !stream
	if known && !hasLength {
		n := strconv.Itoa(w.buf.Len())
		switch {
		case w.pairs:
			field("Content-Length", n)
			hasLength = true
		case w.object == nil && h.Values("Content-Type") != nil && !hasTE:
			field("content-length", n)
			hasLength = true
		case w.suppress || !modern || hasTE || h.Values("Trailer") != nil:
			field("Content-Length", n)
			hasLength = true
		}
	}
	if h.Values("Date") == nil {
		field("Date", time.Now().UTC().Format(http.TimeFormat))
	}
	if !modern && !known && !hasLength && !w.suppress {
		w.close = true
	}
	if h.Values("Connection") != nil {
		w.close = httpguts.HeaderValuesContainsToken(h.Values("Connection"), "close")
	} else if w.close {
		field("Connection", "close")
	} else {
		field("Connection", "keep-alive")
		if h.Values("Keep-Alive") == nil {
			field("Keep-Alive", fmt.Sprintf("timeout=%d", w.server.KeepAliveTimeout/time.Second))
		}
	}
	w.chunked = httpguts.HeaderValuesContainsToken(h.Values("Transfer-Encoding"), "chunked")
	if !hasLength && !hasTE && !w.suppress {
		if known {
			field("Content-Length", strconv.Itoa(w.buf.Len()))
		} else if modern {
			field("Transfer-Encoding", "chunked")
			w.chunked = true
		}
	}
	head.WriteString("\r\n")
	w.sent = true
	if _, err := io.WriteString(w.conn, head.String()); err != nil {
		return err
	}
	err := w.writeChunk(w.buf.Bytes())
	w.buf = bytes.Buffer{}
	return err
}
