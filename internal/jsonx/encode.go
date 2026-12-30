package jsonx

import (
	"encoding/binary"
	"encoding/json"
	"iter"
	"math"
	"math/big"
	"reflect"
	"strconv"
)

const (
	// flushUnits is the length in UTF-16 code units at which buffered output
	// becomes a chunk.
	flushUnits = 16384
	// largeStringUnits is the length from which a string is emitted on its own,
	// in slices of this size, instead of passing through the buffer.
	largeStringUnits = 32768
	// scannedAncestors is how many of the outermost containers cycle detection
	// compares one by one. Those nested deeper are kept in a map.
	scannedAncestors = 16
)

const hexDigits = "0123456789abcdef"

// needsEscape marks the bytes that end a run of literal output. 0xED may start
// a lone surrogate.
var needsEscape = func() (table [256]bool) {
	for c := range 0x20 {
		table[c] = true
	}
	table['"'], table['\\'], table[0xED] = true, true, true
	return table
}()

// Encoding also checks 0xED, the lead byte of a WTF-8 surrogate.
func literalPrefix[T string | []byte](s T) int {
	i := 0
	for ; i <= len(s)-8; i += 8 {
		w := binary.LittleEndian.Uint64([]byte(s[i : i+8]))
		d := w ^ (0xed * byteOnes)
		if (stringFlags(w)|(d-byteOnes)&^d)&(0x80*byteOnes) != 0 {
			break
		}
	}
	return i
}

// AppendEscaped appends s escaped for use inside a JSON string literal, without
// the quotes. s must not start or end between the halves of a surrogate pair.
func AppendEscaped[T string | []byte](dst []byte, s T) []byte {
	run := 0
	for i := literalPrefix(s); i < len(s); i++ {
		c := s[i]
		if !needsEscape[c] {
			continue
		}
		if c == 0xED {
			if surrogateAt(s, i) {
				dst = append(dst, s[run:i]...)
				dst = append(dst, '\\', 'u', 'd', hexDigits[s[i+1]>>2&0xF], hexDigits[s[i+1]&3<<2|s[i+2]>>4&3], hexDigits[s[i+2]&0xF])
				run = i + 3
				i += 2
			}
			continue
		}
		dst = append(dst, s[run:i]...)
		run = i + 1
		switch c {
		case '"', '\\':
			dst = append(dst, '\\', c)
		case '\b':
			dst = append(dst, '\\', 'b')
		case '\t':
			dst = append(dst, '\\', 't')
		case '\n':
			dst = append(dst, '\\', 'n')
		case '\f':
			dst = append(dst, '\\', 'f')
		case '\r':
			dst = append(dst, '\\', 'r')
		default:
			dst = append(dst, '\\', 'u', '0', '0', hexDigits[c>>4], hexDigits[c&0xF])
		}
		if i+1 < len(s) && !needsEscape[s[i+1]] {
			i += literalPrefix(s[i+1:])
		}
	}
	return append(dst, s[run:]...)
}

// EscapedLen returns the length of [AppendEscaped]'s output.
func EscapedLen(s string) int64 {
	n := int64(len(s))
	for i := literalPrefix(s); i < len(s); i++ {
		switch c := s[i]; {
		case !needsEscape[c]:
		case c == 0xED:
			if surrogateAt(s, i) {
				n += 3
			}
		case c == '"', c == '\\', c == '\b', c == '\t', c == '\n', c == '\f', c == '\r':
			n++
		default:
			n += 5
		}
	}
	return n
}

// EscapedChunks yields the output of [AppendEscaped] in bounded pieces. A piece
// is only valid until the next one is requested.
func EscapedChunks(s string) iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		var buf []byte
		for s != "" {
			var head string
			head, s = CutUTF16(s, largeStringUnits)
			buf = AppendEscaped(buf[:0], head)
			if !yield(buf) {
				return
			}
		}
	}
}

// Quote returns s as a JSON string literal, like JSON.stringify.
func Quote(s string) string {
	return string(append(AppendEscaped([]byte{'"'}, s), '"'))
}

// Encode serializes v like JSON.stringify. Undefined and non-finite numbers
// become null, []byte an object keyed by index, and LazyText its structure; use
// [NewReplayableBody] to write LazyText as the string it represents. A bigint, a
// cycle or a Go type outside the value model is a TypeError.
func Encode(v Value) ([]byte, error) {
	var e encoder
	switch v := v.(type) {
	case *Object:
		e.buf = make([]byte, 0, max(128, objectSizeHint(v, true)))
	case *Array:
		e.buf = make([]byte, 0, max(128, arraySizeHint(v.Items())))
	case string:
		e.buf = make([]byte, 0, len(v)+2)
	}
	if err := e.encode(v); err != nil {
		return nil, err
	}
	return e.buf, nil
}

