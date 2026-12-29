package jsregexp

import (
	"math"
	"slices"
	"unicode/utf16"
)

type nodeKind int

const (
	emptyNode           nodeKind = iota
	literalNode                  // units
	classNode                    // set
	textNode                     // nodes, each a literal or a class
	sequenceNode                 // nodes
	disjunctionNode              // nodes
	captureNode                  // body, index
	groupNode                    // body
	lookaroundNode               // body, negative, behind
	quantifierNode               // body, min, max, lazy
	referenceNode                // groups, ignoreCase
	textStartNode                // ^
	textEndNode                  // $
	lineStartNode                // ^ with flag m
	lineEndNode                  // $ with flag m
	wordBoundaryNode             // \b, ignoreCase
	notWordBoundaryNode          // \B, ignoreCase
)

// infinity stands for an unbounded quantity.
const infinity = math.MaxInt32

// node is a part of a parsed pattern. The distinctions between literals, texts
// and sequences are those of V8, whose order of alternatives in a lookbehind
// depends on them.
type node struct {
	kind  nodeKind
	nodes []*node
	body  *node

	units      []uint16
	ignoreCase bool
	set        codePointSet // closed over case and complemented already

	index            int   // number of the capture group
	groups           []int // capture groups a reference may refer to
	negative, behind bool
	min, max         int
	lazy             bool

	minLength, maxLength int          // code units it can match, up to infinity
	captures             captureRange // groups inside, itself included
	depth                int          // levels of nodes, itself included
}

// captureRange is a range of capture group numbers, empty if to is 0.
type captureRange struct{ from, to int }

func (r captureRange) merge(other captureRange) captureRange {
	switch {
	case r.to == 0:
		return other
	case other.to == 0:
		return r
	}
	return captureRange{min(r.from, other.from), max(r.to, other.to)}
}

func addLengths(a, b int) int { return min(a, infinity-b) + b }

func multiplyLength(length, times int) int {
	if times > 0 && length > infinity/times {
		return infinity
	}
	return length * times
}

func newLiteral(units []uint16, ignoreCase bool) *node {
	return &node{kind: literalNode, units: units, ignoreCase: ignoreCase, minLength: len(units), maxLength: len(units), depth: 1}
}

func newClass(set codePointSet) *node {
	return &node{kind: classNode, set: set, minLength: 1, maxLength: maxCodePointLength, depth: 1}
}

func newList(kind nodeKind, nodes []*node) *node {
	n := &node{kind: kind, nodes: nodes}
	if kind == disjunctionNode {
		n.minLength = infinity
	}
	for _, part := range nodes {
		n.depth = max(n.depth, part.depth)
		n.captures = n.captures.merge(part.captures)
		if kind == disjunctionNode {
			n.minLength = min(n.minLength, part.minLength)
			n.maxLength = max(n.maxLength, part.maxLength)
		} else {
			n.minLength = addLengths(n.minLength, part.minLength)
			n.maxLength = addLengths(n.maxLength, part.maxLength)
		}
	}
	n.depth++
	return n
}

// joinNodes returns the node for a list, which needs no node of its own if it
// has fewer than two parts.
func joinNodes(kind nodeKind, nodes []*node) *node {
	switch len(nodes) {
	case 0:
		return &node{kind: emptyNode, depth: 1}
	case 1:
		return nodes[0]
	}
	return newList(kind, nodes)
}

// newParent returns a node that matches what body matches.
func newParent(kind nodeKind, body *node) *node {
	return &node{
		kind: kind, body: body,
		minLength: body.minLength, maxLength: body.maxLength,
		captures: body.captures, depth: body.depth + 1,
	}
}

func newCapture(body *node, index int) *node {
	n := newParent(captureNode, body)
	n.index = index
	n.captures = n.captures.merge(captureRange{index, index})
	return n
}

// newGroup separates body from its surroundings, where the kind of body would
// make a difference.
func newGroup(body *node) *node {
	switch body.kind {
	case emptyNode, literalNode, textNode, lookaroundNode:
		return newParent(groupNode, body)
	}
	return body
}

func newLookaround(body *node, negative, behind bool) *node {
	n := newParent(lookaroundNode, body)
	n.negative, n.behind = negative, behind
	n.minLength, n.maxLength = 0, 0
	return n
}

func newQuantifier(body *node, min, max int, lazy bool) *node {
	n := newParent(quantifierNode, body)
	n.min, n.max, n.lazy = min, max, lazy
	n.minLength = multiplyLength(body.minLength, min)
	n.maxLength = multiplyLength(body.maxLength, max)
	return n
}

