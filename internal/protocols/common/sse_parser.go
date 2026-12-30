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
	line    bytes.Buffer // the unterminated last line
	started bool
	afterCR bool // a directly following LF belongs to the same terminator

	data    strings.Builder
	hasData bool
	event   string
	bare    bool
}

// feed parses chunk and passes on every frame it completes, until emit returns
// false. It does not retain chunk.
func (p *sseParser) feed(chunk []byte, emit func(SSEFrame) bool) bool {
	hasCR := bytes.IndexByte(chunk, '\r') >= 0
	for len(chunk) > 0 {
		if p.afterCR {
			p.afterCR = false
			if chunk[0] == '\n' {
				chunk = chunk[1:]
				continue
			}
		}
		var end int
		if hasCR {
			end = bytes.IndexAny(chunk, "\r\n")
		} else {
			end = bytes.IndexByte(chunk, '\n')
		}
		if end < 0 {
			p.line.Write(chunk)
			return true
		}
		line := chunk[:end]
		if p.line.Len() > 0 {
			p.line.Write(line)
			line = p.line.Bytes()
			p.line.Reset()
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
	if p.bare || raw[0] == '{' {
		p.bare = true
		p.addData(raw)
	} else {
		field, value, _ := bytes.Cut(raw, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "data":
			p.addData(value)
		case "event":
			var name strings.Builder
			writeUTF8(&name, value)
			p.event = name.String()
		}
	}
	return SSEFrame{}, false
}

func (p *sseParser) addData(value []byte) {
	if p.hasData {
		p.data.WriteByte('\n')
	}
	p.hasData = true
	writeUTF8(&p.data, value)
}

func (p *sseParser) dispatch() (SSEFrame, bool) {
	event := p.event
	p.event = ""
	if !p.hasData {
		return SSEFrame{}, false
	}
	text, bare := p.data.String(), p.bare
	// Reuse scratch across consecutive large events, but release it when
	// the stream returns to events that fit in a single read.
	if p.line.Cap() > len(sseReadBuffer{}) && len(text) <= len(sseReadBuffer{}) {
		p.line = bytes.Buffer{}
	}
	p.data.Reset()
	p.hasData, p.bare = false, false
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

// writeUTF8 replaces each maximal invalid subpart with one U+FFFD, as the
// WHATWG decoder does. The standard library replaces single bytes or whole runs.
func writeUTF8(out *strings.Builder, data []byte) {
	if utf8.Valid(data) {
		out.Write(data)
		return
	}
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 {
			size = invalidSubpartLen(data)
		}
		out.WriteRune(r)
		data = data[size:]
	}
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
