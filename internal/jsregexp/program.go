package jsregexp

import (
	"cmp"
	"slices"
)

type opcode uint8

const (
	opFail          opcode = iota
	opMatch                // end of the pattern
	opJump                 // to target
	opSplit                // try the next instruction, then target; in reverse if lazy
	opUnit                 // unit
	opSet                  // set, against a code unit
	opCodePointSet         // set, against a code point
	opRun                  // set, greedily min to max times; followed by its opRunRetry
	opRunRetry             // set
	opSetRegister          // register to the position
	opClear                // registers register to target-1 to -1
	opResetCounter         // counter to 0
	opLoop                 // the body follows, target is the exit; counter, min, max, lazy
	opEndIteration         // target is the opLoop; counter, min, register holds the start
	opLookaround           // register, target follows a negative one
	opLookaroundEnd        // register, negative
	opReference            // to the capture group whose start is register
	opTextStart
	opTextEnd
	opLineStart
	opLineEnd
	opWordBoundary    // set is \w
	opNotWordBoundary // set is \w
)

// instruction is an instruction of the backtracking matcher.
type instruction struct {
	op         opcode
	backward   bool // reads towards the start of the string
	lazy       bool
	negative   bool
	ignoreCase bool
	unicode    bool // the pattern has flag u or v
	unit       uint16
	target     int32
	register   int32
	counter    int32
	min, max   int32
	set        *matchSet
}

// noRegister marks a loop without a counter, because its bounds need none, or
// without a register for the start of an iteration, because it always advances.
const noRegister = -1

// program is a pattern compiled for the matcher. Registers 2n and 2n+1 hold the
// start and end of capture group n, and -1 while it has not matched. Those of
// group 0, which the matcher returns itself, are unused.
type program struct {
	code         []instruction
	captureCount int // including the whole match
	registers    int
	unicodeMode  bool
	// startOnly is set if a match can only start at the start of the string.
	startOnly bool
	// maxFromEnd is how far from the end of the string V8 starts to search if
	// every match ends there, or infinity.
	maxFromEnd int
}

// maxBackSearch is V8's kMaxBacksearchLimit.
const maxBackSearch = 1024

// matchSet is a code point set with a table for ASCII.
type matchSet struct {
	ascii  [2]uint64
	ranges codePointSet
}

func newMatchSet(set codePointSet) *matchSet {
	s := &matchSet{ranges: set}
	for _, r := range set.intersect(codePointSet{{0, 0x7F}}) {
		for c := r.from; c <= r.to; c++ {
			s.ascii[c/64] |= 1 << (c % 64)
		}
	}
	return s
}

func (s *matchSet) contains(c rune) bool {
	if c < 0x80 {
		return s.ascii[c/64]&(1<<(c%64)) != 0
	}
	return s.ranges.contains(c)
}

type programCompiler struct {
	program
	backward bool // inside a lookbehind
}

func compileProgram(tree *node, captureCount int, unicodeMode bool) program {
	c := &programCompiler{program: program{
		captureCount: captureCount,
		registers:    2 * captureCount,
		unicodeMode:  unicodeMode,
		startOnly:    tree.startsAtTextStart(),
		maxFromEnd:   infinity,
	}}
	if !c.startOnly && tree.maxLength < maxBackSearch && tree.endsAtTextEnd() {
		c.maxFromEnd = tree.maxLength
	}
	c.compile(tree)
	c.emit(instruction{op: opMatch})
	return c.program
}

func (c *programCompiler) emit(i instruction) int {
	i.backward = c.backward
	i.unicode = c.unicodeMode
	c.code = append(c.code, i)
	return len(c.code) - 1
}

func (c *programCompiler) here() int32 { return int32(len(c.code)) }

func (c *programCompiler) patch(i int) { c.code[i].target = c.here() }

func (c *programCompiler) allocate(registers int) int32 {
	first := c.registers
	c.registers += registers
	return int32(first)
}

