// Package openairesponses implements the wire protocol of the OpenAI Responses
// API: validating requests, decoding, expanding, reassembling and encoding its
// event stream, its error format, and the conversion and fingerprinting of the
// items that make up a conversation.
//
// Payloads, items and events are *jsonx.Object values with the member names of
// the API. Unknown members and enum values pass through unchanged.
package openairesponses
