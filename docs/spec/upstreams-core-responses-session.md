# upstreams/core: OpenAI Responses continuation and WebSocket

`previous_response_id` continuation, WebSocket transport and fallback between them. Covers `manage-openai-responses-session.ts`, `send-openai-responses-websocket.ts`, `lib/openai-responses-session.ts`, `lib/openai-responses-websocket.ts`, `responses-session.ts`, `outbound-websocket.ts`, `graceful-interrupt.ts`.

See `upstreams-core-scenarios.md` for scenario format and `upstreams-core-stages.md` for other stages.

Dependencies:

- `libs/protocols/openai-responses`: Canonical history functions, `writeValueToHashStream`, `toOpenAIResponsesInputItem`, `isOpenAIResponsesCompactionItem`, `isOpenAIResponsesOutputBoundaryItem`, `isOpenAIResponsesStreamEvent`, `isOpenAIResponsesTerminalEvent`, `normalizeOpenAIResponsesStreamEvents`.
- `libs/protocols/common`: `isOpenAIErrorBody`.
- `libs/json`: `jsonReplayableBody`, `parseJSONWithRawNumbers`, `isRawNumber`, `readSafeJsonInteger`, `isJsonObject`.
- `libs/http`: `WebSocketUpgradeRejectedError`, `HttpTransportError`, `findHttpBodySourceError`, `isFailoverTransportError`.
- `upstreams-core-http.md`: `beginCapturedRequestBody`, `parseBufferedHttpBody`, `UpstreamContractError`, `abortedHttpTransportFailure`.

JavaScript semantics used: RegExp `\b` (ASCII word) and `.` (excludes line breaks), `JSON.stringify`, UTF-16 slicing and WHATWG URL.

## 1. Concepts

Clients send the entire history each turn. When the gateway knows the upstream stored a response for a prefix, it sends only subsequent items and adds `previous_response_id`.

| Layer | Location | Contents | Scope |
|---|---|---|---|
| L1 | WebSocket connection's `state` | One record for the most recently completed turn | Current connection, also available with `store: false` |
| L2 | `responsesSession` store | Prefix hash to response ID | All transports, used when `retentionSeconds > 0` |

L1 record: `{upstreamModelId, requestPropsHash, prefixHash, prefixLength, responseId, durable}`. `durable` indicates that the record was also written to L2.

L2 record (`UpstreamResponsesSessionRecord`): `{upstreamId, prefixHash, responseId, parentPrefixHash: string | null, expiresAt}`, with times in epoch milliseconds. `UpstreamResponsesSessionStore`:

| Member | Requirement |
|---|---|
| `prefixHasher` | Caller-isolated `IncrementalByteHasher` already bound |
| `lookupLongestPrefix(upstreamId, hashesDesc, nowMs)` | Return `{prefixHash, responseId, expiresAt}` for the first unexpired record in candidate order, or null |
| `upsert(record)` | Write |
| `deleteAncestors(upstreamId, prefixHash)` | Delete the record and its `parentPrefixHash` chain and return the count |

## 2. outbound-websocket.ts

`UpstreamWebSocketService` is the single-connection slot interface. See `upstreams-core-scenarios.md` section 5 for semantics. `acquire` takes `{upstream, op, connectionKey, url, headers, signal}` and returns `{connection, reused, discard(reason?)}`. `discard` and `discardActive` are idempotent and never fail.

| Symbol | Behavior |
|---|---|
| `WebSocketStaleConnectionError(message, cause?)` | A reused connection failed before the first event |
| `WebSocketMessageTooLargeError(bodyByteLength, maxMessageBytes)` | Message is `WebSocket request payload ({bodyByteLength} bytes) exceeds server limit ({maxMessageBytes} bytes).`. Retains both fields |
| `toWebSocketUrl(url)` | Parse with WHATWG. Map `https:` to `wss:` and `http:` to `ws:`, keep `wss:`, `ws:` unchanged and return normalized href. Other protocols throw `Error` with `Cannot convert URL with protocol "{protocol}" to WebSocket URL`, including the colon in protocol. Parse failure throws `TypeError` with `Invalid URL` |

Neither error has a failover flag.

## 3. graceful-interrupt.ts

`createGracefulInterruptController()` returns `{control: {register}, trigger}` and stores only one handler.

