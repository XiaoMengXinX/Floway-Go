package testvec

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Matcher is an expected value with its own comparison. Match returns "" if got
// is acceptable, and otherwise what is wrong with it.
type Matcher interface {
	Match(got any) string
}

// Match compares the serialization of got.
func (want ExactJSON) Match(got any) string {
	encoded, err := jsonx.Encode(got)
	if err != nil {
		return fmt.Sprintf("cannot serialize %T: %v", got, err)
	}
	if string(encoded) != want.Text {
		return fmt.Sprintf("got JSON %s\nwant JSON %s", abbreviate(string(encoded)), abbreviate(want.Text))
	}
	return ""
}

// Digest is an expected []byte too long to be written out.
type Digest struct {
	SHA256 string
	Length int64
}

// Match compares the digest of got.
func (want *Digest) Match(got any) string {
	data, ok := got.([]byte)
	if !ok {
		return fmt.Sprintf("got %T, want bytes", got)
	}
	digest := sha256.Sum256(data)
	if int64(len(data)) != want.Length || hex.EncodeToString(digest[:]) != want.SHA256 {
		return fmt.Sprintf("got %d bytes with SHA-256 %x, want %d with %s", len(data), digest, want.Length, want.SHA256)
	}
	return ""
}

// Match compares an error by class and message, and by cause and other fields if
// stated. got is an error or an *Error.
func (want *Error) Match(got any) string {
	var actual *Error
	switch got := got.(type) {
	case error:
		actual = ErrorOf(got)
	case *Error:
		actual = got
	}
	if actual == nil {
		return fmt.Sprintf("got %s, want %s", describe(got), describe(want))
	}
	if actual.Name != want.Name || actual.Message != want.Message {
		return fmt.Sprintf("got %s\nwant %s", describe(actual), describe(want))
	}
	if want.Cause != nil || want.Raw.Has("cause") {
		if diff := Diff(absentAsNil(want.Cause), absentAsNil(actual.Cause)); diff != "" {
			return "cause: " + diff
		}
	}
	for _, field := range want.Fields {
		value := actual.field(field.Key)
		if field.Value == jsonx.Undefined && value != nil && reflect.ValueOf(value).IsZero() {
			continue // how a Go struct represents an absent field
		}
		if diff := Diff(field.Value, value); diff != "" {
			return "error field " + field.Key + ": " + diff
		}
	}
	return ""
}

func absentAsNil(cause any) any {
	if cause == jsonx.Undefined {
		return nil
	}
	return cause
}

// ErrorOf describes a Go error, for use in a [Stream] or wherever the error
// itself cannot be compared.
func ErrorOf(err error) *Error {
	described := &Error{Name: ErrorName(err), Message: err.Error(), source: err}
	if fields, ok := err.(*errorWithFields); ok {
		described.source = fields.error
		described.Fields = fields.fields
	}
	if cause := errors.Unwrap(described.source); cause != nil {
		described.Cause = cause
	}
	return described
}

// WithErrorFields returns err with values for the fields that a vector states
// besides name, message and cause. It is needed only for those that are not
// exported struct fields of err with the same name, ignoring case. A nil err
// stays nil.
func WithErrorFields(err error, fields ...jsonx.Member) error {
	if err == nil {
		return nil
	}
	return &errorWithFields{err, fields}
}

type errorWithFields struct {
	error
	fields []jsonx.Member
}

func (e *errorWithFields) Unwrap() error     { return e.error }
func (e *errorWithFields) ErrorName() string { return ErrorName(e.error) }

func (e *Error) field(key string) any {
	for _, field := range e.Fields {
		if field.Key == key {
			return field.Value
		}
	}
	source := reflect.ValueOf(e.source)
	for source.Kind() == reflect.Pointer {
		source = source.Elem()
	}
	if source.Kind() == reflect.Struct {
		field := source.FieldByNameFunc(func(name string) bool { return strings.EqualFold(name, key) })
		if field.IsValid() && field.CanInterface() {
			return field.Interface()
		}
	}
	return jsonx.Undefined
}

// ErrorName returns the JavaScript class that err stands for.
func ErrorName(err error) string {
	if named, ok := err.(interface{ ErrorName() string }); ok {
		return named.ErrorName()
	}
	return "Error"
}

// AnyOrder marks a Go result whose object members are compared regardless of
// order, at every depth. Use it only where the specification leaves the order
// open. An expected $json is compared in order nevertheless.
func AnyOrder(got any) any { return anyOrder{got} }

type anyOrder struct{ value any }

// Diff compares a decoded expected value with a Go result and returns "" if
// they agree. See the package comment for the rules.
func Diff(want, got any) string { return comparison{}.diff(want, got) }

type comparison struct{ anyOrder bool }

