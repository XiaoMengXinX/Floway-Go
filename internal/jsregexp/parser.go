package jsregexp

import (
	"slices"
	"strings"
	"unicode/utf16"
)

// Reasons as V8 words them.
const (
	stackOverflow                    = "Maximum call stack size exceeded"
	tooLarge                         = "Regular expression too large"
	unterminatedGroup                = "Unterminated group"
	unmatchedParen                   = "Unmatched ')'"
	escapeAtEndOfPattern             = `\ at end of pattern`
	invalidPropertyName              = "Invalid property name"
	invalidEscape                    = "Invalid escape"
	invalidDecimalEscape             = "Invalid decimal escape"
	invalidUnicodeEscape             = "Invalid Unicode escape"
	nothingToRepeat                  = "Nothing to repeat"
	loneQuantifierBrackets           = "Lone quantifier brackets"
	quantifierOutOfOrder             = "numbers out of order in {} quantifier"
	incompleteQuantifier             = "Incomplete quantifier"
	invalidQuantifier                = "Invalid quantifier"
	invalidGroup                     = "Invalid group"
	multipleFlagDashes               = "Multiple dashes in flag group"
	repeatedFlag                     = "Repeated flag in flag group"
	invalidFlagGroup                 = "Invalid flag group"
	tooManyCaptures                  = "Too many captures"
	invalidCaptureGroupName          = "Invalid capture group name"
	duplicateCaptureGroupName        = "Duplicate capture group name"
	invalidNamedReference            = "Invalid named reference"
	invalidNamedCaptureReference     = "Invalid named capture referenced"
	invalidClassPropertyName         = "Invalid property name in character class"
	invalidCharacterClass            = "Invalid character class"
	unterminatedCharacterClass       = "Unterminated character class"
	outOfOrderCharacterClass         = "Range out of order in character class"
	invalidClassSetOperation         = "Invalid set operation in character class"
	invalidCharacterInClass          = "Invalid character in character class"
	negatedCharacterClassWithStrings = "Negated character class may contain strings"
)

const (
	endMarker    rune = 1 << 21
	maxCaptures       = 32767 // V8 RegExpMacroAssembler::kMaxCaptures
	maxClassNest      = 7759  // deepest v-mode nesting Node 26 parses with its default stack

	// maxDepth bounds the recursion over the tree. V8 gives up between about
	// 3900 and 6200 levels, depending on the kind of group and on its stack.
	maxDepth = 20000
)

// parsedPattern is the result of parsing a valid pattern.
type parsedPattern struct {
	tree *node
	// groupNames holds the name of each capture group, "" if unnamed. Index 0
	// is the whole match.
	groupNames []string
}

// parser accepts and rejects patterns exactly as V8 does, reporting the error
// V8 finds first. It follows the structure of V8's regexp-parser.cc, because
// that order determines which error wins. fail unwinds to parsePattern.
type parser struct {
	input  []uint16
	latin1 bool // no character is beyond U+00FF
	flags  flags

	current rune
	nextPos int
	hasMore bool

	forceUnicode       bool
	capturesStarted    int
	scannedForCaptures bool
	captureCount       int // valid once scannedForCaptures
	hasNamedCaptures   bool
	classDepth         int

	state      *groupState
	groupNames []string
	named      map[string][]int // capture indexes by name, of closed groups
	references []namedReference
}

type namedReference struct {
	name string
	node *node
}

type groupKind int

const (
	initialGroup groupKind = iota
	captureGroup
	lookahead
	negativeLookahead
	lookbehind
	negativeLookbehind
	plainGroup
)

type groupState struct {
	parent       *groupState
	kind         groupKind
	captureIndex int // captures started when the group began, itself included
	name         string
	flags        flags
	treeBuilder  treeBuilder
	// inactive lists capture ranges of other alternatives, which cannot
	// participate together with the current one.
	inactive []captureRange
}

type syntaxFailure string

func (p *parser) fail(reason string) { panic(syntaxFailure(reason)) }