- `register(handler)` replaces the existing handler and returns an idempotent unregister function that clears only its own handler if still current.
- `trigger(callbacks)`: Return false without a handler. Otherwise clear it first, invoke `handler(callbacks)` synchronously and return true. Each registration fires at most once.

`callbacks.onAccepted` means the upstream acknowledged and will reach a terminal event. `onRejected` calls for immediate hard cancellation.

## 4. lib/openai-responses-session.ts

Constants: `UPSTREAM_RESPONSES_PREFIX_HASH_DOMAIN = "floway:egress-prefix:v3"`, `UPSTREAM_RESPONSES_REQUEST_PROPS_HASH_DOMAIN = "floway:egress-request-props:v1"`, `UPSTREAM_RESPONSES_MAX_LOOKUP_CANDIDATES = 4`.

`REQUEST_PROPS_IGNORED_KEYS`: `input`, `previous_response_id`, `stream`, `stream_options`, `background`, `generate`, `client_metadata`, `access_programs`, `request_country`.

| Function | Behavior |
|---|---|
| `computeOpenAIResponsesRequestPropsHash(hasher, payload)` | Start a new hash stream, perform `writeValueToHashStream(domain)`, `writeValueToHashStream(payload excluding ignored keys)` in order and return `finalize()`. Encoding ignores key order and distinguishes `x: null` from omission |
| `computeUpstreamResponsesPrefixSeed(hasher, scopeKey, upstreamModelId)` | Write array `[prefix domain, scopeKey, upstreamModelId]` and return checkpoint |
| `createUpstreamResponsesPrefixState(seed)` | Initial canonical history state |
| `advanceUpstreamResponsesPrefixStateMany(hasher, state, items)` | New advanced state, preserving the original |
| `finalizeUpstreamResponsesPrefixHash(hasher, state)` | Hash for the state |
| `advanceUpstreamResponsesPrefixHashMany(hasher, seed, items)` | Combines the three steps above |
| `outputItemsToReplayableInputItems(output)` | Apply `toOpenAIResponsesInputItem` per item. Any null makes the entire result null |
| `findLastCompactionIndex(items)` | Index of last compaction item or -1 if absent. Excludes `compaction_trigger` |
| `computeUpstreamResponsesExpiresAt(nowMs, retentionSeconds)` | `ttl = seconds * 1000`, returning `nowMs + ttl - min(60000, floor(ttl * 0.1))` |

### findOpenAIResponsesBoundaryIndices(input)

Continuation splits fall after upstream output and before new client input. Scan from the beginning, tracking `sawNonReasoning` (initially false):

- Output boundary item (`isOpenAIResponsesOutputBoundaryItem`): Set true for non-reasoning items.
- Otherwise: If `index > 0` and `sawNonReasoning`, record `index`. Then set false.

Keep only the last four in ascending order. Consecutive trailing outputs have no subsequent input and yield no split.

### scanOpenAIResponsesPrefixCandidates(hasher, seed, input)

Return `{candidatesDesc: [{splitIndex, prefixHash}], hashedThroughIndex, stateAtHashedThrough}`. With no splits return an empty list, zero and initial state. Otherwise hash only `input[0 .. largest split index)` in one sequential pass, sampling at each split. Order candidates longest first, with `hashedThroughIndex` equal to the largest split. Hash remaining items at write time.

`scanOpenAIResponsesPrefixCandidatesLazy.json` and `computeOpenAIResponsesRequestPropsHashLazy.json` pair LazyText with equivalent strings. Both must hash identically. Scan results list only candidate hashes, using seed `("scope", "m")` and the scenario test hasher.

### Error classification

`extractOpenAIResponsesErrorCode(error)`: When `kind` is `protocol`, read code (for `isOpenAIErrorBody` from `error.error.error`, otherwise at top level). Return a nonempty string or null. Other kinds yield null.

`classifyOpenAIResponsesPreviousResponseMismatch(error)` returns `none`, `not_found`, `unsupported`. Only handle `protocol` errors with status 400 or 404. Read `code`, `param`, `message` from the same location and check in order:

| # | Condition | Result |
|---|---|---|
| 1 | `mentions` and (code is `unsupported_parameter` or message matches `/\b(unsupported\|not supported)\b/i`) | `unsupported` |
| 2 | Code is `previous_response_not_found` | `not_found` |
| 3 | Param is `previous_response_id` | `not_found` |
| 4 | `mentions` and message matches `/\b(not found\|does not exist\|invalid\|expired\|unknown\|cannot be used\|cannot be resolved)\b/i` | `not_found` |
| 5 | Message matches both `/\bresponse\b.*\bnot found\b/i` and `/\bresp_\|previous/i` | `not_found` |
| 6 | Otherwise | `none` |

