# libs/http WebSocket client

This document covers `ws-upgrade.ts` and `ws-fetch.ts` in Go package `internal/httpx`. For byte streams, error types, vector markers and the definition of `{json x}`, see [libs-http.md](libs-http.md).

Both entry points share the handshake and inbound frame loop.

| Entry point | Result | Use |
|---|---|---|
| `wsUpgradeAndFrame` | Duplex byte stream | WebSocket tunnel for the proxy |
| `wsConnectOnStream` | Message-level connection | Upstream WebSocket |

## 1. Vectors

The random source emits consecutive bytes `00 01 02 … ff 00 …`, resuming where the previous draw ended. Each connection draws a 16-byte key first, then a 4-byte mask per client frame in write order. Inject the same source in Go for bytewise comparison.

- `wsHandshake.json` uses the same argument shape as `fetchOnStream` scenarios. `symbol` identifies the entry point.
- `wsSession.json` completes the handshake with `host = "h"` and `path = "/ws"` before running `ops`. `inHead` contains bytes delivered in the same read as the 101 head. `results` corresponds one-to-one to `ops`. `clientBytes` includes all bytes written after the handshake, `clientFrames` contains their parsed frames and `final` gives the ending state.
- `wrapNativeWebSocket.json` and `wsConnectViaFetch.json` cover the runtime's native WebSocket bridge.

Operations include `server` (deliver bytes), `serverEof`, `serverError`, `read`, `sendText`, `sendTextStream` (chunk list and optional source error), `sendBinary`, `close`, `abort`, `cancelRead`, `state`, `abortSignal` (trigger the signal passed to the handshake) and `failWrites` (fail subsequent writes). The byte stream entry uses `write`, `closeWrite` and `abortWrite`. The argument to `sendText` may be `{text, count, tail}` for repeated concatenation. Wait for all activity to settle after each operation. Results are `{ok}`, `{error}` or `{pending: true, later: …}`, where `later` gives the eventual result triggered by subsequent operations.

## 2. Constants

| Symbol | Value |
|---|---|
| `WS_GUID` | `258EAFA5-E914-47DA-95CA-C5AB0DC85B11` |
| `WS_RESERVED_HEADER_NAMES` | `host`, `upgrade`, `connection`, `sec-websocket-version`, `sec-websocket-key`, `sec-websocket-protocol` |
| `WS_SHORT_LEN_MAX`, `WS_16BIT_LEN_MAX` | 125, 65535 |
| `WS_MAX_MESSAGE_SIZE` | 67108864 (64 MiB) |
| `WS_OUTBOUND_FRAGMENT_BYTES` | 262144 |
| `WS_HEAD_BUFFER_CAP`, `WS_REJECT_BODY_CAP` | 65536, 65536 |
| `WS_CLOSE_NORMAL` | 1000 |
| `WS_CLOSE_PROTOCOL_ERROR` | 1002 |
| `WS_CLOSE_NO_STATUS` | 1005 |
| `WS_CLOSE_ABNORMAL` | 1006 |
| `WS_CLOSE_INVALID_PAYLOAD` | 1007 |
| `WS_CLOSE_MESSAGE_TOO_LARGE` | 1009 |
| `WS_CLOSE_INTERNAL_ERROR` | 1011 |
| `EMPTY_BYTES`, `textEncoder` | Empty bytes and UTF-8 encoder |

## 3. Handshake

### performUpgradeHandshake

1. If the signal has already aborted, fail with `signalAbortReason` without touching the transport.
2. Generate 16 random bytes and encode with standard base64 for the key. The expected accept value is `base64(SHA1(key + WS_GUID))`.
3. Acquire both directions and run `sendUpgradeRequest` and `readUpgradeHead`.
4. For status other than 101, follow the entry point's rejection handling.
5. Run `parseUpgradeHeaders` and `validateUpgradeResponse`.
6. On success detach the signal, release the writer and return response field lines, the reader and bytes remaining after the head.

