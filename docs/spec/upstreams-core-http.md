# upstreams/core: HTTP transmission and bodies

`upstreams/core/runtime/src/http/`: Serialize and send outbound requests, record traffic and parse response bodies.

Dependencies:

- `libs/http`: `Fetcher`, `ReplayableBody`, `isReplayableBody`, `findHttpBodySourceError`, `isFailoverTransportError`, `HttpBodySourceError`.
- `libs/json`: `jsonReplayableBody`, `parseJSONWithRawNumbers`, `isJsonObject`, base64 and hex functions, `LazyText`.
- `libs/pipeline`: Header functions, `unwrapSecret`.
- `libs/protocols/common`: `isJsonMediaType`, `isLazyUploadedFile`, `HttpRequestBody`, `BufferedHttpBody`, `HttpMultipartPart`.

JavaScript semantics used: `TextDecoder` (strip leading BOM, fatal and nonfatal modes), `trim` whitespace set, `JSON.stringify`, UTF-16 length and slicing.

## 1. Vectors

Files live in `internal/upstreams/core/testdata/vectors/`. See `upstreams-core-scenarios.md` for markers and error notation.

- `serializeHttpRequestBody.json`: The third argument is the file store. Results include `headers` plus for each present body, `contentLength` and either `bytes` or `bodyError` (read failure). The random boundary is fixed at `00112233445566778899aabbccddeeff` for random bytes `0x00, 0x11, …, 0xff`.
- `beginCapturedRequestBody.json`: In the first argument, `capture` is `none` (capture absent), `locked` (callback locks the body stream) or `unlocked`. `chunks` gives the body source contents, `{error}` signals read failure and `{wait: s}` yields s after `releaseSource`. The second argument lists steps. Results list new events after each step settles: `["source.open", n]`, `["source.cancel", n, reason]`, `["w1", chunk or "done"]`, `["w1", "error", error]`, `["capture", …]`, `["recorder.<method>", arguments]`. Step `respond` means `onResponseStarted` and `response.*` invokes methods on its return value.

- `encodeMultipartBody.json`: Read a body containing a single lazy file part step by step. `store` gives each key's `chunks` (bytes, `{error}` or `{hang: true}`) and `open` (`reject` means failure with message `store down`, `late` waits for `release`). Step `pull` reads once, `drain` reads until completion or failure, `cancel` cancels with `"stop"` and `release` allows opening to proceed. Each step returns all bytes read in that step `["data", bytes]` followed by events `["open", key]`, `["cancel", key, reason]`, `["done"]`, `["error", error]`. Step `pull` assumes one chunk each for the boundary line, part header and each blob chunk. If Go chunks differently, compare only the concatenated bytes and whether each event occurred.

In `beginCapturedRequestBody`, the count and order of `source.open` describe lazy opening in the reference implementation. Go must meet section 5 and may skip item-by-item comparison of `source.open`.

## 2. types.ts

| Type | Fields |
|---|---|
| `OutboundHttpRequest` | `url`, `method`, `headers`, `body: HttpRequestBody` |
| `HttpResponseHead` | `status`, `headers` |
| `HttpTransportFailure` | `{kind: "aborted", reason?}` or `{kind: "transport", error}` |
| `HttpCaptureRequest` | `upstreamId`, `url`, `method`, `headers` (retains Secret), `body` (bytes, byte stream or undefined) |
| `HttpCaptureRecorder` | `recordResponse(head)`, `recordChunk(bytes)`, `finish()`, `cancel(reason?)`, `fail(error)` |
| `HttpCapture` | `(HttpCaptureRequest) → HttpCaptureRecorder`, synchronous |

`abortedHttpTransportFailure(signal?, fallbackReason?)`: If the signal has aborted, take the reason from `signal.reason` (even if null), otherwise from `fallbackReason`. Omit the key for undefined.

`UpstreamContractError(message, {status, contentType, bodySnippet, headers?, cause?})`: The upstream response violates the protocol. `contentType` is a string or null. Leave `headers`, `cause` unset when absent. No failover flag.

## 3. body.ts

`BufferedHttpBody`: `{kind: "none"}`, `{kind: "json", value}`, `{kind: "text", text}`, `{kind: "bytes", bytes}`.

### formatBufferedBodySnippet(body, maxChars = 1024)

Extract text as follows. For none use `<empty>`, for text use the original, for bytes decode nonfatal UTF-8 replacing invalid sequences with U+FFFD and stripping the BOM, and for json use `JSON.stringify(value)` with original raw number tokens. Return `<empty>` for empty text. Above `maxChars` code units, return the first `maxChars` plus `...[truncated]`, potentially splitting a surrogate pair.

### parseBufferedHttpBody(input, contentType?)

1. Null, empty string or empty bytes: `none`.
2. Decode bytes as fatal UTF-8. On failure return `{kind: "bytes"}` regardless of content type. Decoding strips one BOM. String input retains it.
3. Treat missing, null or trim-empty content type as undeclared. If declared and `isJsonMediaType` is false: `text`.
4. If nonempty after trimming, try `parseJSONWithRawNumbers`. On success, if declared JSON or the value is an object or array: `json`.
5. Otherwise: `text` with untrimmed text.

