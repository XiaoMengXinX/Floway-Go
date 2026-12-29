package jsonrepair

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// end is what [parser.at] returns outside of the text. No predicate accepts it.
const end rune = -1

// parser reads text from i and appends to output. Both hold UTF-16 code units,
// because the text can be cut, and its errors located, inside a surrogate pair.
// A parse method that returns false has consumed and written nothing but white
// space.
type parser struct {
	text   []uint16
	i      int // can exceed len(text)
	output []uint16
	stack  int
}

func (p *parser) at(i int) rune {
	if i < 0 || i >= len(p.text) {
		return end
	}
	return rune(p.text[i])
}

// slice returns the text from start to stop or its end.
func (p *parser) slice(start, stop int) []uint16 {
	return p.text[min(start, len(p.text)):min(stop, len(p.text))]
}

func (p *parser) hasPrefix(i int, prefix string) bool {
	return equalASCII(p.slice(i, i+len(prefix)), prefix)
}

func (p *parser) write(ascii string) {
	for _, c := range []byte(ascii) {
		p.output = append(p.output, uint16(c))
	}
}

// writeQuoted writes text as a JSON string, like JSON.stringify.
func (p *parser) writeQuoted(text []uint16) {
	p.output = append(p.output, jsonx.UTF16Units(jsonx.Quote(jsonx.FromUTF16(text)))...)
}

func (p *parser) parseDocument() {
	p.parseMarkdownCodeBlock("```", "[```", "{```")
	if !p.parseValue() {
		p.fail(len(p.text), "Unexpected end of json string")
	}
	p.parseMarkdownCodeBlock("```", "```]", "```}")

	processedComma := p.parseCharacter(',')
	if processedComma {
		p.parseWhitespaceAndSkipComments()
	}
	if isStartOfValue(p.at(p.i)) && p.endsWithCommaOrNewline() {
		// Another value after the root value looks like newline delimited JSON.
		if !processedComma {
			p.insertBeforeLastWhitespace(',')
		}
		p.parseNewlineDelimitedJSON()
	} else if processedComma {
		p.stripLastComma()
	}

	// Skip redundant closing brackets.
	for p.at(p.i) == '}' || p.at(p.i) == ']' {
		p.i++
		p.parseWhitespaceAndSkipComments()
	}
	if p.i < len(p.text) {
		p.failUnexpectedCharacter()
	}
}

func (p *parser) parseValue() bool {
	p.enter(valueFrame)
	p.parseWhitespaceAndSkipComments()
	processed := p.parseObject() || p.parseArray() || p.parseString(false, -1) || p.parseNumber() ||
		p.parseKeyword() || p.parseUnquotedString(false) || p.parseRegex()
	p.parseWhitespaceAndSkipComments()
	p.leave(valueFrame)
	return processed
}

func (p *parser) parseWhitespaceAndSkipComments() { p.parseWhitespaceAndComments(isWhitespace) }

// parseWhitespaceAndComments skips a comment only at its start and after white
// space, so the second one of "/*a*//*b*/" remains.
func (p *parser) parseWhitespaceAndComments(isWhitespace func(rune) bool) {
	p.parseWhitespace(isWhitespace)
	for p.skipComment() && p.parseWhitespace(isWhitespace) {
	}
}

func (p *parser) parseWhitespace(isWhitespace func(rune) bool) bool {
	start := p.i
	for ; ; p.i++ {
		switch c := p.at(p.i); {
		case isWhitespace(c):
			p.output = append(p.output, uint16(c))
		case isSpecialWhitespace(c):
			p.output = append(p.output, ' ')
		default:
			return p.i > start
		}
	}
}

func (p *parser) skipComment() bool {
	switch {
	case p.hasPrefix(p.i, "/*"):
		// "/*/" is a complete comment.
		for p.i < len(p.text) && !p.hasPrefix(p.i, "*/") {
			p.i++
		}
		p.i += 2
		return true
	case p.hasPrefix(p.i, "//"):
		for p.i < len(p.text) && p.text[p.i] != '\n' {
			p.i++
		}
		return true
	}
	return false
}