`mentions`: Param is `previous_response_id` or message matches `/\b(previous_response_id|previous response)\b/i`. In the table `\|` is Markdown escaping for `|`. Corresponding constants in order: `UNSUPPORTED_MESSAGE_PATTERN`, `PREVIOUS_RESPONSE_MISMATCH_KEYWORD_PATTERN`, `NOT_FOUND_WITH_RESPONSE_REF_PATTERN`, `RESPONSE_REF_HINT_PATTERN`, `PREVIOUS_RESPONSE_MENTION_PATTERN`.

## 5. createManageOpenAIResponsesSessionBranch(options)

Branch, `options`:

| Field | Meaning |
|---|---|
| `name` | Stage name |
| `needs?` | Extra request keys passed to the three resolvers below |
| `resolveRetentionSeconds(input)` | L2 retention in seconds, `<= 0` disables L2 |
| `resolveScopeKey(input)` | String isolating endpoints and accounts |
| `resolveWebSocketEnabled(input)` | Whether this upstream uses WebSocket |

`input` is `{upstream, model}` plus keys from `needs` actually present on the request.

Ports: request needs `upstream`, `model`, `payload`, `action` and `options.needs`. Edge `http` provides `payload`. Edge `ws` provides `payload` and `outbound.ws.connectionKey`. Both edges need and provide `response`. The branch declares `response` for cancellation short circuits. Other keys (e.g. `outbound.dialStartedAt`) come from the selected call.

### 5.1 Entry

1. `action !== "generate"`: Send original request via `http` and return directly.
2. `wsEnabled = ws service present && resolveWebSocketEnabled && payload.background !== true`.
3. `!wsEnabled` and either session missing or `retentionSeconds <= 0`: Send original request via `http` and return directly.
4. `connectionKey = JSON.stringify([upstream.id, upstream.version, scopeKey])`.
5. `externalState`: Any of `previous_response_id`, `conversation`, `prompt` is present and non-null. `canRead = !externalState && input nonempty`.

Call resolvers in order of retention, WebSocket (only with service present), then scope key.

### 5.2 Lookup

Scan prefixes, hash request props and query L2 each at most once per turn, caching results.

**L2** (`resolveL2Continuation`): Requires `canRead`, a session and `retentionSeconds > 0`. Skip database lookup without candidates. Query with all candidate hashes longest first and the current time. A returned `prefixHash` outside the candidate set throws `Error` with `Upstream responses session store returned unmatched prefixHash "{hash}"`.

**L1** (`resolveL1Continuation`): Requires `canRead` and a session (for its hasher). A null `peekState`, different `upstreamModelId` or different request props hash means a miss. Then:

1. Identical candidate hash: Hit.
2. Otherwise if `0 < prefixLength < input.length`, hash `input[0 .. prefixLength)` directly. Equality gives a hit at `prefixLength`. This handles interrupted turns without an ordinary boundary.
3. Otherwise miss. Keep the L1 record.

**Initial continuation** (`resolveInitialWsContinuation`):

| L1 | Condition | Result |
|---|---|---|
| Miss | | L2 |
| Hit | `retentionSeconds <= 0`, L1 split at least as long as the longest candidate, or no candidates | L1, skip database lookup |
| Hit | Longer candidate exists | Query L2. Use L2 only for a strictly longer split, otherwise L1 |

A continuation request (`sliceDeltaPayload`) is `{...payload, previous_response_id: responseId, input: input.slice(splitIndex)}` with other fields unchanged.

### 5.3 WebSocket attempt

`runWsAttempt(continuation, allowFreshWs)` sends once via edge `ws` and awaits the response:

| Classification | Test (in order) | Action |
|---|---|---|
| Success | `response.ok` | Accept |
| `abort` | `aborted` | Accept failure |
| `handshake_rejected` | `transport`, `WebSocketUpgradeRejectedError` | `discardActive(key, "handshake_rejected")`, cool down for 300000ms → HTTP |
| `stale_connection` | `transport`, `WebSocketStaleConnectionError` | `discardActive(key, "stale_connection")` → fresh connection if `allowFreshWs`, otherwise HTTP |
| `message_too_large` | `transport`, `WebSocketMessageTooLargeError` | Keep connection and L1 → HTTP |
| `ws_transport_fallback` | Other `transport` | `discardActive(key, "ws_transport_fallback")` → HTTP |
| `connection_limit` | Code is `websocket_connection_limit_reached` | `discardActive(key, "connection_limit")` → same as stale |
| `message_too_large` | Code is `websocket_message_too_large` | Keep connection and L1 → HTTP |
| `rate_limit` | Status 429 | Accept failure |
| `previous_response_mismatch` | Attempt used continuation and mismatch classification differs from `none` | Invalidate continuation and retry without it on the same connection |
| `server_5xx` | status `>= 500` | `discardActive(key, "server_5xx")` → HTTP |
| `client_4xx` | Otherwise | Accept failure |

- `abort`, `rate_limit`, `client_4xx`: If `allowFreshWs` and this attempt used continuation, first `clearState(key)`.
- For rejected attempts, `scope.cancel(call)` before further action.
- `raw` errors lack a code. Classify by status.

**Invalidate continuation** (`invalidateContinuation`): Record that `responseId`. `clearState(key)`. If `unsupported` set `suppressSessionWrite`. If `durable` await `deleteAncestors(upstream.id, prefixHash)`. If `durable` and session is absent, throw `Error` with `Durable continuation requires UpstreamServices.responsesSession`.

### 5.4 Overall state machine

Check the attempt signal after initial continuation selection, L2 lookup, invalidation and connection discard. Return `aborted` on cancellation. For handshake rejection mark the cooldown before the post-discard check. If a failed exchange has already returned when cancellation is observed, return that failure directly, skipping classification, retries and fallback.

```
start
 ├─ !wsEnabled or cooling down ─────► HTTP(retryOn5xx = wsEnabled)
 └─ WS#1(initial continuation, allowFreshWs = true)
      ├─ accept ► end
      ├─ fresh connection ► WS#2(valid L2 or no continuation, allowFreshWs = false)
      │            ├─ accept ► end
      │            └─ HTTP(retryOn5xx = true)
      └─ HTTP(retryOn5xx = true)
```

At most two WebSocket connections per turn. Each connection allows at most one mismatch retry because the retry omits continuation. WS#2 skips L1.

**HTTP fallback sequence** (`runHttpFallbackLadder`):

1. For a valid L2 hit, send with continuation via `http`:
   - Success: Accept.
   - Mismatch: Cancel, invalidate continuation and proceed to step 2.
   - `retryOn5xx` and a 5xx from `protocol` or `raw`: Cancel and proceed to step 2. Keep continuation.
   - Other failures (abort, transport, 429, remaining 4xx): Accept failure.
2. Send original request via `http` and accept its result.

Thus HTTP 5xx receives no retry when WebSocket is disabled.

### 5.5 Write conditions

When the foreground has disconnected, return a successful response unchanged. An existing session wrapper checks the foreground before each event and continues passing events downstream for metering, skipping L1 updates and clears and L2 writes after disconnect. Earlier writes stand.

Return the selected failure unchanged. On success return unchanged without wrapping the stream if any of the following holds: `externalState`, `payload.truncation === "auto"`, `payload.background === true`, missing session.

| Write | Condition |
|---|---|
| L1 | WebSocket result, non-null `activeGeneration(key)` and no `suppressSessionWrite` |
| L2 | `retentionSeconds > 0`, no `suppressSessionWrite` and `payload.store !== false` |

Return unchanged if neither applies. Thus `store: false` can read L2 but cannot write it.

Compute write context before returning: `seed`, `afterInputState` (state after full input, reusing scan results without rehashing the prefix), input length, `parentPrefixHash` (hash of continuation actually used or null), and whether input contains `compaction_trigger`. The stream must release the payload by return time.

### 5.6 Stream wrapping (wrapUpstreamSessionStream)

Forward item by item. Handle only the first of the following events and complete writes before forwarding it:

| event | L1 | L2 |
|---|---|---|
| `response.completed`, non-null chain | First `setState(generation, record)` | Then `upsert` and await it. When `response.store === false`, skip write and set L1's `durable` to false |
| `response.completed`, null chain | `clearState` | Skip |
| `response.incomplete`, `incomplete_details.reason === "interrupted"`, non-null interrupted chain | `setState`, `durable: false` | Skip |
| Other `response.incomplete` | `clearState` | Skip |
| `response.failed`, `error` | `clearState` | Skip |

