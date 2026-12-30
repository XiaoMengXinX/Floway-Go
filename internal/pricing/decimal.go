package pricing

import (
	"errors"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// decimalLimits bounds the numbers a function accepts.
type decimalLimits struct {
	inputLength       int // UTF-16 code units
	significantDigits int
	integerDigits     int
	scale             int
	exponent          int // absolute value as written
}

var (
	publicLimits     = decimalLimits{inputLength: 512, significantDigits: 100, integerDigits: 400, scale: 400, exponent: 400}
	arithmeticLimits = decimalLimits{inputLength: 2048, significantDigits: 1000, integerDigits: 1000, scale: 1000, exponent: 400}
)

// divisionScale is the number of decimal places kept by a division.
const divisionScale = 100

var decimalPattern = regexp.MustCompile(`^([+-]?)([0-9]+)(?:[.]([0-9]+))?(?:[eE]([+-]?[0-9]+))?$`)

// decimal is the exact number coefficient / 10^scale.
type decimal struct {
	coefficient *big.Int
	scale       int // never negative
}

// decimalLength reports whether value has a JavaScript length that is zero or
// exceeds limit. Reading length from null or undefined throws.
func decimalLength(value jsonx.Value, limit int) (hasLength, invalid bool, err error) {
	if value == nil {
		return false, false, jsonx.TypeErrorf("Cannot read properties of null (reading 'length')")
	}
	if value == jsonx.Undefined {
		return false, false, jsonx.TypeErrorf("Cannot read properties of undefined (reading 'length')")
	}
	switch v := value.(type) {
	case string:
		n := jsonx.UTF16Len(v)
		return true, n == 0 || n > limit, nil
	case *jsonx.Array:
		n := v.Len()
		return true, n == 0 || n > limit, nil
	case []byte:
		n := len(v)
		return true, n == 0 || n > limit, nil
	case *jsonx.Object:
		if v == nil {
			return false, false, jsonx.TypeErrorf("Cannot read properties of null (reading 'length')")
		}
		if !v.Has("length") {
			return false, false, nil
		}
		invalid, err := propertyLengthInvalid(v.Field("length"), limit)
		return true, invalid, err
	}
	return false, false, nil
}

// propertyLengthInvalid evaluates value.length === 0 || value.length > limit
// with JavaScript's property access, strict equality, and relational coercion.
func propertyLengthInvalid(length jsonx.Value, limit int) (bool, error) {
	if length == nil || length == jsonx.Undefined {
		return false, nil
	}
	switch field := length.(type) {
	case jsonx.Number:
		if field.IsRaw() {
			return false, jsonx.TypeErrorf("Cannot convert object to primitive value")
		}
		f := field.Float64()
		return f == 0 || f > float64(limit), nil
	case *big.Int:
		return field.Cmp(big.NewInt(int64(limit))) > 0, nil
	case string:
		return zodx.ToNumber(field) > float64(limit), nil
	case bool:
		return false, nil
	case *jsonx.Object:
		if field == nil {
			return false, nil
		}
		if field.Has("toString") {
			return false, jsonx.TypeErrorf("Cannot convert object to primitive value")
		}
		return false, nil
	case *jsonx.Array:
		text, err := zodx.ToString(field)
		if err != nil {
			return false, err
		}
		return zodx.ToNumber(text) > float64(limit), nil
	case []byte:
		text, err := zodx.ToString(field)
		if err != nil {
			return false, err
		}
		return zodx.ToNumber(text) > float64(limit), nil
	}
	return false, nil
}

// parseDecimal parses value, converted with JavaScript's String, within limits;
// label names it in errors.
func parseDecimal(value jsonx.Value, label string, limits decimalLimits) (decimal, error) {
	hasLength, invalidLength, err := decimalLength(value, limits.inputLength)
	if err != nil {
		return decimal{}, err
	}
	var description string
	hasDescription := false
	describe := func() (string, error) {
		if !hasDescription {
			text, err := stringify(value)
			if err != nil {
				return "", err
			}
			description, hasDescription = text, true
		}
		return description, nil
	}
	if hasLength && invalidLength {
		description, err := describe()
		if err != nil {
			return decimal{}, err
		}
		return decimal{}, jsonx.TypeErrorf("%s must be a decimal string of at most %d characters: %s", label, limits.inputLength, description)
	}
	text, err := zodx.ToString(value)
	if err != nil {
		return decimal{}, err
	}
	match := decimalPattern.FindStringSubmatch(text)
	if match == nil {
		description, err := describe()
		if err != nil {
			return decimal{}, err
		}
		return decimal{}, jsonx.TypeErrorf("%s must be a decimal string: %s", label, description)
	}
	sign, integer, fraction := match[1], match[2], match[3]
	_, isString := value.(string)
	exponent := 0
	if match[4] != "" {
		var err error
		if exponent, err = strconv.Atoi(match[4]); err != nil || exponent < -limits.exponent || exponent > limits.exponent {
			description, err := describe()
			if err != nil {
				return decimal{}, err
			}
			return decimal{}, jsonx.RangeErrorf("%s exponent must be between -%d and %d: %s", label, limits.exponent, limits.exponent, description)
		}
	}

	digits := strings.TrimLeft(integer+fraction, "0")
	if digits == "" {
		if !isString {
			return decimal{}, jsonx.TypeErrorf("value.startsWith is not a function")
		}
		return decimal{coefficient: new(big.Int)}, nil
	}
	significant := strings.TrimRight(digits, "0")
	// The value is significant * 10^shift.
	shift := exponent - len(fraction) + len(digits) - len(significant)
	if len(significant) > limits.significantDigits {
		description, err := describe()
		if err != nil {
			return decimal{}, err
		}
		return decimal{}, jsonx.RangeErrorf("%s must have at most %d significant digits: %s", label, limits.significantDigits, description)
	}
	if len(significant)+shift > limits.integerDigits || -shift > limits.scale {
		description, err := describe()
		if err != nil {
			return decimal{}, err
		}
		return decimal{}, jsonx.RangeErrorf("%s exceeds the supported %d-digit integer or %d-digit scale: %s", label, limits.integerDigits, limits.scale, description)
	}
	if !isString && sign == "+" {
		return decimal{}, errors.New("[big.js] Invalid number")
	}
	coefficient, _ := new(big.Int).SetString(significant, 10)
	if sign == "-" {
		coefficient.Neg(coefficient)
	}
	if shift >= 0 {
		return decimal{coefficient: coefficient.Mul(coefficient, pow10(shift))}, nil
	}
	return decimal{coefficient, -shift}, nil
}

func pow10(n int) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
}

