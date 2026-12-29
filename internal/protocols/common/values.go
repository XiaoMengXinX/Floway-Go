package common

import (
	"fmt"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// JSONText returns the compact JSON of a wire value. It panics if v contains
// something outside the jsonx value model, which no parsed value does.
func JSONText(v jsonx.Value) string {
	encoded, err := jsonx.Encode(v)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// ReadableObject prepares reading property from a wire value that should be an
// object. Like JavaScript, whose error text clients can observe, it fails for
// null and missing values, whereas other values just have no such property and
// yield a nil object.
func ReadableObject(v jsonx.Value, property string) (*jsonx.Object, error) {
	object, _ := v.(*jsonx.Object)
	if object == nil {
		switch v {
		case jsonx.Undefined:
			return nil, jsonx.TypeErrorf("Cannot read properties of undefined (reading '%s')", property)
		case nil, (*jsonx.Object)(nil):
			return nil, jsonx.TypeErrorf("Cannot read properties of null (reading '%s')", property)
		}
	}
	return object, nil
}

// NativeFunction models an inherited built-in method read from a wire lookup.
type NativeFunction string

// StringOf describes a wire value like JavaScript string concatenation, which
// makes "undefined" of a missing value. It returns the token of a raw number,
// for which concatenation fails; [ToString] has that failure.
func StringOf(v jsonx.Value) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case string:
		return v
	case NativeFunction:
		return "function " + string(v) + "() { [native code] }"
	case bool, jsonx.Number:
		return fmt.Sprint(v)
	case *jsonx.Array:
		items := make([]string, v.Len())
		for i, item := range v.All() {
			if item != nil && item != jsonx.Undefined {
				items[i] = StringOf(item)
			}
		}
		return strings.Join(items, ",")
	}
	if v == jsonx.Undefined {
		return "undefined"
	}
	return "[object Object]"
}

// ToString converts a wire value for concatenation with or insertion into text,
// as [StringOf] describes. Like JavaScript it fails with a TypeError for values
// without a usable toString method: raw numbers and objects with a member of that
// name, also as elements of arrays.
func ToString(v jsonx.Value) (string, error) {
	if !convertible(v) {
		return "", jsonx.TypeErrorf("Cannot convert object to primitive value")
	}
	return StringOf(v), nil
}

func convertible(v jsonx.Value) bool {
	switch v := v.(type) {
	case jsonx.Number:
		return !v.IsRaw()
	case *jsonx.Object:
		return !v.Has("toString")
	case *jsonx.Array:
		return !slices.ContainsFunc(v.Items(), func(item jsonx.Value) bool { return !convertible(item) })
	}
	return true
}

// TextAccumulator concatenates the text deltas of a stream in linear time.
// The zero value is empty. It must not be copied.
type TextAccumulator struct {
	text strings.Builder
}

// Append adds text to the end.
func (a *TextAccumulator) Append(text string) {
	current := a.text.String()
	if isSurrogate(current[max(0, len(current)-3):], 0xA0) && isSurrogate(text, 0xB0) {
		// A character that arrived in halves is joined by rebuilding the text.
		text = jsonx.Concat(current, text)
		a.text.Reset()
	}
	a.text.WriteString(text)
}

// isSurrogate reports whether text starts with a surrogate in WTF-8 whose second
// byte has the given high bits: 0xA0 for the first half of a pair, 0xB0 for the
// second.
func isSurrogate(text string, bits byte) bool {
	return len(text) >= 3 && text[0] == 0xED && text[1]&0xF0 == bits
}

// String returns the text so far without copying it.
func (a *TextAccumulator) String() string { return a.text.String() }
