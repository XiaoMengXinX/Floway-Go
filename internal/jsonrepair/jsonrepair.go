// Package jsonrepair turns text that is almost JSON into JSON. It is a port of
// jsonrepair 3.15.0 (https://github.com/josdejong/jsonrepair) and gives the
// same result for every input, including the inputs it repairs badly.
package jsonrepair

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Error is a defect that cannot be repaired.
type Error struct {
	Message  string // ends in the position
	Position int    // in UTF-16 code units
}

func (e *Error) Error() string { return e.Message }

// Repair returns text as JSON: it adds missing quotes, commas, colons, brackets
// and escapes, replaces quotes, white space and constants that JSON does not
// know, and strips comments, code fences, ellipses, trailing commas and function
// calls. Newline delimited values become an array.
//
// Output is not validated. The error is an [*Error], or a [*jsonx.RangeError]
// for input on which the recursion of the library exhausts the JavaScript stack.
func Repair(text string) (repaired string, err error) {
	defer func() {
		switch r := recover().(type) {
		case nil:
		case failure:
			repaired, err = "", r.error
		default:
			panic(r)
		}
	}()
	p := parser{text: jsonx.UTF16Units(text)}
	p.parseDocument()
	return jsonx.FromUTF16(p.output), nil
}

// failure is the panic value that carries an error out of the recursion.
type failure struct{ error }

func (p *parser) fail(position int, format string, args ...any) {
	message := fmt.Sprintf(format, args...)
	panic(failure{&Error{fmt.Sprintf("%s at position %d", message, position), position}})
}

func (p *parser) failUnexpectedCharacter() {
	character := "undefined"
	if p.i < len(p.text) {
		character = jsonx.Quote(jsonx.FromUTF16(p.text[p.i : p.i+1]))
	}
	p.fail(p.i, "Unexpected character %s", character)
}

// The library recurses without a limit, once per nested value and once per
// concatenated string, until the JavaScript engine throws a RangeError. With the
// default stack of Node 26 that takes 3500 to 6200 values or 2300 to 4800
// strings, depending on how much of the code has been optimized.
const (
	stackSize          = 8000
	valueFrame         = 2
	concatenationFrame = 3
)

func (p *parser) enter(frame int) {
	p.stack += frame
	if p.stack > stackSize {
		failStackOverflow()
	}
}

func (p *parser) leave(frame int) { p.stack -= frame }

func failStackOverflow() {
	panic(failure{jsonx.RangeErrorf("Maximum call stack size exceeded")})
}