// startsAtTextStart reports whether every match of n obviously starts at the
// start of the string.
func (n *node) startsAtTextStart() bool {
	switch n.kind {
	case textStartNode:
		return true
	case sequenceNode:
		for _, part := range n.nodes {
			if part.startsAtTextStart() {
				return true
			}
			if part.maxLength > 0 {
				return false
			}
		}
	case disjunctionNode:
		return !slices.ContainsFunc(n.nodes, func(part *node) bool { return !part.startsAtTextStart() })
	case captureNode, groupNode:
		return n.body.startsAtTextStart()
	case lookaroundNode:
		return !n.negative && !n.behind && n.body.startsAtTextStart()
	}
	return false
}

// endsAtTextEnd reports whether V8 notices that every match of n ends at the end
// of the string.
func (n *node) endsAtTextEnd() bool {
	switch n.kind {
	case textEndNode:
		return true
	case sequenceNode:
		for _, part := range slices.Backward(n.nodes) {
			if part.endsAtTextEnd() {
				return true
			}
			if part.maxLength > 0 {
				return false
			}
		}
	case disjunctionNode:
		return !slices.ContainsFunc(n.nodes, func(part *node) bool { return !part.endsAtTextEnd() })
	case captureNode, groupNode:
		return n.body.endsAtTextEnd()
	}
	return false
}

// treeBuilder collects the parts of a disjunction. It joins characters to
// literals and texts as V8 does.
type treeBuilder struct {
	unicodeMode, ignoreCase bool

	units        []uint16 // characters at the end of text
	text         []*node
	terms        []*node
	alternatives []*node
	// ignoredAtom is set after a reference to a group from inside it, which
	// leaves nothing in the tree but takes a quantifier.
	ignoredAtom bool
}

func (b *treeBuilder) addCharacter(c rune) {
	b.ignoredAtom = false
	switch {
	case !b.unicodeMode:
		b.units = append(b.units, uint16(c))
	case surrogateMin <= c && c <= surrogateMax:
		b.addTerm(newClass(codePointSet{{c, c}}))
	default:
		if b.ignoreCase {
			set := caseEquivalents(c, true)
			alone := len(set) == 1 && set[0].from == set[0].to
			if !alone && set[len(set)-1].to > 0xFFFF {
				b.addTerm(newClass(set))
				return
			}
		}
		if c <= 0xFFFF {
			b.units = append(b.units, uint16(c))
			return
		}
		b.flushUnits()
		lead, trail := utf16.EncodeRune(c)
		b.text = append(b.text, newLiteral([]uint16{uint16(lead), uint16(trail)}, b.ignoreCase))
	}
}

func (b *treeBuilder) addClass(n *node) {
	if b.unicodeMode && (b.ignoreCase || needsCodePoints(n.set)) {
		b.addTerm(n)
		return
	}
	b.ignoredAtom = false
	b.flushUnits()
	b.text = append(b.text, n)
}

// needsCodePoints reports whether matching set in Unicode mode has to look at
// surrogates.
func needsCodePoints(set codePointSet) bool {
	return len(set.intersect(codePointSet{{surrogateMin, surrogateMax}, {0x10000, 0x10FFFF}})) > 0
}

func (b *treeBuilder) addTerm(n *node) {
	b.ignoredAtom = false
	b.flushText()
	b.terms = append(b.terms, n)
}

func (b *treeBuilder) flushUnits() {
	if len(b.units) > 0 {
		b.text = append(b.text, newLiteral(b.units, b.ignoreCase))
		b.units = nil
	}
}

func (b *treeBuilder) flushText() {
	b.flushUnits()
	if len(b.text) > 0 {
		b.terms = append(b.terms, joinNodes(textNode, b.text))
		b.text = nil
	}
}

func (b *treeBuilder) finishAlternative() {
	b.flushText()
	b.alternatives = append(b.alternatives, joinNodes(sequenceNode, b.terms))
	b.terms = nil
}

func (b *treeBuilder) finish() *node {
	b.finishAlternative()
	return joinNodes(disjunctionNode, b.alternatives)
}

// quantify applies a quantifier to what was added last. It returns false if
// that cannot take one.
func (b *treeBuilder) quantify(min, max int, lazy bool) bool {
	if b.ignoredAtom {
		b.ignoredAtom = false
		return true
	}
	var atom *node
	if n := len(b.units); n > 0 {
		atom = newLiteral([]uint16{b.units[n-1]}, b.ignoreCase)
		b.units = b.units[:n-1]
		b.flushText()
	} else if n := len(b.text); n > 0 {
		atom = b.text[n-1]
		b.text = b.text[:n-1]
		b.flushText()
	} else {
		n := len(b.terms)
		atom = b.terms[n-1]
		if atom.kind == lookaroundNode && (b.unicodeMode || atom.behind) {
			return false
		}
		b.terms = b.terms[:n-1]
		if atom.maxLength == 0 {
			if min > 0 {
				b.terms = append(b.terms, atom)
			}
			return true
		}
	}
	b.terms = append(b.terms, newQuantifier(atom, min, max, lazy))
	return true
}
