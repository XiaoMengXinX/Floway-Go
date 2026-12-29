package jsonx

import (
	"encoding/binary"
	"math/bits"
	"strings"
)

// Parse is JSON.parse, except that numbers a double cannot print back keep
// their token. V8 recursively revives documents containing raw tokens.
func Parse(text string) (Value, error) {
	p := parser{text: text}
	return p.document()
}

// ParseDetached lets a retained value outlive its source without holding
// the entire message through a key, string or raw number.
func ParseDetached(text string) (Value, error) {
	p := parser{text: text, detach: true}
	return p.document()
}

type parser struct {
	detach bool
	text   string
	pos    int
}

// openContainer is an array or object whose end has not been read. Its elements
// so far are the tail of the parser's items or members, starting at base.
type openContainer struct {
	isObject bool
	base     int
	key      string // object only: name of the member being read
}

func (p *parser) document() (Value, error) {
	var frames [8]openContainer
	var elements [8]Value
	var fields [lookupThreshold]Member
	open, items, members := frames[:0], elements[:0], fields[:0]
	var hasRaw bool
	var depth int
	for {
		depth = max(depth, len(open))
		p.skipSpace()
		value, opener, err := p.startValue()
		if err != nil {
			return nil, err
		}
		switch opener {
		case '[':
			if p.skipSpace(); p.peek() != ']' {
				open = append(open, openContainer{base: len(items)})
				continue
			}
			p.pos++
			value = &Array{}
		case '{':
			if p.skipSpace(); p.peek() != '}' {
				key, err := p.propertyName("Expected property name or '}'")
				if err != nil {
					return nil, err
				}
				open = append(open, openContainer{isObject: true, base: len(members), key: key})
				continue
			}
			p.pos++
			value = &Object{}
		}

		if n, ok := value.(Number); ok && n.raw != "" {
			hasRaw = true
			if p.detach {
				n.raw = strings.Clone(n.raw)
				value = n
			}
		}
		// value is complete; close every container that ends with it.
		for {
			p.skipSpace()
			if len(open) == 0 {
				if p.pos < len(p.text) {
					return nil, p.positionError("Unexpected non-whitespace character after JSON", p.pos)
				}
				// V8 exhausts the revival stack between 1,000 and 3,000 levels.
				if hasRaw && depth >= 3000 {
					return nil, errNestingTooDeep()
				}
				return value, nil
			}
			container := &open[len(open)-1]
			next := p.peek()
			if container.isObject {
				members = append(members, Member{container.key, value})
				if next == ',' {
					p.pos++
					p.skipSpace()
					if container.key, err = p.propertyName("Expected double-quoted property name"); err != nil {
						return nil, err
					}
					break
				}
				if next != '}' {
					return nil, p.errorAt("Expected ',' or '}' after property value", p.pos)
				}
				value = newParsedObject(members[container.base:])
				members = members[:container.base]
			} else {
				items = append(items, value)
				if next == ',' {
					p.pos++
					break
				}
				if next != ']' {
					return nil, p.errorAt("Expected ',' or ']' after array element", p.pos)
				}
				value = &Array{append([]Value(nil), items[container.base:]...)}
				items = items[:container.base]
			}
			p.pos++
			open = open[:len(open)-1]
		}
	}
}

// peek returns the next byte, or 0 at the end; a literal NUL is never valid
// where peek is used.
func (p *parser) peek() byte {
	if p.pos < len(p.text) {
		return p.text[p.pos]
	}
	return 0
}