// parseMarkdownCodeBlock skips a fence and its language, as in "```json".
func (p *parser) parseMarkdownCodeBlock(fences ...string) {
	p.parseWhitespace(isWhitespace)
	for _, fence := range fences {
		if !p.hasPrefix(p.i, fence) {
			continue
		}
		p.i += len(fence)
		p.skipFunctionName()
		p.parseWhitespaceAndSkipComments()
		return
	}
}

func (p *parser) skipFunctionName() bool {
	if !isFunctionNameCharStart(p.at(p.i)) {
		return false
	}
	for isFunctionNameChar(p.at(p.i)) {
		p.i++
	}
	return true
}

func (p *parser) parseCharacter(c rune) bool {
	if p.skipCharacter(c) {
		p.output = append(p.output, uint16(c))
		return true
	}
	return false
}

func (p *parser) skipCharacter(c rune) bool {
	if p.at(p.i) == c {
		p.i++
		return true
	}
	return false
}

// skipEllipsis skips the dots in [1, 2, ...] or [1, ..., 9] and a comma after
// them.
func (p *parser) skipEllipsis() {
	p.parseWhitespaceAndSkipComments()
	if p.hasPrefix(p.i, "...") {
		p.i += 3
		p.parseWhitespaceAndSkipComments()
		p.skipCharacter(',')
	}
}

func (p *parser) skipLeadingComma() {
	p.parseWhitespaceAndSkipComments()
	if p.skipCharacter(',') {
		p.parseWhitespaceAndSkipComments()
	}
}

func (p *parser) parseObject() bool {
	if !p.parseCharacter('{') {
		return false
	}
	p.skipLeadingComma()
	for initial := true; p.i < len(p.text) && p.text[p.i] != '}'; initial = false {
		if !initial {
			if !p.parseCharacter(',') {
				p.insertBeforeLastWhitespace(',')
			}
			p.parseWhitespaceAndSkipComments()
		}
		p.skipEllipsis()

		if !p.parseString(false, -1) && !p.parseUnquotedString(true) {
			switch p.at(p.i) {
			case '}', '{', ']', '[', end:
				if !initial {
					p.stripLastComma()
				}
			default:
				p.fail(p.i, "Object key expected")
			}
			break
		}

		p.parseWhitespaceAndSkipComments()
		processedColon := p.parseCharacter(':')
		truncated := p.i >= len(p.text)
		if !processedColon {
			if !isStartOfValue(p.at(p.i)) && !truncated {
				p.fail(p.i, "Colon expected")
			}
			p.insertBeforeLastWhitespace(':')
		}
		if !p.parseValue() {
			if !processedColon && !truncated {
				p.fail(p.i, "Colon expected")
			}
			p.write("null")
		}
	}
	if !p.parseCharacter('}') {
		p.insertBeforeLastWhitespace('}')
	}
	return true
}

func (p *parser) parseArray() bool {
	if !p.parseCharacter('[') {
		return false
	}
	p.skipLeadingComma()
	for initial := true; p.i < len(p.text) && p.text[p.i] != ']'; initial = false {
		if !initial && !p.parseCharacter(',') {
			p.insertBeforeLastWhitespace(',')
		}
		p.skipEllipsis()
		if !p.parseValue() {
			if !initial {
				p.stripLastComma()
			}
			break
		}
	}
	if !p.parseCharacter(']') {
		p.insertBeforeLastWhitespace(']')
	}
	return true
}

// parseNewlineDelimitedJSON parses the values after the first one, which is in
// output already, and wraps all of them in an array.
func (p *parser) parseNewlineDelimitedJSON() {
	for p.parseValue() {
		if !p.parseCharacter(',') {
			p.insertBeforeLastWhitespace(',')
		}
	}
	p.stripLastComma()
	p.output = slices.Concat([]uint16{'[', '\n'}, p.output, []uint16{'\n', ']'})
}

