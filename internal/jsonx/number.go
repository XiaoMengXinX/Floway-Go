package jsonx

import (
	"math"
	"math/big"
	"strconv"
	"strings"
)

// maxSafeInteger is JavaScript's Number.MAX_SAFE_INTEGER.
const maxSafeInteger = 1<<53 - 1

// Number is a JSON number: either a double, or a raw token kept because its
// text would not survive a round trip through a double (1.0, 1e999,
// 9007199254740993). The zero value is the double 0. Use == only to compare
// representations; [Equal] compares by text.
type Number struct {
	raw   string // token text, or "" for a double
	value float64
}

// Float returns f as a Number. Non-finite values encode as null.
func Float(f float64) Number { return Number{value: f} }

// Int returns i as a double when that prints the same digits, and otherwise as
// a raw token.
func Int(i int64) Number {
	if i >= -maxSafeInteger && i <= maxSafeInteger {
		return Number{value: float64(i)}
	}
	return tokenNumber(strconv.FormatInt(i, 10))
}

// BigInt is [Int] for arbitrary precision.
func BigInt(i *big.Int) Number { return tokenNumber(i.String()) }

// RawNumber returns a raw Number for text, which must be exactly one JSON
// number token without surrounding white space.
func RawNumber(text string) (Number, error) {
	value, err := RawJSON(text)
	if err != nil {
		return Number{}, err
	}
	number, ok := value.(Number)
	if !ok {
		return Number{}, SyntaxErrorf("Expected a JSON number token, got %s", text)
	}
	return number, nil
}

// RawJSONValue holds a validated non-numeric primitive token.
type RawJSONValue struct{ text string }

// RawJSON preserves a single primitive token verbatim. Numeric tokens use Number.
func RawJSON(text string) (Value, error) {
	if text == "" {
		return nil, SyntaxErrorf("Invalid value for JSON.rawJSON")
	}
	p := parser{text: text}
	if strings.IndexByte(" \t\n\r{[", text[0]) >= 0 {
		return nil, p.unexpectedToken(0)
	}
	value, _, err := p.startValue()
	if err != nil {
		return nil, err
	}
	if p.pos != len(text) {
		return nil, SyntaxErrorf("Invalid value for JSON.rawJSON")
	}
	if number, ok := value.(Number); ok {
		return Number{raw: text, value: number.value}, nil
	}
	return RawJSONValue{text}, nil
}

// RawJSONText returns the original token of a raw value.
func RawJSONText(v Value) (string, bool) {
	switch v := v.(type) {
	case RawJSONValue:
		return v.text, v.text != ""
	case Number:
		return v.raw, v.IsRaw()
	}
	return "", false
}

func IsRawJSON(v Value) bool { _, ok := RawJSONText(v); return ok }

// tokenNumber converts a valid number token, keeping its text only if needed.
func tokenNumber(token string) Number {
	// The only possible error is ErrRange, for which the result is ±Inf.
	value, _ := strconv.ParseFloat(token, 64)
	if numberTokenNeedsRaw(token, value) {
		return Number{raw: token, value: value}
	}
	return Number{value: value}
}

func numberTokenNeedsRaw(token string, value float64) bool {
	if value == 0 {
		return token != "0"
	}
	var scratch [32]byte
	return math.IsInf(value, 0) || string(appendFloat(scratch[:0], value)) != token
}

// IsRaw reports whether n keeps its original token.
func (n Number) IsRaw() bool { return n.raw != "" }

// Float64 returns the nearest double, which is infinite for tokens such as
// 1e999.
func (n Number) Float64() float64 { return n.value }

// String returns the raw token, or the double as JavaScript's String prints it.
func (n Number) String() string {
	if n.raw != "" {
		return n.raw
	}
	return FormatFloat(n.value)
}

// SafeInteger returns the exact integer value of n, which may be written with a
// fraction or exponent. ok is false if n is not an integer or exceeds 2^53-1 in
// magnitude.
func (n Number) SafeInteger() (value int64, ok bool) {
	if math.Abs(n.value) > maxSafeInteger || n.value != math.Trunc(n.value) {
		return 0, false
	}
	if n.raw != "" && !isExactIntegerToken(n.raw) {
		return 0, false
	}
	return int64(n.value), true
}

