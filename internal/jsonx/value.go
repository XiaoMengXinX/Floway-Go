package jsonx

import (
	"bytes"
	"iter"
	"math/big"
	"reflect"
	"slices"
	"strconv"
)

// Value is a JSON value; the package comment lists the possible dynamic types.
type Value = any

type undefined struct{}

// Undefined stands for a missing value where JavaScript would see undefined.
// Setting an Object member to it removes the member; as an Array element or at
// the root it encodes as null.
var Undefined Value = undefined{}

// Array is a mutable JSON array. Methods that only read accept a nil *Array and
// treat it as empty.
type Array struct {
	items []Value
}

// NewArray returns an array that takes ownership of items.
func NewArray(items ...Value) *Array { return &Array{items} }

func (a *Array) Len() int { return len(a.Items()) }

// At returns the element at index i, which must be in range.
func (a *Array) At(i int) Value { return a.items[i] }

// Set replaces the element at index i, which must be in range.
func (a *Array) Set(i int, v Value) { a.items[i] = v }

func (a *Array) Append(items ...Value) { a.items = append(a.items, items...) }

// Items returns the elements. The slice is the array's own storage: treat it as
// read-only.
func (a *Array) Items() []Value {
	if a == nil {
		return nil
	}
	return a.items
}

func (a *Array) All() iter.Seq2[int, Value] { return slices.All(a.Items()) }

// ShallowCopy returns a new array with the same elements.
func (a *Array) ShallowCopy() *Array { return &Array{slices.Clone(a.Items())} }

// IsObject reports whether v is an object that is not an array, LazyText or
// number. Only *Object is an object on the wire; assert to that type to use
// one. Foreign values such as []byte also count.
func IsObject(v Value) bool {
	switch v.(type) {
	case nil, undefined, bool, string, Number, RawJSONValue, Symbol, *Symbol, *big.Int, *Array, LazyText:
		return false
	}
	return reflect.ValueOf(v).Kind() != reflect.Func
}

// Clone copies arrays and objects at every depth and shares immutable values. A
// member named __proto__ is dropped, as assigning it does in JavaScript, and
// []byte becomes the plain object that [Encode] writes for it.
func Clone(v Value) Value {
	return clone(v, make(map[Value]bool))
}

func clone(v Value, path map[Value]bool) Value {
	switch v := v.(type) {
	case *Array:
		if path[v] {
			panic(errNestingTooDeep())
		}
		path[v] = true
		copied := v.ShallowCopy()
		for i, item := range copied.items {
			copied.items[i] = clone(item, path)
		}
		delete(path, v)
		return copied
	case *Object:
		if path[v] {
			panic(errNestingTooDeep())
		}
		path[v] = true
		copied := v.ShallowCopy()
		copied.Delete("__proto__")
		for i, m := range copied.members {
			copied.members[i].Value = clone(m.Value, path)
		}
		delete(path, v)
		return copied
	case []byte:
		return bytesObject(v)
	}
	return v
}

// bytesObject returns the enumerable members of a JavaScript Uint8Array.
func bytesObject(data []byte) *Object {
	members := make([]Member, len(data))
	for i, b := range data {
		members[i] = Member{strconv.Itoa(i), Float(float64(b))}
	}
	o := &Object{members: members, indexed: len(members)}
	o.reindex(0)
	return o
}

// Equal reports deep equality. Object member order is irrelevant, numbers are
// equal when their text is (so 1 and 1.0 differ), and LazyText values are equal
// when their chunks are.
func Equal(a, b Value) bool {
	pending := [][2]Value{{a, b}}
	for len(pending) > 0 {
		a, b := pending[len(pending)-1][0], pending[len(pending)-1][1]
		pending = pending[:len(pending)-1]
		switch a := a.(type) {
		case *Array:
			b, ok := b.(*Array)
			if !ok || a.Len() != b.Len() {
				return false
			}
			if a == b {
				continue
			}
			for i, item := range a.All() {
				pending = append(pending, [2]Value{item, b.items[i]})
			}
		case *Object:
			b, ok := b.(*Object)
			if !ok || a.Len() != b.Len() {
				return false
			}
			if a == b {
				continue
			}
			for key, value := range a.All() {
				other, ok := b.Get(key)
				if !ok {
					return false
				}
				pending = append(pending, [2]Value{value, other})
			}
		case Number:
			b, ok := b.(Number)
			if !ok || a != b && a.String() != b.String() {
				return false
			}
		case LazyText:
			b, ok := b.(LazyText)
			if !ok || !slices.EqualFunc(a.chunkList(), b.chunkList(), equalChunk) {
				return false
			}
		case []byte:
			b, ok := b.([]byte)
			if !ok || !bytes.Equal(a, b) {
				return false
			}
		default:
			if a != b {
				return false
			}
		}
	}
	return true
}