// EncodeChunks is [Encode] producing bounded chunks incrementally. A chunk is
// only valid until the next one is requested. An error ends the sequence and
// may follow chunks already produced.
func EncodeChunks(v Value) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		e := encoder{
			flush: func(buf []byte) ([]byte, error) {
				if !yield(buf, nil) {
					return nil, errStopped
				}
				return buf[:0], nil
			},
			large: func(text string) error {
				for chunk := range EscapedChunks(text) {
					if !yield(chunk, nil) {
						return errStopped
					}
				}
				return nil
			},
		}
		err := e.encode(v)
		if err == nil {
			err = e.flushAll()
		}
		if err != nil && err != errStopped {
			yield(nil, err)
		}
	}
}

// errStopped unwinds the encoder when the consumer stops iterating.
var errStopped = &TypeError{Message: "iteration stopped"}

// encoder walks a value and appends its JSON to buf. The hooks divert output;
// without them everything stays in buf.
type encoder struct {
	buf     []byte
	counted int // leading bytes of buf included in units
	units   int // UTF-16 length of buf[:counted]
	// flush takes the non-empty buffer and returns the one to continue with.
	flush func(buf []byte) ([]byte, error)
	// flushParts allows a flush after every piece of punctuation and inside
	// strings, instead of only after whole strings, scalars and brackets.
	flushParts bool
	// large receives the unescaped content of a long string; set with flush.
	large func(text string) error
	// lazy writes a LazyText in place of its structure.
	lazy func(LazyText) error
}

type encodeFrame struct {
	container   Value
	array       *Array
	members     []Member
	next        int
	wroteMember bool
}

// Size the initial buffer from immediate strings and arrays of records.
// Stay shallow so cycles do not cause recursion during sizing.
func objectSizeHint(o *Object, includeArrays bool) int {
	if o == nil {
		return 4
	}
	n := 1
	for _, m := range o.members {
		if m.Value == Undefined {
			continue
		}
		n += len(m.Key) + 4
		switch v := m.Value.(type) {
		case string:
			n += len(v) + 2
		case *Array:
			if includeArrays {
				n += arraySizeHint(v.Items())
			}
		default:
			n += 4
		}
	}
	return n
}

func arraySizeHint(items []Value) int {
	n := 1
	for _, item := range items {
		switch v := item.(type) {
		case string:
			n += len(v) + 3
		case *Object:
			n += objectSizeHint(v, false) + 1
		default:
			n += 2
		}
	}
	return n
}

// ToJSONFunc models a callable toJSON property on an Object.
type ToJSONFunc func(receiver Value, key string) (Value, error)

// ReplaceJSONValue applies toJSON once, then normalizes the result for both encoders.
func ReplaceJSONValue(value Value, key string) (Value, error) {
	return replaceJSONValue(value, key, -1)
}

func replaceJSONValue(value Value, key string, index int) (Value, error) {
	// Only callbacks need a decimal representation of an array index.
	propertyKey := func() string {
		if index >= 0 {
			return strconv.Itoa(index)
		}
		return key
	}
	var err error
	switch v := value.(type) {
	case *Object:
		if fn, ok := v.Field("toJSON").(ToJSONFunc); ok && fn != nil {
			value, err = fn(v, propertyKey())
		}
	case interface{ ToJSON(string) (Value, error) }:
		if reflect.ValueOf(v).Kind() == reflect.Func {
			return Undefined, nil
		}
		value, err = v.ToJSON(propertyKey())
	}
	if err != nil {
		return nil, err
	}
	switch v := value.(type) {
	case Symbol, *Symbol:
		return Undefined, nil
	case *Number:
		return *v, nil
	case *bool:
		return *v, nil
	case *string:
		return *v, nil
	}
	if reflect.ValueOf(value).Kind() == reflect.Func {
		return Undefined, nil
	}
	return value, nil
}

