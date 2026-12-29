package jsregexp

import (
	"cmp"
	"slices"
	"strings"
)

// classValue is what a character class, or a part of one, can match.
type classValue struct {
	set codePointSet
	// strings holds the strings that are not a single character, by their
	// code points after case folding.
	strings map[string]*node
	// mayContainStrings is the static property the grammar refers to. It can
	// hold for a class without strings.
	mayContainStrings bool
	// maxLength is V8's estimate, the maximum over all operands. Zero makes a
	// quantifier of the class pointless.
	maxLength int
}

const maxCodePointLength = 2

// addString adds the string that n matches. A key takes three bytes for each
// code point, so that keys sort by code points.
func (v *classValue) addString(codePoints []rune, n *node) {
	key := make([]byte, 0, 3*len(codePoints))
	for _, c := range codePoints {
		key = append(key, byte(c>>16), byte(c>>8), byte(c))
	}
	if v.strings == nil {
		v.strings = map[string]*node{}
	}
	v.strings[string(key)] = n
	v.maxLength = max(v.maxLength, n.maxLength)
}

func (v *classValue) union(other classValue) {
	v.set = newCodePointSet(append(slices.Clone(v.set), other.set...))
	for key, n := range other.strings {
		if v.strings == nil {
			v.strings = map[string]*node{}
		}
		v.strings[key] = n
	}
	v.mayContainStrings = v.mayContainStrings || other.mayContainStrings
	v.maxLength = max(v.maxLength, other.maxLength)
}

func (v *classValue) intersect(other classValue) {
	v.set = v.set.intersect(other.set)
	v.filterStrings(func(key string) bool { return other.strings[key] != nil })
	v.mayContainStrings = v.mayContainStrings && other.mayContainStrings
	v.maxLength = max(v.maxLength, other.maxLength)
}

func (v *classValue) subtract(other classValue) {
	v.set = v.set.subtract(other.set)
	v.filterStrings(func(key string) bool { return other.strings[key] == nil })
	v.maxLength = max(v.maxLength, other.maxLength)
}

func (v *classValue) filterStrings(keep func(key string) bool) {
	kept := map[string]*node{}
	for key, n := range v.strings {
		if keep(key) {
			kept[key] = n
		}
	}
	v.strings = kept
}

// node returns a disjunction that tries longer strings first.
func (v *classValue) node() *node {
	var keys []string
	for key := range v.strings {
		if key != "" {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), cmp.Compare(a, b))
	})
	alternatives := make([]*node, 0, len(keys)+2)
	for _, key := range keys {
		alternatives = append(alternatives, v.strings[key])
	}
	empty := v.strings[""]
	if len(v.set) > 0 || len(keys) == 0 && empty == nil {
		alternatives = append(alternatives, newClass(v.set))
	}
	if empty != nil {
		alternatives = append(alternatives, empty)
	}
	n := joinNodes(disjunctionNode, alternatives)
	n.maxLength = v.maxLength
	return n
}

func (p *parser) parseCharacterClass() (class classValue) {
	p.classDepth++
	if p.classDepth > maxClassNest {
		p.fail(stackOverflow)
	}
	p.advance()
	negated := false
	if p.current == '^' {
		negated = true
		p.advance()
	}
	if p.current == ']' {
		p.advance()
		if !p.flags.unicodeSets {
			class.maxLength = maxCodePointLength
		}
	} else if p.flags.unicodeSets {
		class = p.parseClassSet(negated)
	} else {
		class.set = p.parseClassRanges()
		class.maxLength = maxCodePointLength
		if p.latin1 { // V8 overlooks what a complement or an escape can match
			class.maxLength = 1
		}
	}
	if negated {
		class.set = class.set.complement()
		if p.flags.unicodeSets {
			class.maxLength = maxCodePointLength
		}
	}
	p.classDepth--
	return class
}

