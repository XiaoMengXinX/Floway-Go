// Package common holds what the wire protocols share: server-sent event
// framing, stream decoding, error envelopes, media types and accumulation of
// unknown fields.
//
// Wire payloads are *jsonx.Object values. A stream of events is an
// iter.Seq2[T, error] that ends with the first error. An expected failure of
// the upstream stream is a [*StreamError]; every other error means that
// producing the stream itself went wrong and is passed on untouched.
package common