On any failure, cancel the transport read half with the error and release the writer. Unlike `fetchOnStream`, this includes argument validation failures before writing. Leave the write half open.

An abort while awaiting the head cancels the transport with the abort reason, but the function returns `WS upgrade: unexpected EOF before response head; got {n} bytes` (`EOF`). When the signal has aborted, gateway-dial propagates the received error unchanged, exposing this EOF error to higher layers.

### sendUpgradeRequest

Validate path, then host, then each custom field (reserved name → token → value).

```
GET {path} HTTP/1.1
Host: {host}
Upgrade: websocket
Connection: Upgrade
Sec-WebSocket-Key: {key}
Sec-WebSocket-Version: 13
Sec-WebSocket-Protocol: {joined with ", "}     (only for nonempty subprotocols)
{custom fields in original order and case}
(blank line)
```

Terminate each line with CRLF, encode as UTF-8 and combine with any nonempty `prefix` in one write. `prefix` exists only in `wsConnectOnStream`. The client does not add `Sec-WebSocket-Extensions` but callers may provide it.

| Condition | Message | rfc |
|---|---|---|
| Empty path | `caller-supplied WS upgrade path is empty` | `RFC 9112 §3.2` |
| Forbidden character in path | `caller-supplied WS upgrade path contains a forbidden byte 0x{hex}` | `RFC 9112 §3.2` |
| Control character in host (empty host allowed) | `caller-supplied WS upgrade Host contains a forbidden control byte 0x{hex}` | `RFC 9110 §7.2` |
| Reserved field name, case-insensitive | `caller cannot override reserved WebSocket upgrade header {json name}` | None |
| Invalid field name | `caller-supplied WS upgrade header name is not a valid token: {json name}` | `RFC 9110 §5.6.2` |
| Invalid field value | `caller-supplied WS upgrade header value for {json name} contains a forbidden control byte 0x{hex}` | `RFC 9110 §5.5` |

All use code `BAD_HEADERS`.

### readUpgradeHead

Use `readHeadSection` with limit 65536 and context `WS upgrade response head`.

| Condition | Message | code |
|---|---|---|
| EOF | `WS upgrade: unexpected EOF before response head; got {n} bytes` | `EOF` |
| Over limit | `WS upgrade response head exceeded 65536 bytes without a terminator` | `HEADER_BUFFER_OVERFLOW` |
| Status line mismatch | `WS upgrade: bad status line {json line}` | `BAD_STATUS_LINE` / `RFC 9112 §4` |

Accept HTTP/1.0 status 101. Process 1xx directly, treating 100 as rejection. Preserve trailing whitespace in the reason.

### parseUpgradeHeaders

Split each line at the first colon. Keep the left side unchanged as the name and trim OWS from the right side for the value. A missing colon throws `WS upgrade: header line missing colon: {json line}` (`BAD_HEADERS` / `RFC 9112 §5`). Apply no further name, value or line count checks. Produce field lines in wire order and a map from lowercase names to values, joining duplicates with `, `.

### validateUpgradeResponse

Check in order. All errors use code `BAD_HEADERS` and rfc `RFC 6455 §4.1`.

| Requirement | Failure message |
|---|---|
| Merged `upgrade` lowercases to `websocket`. Two duplicate lines fail | `WS upgrade: missing or wrong Upgrade header: {json value or empty string}` |
| Comma-separated `connection` contains `upgrade` case-insensitively | `WS upgrade: Connection header missing Upgrade token: {json value or empty string}` |
| `sec-websocket-accept` exactly matches the expected value | `WS upgrade: Sec-WebSocket-Accept mismatch (got {json value or empty string}, expected {json expected})` |
| If present, `sec-websocket-protocol` exactly matches an offered value | `WS upgrade: server selected subprotocol {json value} not offered by client` |

