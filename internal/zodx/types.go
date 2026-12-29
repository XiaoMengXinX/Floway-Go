package zodx

import (
	"context"
	"math"
	"math/big"
	"regexp"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

// typeName is what messages call the type of v. A raw number is an object to
// Zod.
func typeName(v jsonx.Value) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case *big.Int:
		return "bigint"
	case bool:
		return "boolean"
	case string:
		return "string"
	case *jsonx.Array:
		return "array"
	case jsonx.Number:
		if v.IsRaw() {
			return "object"
		}
		if f := v.Float64(); math.IsNaN(f) || math.IsInf(f, 0) {
			return jsonx.FormatFloat(f)
		}
		return "number"
	}
	if v == jsonx.Undefined {
		return "undefined"
	}
	return "object"
}

func typeMessage(expected string, v jsonx.Value) string {
	return "Invalid input: expected " + expected + ", received " + typeName(v)
}

func invalidType(expected string, v jsonx.Value) Result {
	return Result{Value: v, Issues: []Issue{newIssue(aborting, typeMessage(expected, v),
		jsonx.M("expected", expected), jsonx.M("code", "invalid_type"))}}
}

// scalar returns a schema for the values that accept returns true for.
func scalar(expected string, accept func(v jsonx.Value) bool) *Type {
	return &Type{parse: func(_ context.Context, input jsonx.Value) (Result, error) {
		if !accept(input) {
			return invalidType(expected, input), nil
		}
		return Result{Value: input}, nil
	}}
}

func is[T any](v jsonx.Value) bool {
	_, ok := v.(T)
	return ok
}

// Boolean accepts true and false.
func Boolean() *Type { return scalar("boolean", is[bool]) }

// Null accepts null.
func Null() *Type { return scalar("null", func(v jsonx.Value) bool { return v == nil }) }

// Never accepts nothing. As an optional member it forbids a key.
func Never() *Type { return scalar("never", func(jsonx.Value) bool { return false }) }

// Unknown accepts everything, but an object must have such a member.
func Unknown() *Type { return scalar("unknown", func(jsonx.Value) bool { return true }) }

// Custom accepts the values that accept returns true for. No check runs for
// others.
func Custom(accept func(v jsonx.Value) bool, message string) *Type {
	return &Type{parse: func(_ context.Context, input jsonx.Value) (Result, error) {
		result := Result{Value: input}
		if !accept(input) {
			issue := newIssue(fatal, invalidInput, jsonx.M("code", "custom"))
			issue.Message = message
			result.Issues = []Issue{issue}
		}
		return result, nil
	}}
}

// Literal accepts exactly one string, bool or number.
func Literal(value any) *Type {
	switch v := value.(type) {
	case int:
		value = jsonx.Int(int64(v))
	case float64:
		value = jsonx.Float(v)
	}
	return oneOf([]jsonx.Value{value})
}

// Enum accepts the given strings.
func Enum[S ~string](values ...S) *Type {
	literals := make([]jsonx.Value, len(values))
	for i, value := range values {
		literals[i] = string(value)
	}
	return oneOf(literals)
}

func oneOf(literals []jsonx.Value) *Type {
	quoted := make([]string, len(literals))
	for i, literal := range literals {
		if text, ok := literal.(string); ok {
			quoted[i] = `"` + text + `"`
		} else {
			quoted[i] = StringOf(literal)
		}
	}
	message := "Invalid input: expected " + quoted[0]
	if len(quoted) > 1 {
		message = "Invalid option: expected one of " + strings.Join(quoted, "|")
	}
	return &Type{literals: literals, parse: func(_ context.Context, input jsonx.Value) (Result, error) {
		result := Result{Value: input}
		if !contains(literals, input) {
			result.Issues = []Issue{newIssue(aborting, message,
				jsonx.M("code", "invalid_value"), jsonx.M("values", jsonx.NewArray(literals...)))}
		}
		return result, nil
	}}
}

func contains(literals []jsonx.Value, v jsonx.Value) bool {
	for _, literal := range literals {
		if number, ok := literal.(jsonx.Number); ok {
			other, ok := v.(jsonx.Number)
			if ok && !other.IsRaw() && number.Float64() == other.Float64() {
				return true
			}
		} else if literal == v {
			return true
		}
	}
	return false
}

// StringType is a schema for strings.
type StringType struct{ *Type }

// String accepts strings.
func String() StringType { return StringType{scalar("string", is[string])} }

// Message is [Type.Message].
func (t StringType) Message(message string) StringType { return StringType{t.Type.Message(message)} }

