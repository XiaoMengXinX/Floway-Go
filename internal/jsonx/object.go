package jsonx

import (
	"cmp"
	"iter"
	"maps"
	"slices"
	"strconv"
)

// lookupThreshold is the size above which an Object maintains a hash index;
// scanning a handful of keys is faster and allocates nothing.
const lookupThreshold = 16

// Member is one key and value of an [Object].
type Member struct {
	Key   string
	Value Value
}

// M is shorthand for a Member literal.
func M(key string, value Value) Member { return Member{key, value} }

// Object is a mutable JSON object. By default, members enumerate in JavaScript
// order: array index keys ascending, then all others by first insertion.
// [NewInsertionOrderedObject] preserves insertion order for every key.
// Replacing a value keeps its position. Re-adding a deleted key is a new insertion.
//
// Methods that only read accept a nil *Object and treat it as empty, so typed
// accessors can be chained without checking for absent parents.
type Object struct {
	symbols          map[*Symbol]Value
	enumerationError error
	members          []Member
	indexed          int            // length of the sorted array index prefix, or insertionOrder
	lookup           map[string]int // positions in members; nil up to lookupThreshold
}

// NewObject builds an object by setting members in order. Members whose value
// is Undefined are left out.
func NewObject(members ...Member) *Object {
	o := NewObjectWithCapacity(len(members))
	for _, m := range members {
		o.Set(m.Key, m.Value)
	}
	return o
}

// NewObjectWithCapacity reserves space for members added with Set or Define.
func NewObjectWithCapacity(capacity int) *Object {
	return &Object{members: make([]Member, 0, capacity)}
}

const insertionOrder = -1

// NewInsertionOrderedObject creates an empty object that enumerates and
// encodes all keys, including array indexes, in insertion order.
func NewInsertionOrderedObject() *Object {
	return &Object{indexed: insertionOrder}
}

// NewInsertionOrderedObjectWithError preserves a proxy whose ownKeys trap
// fails when serializing the object. Its individual properties remain readable.
func NewInsertionOrderedObjectWithError(err error) *Object {
	return &Object{indexed: insertionOrder, enumerationError: err}
}

// newParsedObject builds an object from members in source order. It copies them
// and handles duplicate and array index keys in bulk, which keeps hostile input
// from costing quadratic time.
func newParsedObject(source []Member) *Object {
	o := NewObjectWithCapacity(len(source))
	if len(source) > lookupThreshold {
		o.lookup = make(map[string]int, len(source))
	}
	hasIndex := false
	for _, m := range source {
		if at, ok := o.find(m.Key); ok {
			o.members[at].Value = m.Value
			continue
		}
		if o.lookup != nil {
			o.lookup[m.Key] = len(o.members)
		}
		o.members = append(o.members, m)
		if !hasIndex {
			_, hasIndex = arrayIndex(m.Key)
		}
	}
	if hasIndex {
		slices.SortStableFunc(o.members, func(a, b Member) int {
			return cmp.Compare(enumerationRank(a.Key), enumerationRank(b.Key))
		})
		o.indexed, _ = slices.BinarySearchFunc(o.members, uint64(notAnIndex), func(m Member, rank uint64) int {
			return cmp.Compare(enumerationRank(m.Key), rank)
		})
		o.reindex(0)
	}
	return o
}

const notAnIndex = 1<<32 - 1

// enumerationRank sorts array indexes by value before every other key.
func enumerationRank(key string) uint64 {
	if index, ok := arrayIndex(key); ok {
		return index
	}
	return notAnIndex
}

// arrayIndex parses key as a canonical integer in 0..2^32-2.
func arrayIndex(key string) (uint64, bool) {
	if key == "" || len(key) > 10 || key[0] < '0' || key[0] > '9' || key[0] == '0' && len(key) > 1 {
		return 0, false
	}
	index, err := strconv.ParseUint(key, 10, 64)
	return index, err == nil && index < notAnIndex
}

func (o *Object) find(key string) (int, bool) {
	if o.lookup != nil {
		at, ok := o.lookup[key]
		return at, ok
	}
	for i := range o.members {
		if o.members[i].Key == key {
			return i, true
		}
	}
	return 0, false
}

// reindex refreshes the lookup positions of members[from:].
func (o *Object) reindex(from int) {
	if o.lookup == nil {
		if len(o.members) <= lookupThreshold {
			return
		}
		o.lookup = make(map[string]int, 2*len(o.members))
		from = 0
	}
	for i := from; i < len(o.members); i++ {
		o.lookup[o.members[i].Key] = i
	}
}

// Len returns the number of members.
func (o *Object) Len() int {
	if o == nil {
		return 0
	}
	return len(o.members)
}

// Get returns the value of key; ok is false if the member is missing. A null
// member yields (nil, true).
func (o *Object) Get(key string) (value Value, ok bool) {
	if o == nil {
		return nil, false
	}
	at, ok := o.find(key)
	if !ok {
		return nil, false
	}
	return o.members[at].Value, true
}

// Field returns the value of key, or Undefined if the member is missing.
func (o *Object) Field(key string) Value {
	if value, ok := o.Get(key); ok {
		return value
	}
	return Undefined
}

