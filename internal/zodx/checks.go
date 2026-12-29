package zodx

import (
	"math"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// check inspects or rewrites the value of a result and adds its issues.
type check struct {
	ofLength bool // runs for any value that has a length, even one of a wrong type
	run      func(r *Result)
}

func hasLength(v jsonx.Value) bool {
	switch v := v.(type) {
	case string, *jsonx.Array:
		return true
	case *jsonx.Object:
		return v.Has("length")
	}
	return false
}

// lengthOf measures a value for which hasLength is true. Unit is empty for
// objects, whose length is just a member.
func lengthOf(v jsonx.Value) (length float64, origin, unit string) {
	switch v := v.(type) {
	case string:
		return float64(codePointLen(v)), "string", "characters"
	case *jsonx.Array:
		return float64(v.Len()), "array", "items"
	}
	return ToNumber(v.(*jsonx.Object).Field("length")), "unknown", ""
}

// codePointLen counts a lone surrogate as one character.
func codePointLen(s string) int {
	n := 0
	for i := range len(s) {
		if s[i]&0xC0 != 0x80 {
			n++
		}
	}
	return n
}

func minLength(limit int, message []string) check {
	return check{ofLength: true, run: func(r *Result) {
		if length, origin, unit := lengthOf(r.Value); !(length >= float64(limit)) {
			r.Issues = append(r.Issues, bound("too_small", "minimum", origin, float64(limit), true, unit, message))
		}
	}}
}

func maxLength(limit int, message []string) check {
	return check{ofLength: true, run: func(r *Result) {
		if length, origin, unit := lengthOf(r.Value); !(length <= float64(limit)) {
			r.Issues = append(r.Issues, bound("too_big", "maximum", origin, float64(limit), true, unit, message))
		}
	}}
}

// numberCheck reports the issue unless accept returns true.
func numberCheck(accept func(n float64) bool, issue Issue) check {
	return check{run: func(r *Result) {
		if !accept(r.Value.(jsonx.Number).Float64()) {
			r.Issues = append(r.Issues, issue)
		}
	}}
}

// bound describes a violated limit. Unit is empty if the value itself, not its
// size, is limited.
func bound(code, member, origin string, limit float64, inclusive bool, unit string, message []string) Issue {
	issue := newIssue(continuable, boundMessage(code, origin, limit, inclusive, unit),
		jsonx.M("origin", origin), jsonx.M("code", code), jsonx.M(member, jsonx.Float(limit)), jsonx.M("inclusive", inclusive))
	issue.Message = first(message)
	return issue
}

func boundMessage(code, origin string, limit float64, inclusive bool, unit string) string {
	text, operator := "Too small: expected ", ">"
	if code == "too_big" {
		text, operator = "Too big: expected ", "<"
	}
	if inclusive {
		operator += "="
	}
	text += origin
	if unit == "" {
		return text + " to be " + operator + jsonx.FormatFloat(limit)
	}
	return text + " to have " + operator + jsonx.FormatFloat(limit) + " " + unit
}

func first(message []string) string {
	if len(message) == 0 {
		return ""
	}
	return message[0]
}

const maxSafeInteger = 1<<53 - 1

func intCheck(message []string) check {
	return check{run: func(r *Result) {
		n := r.Value.(jsonx.Number).Float64()
		var issue Issue
		unsafe := func(code, member string, limit float64) Issue {
			return newIssue(continuable, boundMessage(code, "int", limit, true, ""),
				jsonx.M("code", code), jsonx.M(member, jsonx.Float(limit)),
				jsonx.M("note", "Integers must be within the safe integer range."),
				jsonx.M("origin", "int"), jsonx.M("inclusive", true))
		}
		switch {
		case n != math.Trunc(n):
			issue = newIssue(fatal, typeMessage("int", r.Value),
				jsonx.M("expected", "int"), jsonx.M("format", "safeint"), jsonx.M("code", "invalid_type"))
		case n > maxSafeInteger:
			issue = unsafe("too_big", "maximum", maxSafeInteger)
		case n < -maxSafeInteger:
			issue = unsafe("too_small", "minimum", -maxSafeInteger)
		default:
			return
		}
		issue.Message = first(message)
		r.Issues = append(r.Issues, issue)
	}}
}

// isMultiple tolerates the rounding errors of a division of doubles.
func isMultiple(n, step float64) bool {
	ratio := n / step
	rounded := math.Floor(ratio)
	if ratio-rounded >= 0.5 {
		rounded++
	}
	return math.Abs(ratio-rounded) < 4*0x1p-52*math.Max(math.Abs(ratio), 1)
}

// regExpText is the toString of a JavaScript regular expression without flags.
func regExpText(source string) string {
	var b strings.Builder
	b.WriteByte('/')
	inClass := false
	for i := 0; i < len(source); i++ {
		switch c := source[i]; {
		case c == '\\' && i+1 < len(source):
			b.WriteByte(c)
			i++
		case c == '[':
			inClass = true
		case c == ']':
			inClass = false
		case c == '/' && !inClass:
			b.WriteByte('\\')
		}
		b.WriteByte(source[i])
	}
	b.WriteByte('/')
	return b.String()
}
