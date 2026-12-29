package jsonrepair

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// parseString parses a string in any kind of quotes, or in HTML entities for
// quotes, and the strings concatenated to it with a plus sign.
//
// It first takes the string to have an end quote. If what surrounds the quote it
// finds shows that the end quote is missing, it starts over and ends the string
// at the first delimiter (stopAtDelimiter) or at the index of the comma where the
// quote should have been (stopAtIndex, or -1).
func (p *parser) parseString(stopAtDelimiter bool, stopAtIndex int) bool {
	// An escaped string has a backslash before every quote.
	escaped := p.skipCharacter('\\')
	if escaped && !isQuote(p.at(p.i)) {
		p.failUnexpectedCharacter()
	}

	opening := p.at(p.i)
	entityQuote, size := p.matchHTMLEntity()
	openedByEntity := size > 0 && (entityQuote == '"' || entityQuote == '\'')
	if !isQuote(opening) && !openedByEntity {
		return false
	}
	if !openedByEntity {
		size = 1
	}

	start, outputStart := p.i, len(p.output)
	retry := func(stopAtDelimiter bool, stopAtIndex int) bool {
		p.i, p.output = start, p.output[:outputStart]
		return p.parseString(stopAtDelimiter, stopAtIndex)
	}
	isEndQuote := endQuoteOf(opening)

	p.write(`"`)
	p.i += size
	for {
		if p.i >= len(p.text) {
			// After a truncated escape sequence i is beyond the end, which counts
			// as a delimiter.
			last := p.prevNonWhitespaceIndex(p.i - 1)
			if !stopAtDelimiter && (last >= len(p.text) || isDelimiter(p.at(last))) {
				return retry(true, -1)
			}
			p.insertBeforeLastWhitespace('"')
			return true
		}
		if p.i == stopAtIndex {
			p.insertBeforeLastWhitespace('"')
			return true
		}

		c := p.at(p.i)
		var entity rune
		entitySize := 0
		if openedByEntity {
			entity, entitySize = p.matchHTMLEntity()
		}
		isEnd := isEndQuote(c)
		if entitySize > 0 {
			isEnd = entity == entityQuote
		}

		switch {
		case isEnd:
			quote, outputQuote := p.i, len(p.output)
			p.write(`"`)
			p.i += max(entitySize, 1)
			next := p.i
			p.parseWhitespaceAndComments(isWhitespaceExceptNewline)
			if stopAtDelimiter || p.isAfterEndQuote(p.output[outputStart:outputQuote]) {
				p.parseConcatenatedStrings()
				return true
			}
			if p.at(p.i) == '\\' {
				p.failUnexpectedCharacter()
			}
			before := p.prevNonWhitespaceIndex(quote - 1)
			if p.at(before) == ',' {
				// As in {"a":"b,c,"d":"e"}: this is the start quote of the next
				// string, and the end quote is missing before the comma.
				if before == stopAtIndex {
					// The comma is part of an escape sequence, so that parsing never
					// stops there. The library starts over until the stack is full.
					failStackOverflow()
				}
				return retry(false, before)
			}
			if isDelimiter(p.at(before)) {
				return retry(true, -1)
			}
			// The quote is part of the string.
			p.i, p.output = next, p.output[:outputQuote]
			p.write(`\"`)

		case stopAtDelimiter && isUnquotedStringDelimiter(c):
			if p.atURLSlashes(start + 1) {
				for isURLChar(p.at(p.i)) {
					p.output = append(p.output, p.text[p.i])
					p.i++
				}
			}
			p.insertBeforeLastWhitespace('"')
			p.parseConcatenatedStrings()
			return true

		case entitySize > 0:
			if entity == '"' {
				p.write(`\"`)
			} else {
				p.writeStringCharacter(entity)
			}
			p.i += entitySize

		case c == '\\':
			p.parseEscapeSequence()

		case c == '"' && p.at(p.i-1) != '\\':
			p.write(`\"`)
			p.i++

		default:
			if c < ' ' && controlEscape(c) == 0 {
				p.fail(p.i, "Invalid character %s", jsonx.Quote(string(c)))
			}
			p.writeStringCharacter(c)
			p.i++
		}
		if escaped {
			p.skipCharacter('\\')
		}
	}
}

// isAfterEndQuote reports whether i, which follows a quote and white space,
// confirms that the quote is the end of the string with the given content.
func (p *parser) isAfterEndQuote(content []uint16) bool {
	switch c := p.at(p.i); {
	case c == end:
		return true
	case isDelimiter(c):
		return !isInsideUnclosedBracket(content, c)
	case isQuote(c):
		return !p.nextQuoteIsEndQuote()
	default:
		return isDigit(c)
	}
}

// nextQuoteIsEndQuote reports whether the quote at i is an end quote by what
// follows it. The one before it is part of the string then, as in "TV is 72"".
func (p *parser) nextQuoteIsEndQuote() bool {
	next := p.i + 1
	for isWhitespace(p.at(next)) {
		next++
	}
	return next >= len(p.text) || isDelimiter(p.at(next))
}

func (p *parser) prevNonWhitespaceIndex(i int) int {
	for i > 0 && isWhitespace(p.at(i)) {
		i--
	}
	return i
}

// writeStringCharacter writes c, escaping the control characters that have a
// short escape sequence.
func (p *parser) writeStringCharacter(c rune) {
	if escape := controlEscape(c); escape != 0 {
		p.output = append(p.output, '\\', escape)
		return
	}
	p.output = appendCodePoint(p.output, c)
}

// parseEscapeSequence copies a valid escape sequence and strips the backslash
// of an invalid one.
func (p *parser) parseEscapeSequence() {
	c := p.at(p.i + 1)
	switch c {
	case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
		p.output = append(p.output, '\\', uint16(c))
	case 'u':
		size := 2
		for size < 6 && isHex(p.at(p.i+size)) {
			size++
		}
		switch {
		case size == 6:
			p.output = append(p.output, p.text[p.i:p.i+6]...)
			p.i += 6
		case p.i+size >= len(p.text):
			p.i = len(p.text) // drop a truncated sequence
		default:
			p.fail(p.i, `Invalid unicode character "%s"`, jsonx.FromUTF16(p.slice(p.i, p.i+6)))
		}
		return
	case '\n':
		p.write(`\n`)
	case end:
	default:
		p.output = append(p.output, uint16(c))
	}
	p.i += 2
}

// parseConcatenatedStrings joins the string at the end of output with those that
// follow it after a plus sign, as in "hello" + "world".
func (p *parser) parseConcatenatedStrings() {
	p.parseWhitespaceAndSkipComments()
	for p.skipCharacter('+') {
		p.parseWhitespaceAndSkipComments()

		// Reopen the string, and remove the start quote of the next one.
		if quote := lastIndex(p.output, '"'); quote >= 0 {
			p.output = p.output[:quote]
		}
		joint := len(p.output)
		p.enter(concatenationFrame)
		parsed := p.parseString(false, -1)
		p.leave(concatenationFrame)
		if parsed {
			p.output = slices.Delete(p.output, joint, joint+1)
		} else {
			p.insertBeforeLastWhitespace('"')
		}
	}
}
