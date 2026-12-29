package jsonx

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// StreamParseError reports a syntax or decoding error in a JSON stream.
type StreamParseError struct {
	Message string
	Cause   error
}

func (e *StreamParseError) Error() string     { return e.Message }
func (e *StreamParseError) ErrorName() string { return "JsonStreamParseError" }
func (e *StreamParseError) Unwrap() error     { return e.Cause }

func streamSyntax(message string) error { return &StreamParseError{Message: message} }

type spillFrame struct {
	schema  *SpillSchema
	array   *Array
	members []Member
	key     string
}

type spillState uint8

const (
	wantValue spillState = iota
	firstItem
	firstKey
	nextKey
	wantColon
	afterItem
	afterMember
	afterRoot
)

// SpillParser accepts sequential chunks of one UTF-8 JSON document.
// The caller owns the store and any pack containing the written blobs.
type SpillParser struct {
	ctx     context.Context
	opts    SpillOptions
	started bool
	pending []byte

	root  Value
	stack []spillFrame
	state spillState

	literal string
	matched int
	number  spillNumberState
	token   strings.Builder

	inString bool
	carry    string
	text     *spillText
}

func NewSpillParser(ctx context.Context, opts SpillOptions) *SpillParser {
	return &SpillParser{ctx: ctx, opts: opts}
}

// Abort releases the current string and aborts its unfinished upload.
func (p *SpillParser) Abort(reason error) {
	p.carry = ""
	if p.inString {
		p.token.Reset()
	}
	if p.text != nil {
		p.text.abort(reason)
		p.text = nil
	}
}

// Feed validates the entire chunk before delivering any of its text.
func (p *SpillParser) Feed(chunk []byte) error {
	if err := context.Cause(p.ctx); err != nil {
		p.Abort(err)
		return err
	}
	if len(p.pending) > 0 {
		chunk = append(p.pending, chunk...)
		p.pending = nil
	}
	if len(chunk) == 0 {
		return nil
	}
	// An incomplete final rune is the only invalid suffix allowed across feeds.
	end := len(chunk) - 1
	for end > 0 && !utf8.RuneStart(chunk[end]) {
		end--
	}
	if !utf8.FullRune(chunk[end:]) {
		p.pending = append([]byte(nil), chunk[end:]...)
		chunk = chunk[:end]
	}
	if !utf8.Valid(chunk) {
		cause := TypeErrorf("The encoded data was not valid for encoding utf-8")
		p.Abort(cause)
		return &StreamParseError{"Invalid UTF-8 byte sequence in JSON stream", cause}
	}
	if len(chunk) == 0 {
		return nil
	}
	s := string(chunk)
	if !p.started {
		p.started = true
		s = strings.TrimPrefix(s, "\uFEFF")
	}
	err := p.consume(s)
	if err != nil {
		p.Abort(err)
	}
	return err
}

// Finish flushes the decoder and returns the completed root.
func (p *SpillParser) Finish() (Value, error) {
	if err := context.Cause(p.ctx); err != nil {
		p.Abort(err)
		return nil, err
	}
	if len(p.pending) > 0 {
		cause := TypeErrorf("The encoded data was not valid for encoding utf-8")
		p.Abort(cause)
		return nil, &StreamParseError{"Incomplete UTF-8 byte sequence at end of JSON stream", cause}
	}
	if p.number != 0 {
		switch p.number {
		case numZero, numInteger, numFraction, numExponent:
			p.endNumber()
		default:
			return nil, streamSyntax("Incomplete JSON number at end of input")
		}
	}
	if p.state != afterRoot {
		err := streamSyntax("Unexpected end of JSON input")
		p.Abort(err)
		return nil, err
	}
	return p.root, nil
}

func (p *SpillParser) top() *spillFrame { return &p.stack[len(p.stack)-1] }

func (p *SpillParser) accept(v Value) {
	if len(p.stack) == 0 {
		p.root = v
		p.state = afterRoot
		return
	}
	f := p.top()
	if f.array != nil {
		f.array.Append(v)
		p.state = afterItem
	} else {
		f.members = append(f.members, M(f.key, v))
		f.key = ""
		p.state = afterMember
	}
}

