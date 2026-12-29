package httpx

import (
	"bytes"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// This file parses the HTTP/1.1 responses of [Client.Fetch]. The rules are those
// of the parser in Node.js, which differ from the ones of [ParseResponse] in
// both directions.

// maxFetchHeadBytes limits the names and values of a head or trailer section.
const maxFetchHeadBytes = 16384

func parserError(reason string) error {
	return &SystemError{Name: "HTTPParserError", Message: "Response does not match the HTTP/1.1 protocol (" + reason + ")"}
}

func headersOverflow() error {
	return &SystemError{Name: "HeadersOverflowError", Code: "UND_ERR_HEADERS_OVERFLOW", Message: "Headers Overflow Error"}
}

func otherSideClosed() error {
	return &SystemError{Name: "SocketError", Code: "UND_ERR_SOCKET", Message: "other side closed"}
}

// fetchHead is the head of a response.
type fetchHead struct {
	status    int
	reason    string
	lines     []HeaderLine
	keepAlive bool
}

func (h *fetchHead) values(name string) []string { return lineValues(h.lines, name) }

// Fetch buffers only the lines framing a response. Large payloads go
// directly to the caller through buffered.Read. Reclaim consumed lines
// before growing so a split chunk size can reuse the same storage.
func (b *buffered) moreFetchLine() error {
	const initial = 4 << 10
	if len(b.buf) == 0 && cap(b.storage) > initial {
		b.storage = nil
	}
	if len(b.buf) == cap(b.storage) {
		b.storage = make([]byte, 0, max(initial, 2*len(b.buf)))
	}
	b.buf = append(b.storage, b.buf...)
	return b.fill()
}

// lineReader reads the lines of a head or trailer section.
type lineReader struct {
	src  *buffered
	size int // of the names and values so far
}

// line consumes a line, which is valid until the next read. onlyCRLF is the
// error for a line that ends in a mere line feed.
func (r *lineReader) line(onlyCRLF string, limit int) ([]byte, error) {
	searched := 0
	for {
		if i := bytes.IndexByte(r.src.buf[searched:], '\n'); i >= 0 {
			end := searched + i
			if end == 0 || r.src.buf[end-1] != '\r' {
				return nil, parserError(onlyCRLF)
			}
			line := r.src.buf[:end-1]
			r.src.discard(end + 1)
			return line, nil
		}
		if searched = len(r.src.buf); searched > limit {
			return nil, headersOverflow()
		}
		if err := r.src.moreFetchLine(); isEOF(err) {
			return nil, otherSideClosed()
		} else if err != nil {
			return nil, ioError("read", err)
		}
	}
}

// field reads the next field, or returns done at the end of the section.
func (r *lineReader) field() (field HeaderLine, done bool, err error) {
	line, err := r.line("Missing expected CR after header value", 2*maxFetchHeadBytes)
	if err != nil || len(line) == 0 {
		return HeaderLine{}, true, err
	}
	if line[0] == ' ' || line[0] == '\t' {
		return HeaderLine{}, true, parserError("Unexpected whitespace after header value")
	}
	name, value, found := strings.Cut(string(line), ":")
	if !found || !isToken(name) {
		return HeaderLine{}, true, parserError("Invalid header token")
	}
	value = strings.TrimLeft(value, " \t")
	if strings.Trim(value, " \t") == "" {
		value = ""
	}
	if _, found := forbiddenFieldByte(value); found {
		return HeaderLine{}, true, parserError("Invalid header value char")
	}
	if r.size += len(name) + len(value); r.size >= maxFetchHeadBytes {
		return HeaderLine{}, true, headersOverflow()
	}
	return HeaderLine{name, decodeLatin1(value)}, false, nil
}

var fetchStatusLine = regexp.MustCompile(`^(?:HTTP/(0\.9|1\.0|1\.1|2\.0)|RTSP/[0-9]\.[0-9]|ICE/[0-9]\.[0-9]) ([0-9]{3})(?: ([^\r]*))?$`)

// readFetchHead returns the head of the final response.
func readFetchHead(src *buffered) (*fetchHead, error) {
	for {
		head, err := readAnyFetchHead(src)
		switch {
		case err != nil:
			return nil, err
		case head.status < 100:
			return nil, parserError("Invalid status code")
		case head.status == 100:
			return nil, &SystemError{Name: "SocketError", Code: "UND_ERR_SOCKET", Message: "bad response"}
		case head.status == 101:
			return nil, &SystemError{Name: "SocketError", Code: "UND_ERR_SOCKET", Message: "bad upgrade"}
		case head.status >= 200:
			return head, nil
		}
	}
}

func readAnyFetchHead(src *buffered) (*fetchHead, error) {
	for { // empty lines may precede the status line
		if len(src.buf) > 0 && src.buf[0] != '\r' && src.buf[0] != '\n' {
			break
		}
		if len(src.buf) > 0 {
			src.discard(1)
		} else if err := src.moreFetchLine(); isEOF(err) {
			return nil, otherSideClosed()
		} else if err != nil {
			return nil, ioError("read", err)
		}
	}
	reader := &lineReader{src: src}
	line, err := reader.line("Missing expected CR after response line", 2*maxFetchHeadBytes)
	if err != nil {
		return nil, err
	}
	// Matching works on characters, so every byte is turned into one.
	match := fetchStatusLine.FindStringSubmatch(decodeLatin1(string(line)))
	if match == nil {
		return nil, parserError("Expected HTTP/, RTSP/ or ICE/")
	}
	reason, _ := toByteString(match[3])
	head := &fetchHead{reason: decodeUTF8Lossy([]byte(reason))}
	head.status, _ = strconv.Atoi(match[2])
	for {
		field, done, err := reader.field()
		if err != nil {
			return nil, err
		}
		if done {
			break
		}
		head.lines = append(head.lines, field)
	}
	connection := listTokens(head.values("connection"))
	if match[1] == "1.1" {
		head.keepAlive = !slices.Contains(connection, "close")
	} else {
		head.keepAlive = slices.Contains(connection, "keep-alive")
	}
	return head, nil
}

// body returns what follows the head in src. lasts reports that the body ends
// with the connection.
func (h *fetchHead) body(src *buffered) (body io.Reader, lasts bool, err error) {
	encodings, lengths := h.values("transfer-encoding"), h.values("content-length")
	encoding := strings.Join(encodings, "")
	if len(lengths) > 0 {
		if encoding != "" {
			return nil, false, parserError("Content-Length can't be present with Transfer-Encoding")
		}
		length, err := strconv.ParseUint(lengths[0], 10, 64)
		if err != nil || len(lengths) > 1 || strings.Trim(lengths[0], "0123456789") != "" {
			return nil, false, &SystemError{
				Name: "ResponseContentLengthMismatchError", Code: "UND_ERR_RES_CONTENT_LENGTH_MISMATCH",
				Message: "Response body length does not match content-length header",
			}
		}
		return &fetchLengthReader{src, uint64(min(length, math.MaxInt64))}, false, nil
	}
	if encoding != "" {
		// Only the last coding counts, and empty lines do not.
		all := strings.Split(strings.Join(nonEmpty(encodings), ","), ",")
		if strings.EqualFold(trimOWS(all[len(all)-1]), "chunked") {
			return &fetchChunkedReader{src: src}, false, nil
		}
	}
	return ioReader{src}, true, nil
}

func nonEmpty(values []string) []string {
	var kept []string
	for _, value := range values {
		if value != "" {
			kept = append(kept, value)
		}
	}
	return kept
}

// ioReader words the errors of a connection.
type ioReader struct{ r io.Reader }

func (r ioReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if err != nil && err != io.EOF {
		err = ioError("read", err)
	}
	return n, err
}

type fetchLengthReader struct {
	src       *buffered
	remaining uint64
}

func (r *fetchLengthReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		return 0, io.EOF
	}
	n, err := readPart(r.src, p, r.remaining)
	if r.remaining -= uint64(n); r.remaining == 0 {
		err = io.EOF
	}
	return n, err
}