// parsePattern returns the parsed pattern, or V8's reason for rejecting it.
func parsePattern(pattern string, f flags) (parsed parsedPattern, reason string) {
	p := &parser{
		input:      decodeUTF16(pattern),
		flags:      f,
		current:    endMarker,
		hasMore:    true,
		groupNames: []string{""},
		named:      map[string][]int{},
	}
	defer func() {
		if r := recover(); r != nil {
			failure, ok := r.(syntaxFailure)
			if !ok {
				panic(r)
			}
			reason = string(failure)
		}
	}()
	p.latin1 = !slices.ContainsFunc(p.input, func(unit uint16) bool { return unit > 0xFF })
	p.advance()
	tree := p.parseDisjunction()
	for _, r := range p.references {
		if r.node.groups = p.named[r.name]; r.node.groups == nil {
			p.fail(invalidNamedCaptureReference)
		}
	}
	if tree.depth > maxDepth {
		p.fail(tooLarge)
	}
	return parsedPattern{tree: tree, groupNames: p.groupNames}, ""
}

func (p *parser) unicodeMode() bool {
	return p.flags.unicode || p.flags.unicodeSets || p.forceUnicode
}

func (p *parser) ignoreCase() bool { return p.state.flags.ignoreCase }

func (p *parser) builder() *treeBuilder { return &p.state.treeBuilder }

func (p *parser) newTreeBuilder(f flags) treeBuilder {
	return treeBuilder{unicodeMode: p.unicodeMode(), ignoreCase: f.ignoreCase}
}

// Cursor. current is the character before nextPos.

func (p *parser) read(pos int) (rune, int) {
	c := rune(p.input[pos])
	pos++
	if p.unicodeMode() && isLead(c) && pos < len(p.input) && isTrail(rune(p.input[pos])) {
		return utf16.DecodeRune(c, rune(p.input[pos])), pos + 1
	}
	return c, pos
}

func (p *parser) next() rune {
	if p.nextPos >= len(p.input) {
		return endMarker
	}
	c, _ := p.read(p.nextPos)
	return c
}

func (p *parser) advance() {
	if p.nextPos < len(p.input) {
		p.current, p.nextPos = p.read(p.nextPos)
		return
	}
	p.current = endMarker
	p.nextPos = len(p.input) + 1 // keeps position() at the end of the input
	p.hasMore = false
}

func (p *parser) advanceBy(n int) {
	p.nextPos += n - 1
	p.advance()
}

func (p *parser) reset(pos int) {
	p.nextPos = pos
	p.hasMore = pos < len(p.input)
	p.advance()
}

func (p *parser) position() int {
	if p.current != endMarker && p.current > 0xFFFF {
		return p.nextPos - 2
	}
	return p.nextPos - 1
}

func (p *parser) rewindByOneCodePoint() {
	if !p.hasMore {
		return
	}
	if p.current > 0xFFFF {
		p.advanceBy(-2)
	} else {
		p.advanceBy(-1)
	}
}

func isDigit(c rune) bool { return '0' <= c && c <= '9' }
func isOctal(c rune) bool { return '0' <= c && c <= '7' }

func hexValue(c rune) rune {
	switch {
	case isDigit(c):
		return c - '0'
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10
	case 'A' <= c && c <= 'F':
		return c - 'A' + 10
	}
	return -1
}

