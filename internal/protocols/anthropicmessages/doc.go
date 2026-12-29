// Package anthropicmessages implements the wire protocol of the Anthropic
// Messages API: decoding, reassembling and encoding its event stream, its error
// format and its token usage.
//
// Payloads, events and usage are *jsonx.Object values with the member names of
// the API. Unknown members and enum values pass through unchanged.
package anthropicmessages