func (p *parser) skipSpace() {
	for p.pos < len(p.text) {
		switch p.text[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *parser) propertyName(expected string) (string, error) {
	if p.peek() != '"' {
		return "", p.errorAt(expected, p.pos)
	}
	key, err := p.string()
	if err != nil {
		return "", err
	}
	p.skipSpace()
	if p.peek() != ':' {
		return "", p.errorAt("Expected ':' after property name", p.pos)
	}
	p.pos++
	return key, nil
}

// startValue reads a scalar, or consumes and returns an opening bracket.
func (p *parser) startValue() (value Value, opener byte, err error) {
	if p.pos == len(p.text) {
		return nil, 0, errUnexpectedEnd()
	}
	switch c := p.text[p.pos]; {
	case c == '[' || c == '{':
		p.pos++
		return nil, c, nil
	case c == '"':
		value, err = p.string()
	case c == '-' || isDigit(c):
		start := p.pos
		if err = p.number(); err == nil {
			value = tokenNumber(p.text[start:p.pos])
		}
	case c == 't':
		value, err = true, p.literal("true")
	case c == 'f':
		value, err = false, p.literal("false")
	case c == 'n':
		err = p.literal("null")
	default:
		err = p.unexpectedToken(p.pos)
	}
	return value, 0, err
}

func (p *parser) literal(word string) error {
	for i := range len(word) {
		if p.pos == len(p.text) {
			return errUnexpectedEnd()
		}
		if c := p.text[p.pos]; c != word[i] {
			switch {
			case c == '-' || isDigit(c):
				return p.errorAt("Unexpected number", p.pos)
			case c == '"':
				return p.errorAt("Unexpected string", p.pos)
			}
			return p.unexpectedToken(p.pos)
		}
		p.pos++
	}
	return nil
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func (p *parser) digits() (any bool) {
	start := p.pos
	for isDigit(p.peek()) {
		p.pos++
	}
	return p.pos > start
}

// number advances past a number token.
func (p *parser) number() error {
	if p.peek() == '-' {
		p.pos++
	}
	if p.peek() == '0' {
		p.pos++
		if isDigit(p.peek()) {
			return p.errorAt("Unexpected number", p.pos)
		}
	} else if !p.digits() {
		return p.errorAt("No number after minus sign", p.pos)
	}
	if p.peek() == '.' {
		p.pos++
		if !p.digits() {
			return p.errorAt("Unterminated fractional number", p.pos)
		}
	}
	if c := p.peek(); c == 'e' || c == 'E' {
		p.pos++
		if c := p.peek(); c == '+' || c == '-' {
			p.pos++
		}
		if !p.digits() {
			return p.errorAt("Exponent part is missing a number", p.pos)
		}
	}
	return nil
}

const byteOnes = 0x0101010101010101

// Mark control bytes, quotes and backslashes. XOR maps delimiters to zero.
// A borrow can flag later bytes, but the first high bit in little-endian
// order always identifies the first special byte.
func stringFlags(w uint64) uint64 {
	q, b := w^('"'*byteOnes), w^('\\'*byteOnes)
	// Both delimiters are ASCII, so all three tests share the high-bit mask.
	return ((w - 0x20*byteOnes) | (q - byteOnes) | (b - byteOnes)) &^ w
}

func stringRun(s string) int {
	i := 0
	for len(s)-i >= 8 {
		w := binary.LittleEndian.Uint64([]byte(s[i : i+8]))
		if hits := stringFlags(w) & (0x80 * byteOnes); hits != 0 {
			return i + bits.TrailingZeros64(hits)/8
		}
		i += 8
	}
	for i < len(s) && s[i] >= 0x20 && s[i] != '"' && s[i] != '\\' {
		i++
	}
	return i
}

// string reads a string token. Without escapes the result aliases the input.
func (p *parser) string() (string, error) {
	text := p.text
	runStart := p.pos + 1
	var decoded []byte
	for {
		i := runStart + stringRun(text[runStart:])
		if i == len(text) {
			return "", p.errorAt("Unterminated string", i)
		}
		switch text[i] {
		case '"':
			p.pos = i + 1
			if decoded == nil {
				if p.detach {
					return strings.Clone(text[runStart:i]), nil
				}
				return text[runStart:i], nil
			}
			tail := text[runStart:i]
			// Avoid growing the scratch buffer just to copy the final literal.
			if len(tail) > cap(decoded)-len(decoded) && !joinsSurrogates(decoded, tail) {
				return string(decoded) + tail, nil
			}
			return string(appendText(decoded, tail)), nil
		case '\\':
			decoded = appendText(decoded, text[runStart:i])
			unit, size, err := p.escape(i + 1)
			if err != nil {
				return "", err
			}
			decoded = appendUnit(decoded, unit)
			runStart = i + 1 + size
		default:
			return "", p.errorAt("Bad control character in string literal", i)
		}
	}
}

// escape decodes the escape sequence whose first byte after the backslash is at
// index at.
func (p *parser) escape(at int) (unit rune, size int, err error) {
	if at == len(p.text) {
		return 0, 0, errUnexpectedEnd()
	}
	switch c := p.text[at]; c {
	case '"', '\\', '/':
		return rune(c), 1, nil
	case 'b':
		return '\b', 1, nil
	case 'f':
		return '\f', 1, nil
	case 'n':
		return '\n', 1, nil
	case 'r':
		return '\r', 1, nil
	case 't':
		return '\t', 1, nil
	case 'u':
		for i := at + 1; i <= at+4; i++ {
			digit := -1
			if i < len(p.text) {
				digit = hexDigit(p.text[i])
			}
			if digit < 0 {
				return 0, 0, p.errorAt("Bad Unicode escape", i)
			}
			unit = unit<<4 | rune(digit)
		}
		return unit, 5, nil
	}
	// V8 has a message of its own for one-byte characters only.
	if r, _ := decodeRune(p.text[at:]); r > 0xFF {
		return 0, 0, p.unexpectedToken(at)
	}
	return 0, 0, p.errorAt("Bad escaped character", at)
}

func hexDigit(c byte) int {
	switch {
	case isDigit(c):
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

func errUnexpectedEnd() error { return SyntaxErrorf("Unexpected end of JSON input") }

func (p *parser) errorAt(message string, pos int) error {
	return p.positionError(message+" in JSON", pos)
}

func (p *parser) positionError(message string, pos int) error {
	line, lineStart := 1, 0
	for i := range pos {
		if c := p.text[i]; c == '\n' || c == '\r' && !strings.HasPrefix(p.text[i+1:], "\n") {
			line++
			lineStart = i + 1
		}
	}
	return SyntaxErrorf("%s at position %d (line %d column %d)",
		message, UTF16Len(p.text[:pos]), line, UTF16Len(p.text[lineStart:pos])+1)
}

func (p *parser) unexpectedToken(pos int) error {
	switch p.text {
	case "undefined", "NaN", "Infinity", "[object Object]":
		return SyntaxErrorf(`"%s" is not valid JSON`, p.text)
	}
	const (
		wholeTextUnits = 20
		contextUnits   = 10
	)
	at, length := UTF16Len(p.text[:pos]), UTF16Len(p.text)
	context := `"` + p.text + `"`
	if length > wholeTextUnits {
		context = `"` + Slice(p.text, max(at-contextUnits, 0), at+contextUnits) + `"`
		if at >= contextUnits {
			context = "..." + context
		}
		if at < length-contextUnits {
			context += "..."
		}
	}
	return SyntaxErrorf("Unexpected token '%s', %s is not valid JSON", Slice(p.text, at, at+1), context)
}