func (p *parser) parseDisjunction() *node {
	p.state = &groupState{kind: initialGroup, flags: p.flags, treeBuilder: p.newTreeBuilder(p.flags)}
	for {
		switch p.current {
		case endMarker:
			if p.state.parent != nil {
				p.fail(unterminatedGroup)
			}
			return p.builder().finish()
		case ')':
			p.closeGroup()
		case '|':
			p.advance()
			p.state.newAlternative(p.capturesStarted)
			p.builder().finishAlternative()
			continue
		case '*', '+', '?':
			p.fail(nothingToRepeat)
		case '^':
			p.advance()
			p.addAssertion(textStartNode, lineStartNode)
			continue
		case '$':
			p.advance()
			p.addAssertion(textEndNode, lineEndNode)
			continue
		case '.':
			p.advance()
			if p.state.flags.dotAll {
				p.builder().addClass(newClass(codePointSet(nil).complement()))
			} else {
				p.builder().addClass(newClass(lineTerminators.complement()))
			}
		case '(':
			p.openGroup()
			continue
		case '[':
			if class := p.parseCharacterClass(); p.flags.unicodeSets {
				p.builder().addTerm(newGroup(class.node()))
			} else {
				p.builder().addClass(class.node())
			}
		case '\\':
			if next := p.next(); next == 'b' || next == 'B' {
				p.advanceBy(2)
				kind := wordBoundaryNode
				if next == 'B' {
					kind = notWordBoundaryNode
				}
				p.builder().addTerm(&node{kind: kind, ignoreCase: p.ignoreCase(), depth: 1})
				continue
			}
			p.parseAtomEscape()
		case '{':
			if _, _, ok := p.parseIntervalQuantifier(); ok {
				p.fail(nothingToRepeat)
			}
			p.parseLiteral()
		default:
			p.parseLiteral()
		}
		p.parseQuantifier()
	}
}

func (p *parser) addAssertion(kind, multilineKind nodeKind) {
	if p.state.flags.multiline {
		kind = multilineKind
	}
	p.builder().addTerm(&node{kind: kind, depth: 1})
}

func (p *parser) parseLiteral() {
	c := p.current
	if p.unicodeMode() && (c == '{' || c == '}' || c == ']') {
		p.fail(loneQuantifierBrackets)
	}
	p.advance()
	p.builder().addCharacter(c)
}

// parseQuantifier parses the quantifier of the last atom, if there is one.
func (p *parser) parseQuantifier() {
	var low, high int
	switch p.current {
	case '*':
		high = infinity
		p.advance()
	case '+':
		low, high = 1, infinity
		p.advance()
	case '?':
		high = 1
		p.advance()
	case '{':
		var ok bool
		if low, high, ok = p.parseIntervalQuantifier(); !ok {
			if p.unicodeMode() {
				p.fail(incompleteQuantifier)
			}
			return
		}
		if high < low {
			p.fail(quantifierOutOfOrder)
		}
	default:
		return
	}
	lazy := p.current == '?'
	if lazy {
		p.advance()
	}
	if !p.builder().quantify(low, high, lazy) {
		p.fail(invalidQuantifier)
	}
}

func (s *groupState) newAlternative(capturesStarted int) {
	if s.captureIndex == capturesStarted {
		return
	}
	// The previous alternative or an adjacent range inherited from the
	// parent can extend through the last capture of this alternative.
	if n := len(s.inactive); n > 0 && s.inactive[n-1].to >= s.captureIndex {
		s.inactive[n-1].to = capturesStarted
		return
	}
	s.inactive = append(s.inactive, captureRange{s.captureIndex + 1, capturesStarted})
}

func (p *parser) closeGroup() {
	s := p.state
	if s.parent == nil {
		p.fail(unmatchedParen)
	}
	p.advance()
	body := s.treeBuilder.finish()
	if s.name != "" {
		p.checkDuplicateName(s)
		p.named[s.name] = append(p.named[s.name], s.captureIndex)
	}
	p.state = s.parent
	switch s.kind {
	case captureGroup:
		body = newCapture(body, s.captureIndex)
	case plainGroup:
		body = newGroup(body)
	default:
		negative := s.kind == negativeLookahead || s.kind == negativeLookbehind
		body = newLookaround(body, negative, s.kind == lookbehind || s.kind == negativeLookbehind)
	}
	p.builder().addTerm(body)
}

func (p *parser) checkDuplicateName(s *groupState) {
	for _, index := range p.named[s.name] {
		active := true
		for _, r := range s.inactive {
			if r.from <= index && index <= r.to {
				active = false
				break
			}
			if index <= r.from {
				break
			}
		}
		if active {
			p.fail(duplicateCaptureGroupName)
		}
	}
	for parent := s.parent; parent != nil; parent = parent.parent {
		if parent.name == s.name {
			p.fail(duplicateCaptureGroupName)
		}
	}
}

