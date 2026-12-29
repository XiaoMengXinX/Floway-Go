// Package ir is the protocol-independent form of a chat request and of the
// stream that answers it. A source protocol reads requests into it and writes
// streams from it; a target protocol does the opposite.
//
// # Requests
//
// A request is a [Header] and a list of [Turn] values. The settings, tools,
// items and content parts in them are *jsonx.Object values with the members
// that section 2 of docs/spec/libs-translate-core.md lists. They are not Go
// structs because wire values of any type travel through them unchecked, and
// because a missing member and a null member mean different things. All of it is
// immutable: to change something, copy the containers around it.
//
// # Streams
//
// A stream is a sequence of [Record] values, which are writes to a JSON
// document, the output IR, and events. The document is described by section 3 of
// the specification; its choices, items and content parts are units that are
// opened, written to and ended. A target reader creates records with a
// [Builder]. A source writer iterates over them with [Consume], which also
// accumulates the document in a [Collector]. Both check every record against
// the schema of the document.
package ir
