package jsregexp

import (
	"fmt"
	"regexp"
	"strings"
)

// compileLinear translates a pattern to a Go regexp that matches the same ASCII
// strings, or returns nil if the pattern uses lookarounds, backreferences or
// multiline anchors.
//
// Any other pattern describes a regular language, and whether some substring
// belongs to it does not depend on the order in which an engine tries
// alternatives. Go decides that in linear time. The two engines may still
// choose different matches, so the result only answers whether there is one.
func compileLinear(tree *node, f flags) *regexp.Regexp {
	t := linearTranslator{unicodeMode: f.unicode || f.unicodeSets}
	if f.sticky {
		t.WriteString(`\A`)
	}
	if !t.translate(tree) {
		return nil
	}
	re, err := regexp.Compile(t.String())
	if err != nil { // Go limits repetition counts and nesting
		return nil
	}
	return re
}

// linearTranslator writes Go syntax for a tree. It spells out everything it
// takes from the pattern, and each node as a single operand.
type linearTranslator struct {
	strings.Builder
	unicodeMode bool
}

func (t *linearTranslator) translate(n *node) bool {
	switch n.kind {
	case emptyNode:
		t.WriteString("(?:)")
	case literalNode:
		t.WriteString("(?:")
		for _, u := range n.units {
			c := rune(u)
			if n.ignoreCase {
				t.writeSet(caseEquivalents(c, t.unicodeMode))
			} else {
				t.writeSet(codePointSet{{c, c}})
			}
		}
		t.WriteByte(')')
	case classNode:
		t.writeSet(n.set)
	case textNode, sequenceNode, disjunctionNode:
		t.WriteString("(?:")
		for i, part := range n.nodes {
			if n.kind == disjunctionNode && i > 0 {
				t.WriteByte('|')
			}
			if !t.translate(part) {
				return false
			}
		}
		t.WriteByte(')')
	case captureNode, groupNode:
		return t.translate(n.body)
	case quantifierNode:
		t.WriteString("(?:")
		if !t.translate(n.body) {
			return false
		}
		switch {
		case n.max < infinity:
			fmt.Fprintf(t, "{%d,%d})", n.min, n.max)
		case n.min == 0:
			t.WriteString("*)")
		case n.min == 1:
			t.WriteString("+)")
		default:
			fmt.Fprintf(t, "{%d,})", n.min)
		}
	case textStartNode:
		t.WriteString(`\A`)
	case textEndNode:
		t.WriteString(`\z`)
	case wordBoundaryNode:
		t.WriteString(`\b`)
	case notWordBoundaryNode:
		t.WriteString(`\B`)
	default:
		return false
	}
	return true
}

// writeSet writes the ASCII members of set as a class.
func (t *linearTranslator) writeSet(set codePointSet) {
	set = set.intersect(codePointSet{{0, 0x7F}})
	if len(set) == 0 {
		t.WriteString(`[^\x00-\x{10FFFF}]`)
		return
	}
	t.WriteByte('[')
	for _, r := range set {
		fmt.Fprintf(t, `\x{%x}-\x{%x}`, r.from, r.to)
	}
	t.WriteByte(']')
}
