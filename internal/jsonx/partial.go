package jsonx

import (
	"slices"
	"strings"
)

// The tokenizer and suffix rules in this file are adapted from the partial JSON
// parser of the Anthropic TypeScript SDK (MIT); see NOTICE.

// ParsePartial parses the complete part of a JSON text that is still being
// received: unfinished trailing tokens are dropped and open containers closed.
// Errors describe the repaired text, not the input.
func ParsePartial(text string) (Value, error) {
	tokens := tokenizePartial(text)
	tokens = stripIncompleteSuffix(tokens)
	tokens = closeOpenContainers(tokens)
	return Parse(joinTokens(tokens))
}

type partialTokenKind uint8

const (
	openerToken partialTokenKind = iota
	closerToken
	separatorToken // :
	delimiterToken // ,
	stringToken
	numberToken
	nameToken
)

type partialToken struct {
	kind         partialTokenKind
	text         string // source text, including quotes
	unterminated bool   // number that ends at the end of input
}

// tokenizePartial never fails: it skips what it does not recognize.
func tokenizePartial(text string) []partialToken {
	var tokens []partialToken
	for i := 0; i < len(text); {
		start := i
		switch c := text[i]; {
		case c == '{' || c == '[':
			i++
			tokens = append(tokens, partialToken{kind: openerToken, text: text[start:i]})
		case c == '}' || c == ']':
			i++
			tokens = append(tokens, partialToken{kind: closerToken, text: text[start:i]})
		case c == ':':
			i++
			tokens = append(tokens, partialToken{kind: separatorToken, text: ":"})
		case c == ',':
			i++
			tokens = append(tokens, partialToken{kind: delimiterToken, text: ","})
		case c == '"':
			for i++; i < len(text) && text[i] != '"'; i++ {
				if text[i] == '\\' {
					i++
				}
			}
			if i >= len(text) {
				return tokens
			}
			i++
			tokens = append(tokens, partialToken{kind: stringToken, text: text[start:i]})
		case isDigit(c) || c == '-' || c == '.':
			for i++; i < len(text) && continuesNumber(text[i], text[i-1]); i++ {
			}
			tokens = append(tokens, partialToken{kind: numberToken, text: text[start:i], unterminated: i == len(text)})
		case isASCIILetter(c):
			for i < len(text) && isASCIILetter(text[i]) {
				i++
			}
			switch word := text[start:i]; word {
			case "true", "false", "null":
				tokens = append(tokens, partialToken{kind: nameToken, text: word})
			default:
				// The reference also swallows the character after an unknown word.
				_, size := decodeRune(text[i:])
				i += size
			}
		default:
			i++
		}
	}
	return tokens
}

func continuesNumber(c, previous byte) bool {
	return isDigit(c) || c == '.' || c == 'e' || c == 'E' ||
		(c == '-' || c == '+') && (previous == 'e' || previous == 'E')
}

func isASCIILetter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

func isNumberToken(text string) bool {
	p := parser{text: text}
	return p.number() == nil && p.pos == len(text)
}

func stripIncompleteSuffix(tokens []partialToken) []partialToken {
	var open []string
	for _, token := range tokens {
		switch {
		case token.kind == openerToken:
			open = append(open, token.text)
		case token.kind == closerToken && len(open) > 0:
			open = open[:len(open)-1]
		}
	}
	inObject := len(open) > 0 && open[len(open)-1] == "{"

	for len(tokens) > 0 {
		rest, last := tokens[:len(tokens)-1], tokens[len(tokens)-1]
		switch last.kind {
		case separatorToken:
		case numberToken:
			if !last.unterminated && isNumberToken(last.text) {
				return tokens
			}
		case stringToken:
			isKey := inObject && len(rest) > 0 &&
				(rest[len(rest)-1].kind == delimiterToken || rest[len(rest)-1].text == "{")
			if !isKey {
				return tokens
			}
		case delimiterToken:
			return rest
		default:
			return tokens
		}
		tokens = rest
	}
	return tokens
}

func closeOpenContainers(tokens []partialToken) []partialToken {
	var closers []string
	for _, token := range tokens {
		switch token.kind {
		case openerToken:
			closer := "]"
			if token.text == "{" {
				closer = "}"
			}
			closers = append(closers, closer)
		case closerToken:
			at := len(closers) - 1
			for at >= 0 && closers[at] != token.text {
				at--
			}
			if at < 0 {
				at = len(closers) - 1
			}
			if at >= 0 {
				closers = slices.Delete(closers, at, at+1)
			}
		}
	}
	for _, closer := range slices.Backward(closers) {
		tokens = append(tokens, partialToken{kind: closerToken, text: closer})
	}
	return tokens
}

func joinTokens(tokens []partialToken) string {
	size := 0
	for _, token := range tokens {
		size += len(token.text)
	}
	var text strings.Builder
	text.Grow(size)
	for _, token := range tokens {
		text.WriteString(token.text)
	}
	return text.String()
}
