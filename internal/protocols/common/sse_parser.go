package common

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// sseParser is an incremental event stream parser. Besides standard SSE it
// accepts bare JSON: a line starting with "{" turns the rest of its block into
// raw data, which is how some upstreams report an error in mid-stream.
//
// It works on bytes because line terminators never occur inside a UTF-8
// sequence, so text can be decoded a whole line at a time.
type sseParser struct {
	line    []byte // the unterminated last line
	started bool
	afterCR bool // a directly following LF belongs to the same terminator

	data  []string
	event string
	bare  bool
}

// feed parses chunk and passes on every frame it completes, until emit returns
// false. It does not retain chunk.
func (p *sseParser) feed(chunk []byte, emit func(SSEFrame) bool) bool {
	for len(chunk) > 0 {
		if p.afterCR {
			p.afterCR = false
			if chunk[0] == '\n' {
				chunk = chunk[1:]
				continue
			}
		}
		end := bytes.IndexAny(chunk, "\r\n")
		if end < 0 {
			p.line = append(p.line, chunk...)
			return true
		}
		line := chunk[:end]
		if len(p.line) > 0 {
			line = append(p.line, line...)
			p.line = line[:0]
		}
		p.afterCR = chunk[end] == '\r'
		chunk = chunk[end+1:]
		if frame, ok := p.acceptLine(line); ok && !emit(frame) {
			return false
		}
	}
	return true
}

// finish completes a last block that lacks its terminating blank line.
func (p *sseParser) finish(emit func(SSEFrame) bool) { p.feed([]byte("\n\n"), emit) }

func (p *sseParser) acceptLine(raw []byte) (SSEFrame, bool) {
	if !p.started {
		p.started = true
		raw = trimByteOrderMarks(raw)
	}
	if len(raw) == 0 {
		return p.dispatch()
	}
	line := decodeUTF8(raw)
	if p.bare || line[0] == '{' {
		p.bare = true
		p.data = append(p.data, line)
		return SSEFrame{}, false
	}
	// A comment has an empty field name and is ignored like unknown fields.
	field, value, _ := strings.Cut(line, ":")
	value = strings.TrimPrefix(value, " ")
	switch field {
	case "data":
		p.data = append(p.data, value)
	case "event":
		p.event = value
	}
	return SSEFrame{}, false
}

func (p *sseParser) dispatch() (SSEFrame, bool) {
	data, event, bare := p.data, p.event, p.bare
	p.data, p.event, p.bare = nil, "", false
	if len(data) == 0 {
		return SSEFrame{}, false
	}
	text := strings.Join(data, "\n")
	switch {
	case bare:
		return NewSSERawFrame(text), true
	case event != "":
		return NewNamedSSEFrame(text, event), true
	}
	return NewSSEFrame(text), true
}

// trimByteOrderMarks removes the mark a text decoder strips from the start of a
// stream and then the one the SSE grammar strips, which may also be the mark's
// bytes misread as Latin-1.
func trimByteOrderMarks(line []byte) []byte {
	const mark = "\uFEFF"
	line = bytes.TrimPrefix(line, []byte(mark))
	if rest, ok := bytes.CutPrefix(line, []byte(mark)); ok {
		return rest
	}
	return bytes.TrimPrefix(line, []byte("\u00EF\u00BB\u00BF"))
}

// decodeUTF8 replaces each maximal invalid subpart with one U+FFFD, as the
// WHATWG decoder does. The standard library replaces single bytes or whole runs.
func decodeUTF8(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var out strings.Builder
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 {
			size = invalidSubpartLen(data)
		}
		out.WriteRune(r)
		data = data[size:]
	}
	return out.String()
}

// invalidSubpartLen returns how many bytes at the start of data, which does not
// start with a valid sequence, are the beginning of one.
func invalidSubpartLen(data []byte) int {
	low, high, length := byte(0x80), byte(0xBF), 1
	switch lead := data[0]; {
	case lead >= 0xE0 && lead <= 0xEF:
		length = 3
		if lead == 0xE0 {
			low = 0xA0
		} else if lead == 0xED {
			high = 0x9F
		}
	case lead >= 0xF0 && lead <= 0xF4:
		length = 4
		if lead == 0xF0 {
			low = 0x90
		} else if lead == 0xF4 {
			high = 0x8F
		}
	}
	n := 1
	for n < min(length, len(data)) && data[n] >= low && data[n] <= high {
		low, high = 0x80, 0xBF
		n++
	}
	return n
}
