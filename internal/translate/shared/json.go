package shared

import (
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// JSONParser parses a JSON text. Nil stands for [jsonx.Parse].
type JSONParser func(text string) (jsonx.Value, error)

// RequireJSONObject returns value if it is a JSON object.
func RequireJSONObject(value jsonx.Value) (*jsonx.Object, error) {
	object, ok := value.(*jsonx.Object)
	if !ok {
		return nil, jsonx.TypeErrorf("Expected a JSON object")
	}
	return object, nil
}

// ParseJSONObject parses complete tool arguments.
func ParseJSONObject(text string, parse JSONParser) (*jsonx.Object, error) {
	if parse == nil {
		parse = jsonx.Parse
	}
	value, err := parse(text)
	if err != nil {
		return nil, err
	}
	object, ok := value.(*jsonx.Object)
	if !ok {
		return nil, jsonx.TypeErrorf("Tool arguments require a JSON object")
	}
	return object, nil
}

// ParseJSONObjectUnlessTruncated is [ParseJSONObject] for arguments that may
// have been cut off, in which case it returns nil without looking at them.
func ParseJSONObjectUnlessTruncated(text string, truncated bool, parse JSONParser) (*jsonx.Object, error) {
	if truncated {
		return nil, nil
	}
	return ParseJSONObject(text, parse)
}

// IsCompleteJSONObject reports whether text is a JSON object.
func IsCompleteJSONObject(text string) (bool, error) {
	value, err := jsonx.Parse(text)
	if _, invalid := errors.AsType[*jsonx.SyntaxError](err); invalid {
		return false, nil
	}
	_, ok := value.(*jsonx.Object)
	return ok, err
}

// SameJSONValue reports deep equality regardless of member order. Doubles are
// compared by value, unless one number is raw, which makes the text decide.
// Values that are not JSON are only equal to themselves.
func SameJSONValue(left, right jsonx.Value) bool {
	switch left := left.(type) {
	case jsonx.Number:
		right, ok := right.(jsonx.Number)
		if ok && (left.IsRaw() || right.IsRaw()) {
			return left.String() == right.String()
		}
		return ok && left.Float64() == right.Float64()
	case *jsonx.Array:
		right, ok := right.(*jsonx.Array)
		if !ok || left.Len() != right.Len() {
			return false
		}
		for i, item := range left.All() {
			if !SameJSONValue(item, right.At(i)) {
				return false
			}
		}
		return true
	case *jsonx.Object:
		right, ok := right.(*jsonx.Object)
		if !ok || left.Len() != right.Len() {
			return false
		}
		for key, value := range left.All() {
			if other, ok := right.Get(key); !ok || !SameJSONValue(value, other) {
				return false
			}
		}
		return true
	}
	return left == right
}
