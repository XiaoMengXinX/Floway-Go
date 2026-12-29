package zodx

import (
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// StringOf is JavaScript's String(v). It panics with a TypeError for a value
// that cannot be converted to a primitive, such as a raw number.
func StringOf(v jsonx.Value) string {
	text, err := ToString(v)
	if err != nil {
		panic(err)
	}
	return text
}

// ToString is JavaScript's String(v). It returns a TypeError for a value whose
// conversion throws, such as a raw number.
func ToString(v jsonx.Value) (string, error) {
	if !convertible(v) {
		return "", jsonx.TypeErrorf("Cannot convert object to primitive value")
	}
	return stringOf(v), nil
}

func convertible(v jsonx.Value) bool {
	switch v := v.(type) {
	case jsonx.Number:
		return !v.IsRaw()
	case *jsonx.Object:
		return v == nil || !v.Has("toString")
	case *jsonx.Array:
		return !slices.ContainsFunc(v.Items(), func(item jsonx.Value) bool { return !convertible(item) })
	}
	return true
}

func nullish(v jsonx.Value) bool {
	if v == nil || v == jsonx.Undefined {
		return true
	}
	if obj, ok := v.(*jsonx.Object); ok && obj == nil {
		return true
	}
	return false
}

func stringOf(v jsonx.Value) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case *jsonx.Object:
		if v == nil {
			return "null"
		}
		return "[object Object]"
	case bool:
		return strconv.FormatBool(v)
	case string:
		return v
	case jsonx.Number:
		return v.String()
	case *big.Int:
		return v.String()
	case *jsonx.Array:
		items := make([]string, v.Len())
		for i, item := range v.All() {
			if !nullish(item) {
				items[i] = stringOf(item)
			}
		}
		return strings.Join(items, ",")
	case []byte:
		items := make([]string, len(v))
		for i, b := range v {
			items[i] = strconv.Itoa(int(b))
		}
		return strings.Join(items, ",")
	}
	if v == jsonx.Undefined {
		return "undefined"
	}
	return "[object Object]"
}

var decimalLiteral = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$`)

// ToNumber is JavaScript's Number(v), NaN if v does not denote a number.
func ToNumber(v jsonx.Value) float64 {
	switch v := v.(type) {
	case nil:
		return 0
	case bool:
		if v {
			return 1
		}
		return 0
	case jsonx.Number:
		if v.IsRaw() {
			panic(jsonx.TypeErrorf("Cannot convert object to primitive value"))
		}
		return v.Float64()
	case *big.Int:
		f, _ := new(big.Float).SetInt(v).Float64()
		return f
	case *jsonx.Object:
		if v == nil {
			return 0
		}
		if v.Has("toString") {
			panic(jsonx.TypeErrorf("Cannot convert object to primitive value"))
		}
		return math.NaN()
	case string:
		return textToNumber(jsonx.Trim(v))
	case *jsonx.Array:
		return textToNumber(jsonx.Trim(StringOf(v)))
	case []byte:
		return textToNumber(jsonx.Trim(stringOf(v)))
	}
	return math.NaN()
}

func textToNumber(text string) float64 {
	switch text {
	case "":
		return 0
	case "Infinity", "+Infinity":
		return math.Inf(1)
	case "-Infinity":
		return math.Inf(-1)
	}
	if len(text) > 2 && text[0] == '0' {
		base := map[byte]int{'x': 16, 'o': 8, 'b': 2}[text[1]|0x20]
		if base != 0 && !strings.ContainsAny(text[2:], "+-_") {
			if integer, ok := new(big.Int).SetString(text[2:], base); ok {
				float, _ := new(big.Float).SetInt(integer).Float64()
				return float
			}
			return math.NaN()
		}
	}
	if !decimalLiteral.MatchString(text) {
		return math.NaN()
	}
	number, _ := strconv.ParseFloat(text, 64) // infinite if out of range, as in JavaScript
	return number
}