Skip validation of `Sec-WebSocket-Extensions`. The later RSV check rejects compressed frames.

### Responses other than 101

`wsUpgradeAndFrame` throws `HttpProtocolError` with message `WS upgrade replied {status} {json statusText}`, `BAD_STATUS_LINE` and rfc `RFC 6455 §4.1`.

`wsConnectOnStream` parses field lines (possibly throwing for a missing colon), reads a bounded body and throws `WebSocketUpgradeRejectedError`.

Rules for `readBoundedRejectBody(reader, headers, remainder)`

| framing | body |
|---|---|
| Final TE token is chunked | Read after `decodeChunked`, up to 65536 bytes |
| CL present and a canonical positive integer | Remaining bytes plus subsequent reads, up to `min(CL, 65536)` bytes |
| CL present but zero or invalid (including duplicates) | Empty |
| Neither present | Use only buffered remaining bytes up to 65536, without further reads |

Skip content decoding for the body.

`readBoundedRejectionBytes(reader, max, {initialBytes, cancelOnDone})` starts with truncated `initialBytes` and reads until max or EOF. Skip empty chunks. Suppress read errors and retain bytes collected so far. If `cancelOnDone` is true, cancel and release the reader afterward, ignoring errors.

Only the transport and signal constrain rejection body reads. There is no separate timeout. An abort during this phase still returns the rejection error with bytes already read.

## 4. Frame encoding and decoding

### tryParseFrameHeader(buf)

Return null for insufficient bytes and continue reading. Check in order.

1. Require at least two bytes. Nonzero RSV bits produce `WS frame: non-zero reserved bits 0x{hex}` (hex is `b0 & 0x70`). RFC reference `§5.2`
2. Length 126 requires four bytes and 127 requires ten. Nonminimal encodings are allowed.
3. A set high bit in a 64-bit length produces `WS frame: 64-bit length with MSB set`. RFC reference `§5.2`
4. A 64-bit length above 2^53−1 produces `WS frame: 64-bit length {n} is not a safe integer` with n formatted as float64. RFC reference `§5.2`
5. Opcode ≥ 8 and length above 125 produce `WS frame: control frame opcode 0x{hex} with payload length {n}`. RFC reference `§5.5`
6. Opcode ≥ 8 and FIN zero produce `WS frame: control frame opcode 0x{hex} with FIN=0`. RFC reference `§5.5`

A set mask bit adds four bytes to the header length. The caller rejects masked frames. All errors above use code `BAD_HEADERS` with rfc formatted as `RFC 6455 §x`.

### writeFrame(writer, opcode, payload, fin = true)

Draw a fresh 4-byte mask per frame and combine header, mask and masked payload in one write. The first byte is `FIN | opcode`. Use the shortest length encoding (≤125, ≤65535, then 64-bit big-endian) and always set the high bit of the length byte.

### encodeClosePayload(code, reason)

Write a two-byte big-endian code (low 16 bits only) followed by the reason truncated to 123 bytes using `truncateUtf8Bytes`. Include the code even for an empty reason.

### isValidWireCloseCode(code)

1000–1003, 1007–1014, 3000–4999.

### parseClosePayload(payload, decoder)

| Payload | Result |
|---|---|
| Empty | Code 1005, empty reason |
| One byte | Fail and reply with 1002, `WS close frame payload MUST be 0 or ≥ 2 bytes (RFC 6455 §5.5.1)`, rfc `§5.5.1` |
| Invalid code | Fail and reply with 1002, `WS close frame has invalid status code {code}`, rfc `§7.4.1` |
| Invalid UTF-8 reason | Fail and reply with 1007, `WS close frame reason contains invalid UTF-8`, rfc `§5.5.1` |
| Otherwise | Code and reason with any leading BOM stripped from the reason |

Failures have type `HttpProtocolError` and code `BAD_HEADERS`.

## 5. runInboundFramePump