Result text excludes the stripped BOM. BOM-only bytes yield `{kind: "text", text: ""}`.

`toOwnedBytes(bytes)` returns a byte view safe to retain, an ordinary `[]byte` in Go.

### decodeJsonObjectFromBufferedBody(body, head)

For a JSON object value return `ok(value)` preserving identity. Otherwise return `err(UpstreamContractError)` with `contentType` taken from head:

| body | message | `bodySnippet` |
|---|---|---|
| none or trim-empty text | `Upstream returned invalid JSON ({status}): empty body` | `<empty>` |
| Other text or bytes | `Upstream returned invalid JSON ({status}): {snippet}` | snippet |
| Non-object json | `Upstream returned non-object JSON ({status}): {snippet}` | snippet |

Even valid JSON in text reports invalid because its content type is not JSON.

### serializeHttpRequestBody(body, headers, fileStore?)

| `kind` | body | headers |
|---|---|---|
| `none` | None | Unchanged |
| `json` | `jsonReplayableBody(value, fileStore)` | If `content-type` is absent, append `application/json` |
| `multipart` | See below | `setHeader("content-type", "multipart/form-data; boundary=…")`, replacing the previous value |

Both JSON and multipart bodies are replayable. A JSON string includes its surrounding quotes and JSON escapes. Compute the length from the plan and reopen external streams on every replay.

## 4. send.ts: sendHttp(request, options)

`request` is `OutboundHttpRequest` plus `upstreamId`. `options` is `fetcher`, `signal`, `capture?`, `fileStore?`.

1. Signal already aborted: `{ok: false, error: aborted}` without `dialStartedAt`. Skip serialization, capture and fetcher.
2. Serialize. Propagate failures directly without calling capture.
3. `beginCapturedRequestBody`.
4. Call `fetcher(url, {method, headers, signal, body?})`. Headers are ordered rows with Secrets unwrapped here. Omit the `body` key for absent bodies. `dialStartedAt` is the monotonic clock reading in milliseconds just before invocation.
5. Success: `{ok: true, head, body, recorder, dialStartedAt}` for any status.

On fetcher failure, check in order:

| Condition | Result | Capture |
|---|---|---|
| Signal aborted | `{ok: false, error: aborted(signal.reason), dialStartedAt}` | `abort(reason)` |
| `findHttpBodySourceError(error)` non-null | Throw the body source error found | `failBodySource` |
| `isFailoverTransportError(error)` | `{ok: false, error: {kind: "transport", error}, dialStartedAt}` | `fail` |
| Otherwise | Rethrow original error | `fail` |

Treat `AbortError` as an ordinary error if the signal has not aborted. This layer never retries.

`headersToWireLines(headers)` converts header entries to `[name, value]` rows and unwraps Secrets.

## 5. send.ts: beginCapturedRequestBody(capture, init)

Provide the request body to capture during upload without retaining the entire body in memory. `init` is `{upstreamId, url, method, headers, body}` and the body is bytes, `ReplayableBody` or undefined. The WebSocket stage also uses this.

Without capture, `wireBody` is the original body and other methods are no-ops. For bodies other than `ReplayableBody`, pass the same bytes directly to capture and wire.

Returns:

| Member | Purpose |
|---|---|
| `wireBody` | Pass to transport, keeping `contentLength` unchanged |
| `recorder` | Recorder returned by capture or undefined |
| `abort(reason)` | End capture body normally, cancel source, `recorder.cancel(reason)` |
| `failBodySource(error)` | Fail capture body with error, cancel source, `recorder.fail(error)` |
| `fail(error)` | Disconnect wire, let capture finish reading, `recorder.fail(error)` |
| `completeWithoutUpload(head, body?)` | Disconnect unread wire, `recordResponse`, then `recordChunk` for nonempty bodies, then `finish` |
| `onResponseStarted(head)` | Disconnect unread wire, `recordResponse`, return response-phase recorder |

If wire is still uploading at `onResponseStarted`, the returned recorder disconnects wire at `finish`, `cancel`, `fail` before forwarding the call. Otherwise return the original recorder.

### Tee requirements

States of `teeReplayableBody`: wire is `unopened`, `open`, `closed`, `detached` and capture is `active`, `detached`, `closed`. If the capture callback returns without locking the body stream, capture enters `detached`.

| Scenario | Wire | Capture |
|---|---|---|
| Both reading | Deliver each chunk to both together. Each waits until the other requests it | Same |
| Wire reaches EOF | Ends | Ends |
| Wire cancels midway | Stops | Reads the remainder from the same source |
| Source read pending when wire cancels | Stops | Receives that chunk |
| Another `open()` (proxy retry) | New complete copy read independently | Unaffected, still receives just one body |
| Wire unread at transport completion | Later reads get a new complete copy | Reads entire body independently |
| Capture cancels | Unaffected | Ends |
| Capture unlocked | Reads source directly | Opens independent copy on first read |
| Source read fails | Fails with the same error | Fails with the same error |

