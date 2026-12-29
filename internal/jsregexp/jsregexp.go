// Package jsregexp matches JavaScript regular expressions supplied at runtime,
// with the semantics and error messages of V8 (Node 26).
//
// Strings are UTF-8, with lone surrogates in their three-byte WTF-8 form.
// Offsets count UTF-16 code units.
//
// Limits that vary with V8's stack or with the code it generates are not
// reproduced: when it first runs them, V8 also rejects some patterns with tens of
// thousands of characters or with thousands of nested groups. The nesting limit
// of classes with flag v is that of Node with its default stack size.
package jsregexp

import (
	"context"
	"regexp"
)

// SyntaxError is the error JavaScript's RegExp constructor throws.
type SyntaxError struct {
	Message string
}

func (e *SyntaxError) Error() string { return e.Message }

// ErrorName returns the JavaScript class of the error.
func (e *SyntaxError) ErrorName() string { return "SyntaxError" }

// RegExp is a compiled regular expression. It has no mutable state and is safe
// for concurrent use.
type RegExp struct {
	flags      flags
	program    program
	groupNames []string
	linear     *regexp.Regexp // answers Test for ASCII strings, if not nil
}

// Compile is new RegExp(pattern, flags). Every error is a *SyntaxError: the one
// JavaScript throws, or "Regular expression too large" for a pattern nested more
// deeply than any that V8 can run.
func Compile(pattern, flagString string) (*RegExp, error) {
	f, ok := parseFlags(flagString)
	if !ok {
		return nil, &SyntaxError{"Invalid flags supplied to RegExp constructor '" + flagString + "'"}
	}
	parsed, reason := parsePattern(pattern, f)
	if reason != "" {
		return nil, &SyntaxError{"Invalid regular expression: /" + pattern + "/" + f.String() + ": " + reason}
	}
	return &RegExp{
		flags:      f,
		program:    compileProgram(parsed.tree, len(parsed.groupNames), f.unicode || f.unicodeSets),
		groupNames: parsed.groupNames,
		linear:     compileLinear(parsed.tree, f),
	}, nil
}

// Test reports whether s contains a match, starting at offset 0. It returns
// context.Cause(ctx) once ctx is done, and ErrStackOverflow if backtracking
// exhausts its memory.
func (re *RegExp) Test(ctx context.Context, s string) (bool, error) {
	if re.linear != nil && isASCII(s) {
		if ctx.Err() != nil {
			return false, context.Cause(ctx)
		}
		return re.linear.MatchString(s), nil
	}
	groups, err := re.match(ctx, decodeUTF16(s), 0)
	return groups != nil, err
}

// Match is a successful match.
type Match struct {
	// Groups holds the whole match at index 0, then the capture groups.
	Groups []Group
}

// Group is one capture group of a match.
type Group struct {
	Name       string // "" if unnamed
	Matched    bool   // false for a group JavaScript reports as undefined
	Text       string
	Start, End int // UTF-16 offsets
}

// Named returns the text of the group called name. Of several groups that share
// the name it picks the one that took part in the match.
func (m *Match) Named(name string) (text string, matched bool) {
	for _, g := range m.Groups[1:] {
		if g.Name != "" && g.Name == name && g.Matched {
			return g.Text, true
		}
	}
	return "", false
}

// Exec returns the first match in s, or nil. As in JavaScript, lastIndex is
// where the search starts with flag g, the only position tried with flag y, and
// ignored otherwise. Errors are those of Test.
func (re *RegExp) Exec(ctx context.Context, s string, lastIndex int) (*Match, error) {
	units := decodeUTF16(s)
	offsets, err := re.match(ctx, units, lastIndex)
	if err != nil || offsets == nil {
		return nil, err
	}
	groups := make([]Group, len(re.groupNames))
	for i := range groups {
		groups[i].Name = re.groupNames[i]
		if start, end := int(offsets[2*i]), int(offsets[2*i+1]); start >= 0 {
			groups[i].Matched, groups[i].Start, groups[i].End = true, start, end
			groups[i].Text = encodeWTF8(units[start:end])
		}
	}
	return &Match{Groups: groups}, nil
}

// match returns the offsets of all groups, or nil without a match.
func (re *RegExp) match(ctx context.Context, units []uint16, lastIndex int) ([]int32, error) {
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	start := 0
	if re.flags.global || re.flags.sticky {
		start = max(lastIndex, 0)
	}
	if start > len(units) {
		return nil, nil
	}
	if !re.flags.sticky {
		start = max(start, len(units)-re.program.maxFromEnd)
	}
	// In Unicode mode, V8 also starts before a surrogate pair if a search from
	// lastIndex would start inside it.
	if re.program.unicodeMode && (re.flags.global || re.flags.sticky) && 0 < start && start < len(units) && isTrail(rune(units[start])) && isLead(rune(units[start-1])) {
		if offsets, err := re.program.match(ctx, units, start-1, re.flags.sticky); offsets != nil || err != nil || !re.flags.sticky {
			return offsets, err
		}
	}
	return re.program.match(ctx, units, start, re.flags.sticky)
}
