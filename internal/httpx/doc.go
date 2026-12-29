// Package httpx is the gateway's outbound HTTP and WebSocket client.
//
// There are two ways to send a request. [Client.Fetch] behaves like the fetch
// function of Node.js: it pools connections, negotiates HTTP/2, follows
// redirects and adds default header fields. What it sends is identical to
// Node.js 26, including the order of fields and the framing of HTTP/2, and it
// accepts the same responses. [FetchOnStream] and
// [ConnectWebSocket] speak HTTP/1.1 over a [DuplexStream] that the caller
// dialed, possibly through a proxy, and send exactly the fields they are given.
// [UpgradeToFrames] turns a WebSocket into a byte stream for tunnels.
//
// # Cancellation
//
// An operation that ends because its context was cancelled reports
// [AbortReason], which is the cancellation cause if there is one.
//
// Error messages are part of the gateway's observable behavior.
package httpx
