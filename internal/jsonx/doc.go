// Package jsonx is the JSON value model shared by the whole gateway.
//
// # Values
//
// A [Value] holds exactly one of
//
//	nil        JSON null
//	bool
//	string     text, see below
//	Number     a double, or a token a double cannot reproduce
//	RawJSONValue  a raw string, boolean or null token
//	*Array
//	*Object    members in JavaScript own-property order by default
//	LazyText   a string whose large parts live in a blob store
//
// so a type switch or assertion (v.(*jsonx.Object)) is the normal way to
// inspect one. [Undefined] is not a wire value: it stands for "no value" where
// JavaScript would see undefined. [Object.Define] can retain it as an own
// property, which is omitted when serializing the object. A missing
// member and a null member are therefore distinct: Get reports ok=false for
// the former and (nil, true) for the latter.
//
// Values are safe for concurrent reads and must not be mutated concurrently.
//
// # Strings
//
// Strings are UTF-8 in which an unpaired surrogate is encoded as its own three
// bytes (WTF-8). Adjacent halves of a pair must be stored as the one four-byte
// character, so use [Concat] instead of + when either side may end in a lone
// surrogate, as slices cut by UTF-16 index can. Lengths and indexes that the
// specifications count in UTF-16 code units go through [UTF16Len], [Slice],
// [IndexOf], [Compare] and [CutUTF16]. Convert with [ToWellFormed] before
// writing text to anything other than JSON.
//
// Parsed strings share memory with the parsed text.
package jsonx