Forward an err item and end, leaving L1 unchanged (underlying connection already discarded). Early stream end skips writes. Failure of `upsert` fails the stream with that error and prevents terminal event delivery. Compute `expiresAt` using write time. Use the generation obtained before stage return so old streams cannot write to replacement connections.

**Completed chain** (`buildCompletedPrefixChain`) is null if:

- `response.id` is not a nonempty string,
- output contains an unreplayable item, is empty, ends without an output boundary or contains only reasoning,
- output contains compaction and an item other than reasoning, a user message or a compaction item precedes the last compaction, or
- output lacks compaction and input contains `compaction_trigger`.

| output | `prefixHash` | `prefixLength` | `parentPrefixHash` |
|---|---|---|---|
| With compaction | Starting from `seed`, hash only the entire output | Output length | null |
| Without | Continue hashing output from `afterInputState` | Input length + output length | Value from write context |

Skip checking `response.truncation` because some upstreams always echo `auto`.

**Interrupted chain** (`buildInterruptedLocalPrefixChain`): If ID is a nonempty string, input excludes `compaction_trigger` and all output is replayable without compaction, compute as for the case without compaction. Output may be empty or reasoning only.

## 6. lib/openai-responses-websocket.ts

| Function | Behavior |
|---|---|
| `extractUpstreamResponseId(event)` | Return `event.response.id` if a nonempty string, otherwise null |
| `parseJsonObjectFrame(text)` | Retain BOM. Leading U+FEFF causes parse failure. Parse via `parseJSONWithRawNumbers`. Failure gives `err({message, cause})` with message `Malformed upstream OpenAI Responses WebSocket JSON: {text}`. Non-object gives `err({message})` with message `Malformed upstream OpenAI Responses WebSocket JSON: expected JSON object` |
| `handshakeHeadersForFirstTurn(lines)` | Remove `connection`, `content-encoding`, `content-length`, `content-type`, `keep-alive`, `sec-websocket-accept`, `sec-websocket-extensions`, `sec-websocket-protocol`, `transfer-encoding`, `upgrade` case-insensitively, preserving remaining entries and order |
| `extractJsonRecordHeaders(value)` | Empty for non-objects. Per key, preserve strings, stringify numbers and booleans using original raw number tokens, take only string array elements as separate rows and ignore everything else |
| `inferErrorStatusFromCode(code)` | `previous_response_not_found`, `websocket_connection_limit_reached`, `websocket_message_too_large`, `invalid_request_error`, `unsupported_parameter` maps to 400, `rate_limit_exceeded` to 429, otherwise null |

`parsePreStreamErrorHead(event)` returns `{status, headers}`:

- Read code from `error.code`, falling back to top-level `code` for non-strings.
- Read status from `status`, falling back to `status_code` for non-safe integers. Use values from 400 through 599, otherwise the inferred value, then 500.
- Headers consist of top-level `headers` followed by `error.headers`, then `setHeader("content-type", "application/json")`.

## 7. createSendOpenAIResponsesWebSocketStage(options)

Terminal with name `options.name`, default `upstream:openai-responses:send-ws`.

| Item | Contents |
|---|---|
| request | Required `upstream`, `model`, `payload`, `outbound.ws.connectionKey`, optional `outbound.http.headers`, plus `options.needs` |
| response | Required `response`, optional `outbound.dialStartedAt` |

| `options` | Meaning |
|---|---|
| `build(input)` | Returns `{url, headers, message}`. Input is `{upstream, model, payload, headers, ...needs}`, with `[]` for absent headers |
| `resolveMaxMessageBytes?(handshake headers)` | Upstream-declared message limit, null for unlimited. Called every turn including on reused connections |
| `createControlEventHandler?({upstream})` | Created once per turn, returns a handler or null. Handler receives `(event, detach)` and returns true for a consumed frame |
| `supportsGracefulInterrupt?` | Defaults to false |

### 7.1 Sending

1. Signal already aborted: Return `aborted` without `dialStartedAt`.
2. Missing `ws` service: Throw `Error` with `Stage "{name}" requires UpstreamServices.ws`.
3. `build`, create control handler and compile message to `jsonReplayableBody`.
4. `beginCapturedRequestBody` with method `WS` and header list returned by `build`.
5. Record `dialStartedAt`, `acquire`.
6. Check size. Fail if message bytes strictly exceed the limit. Keep connection open.
7. Check cancellation again and arm optional attempt retention immediately before sending JSON as one text message without a trailing newline.