One background loop starts with bytes remaining after the head and runs until the connection closes.

1. Exit if closed. If a backpressure hook exists, await it first and check again after waking.
2. Parse the header and read more as needed. Treat EOF here as a clean boundary even within a partial header or between fragments.
3. Once the header is complete, check in order.

| Condition | Message | rfc |
|---|---|---|
| Mask present | `WS frame: server-to-client frame is masked (RFC 6455 §5.1)` | `§5.1` |
| Continuation without an active message | `WS frame: continuation frame with no message in progress` | `§5.4` |
| Text or binary before message completion | `WS frame: new message (opcode {n}) started while a previous message was in progress` | `§5.4` |
| Other non-control opcode | `WS frame: reserved opcode 0x{hex}` | `§5.2` |
| Accumulated size plus frame length exceeds 64 MiB | `WS message exceeded 67108864 bytes across continuation frames` | None, code `WS_MESSAGE_TOO_LARGE` |

Check size from the header alone before reading payload. Opcodes 0xB–0xF fall outside close, ping and pong and produce a reserved opcode error. Excess length or zero FIN triggers the header checks first.

4. For text with an incremental hook, deliver payload segments as they arrive and mark the final message segment. Skip empty nonfinal frames and deliver one empty segment for an empty final frame. Mid-payload EOF produces `WS frame: unexpected EOF with {remaining} payload bytes remaining` with code `EOF`.
5. For other frames wait for the entire payload. Mid-payload EOF produces `WS frame: unexpected EOF after {buffered}/{total header and payload length} bytes` with code `EOF`.
6. Pass close to the hook and end the loop. Pass ping to the hook. Ignore pong.
7. Accumulate binary (also text for the byte stream entry) until FIN and deliver the whole message, including empty messages.

Control frames may occur between fragments. Pass any loop error to the error hook and finally release the reader.

## 6. wsUpgradeAndFrame and frameDuplexOnTransport

After the handshake the byte stream behaves as follows.

- Reads deliver one byte segment per complete message regardless of text or binary, without UTF-8 validation. Without backpressure, unread messages accumulate in memory and pings always receive immediate replies. Go may apply backpressure provided it loses no data.
- Writes send each nonempty chunk as one unfragmented FIN binary frame. Ignore empty chunks.

| Event | Client frame | Read half result | Transport |
|---|---|---|---|
| ping | pong with identical payload, ignoring write failures | None | None |
| Incoming close, contents unchecked | close(1000, empty) | Normal end | Cancel read, close write |
| Boundary EOF | None | Normal end | Close write |
| Protocol error, mid-payload EOF or read error | **None** | Fail with that error | Cancel read, abort write |
| Signal abort | None | Fail with abort reason | Same as above |
| Consumer cancellation (non-Error) | close(1000, empty) | None | Cancel read, close write |
| Consumer cancellation (Error) | close(1000, empty) | None | Cancel read, abort write |
| Close writable side | close(1000, empty) | **Reads remain available** | Close write |
| Abort writable side | close(1011, `String(reason ?? "")`) | Unchanged | Abort write |

The signal stays active for the connection's lifetime and detaches on close. Ignore all close frame write failures.

## 7. wsConnectOnStream and createMessageClientOnTransport

Detach the signal after the handshake. Subsequent aborts have no effect on the connection.

### Connection interface

| Member | Meaning |
|---|---|
| `responseHeaders` | 101 response field lines in original order and case, with OWS trimmed |
| `readable` | Message stream of `{kind: "text", text}` or `{kind: "binary", bytes}` |
| `sendText(string \| ReplayableBody \| byte stream, {signal}?)`, `sendBinary(bytes, {signal}?)` | Send messages |
| `isOpen` | True until closure completes, including while `close()` writes the close frame |
| `closeInfo` | `{code, reason, wasClean}`, null before closure |
| `closed` | Resolves to `closeInfo` on close and never rejects |
| `close(code = 1000, reason = "")`, `abort(reason?)` | Never reject |