// parseClassRanges parses the contents of a class without the v flag, up to and
// including "]".
func (p *parser) parseClassRanges() codePointSet {
	var ranges []codePointRange
	add := func(c rune, set codePointSet, isSet bool) {
		if isSet {
			ranges = append(ranges, set...)
		} else {
			ranges = append(ranges, codePointRange{c, c})
		}
	}
	for p.hasMore && p.current != ']' {
		from, fromSet, fromIsSet := p.parseClassAtom()
		if p.current != '-' {
			add(from, fromSet, fromIsSet)
			continue
		}
		p.advance()
		if !p.hasMore {
			break
		}
		if p.current == ']' {
			add(from, fromSet, fromIsSet)
			add('-', nil, false)
			break
		}
		to, toSet, toIsSet := p.parseClassAtom()
		if fromIsSet || toIsSet {
			if p.unicodeMode() {
				p.fail(invalidCharacterClass)
			}
			add(from, fromSet, fromIsSet)
			add('-', nil, false)
			add(to, toSet, toIsSet)
			continue
		}
		if from > to {
			p.fail(outOfOrderCharacterClass)
		}
		ranges = append(ranges, codePointRange{from, to})
	}
	if !p.hasMore {
		p.fail(unterminatedCharacterClass)
	}
	p.advance()
	return p.closeOverCase(newCodePointSet(ranges))
}

// closeOverCase applies flag i to the characters of a class.
func (p *parser) closeOverCase(set codePointSet) codePointSet {
	if !p.ignoreCase() {
		return set
	}
	return closeOverCase(set, p.unicodeMode())
}

// parseClassAtom parses one class member: a character, or an escape for a set.
func (p *parser) parseClassAtom() (c rune, set codePointSet, isSet bool) {
	if p.current != '\\' {
		c = p.current
		p.advance()
		return c, nil, false
	}
	switch next := p.next(); {
	case next == 'b':
		p.advanceBy(2)
		return '\b', nil, false
	case next == '-' && p.unicodeMode():
		p.advanceBy(2)
		return '-', nil, false
	case next == endMarker:
		p.fail(escapeAtEndOfPattern)
	}
	if class, ok := p.parseCharacterClassEscape(true); ok {
		return 0, class.set, true
	}
	return p.parseCharacterEscape(true), nil, false
}

type classOperandKind int

const (
	classCharacter classOperandKind = iota
	classRange
	classSet // nested class, class escape or string disjunction
)

type classOperand struct {
	kind      classOperandKind
	character rune
	class     classValue
}

// parseClassSet parses the contents of a class with the v flag, up to and
// including "]". It leaves the complement to the caller.
func (p *parser) parseClassSet(negated bool) classValue {
	first := p.parseClassSetOperand()
	if p.current == '-' && p.next() == '-' {
		return p.parseClassSubtraction(negated, first.class)
	}
	if p.current == '&' && p.next() == '&' {
		return p.parseClassIntersection(negated, first.class)
	}
	return p.parseClassUnion(negated, first)
}

func (p *parser) parseClassUnion(negated bool, last classOperand) classValue {
	var class classValue
	var ranges []codePointRange
	add := func(operand classValue) {
		ranges = append(ranges, operand.set...)
		operand.set = nil
		class.union(operand)
	}
	add(last.class)
	for p.hasMore && p.current != ']' {
		if p.current != '-' {
			last = p.parseClassSetOperand()
			add(last.class)
			continue
		}
		if p.next() == '-' {
			p.fail(invalidClassSetOperation)
		}
		p.advance()
		if !p.hasMore {
			break
		}
		if last.kind != classCharacter {
			p.fail(invalidCharacterClass)
		}
		to := p.parseClassSetOperand()
		if to.kind != classCharacter {
			p.fail(invalidCharacterClass)
		}
		if last.character > to.character {
			p.fail(outOfOrderCharacterClass)
		}
		ranges = append(ranges, p.closeOverCase(codePointSet{{last.character, to.character}})...)
		last.kind = classRange
	}
	if !p.hasMore {
		p.fail(unterminatedCharacterClass)
	}
	p.advance()
	if negated && class.mayContainStrings {
		p.fail(negatedCharacterClassWithStrings)
	}
	class.set = newCodePointSet(ranges)
	return class
}