Keep the attempt armed through ping and consumed control events. On any path after arming that exits before stream handoff, determine the result or exception first, then disarm. A successful handoff stays armed even when the first event is terminal.

| Failure | `response` | Connection | Recorder |
|---|---|---|---|
| Abort during `acquire` | `aborted` | None | abort |
| Upgrade rejected, 401 or 429 | `decodeProtocolErrorBody(response head, parseBufferedHttpBody(body))` | None | Record response and finish |
| Upgrade rejected, other status | `transport(WebSocketUpgradeRejectedError)` without head | None | Same |
| Failover error from `acquire` | `transport(error)` | None | fail |
| Other error from `acquire` | Throw | None | fail |
| Oversized message | `transport(WebSocketMessageTooLargeError)` | Keep | fail |
| Abort while sending | `aborted` | discard(reason) | abort |
| Body source failure while sending | Throw that `HttpBodySourceError` | discard(error) | failBodySource |
| Other send failure | `transport(WebSocketStaleConnectionError(message, cause))` for reused connection. Original error for fresh connection, wrapping non-Error in `HttpTransportError` | discard(error) | fail |

All post-dial results include `dialStartedAt`.

### 7.2 Waiting for the first event

Listen for abort while waiting and `discard(reason)` when triggered. Read one message per iteration:

| Message | Result | Connection | Recorder |
|---|---|---|---|
| Read failure | `aborted` on abort, otherwise same wrapping rules as send failure | discard(error) | cancel or fail(original error) |
| Stream end | `aborted` on abort, otherwise stale error for reused connection or `HttpTransportError(Error(message))` for fresh connection | `discard("upstream websocket closed before first response event")` | cancel or fail |
| binary | Contract error with message `Upstream WebSocket emitted unexpected binary frame before first response event` and snippet `<binary>` | discard(error) | fail |
| Not a JSON object | Contract error with message from `parseJsonObjectFrame` | discard(error) | fail |
| `type` is `ping` | Ignore | | |
| `type` is `error` | `decodeProtocolErrorBody(parsePreStreamErrorHead(event), {kind: "json", value: event})` | `discard("upstream websocket returned 401")` only for status 401 | Response head, original text (without newline), finish |
| Control handler returns true | Ignore | | |
| Missing string-valued `type` | Contract error with message `Malformed upstream OpenAI Responses WebSocket event: missing string "type"` | discard(error) | fail |
| Otherwise | Success | | Response head |

Stream end message is `Upstream WebSocket closed before first response event`. With `closeInfo` append ` (code {code}: {reason})`, using ` (code {code})` for an empty reason.

Contract error fields: status 200, contentType `application/json`, headers `[]`. For malformed input the snippet contains the first 1024 original code units without a truncation marker. Return these as `transport` without head.

Ordering: `ping` and `error` precede the control handler. `error` frames bypass the handler.

Success head is `{status: 200, headers}`: `handshakeHeadersForFirstTurn(handshake headers)` for fresh connections and `[]` for reused ones. Thus handshake headers appear only on the connection's first turn.

On unexpected exceptions in the loop (e.g. control handler throws), discard the connection and propagate.

### 7.3 event stream

Emit raw frames via `normalizeOpenAIResponsesStreamEvents` and end after the terminal event. Record each accepted frame as original text plus `\n` in `recorder.recordChunk`, including the first event and interrupt ACK. Skip `ping` and control events.

If the first event is terminal, record it, `finish()`, yield and end.

For each subsequent message:

| Message | Yield | Recorder |
|---|---|---|
| Read failure | `err({kind: "transport", error: {kind: "transport", error}})` | fail(original error) |
| Stream end | Same, error `HttpTransportError(Error("Upstream WebSocket closed before terminal event…"))` with suffix rules above | fail |
| binary | Same, error `UpstreamContractError("Upstream WebSocket emitted unexpected binary frame")` | fail |
| Not a JSON object | `err({kind: "parse", message, raw, cause?})` | fail(Error(message)) |
| `ping` | None | |
| `response.interrupt.accepted`, `.failed` | See 7.4 | chunk |
| Control handler returns true | None | |
| Missing string `type` | `err({kind: "parse", message: missing-type text, raw})` | fail(Error(message)) |
| Terminal event | `ok` then end | chunk, finish |
| `error` | `ok` then end | chunk, finish |
| Otherwise | `ok` | chunk |