### Receiving

- With one unread message, pause before the next frame until the consumer reads it. While paused, the loop cannot answer pings or observe close or EOF. With no unread message it keeps running even without a pending read. Use a capacity-one queue and wait for it to empty before processing the next frame.
- Decode text incrementally with fatal UTF-8. Code points may span fragments. Strip a BOM only at the start of each message. Fail immediately when invalid bytes arrive without waiting for frame completion. Also fail on an incomplete sequence at message end.
- Accumulate binary data and deliver it as a whole.

### Close decisions

| Event | Client close frame | `closeInfo` | `readable` | Transport write |
|---|---|---|---|---|
| Valid incoming close | 1000, empty reason | Peer code and reason, clean | Normal end | Close |
| Invalid incoming close | 1002 or 1007, error message as reason | Same code and message, unclean | Error | Abort |
| Invalid UTF-8 text | 1007, `invalid UTF-8` | 1007, `WS frame: text message contains invalid UTF-8`, unclean | Error with same message, rfc `RFC 6455 §8.1` | Abort |
| Protocol error | 1002, error message | 1002, message, unclean | Error | Abort |
| Over 64 MiB | 1009, error message | 1009, message, unclean | Error | Abort |
| Mid-payload EOF | None | 1002, message, unclean | Error | Abort |
| Boundary EOF | None | 1006, `unexpected EOF`, unclean | **Normal end** | Close |
| Transport read error | None | 1006, error message, unclean | That error | Abort |
| `close(code, reason)` | Code, truncated reason | Original arguments (untruncated), clean | Normal end | Close |
| `abort(reason)` | None | 1011, message, unclean | Error | Abort |
| Cancel readable (non-Error) | 1000, empty | 1000, empty, clean | None | Close |
| Cancel readable (Error) | 1011, message | 1011, message, unclean | None | Abort |

At boundary EOF the transport read side has ended, so close only the write side. Other close paths cancel reads. The first event to complete closure determines `closeInfo`. While a close frame write is blocked, an abort, read failure or EOF can still determine the final outcome.

- `close()` completes once its frame is written, without awaiting a peer reply or validating the code. Concurrent local calls share one frame. A protocol error queues its own close frame. The first close write to finish determines the outcome if the connection is still open. Already queued controls drain in order before the transport write half closes or aborts. Calls after closure return immediately.
- The receive loop waits for each pong write. If a local close is already writing, a ping followed by an invalid frame or EOF queues only the pong. A direct invalid frame queues a second close (1002). Direct boundary EOF settles 1006 immediately and ends reads normally while the local write drains.
- With a binary write blocked, the order in which control frames enter the queue matters. For a ping followed by a buffered RSV error, if the local close queues behind the pong, the observed order is binary → pong → local close → 1002. Without the ping, a protocol close queued first yields 1002 and a read error. A local close queued first yields its clean result. Both close frames reach the transport in either order.
- An abort before the blocked write finishes settles 1011 immediately, fails reads with the abort reason and discards pending control frames. The active write may succeed or fail depending on how the transport responds to the abort. A local close already waiting behind it completes when the write returns.
- If the reason passed to `abort` is not an Error, wrap it as `Error(String(reason ?? "WebSocket aborted"))`.
- Queued messages remain readable after normal completion. Discard unread messages on error.

### Sending

Queue at two levels.

1. Messages execute `sendText` and `sendBinary` in call order. Failure of one does not prevent the next from starting. Invoke `open()` only when its turn arrives.
2. Write one complete frame at a time. Pong and close may intervene between frames of a fragmented message.

When execution begins, fail with the signal's reason if already aborted. If closed or closing, throw `Error("WebSocket connection is closed")`.

`sendBinary` sends one unfragmented FIN binary frame.