// String returns the canonical form: no exponent, plus sign, superfluous zeros
// or negative zero.
func (d decimal) String() string {
	if d.coefficient.Sign() == 0 {
		return "0"
	}
	digits := formatMagnitude(new(big.Int).Abs(d.coefficient).String(), d.scale)
	if d.coefficient.Sign() < 0 {
		return "-" + digits
	}
	return digits
}

// ParseDecimalString returns the canonical form of a decimal number.
func ParseDecimalString(value jsonx.Value, label string) (string, error) {
	number, err := parseDecimal(value, label, publicLimits)
	if err != nil {
		return "", err
	}
	return number.String(), nil
}

// ParseNonNegativeDecimalString is [ParseDecimalString] for a JSON value that
// has to be a string holding a number ≥ 0.
func ParseNonNegativeDecimalString(value jsonx.Value, label string) (string, error) {
	if n, scale, ok := smallDecimal(value); ok {
		return formatMagnitude(strconv.FormatUint(n, 10), scale), nil
	}
	if _, ok := value.(string); !ok {
		description, err := stringify(value)
		if err != nil {
			return "", err
		}
		return "", jsonx.TypeErrorf("%s must be a decimal string: %s", label, description)
	}
	number, err := parseDecimal(value, label, publicLimits)
	if err != nil {
		return "", err
	}
	if number.coefficient.Sign() < 0 {
		description, err := stringify(value)
		if err != nil {
			return "", err
		}
		return "", jsonx.RangeErrorf("%s must be non-negative: %s", label, description)
	}
	return number.String(), nil
}

// stringify is JSON.stringify inside a template string.
func stringify(value jsonx.Value) (string, error) {
	if value == jsonx.Undefined {
		return "undefined", nil
	}
	if object, ok := value.(*jsonx.Object); ok && object == nil {
		return "null", nil
	}
	encoded, err := jsonx.Encode(value)
	return string(encoded), err
}

func parseOperands(left jsonx.Value, leftLabel string, right jsonx.Value, rightLabel string) (a, b decimal, err error) {
	if a, err = parseDecimal(left, leftLabel, arithmeticLimits); err != nil {
		return a, b, err
	}
	b, err = parseDecimal(right, rightLabel, arithmeticLimits)
	return a, b, err
}

