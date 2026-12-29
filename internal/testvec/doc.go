// Package testvec runs the golden vectors described in docs/spec/README.md. It
// is imported by tests only.
//
// # Running
//
// A package tests all of its vector files through one table, keyed by file name
// without extension. [Run] executes every case as a subtest and fails for files
// without a handler and handlers without a file, so nothing is skipped silently:
//
//	func TestVectors(t *testing.T) {
//		testvec.Run(t, testvec.Handlers{
//			"trim": func(c *testvec.Case) {
//				c.Check(jsonx.Trim(testvec.Arg[string](c, 0)), nil)
//			},
//			"decodeHex": func(c *testvec.Case) {
//				got, err := jsonx.DecodeHex(testvec.Arg[string](c, 0))
//				c.Check(got, err)
//			},
//		})
//	}
//
// [Case.Check] compares a Go result, or error, with the "result" or "error" of
// the vector. Case embeds testing.TB for anything else a handler wants to
// report. Scenario vectors read their additional fields with [Case.Field] and
// compare parts with [Case.Diff]; [Case.Raw] is the undecoded vector. Use
// [RunWith] to pass markers of your own or another directory.
//
// # Decoding
//
// Vector values decode to the jsonx value model, plus these types where a
// marker object asks for one:
//
//	$undefined        jsonx.Undefined; as an object member, no member
//	$bytes            []byte
//	$rawNumber        jsonx.Number holding the token
//	$bigint           *big.Int
//	$number           jsonx.Number (NaN, Infinity, -Infinity, -0)
//	$map, $set        *Map, *Set
//	$date             time.Time
//	$json             the parsed text; see below for expected values
//	$utf16            string
//	$stream, $error   *Stream; $error alone is an *Error
//	$lazyText         jsonx.LazyText
//	$repeat           [text or bytes, n] or {"of", "count"}
//	$concat           concatenated text or bytes
//	$object           *jsonx.Object from [key, value] pairs
//	$pattern, $utf8   []byte
//	$sha256, $digest  *Digest
//
// Every other key that starts with "$" must be declared through [Markers], as a
// function that receives the marker object and returns any Go value. It decodes
// nested values with the [Decoder] it is given. An unknown marker fails the
// test instead of passing for data, and so does any member next to a marker that
// the marker does not account for: a function that reads siblings of its key
// names them in a call to [Decoder.Consume].
//
// # Comparing
//
// Before comparison, Go results are converted to the value model: integers and
// floats become numbers, slices become arrays, string kinds become strings, nil
// pointers become null, and types with a VectorValue() any method provide their
// own form. Convert structs to a *jsonx.Object in the handler.
//
// Numbers must agree in token and in being raw or not. Object members must be in
// the same order; wrap the result in [AnyOrder] where the specification does not
// define one. An expected $json is compared with the serialized result byte for
// byte. An expected value that implements [Matcher] decides for itself, which is
// how custom markers customize comparison.
//
// Errors are compared by message and class. The class is the result of an
// ErrorName() string method, or "Error" without one. If the vector states a
// cause, it is compared with errors.Unwrap; a cause with a name and a message
// describes an error, and any other one is the value itself. The note "native",
// which marks messages of the JavaScript engine, is not compared. Any other field
// it states, such as code, is compared with the exported struct field of that
// name, ignoring case, or with the value given to [WithErrorFields]. Describe the
// error that ends a [Stream] with [ErrorOf], which keeps all of this comparable.
package testvec