If the signal has aborted, read failure, stream end and parse failure all yield `err(aborted, reason)` with recorder `cancel(reason)`.

On abort immediately unregister the interrupt handler and `discard(reason)` so unread frames cannot reach the next turn. Listen until producer completion, including after terminal. Canceling the call after consuming the terminal event but before reading to stream end also discards the connection. Consumers must drain the stream to retain the connection.

Connection handling at completion, first match wins:

| Condition | Reason for `discard` |
|---|---|
| Terminal reached without pending or unexpected ACK | Keep for reuse |
| Signal aborted | `signal.reason` |
| Received `error` frame | `upstream emitted mid-stream error event` |
| Pending ACK | `terminal event arrived with unacknowledged response.interrupt in flight` |
| Unexpected ACK | `upstream emitted unexpected response.interrupt acknowledgement` |
| Otherwise | `stream terminated before terminal event` |

`response.incomplete` and `response.failed` are terminal and retain the connection.

Stream released unopened: Use scope abort reason or `unopened websocket response disposed` if unaborted. Recorder `cancel(reason)`, release reader, `discard(reason)`.

Signal already aborted at producer startup: Cancel recorder, discard and yield one `aborted`.

### 7.4 Graceful interrupt

Enable only when `supportsGracefulInterrupt` is true and service provides `gracefulInterrupt`. Register the handler after receiving the first event and before yielding it. If the response ID is still unknown, register on first seeing `event.response.id`.

On trigger the handler sends:

`{"type":"response.interrupt","response_id":"{id}","mode":"discard_partial_items"}`

State is `awaitingAck`, `callbacks`, `unmatchedFrame`:

| Event | Transition |
|---|---|
| Trigger | `awaitingAck = true`, save callbacks and send asynchronously |
| Send fails before terminal without abort | `awaitingAck = false`, clear callbacks, `onRejected()`. Stream continues |
| ACK without callbacks or with mismatched `response_id` | `unmatchedFrame = true`. If callbacks exist, `onRejected()`. Leave `awaitingAck` unchanged |
| Matching `accepted` | `awaitingAck = false`, `onAccepted()` |
| Matching `failed` | `awaitingAck = false`, `onRejected()` |
| Terminal event or `error` | Unregister handler, clear callbacks and retain `awaitingAck` |

Exclude ACK from output stream. If the signal has aborted when `onRejected()` returns, yield `aborted` and end. After upstream acceptance, end the turn with `response.incomplete`, `reason: "interrupted"` and write L1 per 5.6.

If terminal arrives before ACK, discard the connection to prevent the next turn reading the late ACK.

## 8. Concurrency

- A slot serves one turn at a time, enforced by serial inbound WebSocket processing. The stage takes no locks.
- Interrupts originate in a separate execution flow. Synchronize registration, triggering, send failure callbacks and frame handling in Go. `onRejected` may reenter and abort the same scope.
- Interrupt frames and `response.create` share a connection. Serialize writes.
- Abort callbacks and final cleanup may both trigger `discard` repeatedly. Only the first invocation takes effect.
- Prefix hashing must preserve shared state because L1, L2 and writes share scan results.

## 9. Internal symbol index

| Symbol | Location |
|---|---|
| `WS_HANDSHAKE_FALLBACK_COOLDOWN_MS` | 300000, 5.3 |
| `hasExternalStateReference` | 5.1 step 5 |
| `isRetainedCompactionPrefixItem` | 5.6, items allowed before compaction in a completed chain: reasoning, messages with user role and compaction items |
| `buildDurableRecord` | 5.6, null when `response.store === false`, otherwise generates an L2 record |
| `classifyWsAttemptError` | 5.3 test column |
| `isHttpServerError` | 5.4, `protocol` or `raw` with status `>= 500` |
| `UPGRADE_HANDSHAKE_STRIPPED_RESPONSE_HEADERS` | Section 6 set of names for `handshakeHeadersForFirstTurn` |
| `utf8Encoder` | UTF-8 encoding of recorder chunks |
| `createOpenAIResponsesWebSocketEventStream` | 7.3 |
| `readFirstMessageWithAbort` | 7.2. If already aborted on invocation, fail with the reason. Without a reason use an `AbortError` (`DOMException`) with message `Aborted`. Classify as read failure |
