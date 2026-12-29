package jsonrepair

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func isHex(c rune) bool {
	return isDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func isDigit(c rune) bool { return c >= '0' && c <= '9' }

func isLetter(c rune) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func isDelimiter(c rune) bool {
	switch c {
	case ',', ':', '[', ']', '/', '{', '}', '(', ')', '\n', '+':
		return true
	}
	return false
}

func isNumberEnd(c rune) bool { return c == end || isDelimiter(c) || isWhitespace(c) }

func isUnquotedStringDelimiter(c rune) bool {
	switch c {
	case ',', '[', ']', '/', '{', '}', '\n', '+':
		return true
	}
	return false
}

func isFunctionNameCharStart(c rune) bool { return isLetter(c) || c == '_' || c == '$' }

func isFunctionNameChar(c rune) bool { return isFunctionNameCharStart(c) || isDigit(c) }

func isStartOfValue(c rune) bool {
	return isQuote(c) || isLetter(c) || isDigit(c) || c == '_' || c == '[' || c == '{' || c == '-'
}

// isURLStart reports whether text is a known scheme with "://".
func isURLStart(text []uint16) bool {
	for _, scheme := range []string{"http://", "https://", "ftp://", "mailto://", "file://", "data://", "irc://"} {
		if equalASCII(text, scheme) {
			return true
		}
	}
	return false
}

// isURLChar excludes the delimiters "[", "]" and ",", which are valid in a URL.
func isURLChar(c rune) bool {
	switch c {
	case '-', '.', '_', '~', ':', '/', '?', '#', '@', '!', '$', '&', '\'', '(', ')', '*', '+', ';', '=':
		return true
	}
	return isLetter(c) || isDigit(c)
}

func isWhitespace(c rune) bool { return c == '\n' || isWhitespaceExceptNewline(c) }

func isWhitespaceExceptNewline(c rune) bool { return c == ' ' || c == '\t' || c == '\r' }

// isSpecialWhitespace reports whether c is white space that JSON does not allow.
func isSpecialWhitespace(c rune) bool {
	switch c {
	case 0xA0, 0x180E, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return c >= 0x2000 && c <= 0x200B
}

func isQuote(c rune) bool { return isDoubleQuoteLike(c) || isSingleQuoteLike(c) }

func isDoubleQuoteLike(c rune) bool { return c == '"' || c == '“' || c == '”' }

func isSingleQuoteLike(c rune) bool {
	return c == '\'' || c == '‘' || c == '’' || c == '`' || c == '´'
}

// endQuoteOf returns the predicate for the end quote of a string that starts
// with opening. ASCII quotes end with themselves, any other quote with every
// quote of its kind. An HTML entity counts as a special double quote.
func endQuoteOf(opening rune) func(rune) bool {
	switch {
	case opening == '"' || opening == '\'':
		return func(c rune) bool { return c == opening }
	case isSingleQuoteLike(opening):
		return isSingleQuoteLike
	default:
		return isDoubleQuoteLike
	}
}

// controlEscape returns the letter of the short escape sequence for a control
// character, or 0.
func controlEscape(c rune) uint16 {
	switch c {
	case '\b':
		return 'b'
	case '\f':
		return 'f'
	case '\n':
		return 'n'
	case '\r':
		return 'r'
	case '\t':
		return 't'
	}
	return 0
}

// isInsideUnclosedBracket reports whether closing is a closing bracket whose
// opening one is in text, as at the inner quote of "a (b") c".
func isInsideUnclosedBracket(text []uint16, closing rune) bool {
	var opening uint16
	switch closing {
	case ')':
		opening = '('
	case ']':
		opening = '['
	case '}':
		opening = '{'
	default:
		return false
	}
	unclosed := 0
	for _, c := range text {
		switch c {
		case opening:
			unclosed++
		case uint16(closing):
			unclosed--
		}
	}
	return unclosed > 0
}

func equalASCII(units []uint16, ascii string) bool {
	if len(units) != len(ascii) {
		return false
	}
	for i, c := range units {
		if c != uint16(ascii[i]) {
			return false
		}
	}
	return true
}

// appendCodePoint appends c, which can be a surrogate.
func appendCodePoint(dst []uint16, c rune) []uint16 {
	if c > math.MaxUint16 {
		high, low := utf16.EncodeRune(c)
		return append(dst, uint16(high), uint16(low))
	}
	return append(dst, uint16(c))
}

// maxHTMLEntityLength is the longest entity recognized, including the semicolon.
const maxHTMLEntityLength = 12

var namedHTMLEntities = map[string]rune{
	"&quot;": '"', "&amp;": '&', "&lt;": '<', "&gt;": '>', "&apos;": '\'',
}

// matchHTMLEntity returns the character of the HTML entity at i and the length
// of the entity, which is 0 if there is none.
func (p *parser) matchHTMLEntity() (c rune, size int) {
	if p.at(p.i) != '&' {
		return 0, 0
	}
	entity, _, terminated := strings.Cut(jsonx.FromUTF16(p.slice(p.i, p.i+maxHTMLEntityLength)), ";")
	if !terminated {
		return 0, 0
	}
	size = jsonx.UTF16Len(entity) + 1
	if c, named := namedHTMLEntities[entity+";"]; named {
		return c, size
	}
	digits, numeric := strings.CutPrefix(entity, "&#")
	if !numeric {
		return 0, 0
	}
	base := 10
	if strings.HasPrefix(digits, "x") || strings.HasPrefix(digits, "X") {
		digits, base = digits[1:], 16
	}
	code, ok := parseInt(digits, base)
	if !ok || code < 0 || code > 0x10FFFF {
		return 0, 0
	}
	return rune(code), size
}

// parseInt is Number.parseInt for base 10 or 16 and text that fits an int64: it
// ignores leading white space and whatever follows the digits, and accepts a
// sign and, in base 16, the prefix 0x.
func parseInt(text string, base int) (value int64, ok bool) {
	text = strings.TrimLeftFunc(text, jsonx.IsSpace)
	sign := ""
	if text != "" && (text[0] == '-' || text[0] == '+') {
		sign, text = text[:1], text[1:]
	}
	isBaseDigit := isDigit
	if base == 16 {
		isBaseDigit = isHex
		if strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0X") {
			text = text[2:]
		}
	}
	if stop := strings.IndexFunc(text, func(c rune) bool { return !isBaseDigit(c) }); stop >= 0 {
		text = text[:stop]
	}
	value, err := strconv.ParseInt(sign+text, base, 64)
	return value, err == nil
}