// readPart reads at most limit bytes, of which the end of src must not cut off
// any.
func readPart(src *buffered, p []byte, limit uint64) (int, error) {
	if uint64(len(p)) > limit {
		p = p[:limit]
	}
	n, err := src.Read(p)
	if isEOF(err) {
		err = otherSideClosed()
	} else if err != nil {
		err = ioError("read", err)
	}
	return n, err
}

const tokenClass = "[!#$%&'*+\\-.^_`|~0-9A-Za-z]"

// chunkSizeLine is a size with extensions, whose names may be empty before "=".
var chunkSizeLine = regexp.MustCompile(`^0*([0-9A-Fa-f]{0,16})(?:;(?:` + tokenClass + `+|` + tokenClass + `*=(?:` + tokenClass +
	`*|"(?:[\t \x21\x23-\x5B\x5D-\x7E\x{80}-\x{FF}]|\\[\t \x21-\x7E\x{80}-\x{FF}])*")))*$`)

// fetchChunkedReader decodes the chunked transfer coding.
type fetchChunkedReader struct {
	src       *buffered
	remaining uint64
	started   bool
	err       error
}

func (r *fetchChunkedReader) Read(p []byte) (int, error) {
	if r.err != nil || len(p) == 0 {
		return 0, r.err
	}
	n := 0
	for n == 0 && r.err == nil {
		if r.remaining == 0 {
			r.err = r.nextChunk()
			continue
		}
		n, r.err = readPart(r.src, p, r.remaining)
		r.remaining -= uint64(n)
	}
	return n, r.err
}

// nextChunk reads up to the data of the next chunk, or returns io.EOF after the
// trailer section.
func (r *fetchChunkedReader) nextChunk() error {
	lines := &lineReader{src: r.src}
	if r.started {
		if line, err := lines.line("Expected CR after chunk data", 2); err != nil {
			return err
		} else if len(line) > 0 {
			return parserError("Expected CR after chunk data")
		}
	}
	r.started = true
	line, err := lines.line("Expected CR after chunk size", math.MaxInt)
	if err != nil {
		return err
	}
	if len(line) <= 16 {
		if size, err := strconv.ParseUint(string(line), 16, 64); err == nil && size != 0 {
			r.remaining = size
			return nil
		}
	}
	match := chunkSizeLine.FindStringSubmatch(decodeLatin1(string(line)))
	if match == nil || len(line) == 0 || line[0] == ';' {
		return parserError("Invalid character in chunk size")
	}
	if match[1] != "" {
		r.remaining, _ = strconv.ParseUint(match[1], 16, 64) // at most 16 digits
		return nil
	}
	for {
		if _, done, err := lines.field(); err != nil {
			return err
		} else if done {
			return io.EOF
		}
	}
}