func (p *SpillParser) closeContainer() {
	f := p.top()
	var v Value = f.array
	if f.array == nil {
		v = newParsedObject(f.members)
	}
	*f = spillFrame{}
	p.stack = p.stack[:len(p.stack)-1]
	p.accept(v)
}

func (p *SpillParser) schema() *SpillSchema {
	if len(p.stack) == 0 {
		return p.opts.Schema
	}
	f := p.top()
	if f.array != nil {
		return f.schema.Item()
	}
	return f.schema.Field(f.key)
}

func (p *SpillParser) consume(s string) error {
	for len(s) > 0 {
		c := s[0]
		switch {
		case p.inString:
			var err error
			s, err = p.readString(s)
			if err != nil {
				return err
			}
			continue
		case p.number != 0:
			more, err := p.numberByte(c)
			if err != nil {
				return err
			}
			if !more {
				p.endNumber()
				continue
			}
			p.token.WriteByte(c)
		case p.literal != "":
			if c != p.literal[p.matched] {
				return streamSyntax("Unexpected token in JSON literal '" + p.literal + "'")
			}
			p.matched++
			if p.matched == len(p.literal) {
				switch p.literal {
				case "true":
					p.accept(true)
				case "false":
					p.accept(false)
				case "null":
					p.accept(nil)
				}
				p.literal = ""
			}
		case c == ' ' || c == '\n' || c == '\r' || c == '\t':
		default:
			if err := p.structural(s); err != nil {
				return err
			}
		}
		s = s[1:]
	}
	return nil
}

func (p *SpillParser) structural(s string) error {
	unexpected := func(format string) error { return streamSyntax(fmt.Sprintf(format, Slice(s, 0, 1))) }
	c := s[0]
	switch p.state {
	case afterRoot:
		return unexpected("Unexpected trailing token '%s' after JSON value")
	case afterItem:
		switch c {
		case ']':
			p.closeContainer()
		case ',':
			p.state = wantValue
		default:
			return unexpected("Expected ',' or ']' in JSON array, got '%s'")
		}
	case afterMember:
		switch c {
		case '}':
			p.closeContainer()
		case ',':
			p.state = nextKey
		default:
			return unexpected("Expected ',' or '}' in JSON object, got '%s'")
		}
	case firstKey, nextKey:
		if c == '"' {
			p.inString = true
		} else if p.state == nextKey {
			return unexpected("Expected object key after ',', got '%s'")
		} else if c == '}' {
			p.closeContainer()
		} else {
			return unexpected("Expected object key or '}', got '%s'")
		}
	case wantColon:
		if c != ':' {
			return unexpected("Expected ':' after object key, got '%s'")
		}
		p.state = wantValue
	case firstItem, wantValue:
		switch c {
		case ']':
			if p.state != firstItem {
				return unexpected("Unexpected token '%s' in JSON")
			}
			p.closeContainer()
		case '[', '{':
			f := spillFrame{schema: p.schema()}
			p.state = firstKey
			if c == '[' {
				f.array = NewArray()
				p.state = firstItem
			}
			p.stack = append(p.stack, f)
		case '"':
			p.inString = true
			if p.schema().AllowsText() {
				p.text = newSpillText(p.ctx, p.opts)
			}
		case 't', 'f', 'n':
			switch c {
			case 't':
				p.literal = "true"
			case 'f':
				p.literal = "false"
			case 'n':
				p.literal = "null"
			}
			p.matched = 1
		default:
			switch {
			case c == '-':
				p.number = numMinus
			case c == '0':
				p.number = numZero
			case isDigit(c):
				p.number = numInteger
			default:
				return unexpected("Unexpected token '%s' in JSON")
			}
			p.token.WriteByte(c)
		}
	}
	return nil
}

type spillNumberState uint8

const (
	numMinus spillNumberState = iota + 1
	numZero
	numInteger
	numPoint
	numFraction
	numE
	numSign
	numExponent
)