func (p *parser) openGroup() {
	kind := captureGroup
	groupFlags := p.state.flags
	named := false
	p.advance()
	if p.current == '?' {
		kind, named = p.parseGroupPrefix(&groupFlags)
	}
	name := ""
	if kind == captureGroup {
		if p.capturesStarted >= maxCaptures {
			p.fail(tooManyCaptures)
		}
		p.capturesStarted++
		if named {
			name = p.parseGroupName()
		}
		p.groupNames = append(p.groupNames, name)
	}
	p.state = &groupState{
		parent:       p.state,
		kind:         kind,
		captureIndex: p.capturesStarted,
		name:         name,
		flags:        groupFlags,
		treeBuilder:  p.newTreeBuilder(groupFlags),
		inactive:     append([]captureRange(nil), p.state.inactive...),
	}
}

// parseGroupPrefix parses what follows "(", starting at "?".
func (p *parser) parseGroupPrefix(f *flags) (kind groupKind, named bool) {
	var seen flags
	enable, modifiers := true, false
	modifier := func(seen, flag *bool) {
		p.advance()
		if *seen {
			p.fail(repeatedFlag)
		}
		*seen, *flag, modifiers = true, enable, true
	}
	kind = captureGroup
loop:
	for {
		switch p.next() {
		case '-':
			p.advance()
			if !enable {
				p.fail(multipleFlagDashes)
			}
			enable, modifiers = false, true
		case 'i':
			modifier(&seen.ignoreCase, &f.ignoreCase)
		case 'm':
			modifier(&seen.multiline, &f.multiline)
		case 's':
			modifier(&seen.dotAll, &f.dotAll)
		case ':':
			p.advanceBy(2)
			kind = plainGroup
			break loop
		case '=', '!':
			if modifiers {
				p.fail(invalidGroup)
			}
			kind = lookahead
			if p.next() == '!' {
				kind = negativeLookahead
			}
			p.advanceBy(2)
			break loop
		case '<':
			if modifiers {
				p.fail(invalidGroup)
			}
			p.advance()
			if next := p.next(); next == '=' || next == '!' {
				p.advanceBy(2)
				kind = lookbehind
				if next == '!' {
					kind = negativeLookbehind
				}
				break loop
			}
			p.hasNamedCaptures = true
			p.advance()
			return captureGroup, true
		default:
			p.fail(invalidGroup)
		}
	}
	if !enable && seen == (flags{}) {
		p.fail(invalidFlagGroup)
	}
	return kind, false
}

// parseGroupName parses "name>", starting at the first character of the name.
func (p *parser) parseGroupName() string {
	p.rewindByOneCodePoint()
	p.forceUnicode = true
	var name []uint16
	for {
		p.advance()
		c := p.current
		if c == '\\' && p.next() == 'u' {
			p.advanceBy(2)
			var ok bool
			if c, ok = p.parseUnicodeEscape(); !ok {
				p.fail(invalidUnicodeEscape)
			}
			p.rewindByOneCodePoint()
		}
		if len(name) == 0 {
			if !isIdentifierStart(c) {
				p.fail(invalidCaptureGroupName)
			}
		} else if c == '>' {
			break
		} else if !isIdentifierPart(c) {
			p.fail(invalidCaptureGroupName)
		}
		name = appendUTF16(name, c)
	}
	p.forceUnicode = false
	p.advance()
	return encodeWTF8(name)
}

// scanForCaptures counts the capture groups of the whole pattern and finds out
// whether any is named, without validating what it skips.
func (p *parser) scanForCaptures(inClass bool) {
	saved := p.position()
	count := p.capturesStarted
	if inClass {
		for p.current != endMarker {
			c := p.current
			p.advance()
			if c == '\\' {
				p.advance()
			} else if c == ']' {
				break
			}
		}
	}
	for p.current != endMarker {
		c := p.current
		p.advance()
		switch c {
		case '\\':
			p.advance()
		case '[':
			p.skipClass()
		case '(':
			if p.current == '?' {
				p.advance()
				if p.current != '<' {
					continue
				}
				p.advance()
				if p.current == '=' || p.current == '!' {
					continue
				}
				p.hasNamedCaptures = true
			}
			count++
		}
	}
	p.captureCount = count
	p.scannedForCaptures = true
	p.reset(saved)
}