For `sendText` with a string, send an empty string as one empty FIN text frame. Otherwise split by code point. Take the longest prefix of at most 262144 UTF-16 code units and 262144 UTF-8 bytes without splitting a surrogate pair. Encode lone surrogates as U+FFFD.

For `sendText` with a byte stream, regroup bytes into exactly 262144-byte fragments except the last. Splits may cross code points. Hold back at least one byte until EOF to keep the last fragment nonempty. For an empty stream send one empty FIN text frame. Skip UTF-8 validation and the `contentLength` check.

Use opcode 1 for the first frame and 0 for subsequent frames. Set FIN only on the last.

Send failures

| Condition | Connection |
|---|---|
| Frame write failure (string or binary) | Abort with that error |
| Byte stream source error, abort or connection closure before writing any fragment | Remains usable |
| Same after starting a fragment write | Abort with that error because the peer has a partial message |
| String send aborted between fragments | Remains usable before the first fragment. Abort the connection afterward |

On byte stream failure cancel the source with the error. Signal abort immediately cancels the source to unblock pending reads. A signal cannot interrupt an individual frame write in progress.

## 8. ws-fetch.ts

### toWebSocketMessage(data) and fatalUtf8Decoder

Strings become text. Bytes or buffer views become binary with shared storage limited to the view. Other inputs throw `TypeError` with message `Unsupported WebSocket message data: {typeof data}`. The typeof of null is `object`. `fatalUtf8Decoder` only converts truncated reasons back to strings and never receives invalid input.

### readStreamToUtf8(stream, signal?)

Read the entire stream and decode with nonfatal UTF-8, replacing invalid sequences with U+FFFD and stripping an initial BOM. On abort cancel the source and fail with the reason. For other errors also cancel the source before rethrowing.

### wrapNativeWebSocket(ws, responseHeaders)

Wrap an accepted runtime WebSocket in the §7 interface. Only Cloudflare uses this path because Node deployments do not register runtime WebSocket fetch. Go exposes this adapter as [`ConnectWebSocketViaFetch`](../../internal/httpx/websocket_native.go). The standalone server uses the socket path.

Differences from §7

- Queue message events directly without backpressure. Unsupported data types close with 1011 and `readable` reports the TypeError.
- On native close, `closeInfo` copies the event and `readable` ends normally.
- On native error use code 1006 and the event itself if it is an Error, otherwise `Error("WebSocket error")`. Do not call native close.
- `isOpen` requires an unclosed connection and `readyState === 1`. Sending uses the same condition and error text.
- For streaming text, read the entire string first, then recheck state and send.
- When closing the native socket allow only 1000 and 3000–4999, replacing other codes with 1000. Truncate the reason to 123 UTF-8 bytes and ignore exceptions. `closeInfo` retains the original values.
- Remove all listeners after closure.

### wsConnectViaFetch(upgradeFetch, httpUrl, init)

Include caller fields and `Upgrade: websocket`, adding `Sec-WebSocket-Protocol` only when `subprotocols` is nonempty. Reserved names produce the same error as §3 before any request. Use method `GET` and pass the signal.

- For status other than 101 read at most 65536 body bytes and throw `WebSocketUpgradeRejectedError` with fields enumerated by `Headers` (lowercase and sorted).
- For 101 without a socket, report `WebSocket upgrade response returned 101 without a WebSocket handle`, `BAD_STATUS_LINE`, rfc `RFC 6455 §4.1`.
- On success accept first, then call `wrapNativeWebSocket`.

Skip validation of the returned subprotocol and accept value.

## 9. Go implementation notes

- The standard library has no WebSocket client. Common third-party libraries reject or rewrite custom fields, answer close automatically or impose message limits inconsistent with the tables above. The frame layer is small enough to implement directly from this specification.
- Use one read goroutine per connection that exits on closure. Every close path must close the transport to unblock reads.
- The socket owner determines whether closing transport writes means half-close or full close. Aborting writes means immediate closure.
