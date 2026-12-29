// Package openaichatcompletions implements the wire protocol of the OpenAI Chat
// Completions API: decoding, reassembling and encoding its event stream.
//
// Payloads and events are *jsonx.Object values with the member names of the API.
// Unknown members and enum values pass through unchanged.
package openaichatcompletions