// Min requires a number of Unicode characters.
func (t StringType) Min(length int, message ...string) StringType {
	return StringType{t.with(minLength(length, message))}
}

// Max limits the number of Unicode characters.
func (t StringType) Max(length int, message ...string) StringType {
	return StringType{t.with(maxLength(length, message))}
}

// Trim removes surrounding white space. Later checks see the result.
func (t StringType) Trim() StringType {
	return StringType{t.with(check{run: func(r *Result) { r.Value = jsonx.Trim(r.Value.(string)) }})}
}

// Regex requires a match of pattern, which has to mean the same in JavaScript,
// where the issue says it comes from.
func (t StringType) Regex(pattern *regexp.Regexp, message ...string) StringType {
	text := regExpText(pattern.String())
	issue := newIssue(continuable, "Invalid string: must match pattern "+text,
		jsonx.M("origin", "string"), jsonx.M("code", "invalid_format"), jsonx.M("format", "regex"), jsonx.M("pattern", text))
	issue.Message = first(message)
	return StringType{t.with(check{run: func(r *Result) {
		if !pattern.MatchString(r.Value.(string)) {
			r.Issues = append(r.Issues, issue)
		}
	}})}
}

// WebURL accepts http and https URLs. Surrounding white space is removed, as
// are tabs and line breaks.
func WebURL() *Type {
	invalid := func(note ...jsonx.Member) Issue {
		fields := append([]jsonx.Member{jsonx.M("code", "invalid_format"), jsonx.M("format", "url")}, note...)
		return newIssue(continuable, "Invalid URL", fields...)
	}
	return String().with(check{run: func(r *Result) {
		text := jsonx.Trim(r.Value.(string))
		scheme, _, found := strings.Cut(text, "://")
		if !found || !strings.EqualFold(scheme, "http") && !strings.EqualFold(scheme, "https") {
			r.Issues = append(r.Issues, invalid(jsonx.M("note", "Invalid URL format")))
			return
		}
		if _, err := weburl.Parse(text); err != nil {
			r.Issues = append(r.Issues, invalid())
			return
		}
		r.Value = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(text)
	}})
}

// NumberType is a schema for numbers.
type NumberType struct{ *Type }

// Number accepts finite numbers. Raw numbers are not accepted.
func Number() NumberType {
	return NumberType{&Type{parse: func(_ context.Context, input jsonx.Value) (Result, error) {
		result := Result{Value: input}
		if name := typeName(input); name != "number" {
			result = invalidType("number", input)
			if _, ok := input.(jsonx.Number); ok && name != "object" {
				result.Issues[0] = newIssue(aborting, result.Issues[0].fallback,
					jsonx.M("expected", "number"), jsonx.M("code", "invalid_type"), jsonx.M("received", name))
			}
		}
		return result, nil
	}}}
}

// Message is [Type.Message].
func (t NumberType) Message(message string) NumberType { return NumberType{t.Type.Message(message)} }

// Int requires a safe integer.
func (t NumberType) Int(message ...string) NumberType {
	return NumberType{t.with(intCheck(message))}
}

// Min requires a number ≥ limit.
func (t NumberType) Min(limit float64, message ...string) NumberType {
	return NumberType{t.with(numberCheck(func(n float64) bool { return n >= limit },
		bound("too_small", "minimum", "number", limit, true, "", message)))}
}

// Max requires a number ≤ limit.
func (t NumberType) Max(limit float64, message ...string) NumberType {
	return NumberType{t.with(numberCheck(func(n float64) bool { return n <= limit },
		bound("too_big", "maximum", "number", limit, true, "", message)))}
}

// Positive requires a number > 0.
func (t NumberType) Positive(message ...string) NumberType {
	return NumberType{t.with(numberCheck(func(n float64) bool { return n > 0 },
		bound("too_small", "minimum", "number", 0, false, "", message)))}
}

// NonNegative requires a number ≥ 0.
func (t NumberType) NonNegative(message ...string) NumberType { return t.Min(0, message...) }

// MultipleOf requires a multiple of step, up to rounding errors.
func (t NumberType) MultipleOf(step float64, message ...string) NumberType {
	issue := newIssue(continuable, "Invalid number: must be a multiple of "+jsonx.FormatFloat(step),
		jsonx.M("origin", "number"), jsonx.M("code", "not_multiple_of"), jsonx.M("divisor", jsonx.Float(step)))
	issue.Message = first(message)
	return NumberType{t.with(numberCheck(func(n float64) bool { return isMultiple(n, step) }, issue))}
}