Buffer at most one chunk at any time. Capture always gets the complete body unless aborted, the source fails or capture cancels itself. Disconnected capture must never block wire. Each source opened must eventually be exhausted or canceled.

A locked capture that stops reading blocks upload, so capture implementations must keep reading.

## 6. multipart.ts: encodeMultipartBody(parts, fileStore?)

Returns `{body: ReplayableBody, contentType}`. Generate a boundary of 16 random bytes in lowercase hex once per encoding. Repeated `open()` on the same body use identical content. Content is unchecked for boundary collisions.

```
--{boundary}\r\n
{part header}\r\n
\r\n
{part body}\r\n
…
--{boundary}--\r\n
```

| part | header |
|---|---|
| string | `Content-Disposition: form-data; name="{name}"` |
| file | `Content-Disposition: form-data; name="{name}"; filename="{filename}"`, newline, `Content-Type: {mediaType}` |

- `escapeQuotedParameter`: Replace CR with `%0D`, LF with `%0A` and `"` with `%22`. Leave other characters unchanged and write UTF-8. Preserve part contents without escaping or newline normalization.
- `validateMediaType`: Replace an empty string with `application/octet-stream`. CR or LF throws `TypeError` with `Invalid multipart Content-Type value: {JSON.stringify(value)}`.
- With zero parts, emit only the closing delimiter line.
- Preserve field order and duplicates. Chunk boundaries are outside the contract.

Lazy files (`isLazyUploadedFile`) are `{name, mediaType, byteLength, lazyBase64}`. Check during encoding:

| Condition | Error |
|---|---|
| Store absent | `Error`: `Cannot serialize lazy multipart file part without a fileStore` |
| `byteLength` is not a nonnegative safe integer | `RangeError`: `Invalid lazy multipart file byteLength: {n}` |
| Sole chunk is a `base64-binary` blob and `rawByteLength` differ | `Error`: `Lazy multipart file byteLength mismatch for {fileKey}: expected {rawByteLength}, got {byteLength}` |
| Total length exceeds safe integer range | `RangeError`: `Multipart body exceeds safe content length` |

Compute `contentLength` from declared lengths without reading blobs. Emit raw bytes directly for a single `base64-binary` blob. Otherwise decode base64 chunk by chunk.

### openLazyMultipartStream

Read on demand without buffering the entire file. All failures are `HttpBodySourceError`. Wrap other errors in `HttpBodySourceError` with the same message and set the cause.

Count raw bytes separately for each direct binary, mixed binary and UTF-8 blob. Skip empty chunks. Reject an oversized chunk before yielding it and check for short input at EOF. Equal-length replacements pass this check. Cancellation takes precedence over a late read error or short EOF.

| Case | Message |
|---|---|
| `getStream` fails | `Failed to open external lazy-text blob stream {key}` |
| Returns null | `External lazy-text blob missing: {key}` |
| Cannot obtain reader | `Failed to acquire reader for external lazy-text blob stream {key}` |
| Overflow | `Blob size mismatch for {key}: exceeded expected {n} bytes` |
| Underflow | `Blob size mismatch for {key}: expected {n}, got {m}` |
| Read fails | `Failed reading external lazy-text blob stream {key}` |

Base64 decoding (`streamLazyBase64`) treats all chunks as continuous text. A `utf8` blob contains base64 text. Encode a `base64-binary` blob as base64 before appending.

| Case | Message |
|---|---|
| Content after padding | `Invalid canonical base64 in lazy multipart file: unexpected characters after padding` |
| Noncanonical base64 | `Invalid canonical base64 in lazy multipart file` |
| Fewer than 4 trailing characters | `Invalid canonical base64 in lazy multipart file: truncated base64 group` |
| Decoded length exceeds declared length | `Lazy multipart file decoded byteLength mismatch: expected {n}, got more than {n}` |
| Decoded length falls short | `Lazy multipart file decoded byteLength mismatch: expected {n}, got {m}` |
| Invalid UTF-8 blob | `External lazy-text blob contains invalid UTF-8: {key}`, or `External lazy-text blob contains invalid UTF-8 at EOF: {key}` if detected at the end |
| Encoded length of `base64-binary` differs from `textByteLength` | `External lazy-text base64 length mismatch for {key}: expected {n}, got {m}` |

- UTF-8 decoding preserves the BOM, making BOM-prefixed content noncanonical.
- Report “content after padding” only when padding ends a processing segment and more text follows. Interior padding in the same segment reports noncanonical. Each segment spans at most 65536 code units (`BASE64_DECODE_STEP_CHARS`) and also respects blob read chunk boundaries. Go can match this by splitting at read chunk boundaries and applying the same limit.
- Process all text first, then check truncation and finally total length.

Invalid UTF-8 has cause `TypeError`: `The encoded data was not valid for encoding utf-8`.

On cancellation, cancel the current blob reader and open no further blobs. If `getStream` is pending, cancel the resulting stream immediately. Cancellation produces no error.

Internal constants: `CRLF` is `\r\n` bytes, `randomBoundary` generates boundaries and `textEncoder`, `fatalUtf8Decoder`, `forgivingUtf8Decoder` are shared stateless UTF-8 codecs.