// Up to 18 digits fit in uint64 even when two such coefficients are
// added. Other forms go through parseDecimal for limits and diagnostics.
const smallDigits = 18

func smallDecimal(value jsonx.Value) (uint64, int, bool) {
	s, ok := value.(string)
	if !ok || len(s) == 0 || len(s) > smallDigits {
		return 0, 0, false
	}
	var n uint64
	scale := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '.' && i > 0 && i+1 < len(s) && scale == 0 {
			scale = len(s) - i - 1
		} else if c >= '0' && c <= '9' {
			n = n*10 + uint64(c-'0')
		} else {
			return 0, 0, false
		}
	}
	return n, scale, true
}

func formatMagnitude(digits string, scale int) string {
	if scale == 0 || digits == "0" {
		return digits
	}
	point := len(digits) - scale
	if point <= 0 {
		return "0." + strings.Repeat("0", -point) + strings.TrimRight(digits, "0")
	}
	fraction := strings.TrimRight(digits[point:], "0")
	if fraction == "" {
		return digits[:point]
	}
	return digits[:point] + "." + fraction
}

// AddDecimalStrings returns the exact sum.
func AddDecimalStrings(left, right jsonx.Value) (string, error) {
	x, xs, xok := smallDecimal(left)
	y, ys, yok := smallDecimal(right)
	if xok && yok {
		if xs < ys {
			x, y, xs, ys = y, x, ys, xs
		}
		for ys < xs && y < 1e17 {
			y *= 10
			ys++
		}
		if xs == ys {
			return formatMagnitude(strconv.FormatUint(x+y, 10), xs), nil
		}
	}
	a, b, err := parseOperands(left, "left decimal", right, "right decimal")
	if err != nil {
		return "", err
	}
	if a.scale < b.scale {
		a, b = b, a
	}
	aligned := new(big.Int).Mul(b.coefficient, pow10(a.scale-b.scale))
	return decimal{aligned.Add(aligned, a.coefficient), a.scale}.String(), nil
}

// MultiplyDecimalStrings returns the exact product.
func MultiplyDecimalStrings(left, right jsonx.Value) (string, error) {
	x, xs, xok := smallDecimal(left)
	y, ys, yok := smallDecimal(right)
	if xok && yok && (y == 0 || x <= math.MaxUint64/y) {
		return formatMagnitude(strconv.FormatUint(x*y, 10), xs+ys), nil
	}
	a, b, err := parseOperands(left, "left decimal", right, "right decimal")
	if err != nil {
		return "", err
	}
	return decimal{new(big.Int).Mul(a.coefficient, b.coefficient), a.scale + b.scale}.String(), nil
}

// DivideDecimalString returns the quotient rounded to 100 decimal places, half
// away from zero.
func DivideDecimalString(value, divisor jsonx.Value) (string, error) {
	a, b, err := parseOperands(value, "decimal dividend", divisor, "decimal divisor")
	if err != nil {
		return "", err
	}
	if b.coefficient.Sign() == 0 {
		return "", jsonx.RangeErrorf("decimal divisor must not be zero")
	}
	numerator := new(big.Int).Mul(a.coefficient, pow10(b.scale+divisionScale))
	denominator := new(big.Int).Mul(b.coefficient, pow10(a.scale))
	negative := numerator.Sign()*denominator.Sign() < 0
	quotient, remainder := numerator.Abs(numerator).QuoRem(numerator, denominator.Abs(denominator), new(big.Int))
	if remainder.Lsh(remainder, 1).Cmp(denominator) >= 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	if negative {
		quotient.Neg(quotient)
	}
	return decimal{quotient, divisionScale}.String(), nil
}

// DecimalStringIsZero reports whether value denotes zero.
func DecimalStringIsZero(value jsonx.Value) (bool, error) {
	number, err := parseDecimal(value, "decimal", arithmeticLimits)
	if err != nil {
		return false, err
	}
	return number.coefficient.Sign() == 0, nil
}

// DecimalStringToFloat returns the nearest double, which may be infinite, or
// negative zero for a negative number too small to represent.
func DecimalStringToFloat(value jsonx.Value) (float64, error) {
	number, err := parseDecimal(value, "decimal", arithmeticLimits)
	if err != nil {
		return 0, err
	}
	// The text is valid, so the only error is overflow to the infinity returned.
	float, _ := strconv.ParseFloat(number.String(), 64)
	return float, nil
}