func (p *parser) skipClass() {
	depth := 0
	for p.current != endMarker {
		c := p.current
		p.advance()
		switch {
		case c == '\\':
			p.advance()
		case c == '[' && p.flags.unicodeSets:
			depth++
		case c == ']':
			if depth == 0 {
				return
			}
			depth--
		}
	}
}

func (p *parser) patternHasNamedCaptures(inClass bool) bool {
	if !p.hasNamedCaptures && !p.scannedForCaptures {
		p.scanForCaptures(inClass)
	}
	return p.hasNamedCaptures
}

// parseAtomEscape parses an escape outside a character class other than \b and
// \B, starting at the backslash.
func (p *parser) parseAtomEscape() {
	switch next := p.next(); next {
	case endMarker:
		p.fail(escapeAtEndOfPattern)
	case '1', '2', '3', '4', '5', '6', '7', '8', '9':
		if index, ok := p.parseBackReference(); ok {
			p.addReference(p.state.insideCapture(index), []int{index})
			return
		}
		if p.unicodeMode() {
			p.fail(invalidEscape)
		}
		if next >= '8' {
			p.advanceBy(2)
			p.builder().addCharacter(next)
			return
		}
		p.advance()
		p.builder().addCharacter(p.parseOctal())
		return
	case '0':
		p.advance()
		if p.unicodeMode() && isDigit(p.next()) {
			p.fail(invalidDecimalEscape)
		}
		p.builder().addCharacter(p.parseOctal())
		return
	case 'k':
		if p.patternHasNamedCaptures(false) || p.unicodeMode() {
			p.advanceBy(2)
			if p.current != '<' {
				p.fail(invalidNamedReference)
			}
			p.advance()
			name := p.parseGroupName()
			if n := p.addReference(p.state.insideNamed(name), nil); n != nil {
				p.references = append(p.references, namedReference{name, n})
			}
			return
		}
	case 'p', 'P':
		if class, ok := p.parseCharacterClassEscape(false); ok {
			if p.flags.unicodeSets {
				p.builder().addTerm(newGroup(class.node()))
				return
			}
			if p.ignoreCase() {
				class.set = closeOverCase(class.set, true)
			}
			p.builder().addClass(class.node())
			return
		}
	}
	if class, ok := p.parseCharacterClassEscape(false); ok {
		p.builder().addClass(class.node())
		return
	}
	p.builder().addCharacter(p.parseCharacterEscape(false))
}

// addReference adds a reference and returns its node. A reference to a group
// from inside it always matches the empty string, so that it needs none.
func (p *parser) addReference(inside bool, groups []int) *node {
	if inside {
		p.builder().ignoredAtom = true
		return nil
	}
	n := &node{kind: referenceNode, groups: groups, ignoreCase: p.ignoreCase(), maxLength: infinity, depth: 1}
	p.builder().addTerm(n)
	return n
}

func (s *groupState) insideCapture(index int) bool {
	for ; s != nil; s = s.parent {
		if s.kind == captureGroup && s.captureIndex == index {
			return true
		}
	}
	return false
}

func (s *groupState) insideNamed(name string) bool {
	for ; s != nil; s = s.parent {
		if s.name == name {
			return true
		}
	}
	return false
}

// parseBackReference consumes a decimal escape that refers to a capture group.
func (p *parser) parseBackReference() (index int, ok bool) {
	start := p.position()
	value := int(p.next() - '0')
	p.advanceBy(2)
	for isDigit(p.current) {
		value = 10*value + int(p.current-'0')
		if value > maxCaptures {
			p.reset(start)
			return 0, false
		}
		p.advance()
	}
	if value > p.capturesStarted {
		if !p.scannedForCaptures {
			p.scanForCaptures(false)
		}
		if value > p.captureCount {
			p.reset(start)
			return 0, false
		}
	}
	return value, true
}

