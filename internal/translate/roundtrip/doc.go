// Package roundtrip preserves the assistant turns of an upstream across a
// conversation in another protocol.
//
// The IR cannot express everything in a native turn, such as signed reasoning.
// A translated response therefore carries a sidecar: the native turn, signed by
// a [SidecarCodec] and placed where the client's protocol keeps opaque data.
// When the client sends the turn back unchanged, [RestoreTurn] recovers the
// native turn from it. Text that the client sees anyway is not repeated in the
// sidecar but referred to by hash.
//
// # Provenance
//
// To know which visible text a native field consists of, the target reader
// registers every piece of upstream text with a [ReferenceBuilder] and passes
// the ID of the piece along in the IR record, and the source writer registers
// where the piece went. Both describe a turn by a state tree: *jsonx.Object and
// *jsonx.Array values in the shape of the turn whose leaves are *[ReadField] or
// *[EmittedField]. It only contains what has a state; an element of an array
// without one is jsonx.Undefined, see [SetElement]. The order in which members
// are added to the objects of a read state determines the order of the hash
// table and is therefore part of the format.
//
// The format is described by docs/spec/libs-translate-round-trip.md. State
// written by the reference implementation can be read and vice versa.
package roundtrip