// isExactIntegerToken decides without rounding whether a number token denotes
// an integer.
func isExactIntegerToken(token string) bool {
	mantissa, exponentText := token, "0"
	if at := strings.IndexAny(token, "eE"); at >= 0 {
		mantissa, exponentText = token[:at], token[at+1:]
	}
	integer, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(integer, "-") + fraction
	significant := strings.TrimRight(digits, "0")
	if significant == "" {
		return true
	}
	// An exponent beyond the double range becomes ±Inf and still compares right.
	exponent, _ := strconv.ParseFloat(exponentText, 64)
	return exponent-float64(len(fraction))+float64(len(digits)-len(significant)) >= 0
}

// FormatFloat is JavaScript's String(number).
func FormatFloat(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	var scratch [32]byte
	return string(appendFloat(scratch[:0], f))
}

func appendFloat(dst []byte, f float64) []byte {
	abs := math.Abs(f)
	if abs <= maxSafeInteger && f == math.Trunc(f) {
		return strconv.AppendInt(dst, int64(f), 10)
	}
	if abs >= 1e-6 && abs < 1e21 {
		return strconv.AppendFloat(dst, f, 'f', -1, 64)
	}
	dst = strconv.AppendFloat(dst, f, 'e', -1, 64)
	// Go pads the exponent to two digits.
	if n := len(dst); dst[n-2] == '0' && (dst[n-3] == '-' || dst[n-3] == '+') {
		dst[n-2] = dst[n-1]
		dst = dst[:n-1]
	}
	return dst
}

// IsNumber reports whether v is a Number, finite or not.
func IsNumber(v Value) bool {
	_, ok := v.(Number)
	return ok
}

// IsRawNumber reports whether v is a Number that keeps its original token.
func IsRawNumber(v Value) bool {
	n, ok := v.(Number)
	return ok && n.IsRaw()
}

// ReadFinite returns the double value of v if v is a finite number.
func ReadFinite(v Value) (float64, bool) {
	n, ok := v.(Number)
	if !ok || math.IsInf(n.value, 0) || math.IsNaN(n.value) {
		return 0, false
	}
	return n.value, true
}

// ReadSafeInteger returns the value of v if v is a number for which
// [Number.SafeInteger] succeeds.
func ReadSafeInteger(v Value) (int64, bool) {
	n, ok := v.(Number)
	if !ok {
		return 0, false
	}
	return n.SafeInteger()
}

// RequireFinite is [ReadFinite] with a RangeError naming label on failure.
// Pass Undefined for a missing value.
func RequireFinite(v Value, label string) (float64, error) {
	f, ok := ReadFinite(v)
	if !ok {
		return 0, RangeErrorf("%s must be a finite number: %s", label, describeInvalidNumber(v))
	}
	return f, nil
}

// RequireSafeInteger is [ReadSafeInteger] with a RangeError on failure.
func RequireSafeInteger(v Value, label string) (int64, error) {
	i, ok := ReadSafeInteger(v)
	if !ok {
		return 0, RangeErrorf("%s must be a safe integer: %s", label, describeInvalidNumber(v))
	}
	return i, nil
}

// RequireNonNegativeSafeInteger is [RequireSafeInteger] for values ≥ 0.
func RequireNonNegativeSafeInteger(v Value, label string) (int64, error) {
	i, ok := ReadSafeInteger(v)
	if !ok || i < 0 {
		return 0, RangeErrorf("%s must be a non-negative safe integer: %s", label, describeInvalidNumber(v))
	}
	return i, nil
}

// ParseNumber returns v unchanged, raw or not, if it is a finite number.
func ParseNumber(v Value, field string) (Number, error) {
	if _, ok := ReadFinite(v); !ok {
		return Number{}, &numberFieldError{field}
	}
	return v.(Number), nil
}

type numberFieldError struct{ field string }

func (e *numberFieldError) Error() string { return e.field + " must be a finite number" }

func describeInvalidNumber(v Value) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case undefined:
		return "undefined"
	case bool:
		return strconv.FormatBool(v)
	case string:
		return v
	case Number:
		return v.String()
	case *big.Int:
		return v.String()
	case *Array:
		return "[object Array]"
	case []byte:
		return "[object Uint8Array]"
	}
	return "[object Object]"
}
