package httpx

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const crlf = "\r\n"

// isToken reports whether s is an RFC 9110 token.
func isToken(s string) bool {
	for i := range len(s) {
		c := s[i]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' ||
			strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0) {
			return false
		}
	}
	return s != ""
}

// ParseStatusLine parses an HTTP/1.0 or HTTP/1.1 status line. The space before
// an empty reason is mandatory. Trailing white space stays in reason.
func ParseStatusLine(line string) (status int, reason string, ok bool) {
	const prefixLen = len("HTTP/1.1 200 ")
	if len(line) < prefixLen || line[8] != ' ' || line[12] != ' ' {
		return 0, "", false
	}
	if version := line[:8]; version != "HTTP/1.1" && version != "HTTP/1.0" {
		return 0, "", false
	}
	for _, digit := range []byte(line[9:12]) {
		if digit < '0' || digit > '9' {
			return 0, "", false
		}
		status = status*10 + int(digit-'0')
	}
	reason = line[prefixLen:]
	if first, _ := utf8.DecodeRuneInString(reason); reason != "" && jsonx.IsSpace(first) ||
		strings.ContainsAny(reason, "\r\n\u2028\u2029") {
		return 0, "", false
	}
	return status, reason, true
}

// forbiddenFieldByte finds the first control byte that a field value must not
// contain.
func forbiddenFieldByte(value string) (c byte, found bool) {
	for i := range len(value) {
		if c := value[i]; c < ' ' && c != '\t' || c == 0x7F {
			return c, true
		}
	}
	return 0, false
}

// forbiddenTargetByte finds the first byte that a request target must not
// contain.
func forbiddenTargetByte(target string) (c byte, found bool) {
	for i := range len(target) {
		if c := target[i]; c <= ' ' || c == 0x7F {
			return c, true
		}
	}
	return 0, false
}

// trimOWS removes optional white space around a field value.
func trimOWS(value string) string { return strings.Trim(value, " \t") }

// decodeASCIIHead returns head as text, rejecting bytes outside ASCII. context
// names the section in the error.
func decodeASCIIHead(head []byte, context string) (string, error) {
	for i, c := range head {
		if c >= 0x80 {
			return "", &ProtocolError{
				fmt.Sprintf("non-ASCII byte 0x%x at offset %d in %s", c, i, context), CodeBadHeaders, "RFC 9112 §5", nil,
			}
		}
	}
	return string(head), nil
}

// decodeLatin1 interprets every byte as the character of the same number.
func decodeLatin1(raw string) string {
	if !strings.ContainsFunc(raw, func(r rune) bool { return r >= utf8.RuneSelf }) {
		return raw
	}
	text := make([]rune, len(raw))
	for i := range len(raw) {
		text[i] = rune(raw[i])
	}
	return string(text)
}

// headSection describes how to report problems with a message head.
type headSection struct {
	context  string
	maxBytes int
	eof      string // format with the number of bytes received
	overflow string // format with maxBytes
}

// read consumes a message head and returns its lines.
func (s headSection) read(src *buffered) ([]string, error) {
	searched := 0
	i := bytes.Index(src.buf[searched:], []byte(crlf+crlf))
	for i < 0 {
		searched = max(0, len(src.buf)-3)
		if err := src.moreWithRoom(s.maxBytes + readBufferBytes); isEOF(err) {
			return nil, &ProtocolError{Message: fmt.Sprintf(s.eof, len(src.buf)), Code: CodeEOF}
		} else if err != nil {
			return nil, err
		}
		i = bytes.Index(src.buf[searched:], []byte(crlf+crlf))
		if i < 0 && len(src.buf) > s.maxBytes {
			return nil, &ProtocolError{Message: fmt.Sprintf(s.overflow, s.maxBytes), Code: CodeHeaderBufferOverflow}
		}
	}
	raw := src.buf[:searched+i]
	head, err := decodeASCIIHead(raw, s.context)
	if err != nil {
		return nil, err
	}
	src.discard(searched + i + 4)
	return strings.Split(head, crlf), nil
}

// parseContentLength accepts a decimal number exactly as JavaScript prints it,
// which excludes integers that a double cannot represent. Lengths beyond int64
// are clamped: no message can reach them.
func parseContentLength(text string) (n int64, ok bool) {
	if strings.Trim(text, "0123456789") != "" {
		return 0, false
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || value >= 1e21 || strconv.FormatFloat(value, 'f', -1, 64) != text {
		return 0, false
	}
	if value >= 1<<63 {
		return 1<<63 - 1, true
	}
	return int64(value), true
}