// Has reports whether the member exists, even if it is null.
func (o *Object) Has(key string) bool {
	_, ok := o.Get(key)
	return ok
}

// getAs treats null, missing and mistyped members alike.
func getAs[T any](o *Object, key string) (T, bool) {
	value, _ := o.Get(key)
	typed, ok := value.(T)
	return typed, ok
}

// String returns the member key if it is a plain string.
func (o *Object) String(key string) (string, bool) { return getAs[string](o, key) }

// Bool returns the member key if it is a boolean.
func (o *Object) Bool(key string) (value, ok bool) { return getAs[bool](o, key) }

// Number returns the member key if it is a number.
func (o *Object) Number(key string) (Number, bool) { return getAs[Number](o, key) }

// Array returns the member key if it is an array, and nil otherwise.
func (o *Object) Array(key string) (*Array, bool) { return getAs[*Array](o, key) }

// Object returns the member key if it is an object, and nil otherwise.
func (o *Object) Object(key string) (*Object, bool) { return getAs[*Object](o, key) }

// Text returns the member key if it is a string or LazyText.
func (o *Object) Text(key string) (Value, bool) {
	value, _ := o.Get(key)
	return value, IsText(value)
}

// Set adds or replaces a member. Setting Undefined deletes it.
func (o *Object) Set(key string, value Value) {
	if value == Undefined {
		o.Delete(key)
		return
	}
	o.Define(key, value)
}

// Define preserves even an explicitly undefined property. Use it for
// JavaScript values whose own keys matter before JSON serialization.
func (o *Object) Define(key string, value Value) {
	if at, ok := o.find(key); ok {
		o.members[at].Value = value
		return
	}
	at := len(o.members)
	if index, ok := arrayIndex(key); ok && o.indexed != insertionOrder {
		at, _ = slices.BinarySearchFunc(o.members[:o.indexed], index, func(m Member, index uint64) int {
			return cmp.Compare(enumerationRank(m.Key), index)
		})
		o.indexed++
	}
	if at == len(o.members) {
		o.members = append(o.members, Member{key, value})
	} else {
		// Reallocate so that a running iteration keeps its snapshot.
		o.members = slices.Insert(slices.Clip(o.members), at, Member{key, value})
	}
	o.reindex(at)
}

// Delete removes a member and reports whether it was present.
func (o *Object) Delete(key string) bool {
	at, ok := o.find(key)
	if !ok {
		return false
	}
	// Reallocate so that a running iteration keeps its snapshot.
	o.members = slices.Concat(o.members[:at], o.members[at+1:])
	if at < o.indexed {
		o.indexed--
	}
	if o.lookup != nil {
		delete(o.lookup, key)
		o.reindex(at)
	}
	return true
}

// Assign sets every member of source on o, like Object.assign or a spread.
func (o *Object) Assign(source *Object) {
	if source != nil {
		for key, v := range source.symbols {
			o.SetSymbol(key, v)
		}
	}
	for key, value := range source.All() {
		o.Define(key, value)
	}
}

// All iterates over the members present when iteration starts, in order. The
// object may be modified meanwhile.
func (o *Object) All() iter.Seq2[string, Value] {
	return func(yield func(string, Value) bool) {
		if o == nil {
			return
		}
		members := o.members
		for i := range members {
			if !yield(members[i].Key, members[i].Value) {
				return
			}
		}
	}
}

// Keys returns the member keys in order.
func (o *Object) Keys() []string {
	keys := make([]string, 0, o.Len())
	for key := range o.All() {
		keys = append(keys, key)
	}
	return keys
}

// Symbol keys use pointer identity. Object spread copies them, but JSON and
// string-key enumeration only see the regular members.
type Symbol string

func (o *Object) Symbol(key *Symbol) (Value, bool) {
	if o == nil {
		return nil, false
	}
	v, ok := o.symbols[key]
	return v, ok
}

func (o *Object) SetSymbol(key *Symbol, value Value) {
	if o.symbols == nil {
		o.symbols = make(map[*Symbol]Value)
	}
	o.symbols[key] = value
}

func (o *Object) DeleteSymbol(key *Symbol) { delete(o.symbols, key) }

// ShallowCopy returns a new object with the same members.
func (o *Object) ShallowCopy() *Object {
	if o == nil {
		return &Object{}
	}
	return &Object{symbols: maps.Clone(o.symbols), members: slices.Clone(o.members), indexed: o.indexed, lookup: maps.Clone(o.lookup), enumerationError: o.enumerationError}
}

// ShallowCopyWithout returns a shallow copy omitting the listed string keys.
func (o *Object) ShallowCopyWithout(keys ...string) *Object {
	if o == nil {
		return &Object{}
	}
	out := &Object{
		symbols:          maps.Clone(o.symbols),
		enumerationError: o.enumerationError,
		members:          make([]Member, 0, len(o.members)),
		indexed:          o.indexed,
	}
	for i, m := range o.members {
		if slices.Contains(keys, m.Key) {
			if i < o.indexed {
				out.indexed--
			}
			continue
		}
		out.members = append(out.members, m)
	}
	out.reindex(0)
	return out
}