// numberByte leaves the delimiter for the enclosing grammar.
func (p *SpillParser) numberByte(c byte) (bool, error) {
	switch p.number {
	case numMinus:
		if !isDigit(c) {
			return false, streamSyntax("Expected digit after minus sign in JSON number")
		}
		p.number = numInteger
		if c == '0' {
			p.number = numZero
		}
	case numZero, numInteger, numFraction:
		switch {
		case isDigit(c):
			if p.number == numZero {
				return false, streamSyntax("Leading zeros are not allowed in JSON numbers")
			}
		case c == '.' && p.number != numFraction:
			p.number = numPoint
		case c == 'e' || c == 'E':
			p.number = numE
		default:
			return false, nil
		}
	case numPoint:
		if !isDigit(c) {
			return false, streamSyntax("Expected fractional digits after decimal point in JSON number")
		}
		p.number = numFraction
	case numE:
		switch {
		case c == '+' || c == '-':
			p.number = numSign
		case isDigit(c):
			p.number = numExponent
		default:
			return false, streamSyntax("Expected exponent digits in JSON number")
		}
	case numSign:
		if !isDigit(c) {
			return false, streamSyntax("Expected exponent digits after sign in JSON number")
		}
		p.number = numExponent
	case numExponent:
		return isDigit(c), nil
	}
	return true, nil
}

func (p *SpillParser) endNumber() {
	p.accept(tokenNumber(p.token.String()))
	p.token.Reset()
	p.number = 0
}

// A partial escape may complete a surrogate pair in the next feed.
func partialEscape(s string) bool {
	if !strings.HasPrefix(s, `\u`) {
		return s == "\\"
	}
	_, units := cutUTF16(s[2:], 4)
	return units < 4 && !strings.ContainsAny(s[2:], "\\\"")
}

// decodeStringRun validates a whole run before the spiller sees it. The rest
// starts after the closing quote or at the first escape held for the next feed.
func decodeStringRun(s string) (run, rest string, closed bool, err error) {
	decoder := parser{text: s}
	var decoded []byte
	start, i := 0, 0
	for i < len(s) {
		c := s[i]
		if c == '"' {
			closed = true
			break
		}
		if c < 0x20 {
			return "", "", false, decoder.errorAt("Bad control character in string literal", i)
		}
		if c != '\\' {
			i++
			continue
		}
		if partialEscape(s[i:]) {
			break
		}
		unit, size, err := decoder.escape(i + 1)
		if err != nil {
			return "", "", false, err
		}
		next := i + 1 + size
		if isHighSurrogate(unit) && (next == len(s) || partialEscape(s[next:])) {
			break
		}
		decoded = appendText(decoded, s[start:i])
		decoded = appendUnit(decoded, unit)
		i = next
		start = i
	}
	if decoded == nil {
		run = s[:i]
	} else {
		run = string(appendText(decoded, s[start:i]))
	}
	if closed {
		i++
	}
	return run, s[i:], closed, nil
}

func (p *SpillParser) readString(s string) (string, error) {
	if p.carry != "" {
		s = p.carry + s
		p.carry = ""
	}
	run, rest, closed, err := decodeStringRun(s)
	if err != nil {
		// The diagnostic position includes the opening quote of this slice.
		quoted := parser{text: `"` + s + `"`}
		_, cause := quoted.string()
		return "", &StreamParseError{"Invalid JSON string escape or control character", cause}
	}
	if len(run) > 0 {
		if p.text != nil {
			if err := p.text.write(run); err != nil {
				return "", err
			}
		} else {
			p.token.WriteString(run)
		}
	}
	if !closed {
		p.carry = strings.Clone(rest)
		return "", nil
	}
	if p.text != nil {
		v, err := p.text.finish()
		if err != nil {
			return "", err
		}
		p.text = nil
		p.accept(v)
	} else {
		value := p.token.String()
		p.token.Reset()
		if p.state == firstKey || p.state == nextKey {
			p.top().key = value
			p.state = wantColon
		} else {
			p.accept(value)
		}
	}
	p.inString = false
	return rest, nil
}