func (p *parser) parseDigits() {
	for isDigit(p.at(p.i)) {
		p.output = append(p.output, p.text[p.i])
		p.i++
	}
}

// parseNumber parses a number and completes a truncated one. A number with
// leading zeros becomes a string.
func (p *parser) parseNumber() bool {
	start, outputStart := p.i, len(p.output)
	// completeDigits adds the digit that is missing before i.
	completeDigits := func() {
		if !isDigit(p.at(p.i)) {
			p.output = append(p.output, '0')
		}
	}

	if p.parseCharacter('-') && isNumberEnd(p.at(p.i)) {
		p.write("0")
	}
	integerStart := p.i
	invalid := p.at(p.i) == '0' && isDigit(p.at(p.i+1))
	p.parseDigits()
	hasInteger := p.i > integerStart
	if p.at(p.i) == '.' {
		if !hasInteger {
			p.write("0")
			hasInteger = true
		}
		p.parseCharacter('.')
		completeDigits()
		p.parseDigits()
	}
	if p.i == start {
		return false
	}
	if p.parseCharacter('e') || p.parseCharacter('E') {
		if !hasInteger {
			invalid = true
		}
		if !p.parseCharacter('-') {
			p.parseCharacter('+')
		}
		completeDigits()
		p.parseDigits()
	}

	if !isNumberEnd(p.at(p.i)) {
		p.i, p.output = start, p.output[:outputStart]
		return false
	}
	if invalid {
		p.output = append(p.output[:outputStart], '"')
		p.output = append(p.output, p.text[start:p.i]...)
		p.output = append(p.output, '"')
	}
	return true
}

var keywords = []struct{ name, value string }{
	{"true", "true"}, {"false", "false"}, {"null", "null"},
	{"True", "true"}, {"False", "false"}, {"None", "null"}, // Python
}

func (p *parser) parseKeyword() bool {
	for _, keyword := range keywords {
		if p.hasPrefix(p.i, keyword.name) && !isFunctionNameChar(p.at(p.i+len(keyword.name))) {
			p.write(keyword.value)
			p.i += len(keyword.name)
			return true
		}
	}
	return false
}

// parseUnquotedString parses a string without quotes. It may contain a slash,
// which is how most regular expressions are read. A function call such as
// NumberLong("2") or callback({}) is replaced by its argument.
func (p *parser) parseUnquotedString(isKey bool) bool {
	start := p.i
	if p.skipFunctionName() {
		open := p.i
		for isWhitespace(p.at(open)) {
			open++
		}
		if p.at(open) == '(' {
			p.i = open + 1
			p.parseValue()
			if p.skipCharacter(')') {
				p.skipCharacter(';')
			}
			return true
		}
	}

	for p.i < len(p.text) {
		if c := p.at(p.i); isUnquotedStringDelimiter(c) || isQuote(c) || isKey && c == ':' {
			break
		}
		p.i++
	}
	if p.atURLSlashes(start) {
		for isURLChar(p.at(p.i)) {
			p.i++
		}
	}
	if p.i == start {
		return false
	}

	for isWhitespace(p.at(p.i - 1)) {
		p.i--
	}
	if symbol := p.text[start:p.i]; equalASCII(symbol, "undefined") {
		p.write("null")
	} else {
		p.writeQuoted(symbol)
	}
	// This quote ends the string if only the start quote is missing.
	p.skipCharacter('"')
	return true
}

// atURLSlashes reports whether i is at the slashes of a URL whose scheme begins
// at start. They would be taken for a comment otherwise.
func (p *parser) atURLSlashes(start int) bool {
	return p.at(p.i-1) == ':' && isURLStart(p.slice(start, p.i+2))
}

func (p *parser) parseRegex() bool {
	if p.at(p.i) != '/' {
		return false
	}
	start := p.i
	p.i++
	for p.i < len(p.text) && (p.text[p.i] != '/' || p.text[p.i-1] == '\\') {
		p.i++
	}
	p.i++
	p.writeQuoted(p.slice(start, p.i))
	return true
}
