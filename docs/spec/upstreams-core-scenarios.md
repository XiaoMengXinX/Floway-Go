# Upstream scenario format

Golden vectors describe “request record + mock upstream exchanges → outbound requests, response record, stream contents and service calls”. `upstreams/core` and vendor upstream specifications share this format. Each `testdata/vectors/scenario-<topic>.json` file contains an array of scenarios.

Compile the pipeline once per scenario and execute `turns` sequentially. Turns share the session store, WebSocket slot, files and upstream records to model connection reuse and continuation.

## 1. Scenario

| Field | Meaning |
|---|---|
| `name` | Unique within file |
| `pipeline` | Pipeline ID. Core uses IDs from section 6. Vendors use op names from the `pipelines` mapping |
| `options` | Pipeline-defined constructor arguments |
| `services` | See section 2, defaults to `{}` |
| `turns` | See section 3 |

Use marker objects from [README](README.md) plus `{"$secret": v}` (pipeline Secret), `{"$utf8": s}` (UTF-8 bytes of s), `{"$lazyText": [chunk]}` (see `libs-json.md`) and `{"$repeat": [s, n]}`. Write valid UTF-8 byte output as `$utf8`, otherwise `$bytes`.

Represent errors as `{"$error": {name, message, …}}`. `name` is the class name. Include extra fields only when present on the error itself: `status`, `statusText`, `contentType`, `bodySnippet`, `headers`, `body`, `retryAfter`, `timeoutMs`, `bodyByteLength`, `maxMessageBytes`, `httpResponse`, `displayResponse`. `cause` directly contains the error object without an outer marker. For non-Error causes use `{"thrown": value}`. The `thrown`, `backgroundErrors` field also holds an error object directly.

## 2. services

| Field | Default | Meaning |
|---|---|---|
| `capture` | None | `full` provides `http.capture` with a callback that synchronously locks and drains the body stream. `metadata` provides capture without reading the body stream |
| `webSocket` | No `ws` service | `true` provides the slot from section 5 |
| `session` | No `responsesSession` | `true` provides an in-memory session store |
| `files` | No `fileStore` | Keys to bytes. Missing keys return null |
| `upstreams` | `{}` | Records for `repo.upstreams`, mapping IDs to `{…, state, version}` |

`repo` is always present. `http.fetcher(upstream)` is always present and responds according to `exchanges`.

**Session store**: `prefixHasher` is the test hasher. A checkpoint contains all bytes written so far. `writeUtf8`, `writeBytes`, `writeCheckpoint` append bytes and `writeBlob` appends UTF-8 bytes of `textHash`. `finalize` returns `"v3:" + hex(HMAC-SHA256(key="test-secret", all bytes))`.

- `lookupLongestPrefix` returns the first record satisfying `expiresAt > nowMs` in candidate order.
- `upsert` writes when no previous record exists or the new `expiresAt` is at least the old value.
- `deleteAncestors` deletes records starting at the given hash and following `parentPrefixHash` until a missing record or cycle, returning the deletion count.

**`saveState`**: Invoke the mutator once with current `(state, version)`. Write only when the result differs from the original state by reference.

## 3. turn

| Field | Default | Meaning |
|---|---|---|
| `request` | Required | Pipeline request record |
| `exchanges` | `[]` | Outbound exchanges matched in occurrence order within this turn. Consume exactly all entries |
| `nowMs` | `1800000000000` | Wall clock fixed throughout the turn |
| `consume` | Drain | For response streams, `0` never opens and `N` stops after reading N items |
| `abort` | None | `"start"` means the external signal aborted before run |
| `interruptAfterItem` | None | Provide `gracefulInterrupt` service and trigger interrupt after reading N items before reading the next |
| `abortOnReject` | false | Abort external signal when interrupt's `onRejected` is called |
| `withoutWebSocket` | false | Omit `ws` service this turn while retaining the slot |
| `expect` | Required | See section 4 |

All external aborts use reason `Error("client gone")`.

Each turn: Create host → `run` → await response → open stream and read item by item → `cancel(call)` (no reason, giving default `AbortError`) → `close()` → await background task completion.

### exchanges

