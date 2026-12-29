// Package core is what the vendors of upstreams build on, and what the gateway
// uses to reach them.
//
// A vendor is a [Registration] in [Registry]: metadata, a function that lists
// models, and one pipeline for each [ProtocolOp] that it supports. The pipelines
// have the keys of this package and mostly consist of its stages, from the
// outermost to the tail:
//
//   - [NewFilterInboundHeadersStage] takes over some headers of the client,
//   - [NewBuildHTTPRequestStage] turns the payload into an HTTP request,
//   - [AttachAnthropicBetaHeaderStage] adds the beta features of a request,
//   - [NewDecodeProtocolResponseStage] or [NewDecodeOpenAIResponsesStage]
//     interprets the response,
//   - [ReadHTTPResponseStage] splits it into events or buffers it,
//   - [SendHTTPStage] performs the exchange.
//
// Stages of the vendor, such as authentication, go in between. For OpenAI
// Responses, [NewResponsesSessionBranch] continues conversations that the
// upstream has stored and chooses between HTTP and a WebSocket, whose tail is
// [NewSendResponsesWebSocketStage].
//
// Package coretest runs the scenario vectors of such pipelines.
//
// # Failures
//
// A response has a [*TransportFailure] or an [*OperationError] where something
// expected went wrong: the upstream cannot be reached, violates its protocol,
// reports an error, or the client has left. Errors returned by a stage mean that
// the gateway itself is at fault, for example its configuration or storage.
package core