func (p *parser) parseClassIntersection(negated bool, class classValue) classValue {
	for p.hasMore && p.current != ']' {
		if p.current != '&' || p.next() != '&' {
			p.fail(invalidClassSetOperation)
		}
		p.advanceBy(2)
		if p.current == '&' {
			p.fail(invalidCharacterInClass)
		}
		class.intersect(p.parseClassSetOperand().class)
	}
	if !p.hasMore {
		p.fail(unterminatedCharacterClass)
	}
	if negated && class.mayContainStrings {
		p.fail(negatedCharacterClassWithStrings)
	}
	p.advance()
	return class
}

func (p *parser) parseClassSubtraction(negated bool, class classValue) classValue {
	if negated && class.mayContainStrings {
		p.fail(negatedCharacterClassWithStrings)
	}
	for p.hasMore && p.current != ']' {
		if p.current != '-' || p.next() != '-' {
			p.fail(invalidClassSetOperation)
		}
		p.advanceBy(2)
		class.subtract(p.parseClassSetOperand().class)
	}
	if !p.hasMore {
		p.fail(unterminatedCharacterClass)
	}
	p.advance()
	return class
}

func (p *parser) parseClassSetOperand() classOperand {
	if p.current == '[' {
		return classOperand{kind: classSet, class: p.parseCharacterClass()}
	}
	if p.current == '\\' {
		if p.next() == 'q' {
			return classOperand{kind: classSet, class: p.parseClassStringDisjunction()}
		}
		if class, ok := p.parseCharacterClassEscape(true); ok {
			return classOperand{kind: classSet, class: class}
		}
	}
	c := p.parseClassSetCharacter()
	return classOperand{
		kind:      classCharacter,
		character: c,
		class:     classValue{set: p.closeOverCase(codePointSet{{c, c}}), maxLength: maxCodePointLength},
	}
}

// foldInString applies flag i to a character of a string.
func (p *parser) foldInString(c rune) rune {
	if !p.ignoreCase() {
		return c
	}
	return foldCase(c, true)
}

// parseClassStringDisjunction parses \q{...}. A single character is a member of
// the set. With flag i, V8 replaces it by its case folding and adds none of the
// other equivalents.
func (p *parser) parseClassStringDisjunction() (class classValue) {
	p.advanceBy(2)
	if p.current != '{' {
		p.fail(invalidEscape)
	}
	p.advance()
	var ranges []codePointRange
	var codePoints []rune
	b := p.newTreeBuilder(p.state.flags)
	finishString := func() {
		if len(codePoints) == 1 {
			ranges = append(ranges, codePointRange{codePoints[0], codePoints[0]})
			class.maxLength = max(class.maxLength, maxCodePointLength)
		} else {
			class.addString(codePoints, b.finish())
			class.mayContainStrings = true
		}
		codePoints, b = nil, p.newTreeBuilder(p.state.flags)
	}
	for p.hasMore && p.current != '}' {
		if p.current == '|' {
			finishString()
			p.advance()
			continue
		}
		c := p.foldInString(p.parseClassSetCharacter())
		codePoints = append(codePoints, c)
		b.addCharacter(c)
	}
	p.advance()
	finishString()
	class.set = newCodePointSet(ranges)
	return class
}

func (p *parser) parseClassSetCharacter() rune {
	c := p.current
	if c == '\\' {
		switch p.next() {
		case 'b':
			p.advanceBy(2)
			return '\b'
		case endMarker:
			p.fail(escapeAtEndOfPattern)
		}
		return p.parseCharacterEscape(true)
	}
	if c < 0x80 && strings.ContainsRune(`()[]{}/-\|`, c) {
		p.fail(invalidCharacterInClass)
	}
	if c < 0x80 && strings.ContainsRune("&!#$%*+,.:;<=>?@^`~", c) && p.next() == c {
		p.fail(invalidClassSetOperation)
	}
	p.advance()
	return c
}