Each entry's `transport` is `http` or `ws`. An `{abort: true}` element has the same meaning everywhere. On reaching it, abort the external signal with no further data.

HTTP:

| Field | Meaning |
|---|---|
| `upload: false` | Upstream responds without reading request body. Default is to read it fully first |
| `abort: true` | Abort during dial |
| `error` | Fetcher failure |
| `response` | `{status, statusText?, headers, body}` |

`response.headers` lists header rows written by the upstream. `Response.headers` combines them per Fetch, so the stage sees lowercase names sorted by name, repeated values joined by `, ` and separate `set-cookie` entries. `body: null` means no body. Each array entry represents one read: string, byte marker, `{error}` (read failure) or `{abort: true}`. Array exhaustion means EOF.

`error` is `{type?, message}`:

| `type` | Object |
|---|---|
| `transport` | `HttpTransportError` with cause `Error(message)`, a failover error |
| `bodySource` | `HttpBodySourceError(message)` |
| `nonError` | Throw string directly |
| Default | `Error(message)` without failover classification |

WebSocket (consume one entry only on fresh dial, none on reuse):

| Field | Meaning |
|---|---|
| `abort`, `error` | Same as HTTP, during dial |
| `reject` | `{status, statusText?, headers?, body?}`, fails with `WebSocketUpgradeRejectedError` |
| `headers` | Header rows of 101 response preserving original case and order |
| `replies` | `replies[i]` corresponds to the ith client message received on the connection, counting across turns. Defaults to empty |

For array `replies[i]`, enqueue elements in order after client message delivery. Elements are strings (text messages), `{binary}`, `{close: {code, reason, wasClean}}`, `{error}` (read failure) or `{abort: true}`. They take effect only when read, so a queued close leaves earlier `isOpen` unaffected. `{failSend: error}` fails that send. `{abort: true}` waits until abort.

## 4. expect

| Field | Meaning |
|---|---|
| `response` | Full response record. Record only presence of `outbound.dialStartedAt` as `{"$time": true}`. Represent streams as `{"$stream": [items read]}` |
| `thrown` | Error on `run` failure, in which case `response` is absent |
| `requests` | Outbound requests in initiation order |
| `capture` | One entry per `capture()` call, present only with capture |
| `trace` | Events in occurrence order |
| `backgroundErrors` | Error received by `onBackgroundError`, omitted if none |

HTTP requests are `{transport, upstreamId, url, method, headers, contentLength?, body?}`. `headers` lists header rows passed to the fetcher with Secrets unwrapped. `body` appears when the upstream read the body. `contentLength` appears only for replayable bodies. Exclude headers automatically added by the connection layer. WebSocket requests are `{transport, upstreamId, url, headers}`.

Entries in `capture` are `{upstreamId, url, method, headers, body?, bodyError?, events}`. `headers` retains Secrets. `body` contains the complete capture stream and `bodyError` its failure. Chunk boundaries are outside the contract. `events` lists recorder calls: `["response", head]`, `["chunk", bytes]`, `["finish"]`, `["cancel", reason or null]`, `["fail", error]`.

Comparison rules:

- Compare all `response`, `requests`, `capture.events`, `trace` item by item. Ignore object key order. Compare request bodies and WebSocket messages as text byte for byte.
- Compare Error `name`, `message` and additional fields, ignoring stack.
- Map default abort errors to `AbortError` and `This operation was aborted`.

### trace