func (c comparison) diff(want, got any) string {
	if marked, ok := got.(anyOrder); ok {
		c.anyOrder = true
		got = marked.value
	}
	got = Normalize(got)
	if matcher, ok := want.(Matcher); ok {
		return matcher.Match(got)
	}
	same := false
	switch want := want.(type) {
	case jsonx.Number:
		got, ok := got.(jsonx.Number)
		// Only zero has two JS values with the same string. NaN's sign varies by CPU.
		same = ok && want.IsRaw() == got.IsRaw() && want.String() == got.String() &&
			(want.Float64() != 0 || math.Signbit(want.Float64()) == math.Signbit(got.Float64()))
	case []byte:
		got, ok := got.([]byte)
		same = ok && bytes.Equal(want, got)
	case *big.Int:
		got, ok := got.(*big.Int)
		same = ok && want.Cmp(got) == 0
	case time.Time:
		got, ok := got.(time.Time)
		same = ok && want.Equal(got)
	case jsonx.LazyText:
		same = jsonx.Equal(want, got)
	case *jsonx.Array:
		if got, ok := got.(*jsonx.Array); ok {
			return c.diffItems(want.Items(), got.Items())
		}
	case *Set:
		if got, ok := got.(*Set); ok {
			return c.diffItems(want.Items, got.Items)
		}
	case *Map:
		if got, ok := got.(*Map); ok {
			return c.diffItems(flatten(want), flatten(got))
		}
	case *Stream:
		got, ok := got.(*Stream)
		if !ok {
			break
		}
		if diff := c.diffItems(want.Items, got.Items); diff != "" {
			return diff
		}
		if want.Err == nil || got.Err == nil {
			if want.Err == got.Err {
				return ""
			}
			return fmt.Sprintf("stream ended with %s, want %s", describe(got.Err), describe(want.Err))
		}
		if diff := want.Err.Match(got.Err); diff != "" {
			return "stream error: " + diff
		}
		return ""
	case *jsonx.Object:
		got, ok := got.(*jsonx.Object)
		if !ok {
			break
		}
		for key, value := range want.All() {
			if diff := c.diff(value, got.Field(key)); diff != "" {
				return "." + key + ": " + diff
			}
		}
		for key, value := range got.All() {
			if !want.Has(key) {
				return fmt.Sprintf(".%s: got %s, want no such member", key, describe(value))
			}
		}
		if !c.anyOrder && !slices.Equal(want.Keys(), got.Keys()) {
			return fmt.Sprintf("got members in order %q, want %q", got.Keys(), want.Keys())
		}
		return ""
	default:
		same = reflect.DeepEqual(want, got)
	}
	if same {
		return ""
	}
	return fmt.Sprintf("got %s\nwant %s", describe(got), describe(want))
}

func flatten(m *Map) []any {
	items := make([]any, 0, len(m.Entries))
	for _, entry := range m.Entries {
		items = append(items, jsonx.NewArray(entry[0], entry[1]))
	}
	return items
}

func (c comparison) diffItems(want, got []any) string {
	for i := range min(len(want), len(got)) {
		if diff := c.diff(want[i], got[i]); diff != "" {
			return fmt.Sprintf("[%d]: %s", i, diff)
		}
	}
	if len(want) != len(got) {
		return fmt.Sprintf("got %d items, want %d", len(got), len(want))
	}
	return ""
}

// Normalize converts a Go result to the value model as described in the package
// comment. Types it does not know are returned unchanged.
func Normalize(v any) any {
	switch v := v.(type) {
	case nil, bool, string, []byte, jsonx.Number, jsonx.LazyText, time.Time:
		return v
	case interface{ VectorValue() any }:
		return Normalize(v.VectorValue())
	case error:
		return v
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Func:
		if r.IsNil() {
			return nil
		}
		if r.Kind() == reflect.Pointer && isBasic(r.Elem().Kind()) {
			return Normalize(r.Elem().Interface())
		}
	case reflect.Bool:
		return r.Bool()
	case reflect.String:
		return r.String()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return jsonx.Int(r.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return jsonx.BigInt(new(big.Int).SetUint64(r.Uint()))
	case reflect.Float32, reflect.Float64:
		return jsonx.Float(r.Float())
	case reflect.Slice, reflect.Array:
		items := make([]any, r.Len())
		for i := range items {
			items[i] = Normalize(r.Index(i).Interface())
		}
		return jsonx.NewArray(items...)
	}
	return v
}

func isBasic(kind reflect.Kind) bool {
	return kind >= reflect.Bool && kind <= reflect.Float64 || kind == reflect.String
}

func describe(v any) string {
	switch v := v.(type) {
	case []byte:
		return abbreviate(fmt.Sprintf("bytes %q", v))
	case *Error:
		if v == nil {
			return "no error"
		}
		return v.Name + ": " + v.Message
	case error:
		return ErrorName(v) + ": " + v.Error()
	case *big.Int:
		return "bigint " + v.String()
	case jsonx.Number:
		if v.IsRaw() {
			return "raw number " + v.String()
		}
		return "number " + v.String()
	}
	if v == jsonx.Undefined {
		return "undefined"
	}
	if encoded, err := jsonx.Encode(v); err == nil {
		return abbreviate(string(encoded))
	}
	return abbreviate(fmt.Sprintf("%T %+v", v, v))
}

func abbreviate(text string) string {
	const limit = 2000
	if len(text) <= limit {
		return text
	}
	return fmt.Sprintf("%s... (%d bytes, SHA-256 %x)", text[:limit], len(text), sha256.Sum256([]byte(text)))
}
