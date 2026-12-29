// Package geminigeneratecontent implements the wire protocol of the Gemini
// generateContent API: decoding, reassembling and encoding its event stream, its
// error format and its content parts.
//
// Payloads and events are *jsonx.Object values with the member names of the API.
// Unknown members and enum values pass through unchanged.
package geminigeneratecontent