| Event | Timing |
|---|---|
| `["http.request", i]` | Fetcher invocation, i indexes exchanges in this turn |
| `["http.cancelBody", i, reason]` | Response body cancellation. Skip bodies already at EOF or failed |
| `["ws.dial", c]` | Fresh dial, c identifies the connection within the scenario |
| `["ws.acquired", key, reused]` | `acquire` succeeds |
| `["ws.send", c, text]`, `["ws.sendFailed", c]` | One client message |
| `["ws.discard", reason]` | Handle's `discard` invoked |
| `["ws.close", c, code, reason]`, `["ws.abort", c, reason]` | Closure of a still-open connection |
| `["ws.setState", generation, state]`, `["ws.clearState", key]`, `["ws.discardActive", key, reason]`, `["ws.cooldown", key, ms]` | Service call |
| `["session.lookup", upstreamId, hashes, nowMs, matched responseId or null]` | |
| `["session.upsert", record]`, `["session.deleteAncestors", upstreamId, hash, count]` | |
| `["repo.metric", upstreamId, name, labels, value, timestamp]` | Metric observation |
| `["repo.getUpstream", id]`, `["repo.saveState", id, state]` | |
| `["file.open", key]` | `fileStore.getStream` |
| `["item", n]` | Consumer receives item n (zero-based) |
| `["interrupt.trigger", hasHandler]`, `["interrupt.accepted"]`, `["interrupt.rejected"]` | Record `trigger` event after call returns |
| `["abort"]` | Triggered by `abort` in an exchange |

Relative ordering of `item` and service calls is contractual. For example, session writes must precede consumer delivery of the terminal event.

## 5. Test WebSocket slot

Scenarios use the gateway's single-connection slot with the following semantics.

- At most one active connection, tracking `connectionKey`, increasing `generation` (starting at 1) and opaque `state` (initially null).
- `acquire`: Reuse an open connection with matching key, setting `reused` to true and ignoring new URL and headers. Otherwise close the old connection with `close(1000, "switching outbound websocket")` before dialing, unwrapping header Secrets here.
- `peekState`, `activeGeneration`: Return null on key mismatch or closed connection.
- `setState(generation, …)`: Ignore stale generations. `clearState(key)` clears only state and retains the connection.
- `discardActive(key, reason)` and handle's `discard(reason)`: Match by key and generation respectively. Mismatches are no-ops. Clear the slot before closing. Use `abort(reason)` for Error reasons, `close(1000, reason)` for strings and `close(1000, "")` otherwise.
- Store cooldown `now + durationMs` by key. It expires when `now >= deadline`.

## 6. Pipelines for core scenarios

Tests compose stages as follows. `filter` is `createFilterInboundHeadersStage({allow: ["X-Keep", "anthropic-beta", /^x-re-/]})`.

| `pipeline` | Stages (outermost first) | Request keys |
|---|---|---|
| `raw` | `sendHttpStage` | `upstream` and four `outbound.http.*` |
| `framed` | `readHttpResponseStage`, `sendHttpStage` | Same |
| Op name | `filter`, (both Anthropic ops: `attachAnthropicBetaHeaderStage`), build, decode, `readHttpResponseStage`, `sendHttpStage` | `upstream`, `model`, `payload`, `inbound.http.headers`, plus `anthropicBeta` for Anthropic and `action` for Responses |
| `openaiResponses:ws` | WebSocket terminal | `upstream`, `model`, `payload`, `action`, `outbound.http.headers?`, `outbound.ws.connectionKey` |
| `openaiResponses:session` | Session branch with `http` set to `openaiResponses` above and `ws` set to `filter` plus WebSocket terminal | Same as `openaiResponses` |

- build: `POST {upstream.config.baseUrl}/{op}`, when `action` is `compact` also add `/compact`. Pass headers unchanged. Body is `{kind: "json", value: {...payload, model: model.upstreamModelId}}`.
- WebSocket terminal: URL `toWebSocketUrl("{baseUrl}/openaiResponses")`, message `{type: "response.create", ...payload, model: model.upstreamModelId}`. `resolveMaxMessageBytes` reads handshake header `x-max-bytes`. Control handler consumes frames with `type` equal to `vendor.control`. `supportsGracefulInterrupt` comes from `options`.
- Session branch: `retentionSeconds` (default 0) and `webSocketEnabled` (default true) come from `options`. Scope key is `upstream.config.scopeKey`, default `scope`.
- `options.customCompact`: Compact uses a custom decoder that parses per default rules then adds `echoed_input: payload.input` to the result.

Core files: `scenario-sendHttpStage.json`, `scenario-readHttpResponseStage.json`, `scenario-decodeProtocolResponseStage.json`, `scenario-decodeOpenAIResponsesStage.json`, `scenario-sendOpenAIResponsesWebSocketStage.json`, `scenario-manageOpenAIResponsesSession.json`.
