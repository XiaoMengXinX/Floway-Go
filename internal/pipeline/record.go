package pipeline

import (
	"fmt"
	"iter"
	"math"
	"reflect"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Key is the name of a record entry together with the Go type of its value.
type Key[T any] struct{ name string }

// NewKey returns the key called name. Request and response records are separate
// namespaces, so one name may have a different type in each.
func NewKey[T any](name string) Key[T] { return Key[T]{name} }

// AnyKey is a [Key] of any value type.
type AnyKey interface{ Name() string }

func (k Key[T]) Name() string { return k.name }

// Get returns the value of a key that the stage declares as required. It panics
// if the key is missing or holds another type.
func (k Key[T]) Get(r Record) T {
	value, ok := k.Lookup(r)
	if !ok {
		panic(fmt.Errorf("record key %q is missing", k.name))
	}
	return value
}

// Lookup returns the value of an optional key and whether it is present. A nil
// value is present and yields the zero T.
func (k Key[T]) Lookup(r Record) (T, bool) {
	value, ok := r.Get(k.name)
	if !ok {
		var zero T
		return zero, false
	}
	typed, ok := cast[T](value)
	if !ok {
		panic(fmt.Errorf("record key %q holds %T, want %s", k.name, value, reflect.TypeFor[T]()))
	}
	return typed, true
}

// Of pairs the key with a value for [NewRecord] and [Record.With].
func (k Key[T]) Of(value T) Field { return Field{k.name, value} }

// Required declares the key as always present.
func (k Key[T]) Required() Slot { return Slot{k.name, Required} }

// Optional declares the key as possibly absent.
func (k Key[T]) Optional() Slot { return Slot{k.name, Optional} }

// cast is a type assertion that accepts nil as the zero value of every type.
func cast[T any](value any) (T, bool) {
	if value == nil {
		var zero T
		return zero, true
	}
	typed, ok := value.(T)
	return typed, ok
}

// Field is one entry of a record.
type Field struct {
	Name  string
	Value any
}

type recordShape uint8

const (
	plainRecordShape recordShape = iota
	customRecordShape
	nullRecord
	undefinedRecord
)

// Record is an immutable request or response. The zero Record is empty.
type Record struct {
	// Unchanged fields retain identity even when Go passes their values by copy.
	fields []*Field
	shape  recordShape
	origin any
}

// WithOrigin associates the caller's object with this exact record. With,
// Without and Project construct new objects and drop the association.
func (r Record) WithOrigin(value any) Record {
	r.origin = value
	return r
}

// Origin returns the caller's object, if the record crossed a runtime boundary.
func (r Record) Origin() any { return r.origin }

// NullishRecord preserves a JS handoff of null or undefined. Neither has
// enumerable fields, and both fail the plain-object check in assertion mode.
func NullishRecord(value jsonx.Value) Record {
	switch value {
	case nil:
		return Record{shape: nullRecord}
	case jsonx.Undefined:
		return Record{shape: undefinedRecord}
	default:
		panic("expected null or undefined")
	}
}

// NullishValue reports the original JS value for a nullish handoff.
func (r Record) NullishValue() (jsonx.Value, bool) {
	if r.shape == undefinedRecord {
		return jsonx.Undefined, true
	}
	return nil, r.shape == nullRecord
}

// NewRecord returns a record of the given fields; a later field replaces an
// earlier one of the same name.
func NewRecord(fields ...Field) Record {
	return Record{}.With(fields...)
}

func (r Record) index(name string) int {
	return slices.IndexFunc(r.fields, func(f *Field) bool { return f.Name == name })
}

// Get returns the value under a name known only at run time. ok distinguishes a
// nil value from a missing key.
func (r Record) Get(name string) (value any, ok bool) {
	if i := r.index(name); i >= 0 {
		return r.fields[i].Value, true
	}
	return nil, false
}

// Len returns the number of keys.
func (r Record) Len() int { return len(r.fields) }

// All iterates in JavaScript own-property order: array indexes first, then
// other keys in insertion order.
func (r Record) All() iter.Seq2[string, any] {
	return func(yield func(string, any) bool) {
		for _, field := range r.fields {
			if !yield(field.Name, field.Value) {
				return
			}
		}
	}
}

// With returns a copy in which fields are added or replaced.
func (r Record) With(fields ...Field) Record {
	all := slices.Grow(slices.Clip(r.fields), len(fields))
	for _, field := range fields {
		all = append(all, &field)
	}
	return Record{fields: objectLiteral(all, func(f *Field) string { return f.Name })}
}

// Without returns a copy that lacks the given keys.
func (r Record) Without(keys ...AnyKey) Record {
	kept := make([]*Field, 0, len(r.fields))
	for _, field := range r.fields {
		if !slices.ContainsFunc(keys, func(k AnyKey) bool { return k.Name() == field.Name }) {
			kept = append(kept, field)
		}
	}
	return Record{fields: kept}
}

// Project returns a copy with only the keys of spec, in its property order.
func (r Record) Project(spec Spec) Record {
	projected := Record{fields: make([]*Field, 0, len(spec))}
	for _, slot := range spec {
		i := r.index(slot.Key)
		if i < 0 {
			continue
		}
		field := r.fields[i]
		if slot.Key == "__proto__" {
			if isObjectValue(field.Value) {
				projected.shape = customRecordShape
			}
		} else {
			projected.fields = append(projected.fields, field)
		}
	}
	projected.fields = objectLiteral(projected.fields, func(f *Field) string { return f.Name })
	return projected
}

func isObjectValue(value any) bool {
	if value == jsonx.Undefined || nilPointer(value) {
		return false
	}
	if n, ok := value.(jsonx.Number); ok {
		return n.IsRaw()
	}
	switch reflect.ValueOf(value).Kind() {
	case reflect.Struct, reflect.Array, reflect.Slice, reflect.Map, reflect.Pointer, reflect.Func:
		return true
	}
	return false
}

func numberValue(value any) (float64, bool) {
	if n, ok := value.(jsonx.Number); ok {
		return n.Float64(), !n.IsRaw()
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Float32, reflect.Float64:
		return v.Float(), true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(v.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return float64(v.Uint()), true
	}
	return 0, false
}

// sameValue compares JavaScript scalars and handles. Assigning a Go struct
// or array by value creates a new object. Use pointers to preserve identity.
func sameValue(a, b any) bool {
	if a == nil || nilPointer(a) {
		return b == nil || nilPointer(b)
	}
	if x, ok := numberValue(a); ok {
		y, ok := numberValue(b)
		return ok && (x == y && math.Signbit(x) == math.Signbit(y) || math.IsNaN(x) && math.IsNaN(y))
	}
	if b == nil || nilPointer(b) {
		return false
	}
	if r := resourceOf(a); r != nil {
		return r == resourceOf(b)
	}
	x, y := reflect.ValueOf(a), reflect.ValueOf(b)
	if result, ok := a.(anyResult); ok && isResultType(x.Type()) {
		other, ok := b.(anyResult)
		if !ok || !isResultType(y.Type()) {
			return false
		}
		if id := result.untyped().carried; id != nil {
			return id == other.untyped().carried
		}
	}
	if IsSecret(a) && IsSecret(b) {
		return reflect.Indirect(x).Equal(reflect.Indirect(y))
	}
	if x.Kind() != y.Kind() {
		return false
	}
	switch x.Kind() {
	case reflect.String:
		return x.String() == y.String()
	case reflect.Bool:
		return x.Bool() == y.Bool()
	case reflect.Slice:
		return x.Type() == y.Type() && x.Cap() != 0 && x.Len() == y.Len() && x.Pointer() == y.Pointer()
	case reflect.Map:
		return x.Pointer() == y.Pointer()
	case reflect.Func, reflect.Array:
		return false
	case reflect.Struct:
		return (a == jsonx.Undefined || a == Service() || jsonx.IsLazyText(a)) && a == b
	default:
		return x.Equal(y)
	}
}