func (e *encoder) encode(root Value) error {
	var frames [4]encodeFrame
	stack := frames[:0]
	deepAncestors := map[Value]bool{}
	enter := func(frame encodeFrame, opener string) error {
		if e.lazy != nil && len(stack) >= maxRecursiveDepth {
			return errNestingTooDeep()
		}
		isCycle := len(stack) > scannedAncestors && deepAncestors[frame.container]
		for i := range min(len(stack), scannedAncestors) {
			isCycle = isCycle || stack[i].container == frame.container
		}
		if isCycle {
			return TypeErrorf("Converting circular structure to JSON")
		}
		if len(stack) >= scannedAncestors {
			deepAncestors[frame.container] = true
		}
		stack = append(stack, frame)
		return e.token(opener)
	}

	value, err := ReplaceJSONValue(root, "")
	if err != nil {
		return err
	}
	for {
		var err error
		switch v := value.(type) {
		case nil, undefined:
			err = e.token("null")
		case bool:
			if v {
				err = e.token("true")
			} else {
				err = e.token("false")
			}
		case string:
			err = e.string(v, `"`)
		case Number:
			err = e.number(v)
		case json.RawMessage:
			if !json.Valid(v) {
				return SyntaxErrorf("Invalid encoded JSON value")
			}
			err = e.token(string(v))
		case RawJSONValue:
			if v.text == "" {
				return SyntaxErrorf("Invalid value for JSON.rawJSON")
			}
			err = e.token(v.text)
		case *Array:
			if v == nil {
				err = e.token("null")
				break
			}
			err = enter(encodeFrame{container: v, array: v}, "[")
		case *Object:
			if v == nil {
				err = e.token("null")
				break
			}
			if v.enumerationError != nil {
				return v.enumerationError
			}
			err = enter(encodeFrame{container: v, members: v.members}, "{")
		case LazyText:
			if e.lazy != nil {
				err = e.lazy(v)
			} else {
				value = v.structure()
				continue
			}
		case []byte:
			value = bytesObject(v)
			continue
		case *big.Int:
			err = TypeErrorf("Do not know how to serialize a BigInt")
		default:
			err = TypeErrorf("Do not know how to serialize a Go %T", value)
		}
		if err != nil {
			return err
		}

		// Move to the next value, leaving every container that is exhausted.
	advance:
		for {
			if len(stack) == 0 {
				return nil
			}
			frame := &stack[len(stack)-1]
			if frame.array != nil && frame.next < len(frame.array.items) {
				if frame.next > 0 {
					if err := e.part(","); err != nil {
						return err
					}
				}
				value, err = replaceJSONValue(frame.array.items[frame.next], "", frame.next)
				if err != nil {
					return err
				}
				frame.next++
				break
			}
			for frame.next < len(frame.members) {
				member := frame.members[frame.next]
				key := member.Key
				frame.next++
				// A callback can delete keys while the original slice keeps their order.
				value = frame.container.(*Object).Field(key)
				value, err = ReplaceJSONValue(value, key)
				if err != nil {
					return err
				}
				if value == Undefined {
					continue
				}
				if frame.wroteMember {
					if err := e.part(","); err != nil {
						return err
					}
				}
				frame.wroteMember = true
				if err := e.key(key); err != nil {
					return err
				}
				break advance
			}
			closer := "]"
			if _, ok := frame.container.(*Object); ok {
				closer = "}"
			}
			if len(stack) > scannedAncestors {
				delete(deepAncestors, frame.container)
			}
			stack = stack[:len(stack)-1]
			if err := e.token(closer); err != nil {
				return err
			}
		}
	}
}

// token writes text that ends a flushable unit.
func (e *encoder) token(text string) error {
	e.buf = append(e.buf, text...)
	return e.flushIfFull()
}

// part writes text after which only flushParts permits a flush.
func (e *encoder) part(text string) error {
	e.buf = append(e.buf, text...)
	if !e.flushParts {
		return nil
	}
	return e.flushIfFull()
}

func (e *encoder) key(name string) error {
	if e.flush == nil || e.flushParts {
		return e.string(name, `":`)
	}
	if err := e.string(name, `"`); err != nil {
		return err
	}
	return e.part(":")
}

func (e *encoder) number(n Number) error {
	switch {
	case n.raw != "":
		e.buf = append(e.buf, n.raw...)
	case math.IsNaN(n.value) || math.IsInf(n.value, 0):
		e.buf = append(e.buf, "null"...)
	default:
		e.buf = appendFloat(e.buf, n.value)
	}
	return e.flushIfFull()
}

// string writes s followed by closer, which includes the closing quote.
func (e *encoder) string(s, closer string) error {
	if e.flush == nil {
		e.buf = append(e.buf, '"')
		e.buf = AppendEscaped(e.buf, s)
		e.buf = append(e.buf, closer...)
		return nil
	}
	if err := e.part(`"`); err != nil {
		return err
	}
	if err := e.stringContent(s); err != nil {
		return err
	}
	return e.token(closer)
}

func (e *encoder) stringContent(s string) error {
	if e.large == nil || len(s) < largeStringUnits || UTF16Len(s) < largeStringUnits {
		e.buf = AppendEscaped(e.buf, s)
		return e.part("")
	}
	if err := e.flushAll(); err != nil {
		return err
	}
	return e.large(s)
}

func (e *encoder) flushIfFull() error {
	// The buffer has at least as many bytes as code units.
	if e.flush == nil || len(e.buf) < flushUnits {
		return nil
	}
	e.units += utf16Len(e.buf[e.counted:])
	e.counted = len(e.buf)
	if e.units < flushUnits {
		return nil
	}
	return e.flushAll()
}

func (e *encoder) flushAll() (err error) {
	if len(e.buf) > 0 {
		e.buf, err = e.flush(e.buf)
		e.counted, e.units = 0, 0
	}
	return err
}