// parseIntervalQuantifier parses {n}, {n,} or {n,m}, or consumes nothing.
func (p *parser) parseIntervalQuantifier() (low, high int, ok bool) {
	start := p.position()
	p.advance()
	if !isDigit(p.current) {
		p.reset(start)
		return 0, 0, false
	}
	low = p.parseQuantity()
	high = low
	if p.current == ',' {
		p.advance()
		if p.current == '}' {
			high = infinity
		} else {
			high = p.parseQuantity()
		}
	}
	if p.current != '}' {
		p.reset(start)
		return 0, 0, false
	}
	p.advance()
	return low, high, true
}

func (p *parser) parseQuantity() int {
	n := 0
	for ; isDigit(p.current); p.advance() {
		digit := int(p.current - '0')
		if n > (infinity-digit)/10 {
			n = infinity
		} else {
			n = 10*n + digit
		}
	}
	return n
}

func (p *parser) parseOctal() rune {
	value := p.current - '0'
	p.advance()
	if isOctal(p.current) {
		value = value*8 + p.current - '0'
		p.advance()
		if value < 32 && isOctal(p.current) {
			value = value*8 + p.current - '0'
			p.advance()
		}
	}
	return value
}

func (p *parser) parseHexEscape(length int) (rune, bool) {
	start := p.position()
	var value rune
	for range length {
		d := hexValue(p.current)
		if d < 0 {
			p.reset(start)
			return 0, false
		}
		value = value*16 + d
		p.advance()
	}
	return value, true
}

// parseUnicodeEscape parses what follows \u.
func (p *parser) parseUnicodeEscape() (rune, bool) {
	start := p.position()
	if p.current == '{' && p.unicodeMode() {
		p.advance()
		var value rune
		digits := 0
		for d := hexValue(p.current); d >= 0; d = hexValue(p.current) {
			value = value*16 + d
			if value > 0x10FFFF {
				p.reset(start)
				return 0, false
			}
			digits++
			p.advance()
		}
		if digits == 0 || p.current != '}' {
			p.reset(start)
			return 0, false
		}
		p.advance()
		return value, true
	}
	value, ok := p.parseHexEscape(4)
	if ok && p.unicodeMode() && isLead(value) && p.current == '\\' {
		start = p.position()
		if p.next() == 'u' {
			p.advanceBy(2)
			if trail, ok := p.parseHexEscape(4); ok && isTrail(trail) {
				return utf16.DecodeRune(value, trail), true
			}
		}
		p.reset(start)
	}
	return value, ok
}

func isSyntaxCharacterOrSlash(c rune) bool {
	return c < 0x80 && strings.ContainsRune(`^$\.*+?()[]{}|/`, c)
}

func isClassSetReservedPunctuator(c rune) bool {
	return c < 0x80 && strings.ContainsRune("&-!#%,:;<=>@`~", c)
}