func (c *programCompiler) compile(n *node) {
	switch n.kind {
	case emptyNode:
	case literalNode:
		units := n.units
		if c.backward {
			units = slices.Clone(units)
			slices.Reverse(units)
		}
		for _, u := range units {
			c.emit(c.unitInstruction(u, n.ignoreCase))
		}
	case classNode:
		c.emit(c.setInstruction(n.set))
	case textNode, sequenceNode:
		if c.backward {
			for _, part := range slices.Backward(n.nodes) {
				c.compile(part)
			}
			break
		}
		for _, part := range n.nodes {
			c.compile(part)
		}
	case disjunctionNode:
		alternatives := n.nodes
		if c.backward {
			alternatives = lookbehindOrder(alternatives, c.unicodeMode)
		}
		var ends []int
		for i, alternative := range alternatives {
			if i == len(alternatives)-1 {
				c.compile(alternative)
				break
			}
			split := c.emit(instruction{op: opSplit})
			c.compile(alternative)
			ends = append(ends, c.emit(instruction{op: opJump}))
			c.patch(split)
		}
		for _, end := range ends {
			c.patch(end)
		}
	case captureNode:
		first, last := int32(2*n.index), int32(2*n.index+1)
		if c.backward {
			first, last = last, first
		}
		c.emit(instruction{op: opSetRegister, register: first})
		c.compile(n.body)
		c.emit(instruction{op: opSetRegister, register: last})
	case groupNode:
		c.compile(n.body)
	case lookaroundNode:
		outer := c.backward
		c.backward = n.behind
		register := c.allocate(2)
		start := c.emit(instruction{op: opLookaround, register: register, negative: n.negative})
		c.compile(n.body)
		c.emit(instruction{op: opLookaroundEnd, register: register, negative: n.negative})
		c.patch(start)
		c.backward = outer
	case quantifierNode:
		c.compileQuantifier(n)
	case referenceNode:
		// At most one of several groups with the same name has matched, and a
		// group that has not matches the empty string.
		for _, group := range n.groups {
			c.emit(instruction{op: opReference, register: int32(2 * group), ignoreCase: n.ignoreCase})
		}
	case textStartNode:
		c.emit(instruction{op: opTextStart})
	case textEndNode:
		c.emit(instruction{op: opTextEnd})
	case lineStartNode:
		c.emit(instruction{op: opLineStart})
	case lineEndNode:
		c.emit(instruction{op: opLineEnd})
	case wordBoundaryNode, notWordBoundaryNode:
		op, word := opWordBoundary, wordCharacters
		if n.kind == notWordBoundaryNode {
			op = opNotWordBoundary
		}
		if c.unicodeMode && n.ignoreCase {
			word = wordCharactersIgnoreCase
		}
		c.emit(instruction{op: op, set: newMatchSet(word)})
	}
}

func (c *programCompiler) unitInstruction(unit uint16, ignoreCase bool) instruction {
	if ignoreCase {
		if set := caseEquivalents(rune(unit), c.unicodeMode); len(set) > 1 || set[0].from != set[0].to {
			return instruction{op: opSet, set: newMatchSet(set)}
		}
	}
	return instruction{op: opUnit, unit: unit}
}

func (c *programCompiler) setInstruction(set codePointSet) instruction {
	switch {
	case len(set) == 0:
		return instruction{op: opFail}
	case c.unicodeMode && needsCodePoints(set):
		return instruction{op: opCodePointSet, set: newMatchSet(set)}
	}
	return instruction{op: opSet, set: newMatchSet(set)}
}

// singleCharacter returns the set that n matches one member of, if that is all
// n does.
func singleCharacter(n *node, unicodeMode bool) (codePointSet, bool) {
	for n.kind == groupNode {
		n = n.body
	}
	switch {
	case n.kind == classNode:
		return n.set, true
	case n.kind == literalNode && len(n.units) == 1:
		c := rune(n.units[0])
		if n.ignoreCase {
			return caseEquivalents(c, unicodeMode), true
		}
		return codePointSet{{c, c}}, true
	}
	return nil, false
}

