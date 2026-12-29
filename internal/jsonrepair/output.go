package jsonrepair

import "slices"

// Repairs of what has been written already. Each one costs time proportional to
// the part of output it moves.

func (p *parser) insertBeforeLastWhitespace(c uint16) {
	at := len(p.output)
	for at > 0 && isWhitespace(rune(p.output[at-1])) {
		at--
	}
	p.output = slices.Insert(p.output, at, c)
}

func (p *parser) stripLastComma() {
	if at := lastIndex(p.output, ','); at >= 0 {
		p.output = slices.Delete(p.output, at, at+1)
	}
}

func (p *parser) endsWithCommaOrNewline() bool {
	for _, c := range slices.Backward(p.output) {
		if !isWhitespaceExceptNewline(rune(c)) {
			return c == ',' || c == '\n'
		}
	}
	return false
}

func lastIndex(text []uint16, c uint16) int {
	for i, unit := range slices.Backward(text) {
		if unit == c {
			return i
		}
	}
	return -1
}