// parseCharacterEscape parses an escape that denotes a single character.
func (p *parser) parseCharacterEscape(inClass bool) rune {
	p.advance()
	c := p.current
	switch c {
	case 'f', 'n', 'r', 't', 'v':
		p.advance()
		return map[rune]rune{'f': '\f', 'n': '\n', 'r': '\r', 't': '\t', 'v': '\v'}[c]
	case 'c':
		control := p.next()
		letter := control &^ 0x20
		if 'A' <= letter && letter <= 'Z' {
			p.advanceBy(2)
			return control & 0x1F
		}
		if p.unicodeMode() {
			p.fail(invalidUnicodeEscape)
		}
		if inClass && (isDigit(control) || control == '_') {
			p.advanceBy(2)
			return control & 0x1F
		}
		return '\\' // the c that follows is a literal of its own
	case '0', '1', '2', '3', '4', '5', '6', '7':
		if c == '0' && !isDigit(p.next()) {
			p.advance()
			return 0
		}
		if p.unicodeMode() {
			p.fail(invalidDecimalEscape)
		}
		return p.parseOctal()
	case 'x':
		p.advance()
		if value, ok := p.parseHexEscape(2); ok {
			return value
		}
		if p.unicodeMode() {
			p.fail(invalidEscape)
		}
		return 'x'
	case 'u':
		p.advance()
		if value, ok := p.parseUnicodeEscape(); ok {
			return value
		}
		if p.unicodeMode() {
			p.fail(invalidUnicodeEscape)
		}
		return 'u'
	}
	if p.flags.unicodeSets && inClass && isClassSetReservedPunctuator(c) {
		p.advance()
		return c
	}
	if p.unicodeMode() {
		if !isSyntaxCharacterOrSlash(c) {
			p.fail(invalidEscape)
		}
		p.advance()
		return c
	}
	p.advance()
	if c == 'k' && p.patternHasNamedCaptures(inClass) {
		p.fail(invalidEscape)
	}
	return c
}

// parseCharacterClassEscape parses \d, \s, \w, \p{} and their negations, if
// that is what the backslash at the cursor starts.
func (p *parser) parseCharacterClassEscape(inClass bool) (class classValue, ok bool) {
	next := p.next()
	switch next {
	case 'd', 'D':
		class.set = digits
	case 's', 'S':
		class.set = whiteSpace
	case 'w', 'W':
		class.set = wordCharacters
		if p.unicodeMode() && p.ignoreCase() {
			class.set = wordCharactersIgnoreCase
		}
	case 'p', 'P':
		if !p.unicodeMode() {
			return classValue{}, false
		}
		p.advanceBy(2)
		return p.parseProperty(next == 'P', inClass), true
	default:
		return classValue{}, false
	}
	if next < 'a' {
		class.set = class.set.complement()
	}
	class.maxLength = maxCodePointLength
	p.advanceBy(2)
	return class, true
}

func (p *parser) parseProperty(negate, inClass bool) (class classValue) {
	invalid := invalidPropertyName
	if inClass {
		invalid = invalidClassPropertyName
	}
	name, value, hasValue, ok := p.parsePropertyName()
	if !ok {
		p.fail(invalid)
	}
	data := loadUnicodeData()
	if class.set, ok = data.lookup(name, value, hasValue); !ok {
		property, ok := data.strings[name]
		if !ok || hasValue || negate || !p.flags.unicodeSets {
			p.fail(invalid)
		}
		class.set = property.set
		class.mayContainStrings = true
		for _, s := range property.strings {
			b := p.newTreeBuilder(p.state.flags)
			var key []rune
			for _, c := range s {
				b.addCharacter(c)
				key = append(key, p.foldInString(c))
			}
			class.addString(key, b.finish())
		}
	}
	if p.flags.unicodeSets && p.ignoreCase() { // flag u folds the complement
		class.set = closeOverCase(class.set, true)
	}
	if negate {
		class.set = class.set.complement()
	}
	if len(class.set) > 0 {
		class.maxLength = max(class.maxLength, maxCodePointLength)
	}
	return class
}

func (p *parser) parsePropertyName() (name, value string, hasValue, ok bool) {
	if p.current != '{' {
		return "", "", false, false
	}
	read := func(stopAtEquals bool) (string, bool) {
		var b []byte
		for p.advance(); p.current != '}' && !(stopAtEquals && p.current == '='); p.advance() {
			c := byte(p.current) // V8 truncates to char as well
			if c != '_' && !isDigit(rune(c)) && !('a' <= c|0x20 && c|0x20 <= 'z') || p.nextPos >= len(p.input) {
				return "", false
			}
			b = append(b, c)
		}
		return string(b), true
	}
	if name, ok = read(true); ok && p.current == '=' {
		hasValue = true
		value, ok = read(false)
	}
	if ok {
		p.advance()
	}
	return name, value, hasValue, ok
}