func (c *programCompiler) compileQuantifier(n *node) {
	if n.max == 0 {
		return
	}
	if set, ok := singleCharacter(n.body, c.unicodeMode); ok && len(set) > 0 && !n.lazy && !c.backward {
		run := instruction{op: opRun, set: newMatchSet(set), min: int32(n.min), max: int32(n.max)}
		c.emit(run)
		run.op = opRunRetry
		c.emit(run)
		return
	}
	if n.min == 1 && n.max == 1 {
		c.compile(n.body)
		return
	}
	loop := instruction{op: opLoop, counter: noRegister, min: int32(n.min), max: int32(n.max), lazy: n.lazy}
	end := instruction{op: opEndIteration, counter: noRegister, register: noRegister, min: loop.min}
	advances := n.body.minLength > 0
	if !advances {
		end.register = c.allocate(1)
	}
	if n.min == 0 && n.max == 1 {
		split := c.emit(instruction{op: opSplit, lazy: n.lazy})
		if !advances {
			c.emit(instruction{op: opSetRegister, register: end.register})
		}
		c.compile(n.body)
		if !advances { // an empty iteration does not count
			end.target = c.here() + 1
			c.emit(end)
		}
		c.patch(split)
		return
	}
	entry := -1
	switch {
	case n.min == 0 && n.max == infinity:
	case n.min == 1 && n.max == infinity && advances:
		entry = c.emit(instruction{op: opJump}) // to the body
	default:
		loop.counter = c.allocate(1)
		end.counter = loop.counter
		c.emit(instruction{op: opResetCounter, counter: loop.counter})
	}
	start := c.emit(loop)
	if entry >= 0 {
		c.patch(entry)
	}
	if groups := n.body.captures; groups.to > 0 {
		c.emit(instruction{op: opClear, register: int32(2 * groups.from), target: int32(2*groups.to + 2)})
	}
	if !advances {
		c.emit(instruction{op: opSetRegister, register: end.register})
	}
	c.compile(n.body)
	end.target = int32(start)
	c.emit(end)
	c.patch(start)
}

// lookbehindOrder returns alternatives in the order in which V8 tries them when
// it reads backwards. V8 sorts literals by their first character and factors
// out common prefixes. That does not matter to a match that reads forwards, but
// it does to one that starts at the ends of the literals.
func lookbehindOrder(alternatives []*node, unicodeMode bool) []*node {
	if len(alternatives) <= 2 {
		return alternatives
	}
	key := func(literal *node, i int) rune {
		c := rune(literal.units[i])
		if literal.ignoreCase {
			return foldCase(c, unicodeMode)
		}
		return c
	}
	first := func(n *node) rune { return key(leadingLiteral(n), 0) }

	sorted := slices.Clone(alternatives)
	for i := 0; i < len(sorted); i++ {
		start := i
		for i < len(sorted) && leadingLiteral(sorted[i]) != nil {
			i++
		}
		slices.SortStableFunc(sorted[start:i], func(a, b *node) int { return cmp.Compare(first(a), first(b)) })
	}

	var out []*node
	for i := 0; i < len(sorted); {
		literal := leadingLiteral(sorted[i])
		end := i + 1
		if literal != nil {
			for end < len(sorted) && leadingLiteral(sorted[end]) != nil && first(sorted[end]) == first(sorted[i]) {
				end++
			}
		}
		run := sorted[i:end]
		i = end
		if len(run) <= 2 {
			out = append(out, run...)
			continue
		}
		length := len(literal.units)
		for _, n := range run[1:] {
			other := leadingLiteral(n)
			length = min(length, len(other.units))
			for k := 1; k < length; k++ {
				if key(literal, k) != key(other, k) {
					length = k
				}
			}
		}
		suffixes := make([]*node, len(run))
		for j, n := range run {
			suffixes[j] = withoutPrefix(n, length)
		}
		prefix := newLiteral(literal.units[:length], literal.ignoreCase)
		out = append(out, newList(sequenceNode, []*node{prefix, newList(disjunctionNode, suffixes)}))
	}
	return out
}

// leadingLiteral returns the literal at the start of a literal or text, or nil.
func leadingLiteral(n *node) *node {
	if n.kind == textNode {
		n = n.nodes[0]
	}
	if n.kind != literalNode {
		return nil
	}
	return n
}

// withoutPrefix removes length characters from the leading literal of n.
func withoutPrefix(n *node, length int) *node {
	literal := leadingLiteral(n)
	var parts []*node
	if len(literal.units) > length {
		parts = append(parts, newLiteral(literal.units[length:], literal.ignoreCase))
	}
	if n.kind == textNode {
		parts = append(parts, n.nodes[1:]...)
	}
	return joinNodes(textNode, parts)
}
