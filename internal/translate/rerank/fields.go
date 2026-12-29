package rerank

import (
	"fmt"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// fields reads members of a wire object and keeps the first failure, after which
// all results are meaningless. Prefix goes before member names in messages.
type fields struct {
	object *jsonx.Object
	prefix string
	err    error
}

func (f *fields) fail(format string, args ...any) {
	if f.err == nil {
		f.err = fmt.Errorf(format, args...)
	}
}

func (f *fields) requiredString(name string) string {
	text, _ := f.object.String(name)
	if text == "" {
		f.fail("%s%s must be a non-empty string", f.prefix, name)
	}
	return text
}

// optional reads a member that may be missing.
func optional[T any](f *fields, name, requirement string, read func(jsonx.Value) (T, bool)) *T {
	member := f.object.Field(name)
	if member == jsonx.Undefined {
		return nil
	}
	value, ok := read(member)
	if !ok {
		f.fail("%s%s must be %s", f.prefix, name, requirement)
		return nil
	}
	return &value
}

func (f *fields) isNull(name string) bool {
	return f.object.Field(name) == nil
}

func (f *fields) optionalBool(name string) *bool {
	return optional(f, name, "a boolean", func(v jsonx.Value) (bool, bool) {
		value, ok := v.(bool)
		return value, ok
	})
}

func (f *fields) optionalNullableBool(name string) *bool {
	if f.isNull(name) {
		return nil
	}
	return f.optionalBool(name)
}

func (f *fields) optionalNullableNumber(name string) *float64 {
	if f.isNull(name) {
		return nil
	}
	return f.optionalFiniteNumber(name)
}

func (f *fields) optionalFiniteNumber(name string) *float64 {
	return optional(f, name, "a finite number", jsonx.ReadFinite)
}

func (f *fields) requireNonNegative(name string, value *float64) {
	if value != nil && *value < 0 {
		f.fail("%s%s must not be negative", f.prefix, name)
	}
}

func (f *fields) optionalInteger(name string) *int64 {
	return optional(f, name, "an integer", jsonx.ReadSafeInteger)
}

func (f *fields) optionalPositiveInteger(name string) *int64 {
	return optional(f, name, "a positive integer", func(v jsonx.Value) (int64, bool) {
		value, ok := jsonx.ReadSafeInteger(v)
		return value, ok && value >= 1
	})
}

func (f *fields) optionalNullablePositiveInteger(name string) *int64 {
	if f.isNull(name) {
		return nil
	}
	return f.optionalPositiveInteger(name)
}

// optionalRecord returns an object without members for a missing or null one.
func (f *fields) optionalRecord(name string) *fields {
	member := f.object.Field(name)
	record, ok := member.(*jsonx.Object)
	if member != jsonx.Undefined && member != nil && !ok {
		f.fail("%s%s must be an object or null", f.prefix, name)
	}
	return &fields{object: record, prefix: f.prefix + name + "."}
}

func (f *fields) nonEmptyArray(name, requirement string) []jsonx.Value {
	if f.err != nil {
		return nil
	}
	array, _ := f.object.Array(name)
	if array.Len() == 0 {
		f.fail("%s%s must be %s", f.prefix, name, requirement)
	}
	return array.Items()
}

func (f *fields) stringArray(name string) []jsonx.Value {
	const requirement = "a non-empty array of strings"
	items := f.nonEmptyArray(name, requirement)
	if slices.ContainsFunc(items, func(item jsonx.Value) bool { return !isString(item) }) {
		f.fail("%s%s must be %s", f.prefix, name, requirement)
	}
	return items
}

func isString(v jsonx.Value) bool {
	_, ok := v.(string)
	return ok
}

// isStringRecord reports whether v is an object with only string values.
func isStringRecord(v jsonx.Value) bool {
	object, ok := v.(*jsonx.Object)
	if !ok {
		return false
	}
	for _, value := range object.All() {
		if !isString(value) {
			return false
		}
	}
	return true
}

func (f *fields) cohereV1Documents() []Input {
	documents := f.nonEmptyArray("documents", "a non-empty array")
	for i, document := range documents {
		if !isString(document) && !isStringRecord(document) {
			f.fail("documents[%d] must be a string or an object whose values are strings", i)
			return nil
		}
	}
	return slices.Clone(documents)
}

// checkJinaInput requires a string or an object with a string in one of keys.
func (f *fields) checkJinaInput(input jsonx.Value, label string, keys ...string) {
	object, _ := input.(*jsonx.Object)
	hasString := func(key string) bool { return isString(object.Field(key)) }
	if !isString(input) && !slices.ContainsFunc(keys, hasString) {
		f.fail("%s must be a string or an object with a string %s field", label, strings.Join(keys, " or "))
	}
}

func (f *fields) jinaDocuments() []Input {
	documents := f.nonEmptyArray("documents", "a non-empty array")
	for i, document := range documents {
		f.checkJinaInput(document, fmt.Sprintf("documents[%d]", i), "text", "image")
		if f.err != nil {
			return nil
		}
	}
	return slices.Clone(documents)
}

func (f *fields) reject(protocol Protocol, names ...string) {
	present := slices.DeleteFunc(names, func(name string) bool { return f.object.Field(name) == jsonx.Undefined })
	if len(present) > 0 {
		f.fail("%s does not support %s", protocol, strings.Join(present, ", "))
	}
}
