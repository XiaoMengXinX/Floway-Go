# gateway/data-plane OpenAI Responses state and WebSocket

Covers `lib/session/*`, `stages/manage-session.ts` and `websocket/*` under `pipelines/chat/openai-responses`. See [gateway-data-plane-responses.md](gateway-data-plane-responses.md) for the rest of the route.

Dependencies include `cloneStoredOpenAIResponsesItem`, `cloneStoredOpenAIResponsesSnapshot`, `compareOpenAIResponsesItemsByFreshness`, `scopedOpenAIResponsesKey`, `openaiResponsesStateCutoff`, `quantizeOpenAIResponsesRefreshedAt`, the content hasher and both repos from [gateway-repo-responses.md](gateway-repo-responses.md), `createWebSocketSessionStage`, `createStreamKeepAliveWaiter`, `responsesContentHasherFor` and `panicHttpStatus` from [gateway-data-plane-common.md](gateway-data-plane-common.md), and `createGracefulInterruptController` from [upstreams-core-services.md](upstreams-core-services.md).

This document covers client-facing state. `previous_response_id` points to the gateway's own snapshot. See [upstreams-core-responses-session.md](upstreams-core-responses-session.md) for upstream continuation (upstream `previous_response_id`, WebSocket slot and generation).

## 1. Data

- An item has shape `{id, apiKeyId, payload: {item}, itemHash, refreshedAt}`. `id` is the item's own ID. Input items without IDs use `stored_…` only as a storage key, leaving the item itself unchanged.
- A snapshot has shape `{id: <response id>, apiKeyId, itemIds, refreshedAt}`. `itemIds` follows conversation order and may contain duplicates.
- Scope all queries to `apiKeyId`.
- Always quantize `refreshedAt` to UTC day boundaries.

Each ID must identify the same content. Otherwise `assertSameItem` throws `OpenAI Responses item id collision: <id>`.

### Storage policy

`retention` is `clientSettings.openaiResponsesRetentionSeconds.value`. Zero disables durable storage.

| Scenario | Read order | Writes | Client-visible `store` |
|---|---|---|---|
| HTTP, retention 0 | None | None | false |
| HTTP, `store: false` | repo | None | false |
| HTTP, `store` true, null or absent | repo | repo | true |
| WebSocket, retention 0 or `store: false` | Connection memory, then repo if retention is nonzero | Connection memory | false |
| WebSocket, otherwise | Connection memory, repo | Connection memory, repo | true |

- `httpSessionWritesState(retention, store)` evaluates `retention !== 0 && store !== false`.
- `createDurableBacking` returns null when retention is zero.
- `createOpenAIResponsesHttpStore` and the WebSocket session’s `createStore` require the repository, policy, start time, store option and `sourceFileStore`. Callers convert null `store` to undefined.
- `policy = {apiKeyId, retentionSeconds, contentHasher}`.

## 2. `lib/session/store.ts`

### 2.1 Backing

A backing provides `durable`, `lookupItems({apiKeyId, ids, itemHashes})`, `insertItems`, `refreshItems(items, refreshedAt)`, `lookupSnapshot` and `insertSnapshot`.

**`RepoOpenAIResponsesStatefulBacking`** sets `durable` to true. At construction it fixes `earliestVisibleCutoff` using `openaiResponsesStateCutoff(startedAt, retention)`. All subsequent reads and item writes carry this cutoff, keeping visibility consistent throughout the request.

- `lookupItems` runs ID and hash queries concurrently, merges their results and deduplicates by `scopedOpenAIResponsesKey`. Keep the first position and the last value.
- Forward the remaining operations directly to `openaiResponsesItems.insertMany`, `refreshMany`, `openaiResponsesSnapshots.lookup` and `insert` respectively. `insert` takes no cutoff. Both transports pass `services.fileStore` as the third argument to `insertMany` through durable backing so virtual blobs survive pack deletion as persistent copies.

Each WebSocket connection has one **`MemoryOpenAIResponsesStatefulBacking`** with two ordered maps for items and snapshots. `scoped(hasher)` returns a backing view with `durable: false`. Different API keys share the instance with data partitioned by key. Entries never expire, allowing continuation beyond durable retention.

- `lookupItems` returns copies sorted by freshness for rows matching `apiKeyId` and either an ID or a hash. Empty queries return immediately. ID-only queries probe unique scoped keys directly and omit misses.
- `insertItems(items, hasher)` first quantizes `refreshedAt` for the whole batch and checks collisions via `assertSameItem` against earlier batch entries and stored items. Only after all checks pass does it write copies of new items. Then it raises existing items' `refreshedAt` to the input value if later.
- `refreshItems(items, refreshedAt, hasher)` looks up all items first. If any are missing, throw `Error('OpenAI Responses item disappeared before retention refresh: <first missing id>')`. Then call `assertSameItem` and advance the timestamp for each item.
- `lookupSnapshot` returns a copy or null.
- `insertSnapshot` quantizes the timestamp. If a snapshot with the same key exists and the new timestamp is no later, do nothing. Otherwise delete all snapshots for this API key, save the new one and call `pruneUnreferencedItems`. A connection thus retains only the latest response per API key.
- `evictSnapshot(apiKeyId, id)` deletes the snapshot and prunes even if the snapshot was absent.
- `pruneUnreferencedItems` removes items unreferenced by any remaining snapshot across all API keys.
- `collectReferencedBlobFileKeys` scans every local row’s `payload.item` across API keys, including rows awaiting pruning. Recursively visit arrays and own enumerable object values. Treat `LazyText` as a leaf and collect its blob chunks’ `fileKey` strings in a set.

### 2.2 `LayeredOpenAIResponsesStatefulStore`

Each turn has one instance holding `loadedItems` (ID to item), `loadedByItemHash`, `stagedInputItemIds`, `previousSnapshotItemIds`, a record of canonical row reference and persisted day for each backing and ID and a hash cache keyed by item object identity.

| Member | Behavior |
|---|---|
| `constructor(options)` | Save `{apiKeyId, contentHasher, reads, writes}` |
| `apiKeyId` | Read from options |
| `writesState` | True when `writes` is nonempty |
| `writesDurableState` | True when any write backing is durable |
| `getItemById(id)` | Copy of the loaded item or undefined |
| `hashInputItem(item)` | `contentHasher.hashValue(item)` cached by object identity |
| `stageInputItems(items)` | Do nothing if `writesState` is false. Otherwise call `stageInputItem` for each item |

`loadItems({ids, itemHashes})` excludes loaded IDs and queries in `reads` order. Each backing receives the remaining IDs and all hashes. After passing results through `rememberItem`, update the remaining IDs. Stop early when both IDs and hashes are empty.

`rememberItem(row)` makes a copy. Ignore the row if an existing row with the same ID has an equal or later `refreshedAt`. Otherwise clone it into turn ownership and mark it committed for the source backing only. Update the hash index only if it lacks an entry or the new row ranks higher in freshness.

`loadSnapshot(id)` tries each read backing in order.

1. If the snapshot is absent, try the next backing.
2. Load all its items. If any are missing (for example, expired), try the next backing.
3. If there are write backings, use `quantize(Date.now())` for `refreshedAt`, commit unique items in first-occurrence order and write `{...snapshot, refreshedAt}` concurrently to every other writable backing and to the source only if stale. Preserve the complete ID sequence including repeats. Reads thus renew retention and bring snapshots read from the repo into connection memory.
4. Record `previousSnapshotItemIds` and return a copy with the renewed `refreshedAt`, preserving any later value.

Return null if none succeeds.

On WebSocket continuation with durable writes enabled, backfill or refresh the complete snapshot and its items even if the previous turn used `store: false` or a pack has expired. A missing pack during copying yields 500 `internal_error` before hydration can report a missing `item_reference` (404). Both errors leave the connection open. Check [pack expiry](gateway-data-plane-hosts.md#connection-pack-lifetime) only after hydration. A 404 or expiry-related 400 preserves completed writes for reconnection.

`loadInputItems(sourceItems, inputItemsToStage)` sets `ids` to all nonempty IDs in `sourceItems`. When `writesState` is true, hash items in `inputItemsToStage` that lack IDs and are neither `item_reference` nor `compaction_trigger`. Call `loadItems` once.

`stageInputItem(item)`

- Ignore `compaction_trigger`.
- For `item_reference`, record the ID if loaded. Otherwise throw `Error('Cannot stage unresolved OpenAI Responses item_reference id=<id>')`.
- With an ID, use the stored version if loaded or create a new item.
- Without an ID, reuse the ID for a loaded hash or create an item with `createOpenAIResponsesStorageKey()`.

New items stay local until `commitSnapshot` writes them. Two identical items without IDs in the same request share a record and appear twice in `itemIds`.

`persistOutputItem(item)` throws `TypeError('OpenAI Responses <type> output has no id')` for a missing ID. If `writesState` is false, return the ID immediately. Otherwise clone and hash the output. Compare any loaded or staged row with that ID before writing and persist its canonical reference on equality. For a new output persist the clone before recording it, then return the ID.

`commitSnapshot(responseId, mode, outputItemIds)`

1. Return if there are no write backings.
2. In `replace` mode, `itemIds` contains the output IDs. In `append` mode, concatenate the previous snapshot IDs, staged input IDs and output IDs in that order. If empty, return without writing a snapshot.
3. Deduplicate IDs and retrieve each loaded item. Throw `Error('OpenAI Responses snapshot item disappeared before commit: <id>')` if any is missing.
4. Call `commitAndRefreshItems(rows, quantize(Date.now()))`.
5. Set snapshot `refreshedAt` to the minimum across items so the snapshot expires no later than any item. Write to all write backings concurrently.

`commitAndRefreshItems(rows, refreshedAt)` plans every backing before writing. Insert unknown rows at the later of the row day and the target. For known rows call `assertSameItem` only when the canonical reference differs. Refresh when the recorded day precedes the target. Skip empty batches.

Insert serially in backing order, recording each successful batch. Then refresh concurrently across backings, advancing each successful record. Advance canonical dates only after all item writes succeed. Propagate failures before publishing snapshots.

### 2.3 Expansion and hydration

`expandPreviousResponseId(payload, store)` returns `{ok: true, payload}` with the payload unchanged if `previous_response_id` is null or undefined. If `loadSnapshot` returns null, return `{ok: false, previousResponseId}`. Otherwise remove the field and prepend `{type: 'item_reference', id}` for each item ID in the snapshot to the original input. Even an empty string triggers lookup. Pass the original value to the backing. On durable lookup, Node SQLite treats `["R0"]` and `{"a":1}` as named parameters. They fail before dispatch with 500 `internal_error` and `Unknown named parameter '0'` or `Unknown named parameter 'a'`, respectively.

`hydrateOpenAIResponsesPayload(payload, store)` processes items individually. Keep items without IDs. Replace loaded IDs with stored content, ignoring any content the client supplied alongside the ID. For an unloaded `item_reference` return `{ok: false, itemId}`. Keep other items. Return the original payload if nothing changed. Stored content may contain `LazyText`.

## 3. `lib/session/turn.ts`

`describeOpenAIResponsesSessionError(error)`

| kind | status | error |
|---|---|---|
| `previous_response_not_found` | 400 | `{message: "Previous response with id '<id>' not found.", type: 'invalid_request_error', param: 'previous_response_id', code: 'previous_response_not_found'}` |
| `item_not_found` | 404 | `{message: "Item with id '<id>' not found.", type: 'invalid_request_error', param: 'input', code: null}` |

`sessionErrorToOperationError(error)` returns `protocolError(status, {error})`.

`resolveSessionInput(payload, services, wsSession?)`

1. Construct the store with auth, retention, `responsesContentHasherFor(auth)`, `services.startedAt`, `payload.store ?? undefined` and `services.fileStore`. Use `wsSession` if available.
2. Call `expandPreviousResponseId`. On failure call `dump?.error('gateway')` and return `previous_response_not_found`.
3. Call `store.loadInputItems(expandedInput, originalInput)`.
4. Call `hydrateOpenAIResponsesPayload`. On failure call `dump?.error('gateway')` and return `item_not_found`.
5. Call `store.stageInputItems(originalInput)`. Return `{ok: true, session: {store, hydratedPayload}}`.

### 3.1 Turn committer

`requireMessageId(item)` throws `TypeError('OpenAI Responses message output has no id')` if a `message` lacks a nonempty string ID. Other types are unchecked.

`createOpenAIResponsesTurnCommitter(store, responseId)` tracks `finalizedOutputIds` (output_index to ID), `sawCompactionItem` and `committedTerminal`.

| Method | Behavior |
|---|---|
| `writesState` | Value of `store.writesState` at creation |
| `observeOutputItemAdded(item)` | `requireMessageId` |
| `persistOutputItemDone(item, index)` | Call `requireMessageId`. Return if state writes are disabled. Set `sawCompactionItem` for compaction items. Return if this index is already finalized. After `await persistOutputItem` record the ID |
| `commitNormalTerminal(response)` | Call `requireMessageId` for every item in `output`. Return if writes are disabled or already committed. Each output item's ID or index must have been finalized, otherwise throw `TypeError('OpenAI Responses terminal output_index <i> arrived before output_item.done')`. Then commit |
| `commitInterrupted()` | Return if writes are disabled or already committed. Commit the finalized items directly |

Commit with `commitSnapshot(responseId, sawCompactionItem ? 'replace' : 'append', idsInAscendingOutputIndexOrder)`. Set `committedTerminal` before awaiting. After compaction the snapshot contains only this turn's output and drops references to earlier history.

### 3.2 Event translation

`isOpenAIResponsesSessionLifecycleEvent(type)` recognizes `response.queued`, `created`, `in_progress`, `output_item.added`, `output_item.done`, `output_item.interrupted`, `completed`, `incomplete` and `failed`.

`applyOpenAIResponsesSessionEvent(event, {committer, responseId})` returns `{event, terminal}`.

| Event | Side effect | Output | terminal |
|---|---|---|---|
| `queued`, `created`, `in_progress` | None | Set `response.id` to `responseId` | false |
| `output_item.added` | `observeOutputItemAdded` | Original event | false |
| `output_item.done` | Validate `output_index` with `requireNonNegativeSafeJsonInteger(…, 'OpenAI Responses output_index')`, then `await persistOutputItemDone` | Original event | false |
| `output_item.interrupted` | None | Set `response_id` to `responseId` | false |
| `completed`, `incomplete` | `await commitNormalTerminal` | Rewrite ID | true |
| `failed` | None, skip snapshot write | Rewrite ID | true |
| Other | None | Original event | false |

By the time the client receives `output_item.done`, the item is referenceable by ID. By terminal delivery, the snapshot is available for `previous_response_id`. A failed write suppresses that event and ends the stream with a panic. A `failed` response cannot be continued, but its finalized items remain referenceable.

HTTP uses `wrapOpenAIResponsesSessionOutputStream(scope, source, {store, responseId})`. Create the committer after opening the source. Pass non-lifecycle items through unchanged. Discard successful items after the terminal but keep reading to EOF so metering settles. Always forward Err and stop.

### 3.3 `stages/manage-session.ts`

`manageOpenAIResponsesHttpSessionStage` (`gateway:openai-responses:manage-session`) needs and provides `payload`, reads and writes `response` and can short-circuit `response`. Short-circuit if `resolveSessionInput` fails. Otherwise call downstream with `hydratedPayload`. Return error responses unchanged, with only retention refreshes written so far. On success wrap the stream with a fresh `createOpenAIResponsesResponseId()`.

This also applies to `/responses/compact`. The returned compaction response ID can serve as `previous_response_id`.

## 4. WebSocket pipeline

In `websocket/index.ts`, `openaiResponsesWebSocketPipeline` (`gateway:openai-responses-websocket`) uses space `gatewayWebSocketSpace`, request `INBOUND_WS_REQUEST` and response `INBOUND_WS_RESPONSE`. Its sole stage is `openaiResponsesWebSocketSessionStage`. See section 6 of the hosts specification for the host.

In `websocket/lib/turn.ts`, `openaiResponsesWebSocketTurnPipeline` (`gateway:openai-responses-websocket:turn`) uses request `GATEWAY_CORE_REQUEST` plus `action` and response `GATEWAY_CORE_RESPONSE`. Stages in order are `serializeOpenAIResponsesStreamItemsStage`, `openaiResponsesRoutingStages('gateway:openai-responses-websocket')`, `answerOpenAIResponsesWebSocketWarmupStage` and `openaiResponsesDispatchTail`. Turn code outside the pipeline handles sessions and resource completion. There is no early streaming.

### 4.1 `answerOpenAIResponsesWebSocketWarmupStage`

`gateway:openai-responses-websocket:answer-websocket-warmup` needs `upstream`, `model` and `payload` and can short-circuit `response`. When `payload.generate !== false`, call `next`. Otherwise skip upstream contact, call `emitUsageEntries(scope, [requestOnlyUsageEntry(identity)])` and return a status 200 stream without headers, using `openaiResponsesResultToEvents(…, {genericOutputItems: true})` on the following result.

`{id: '', object: 'response', model: model.id, status: 'completed', output: [], error: null, incomplete_details: null, usage: {input_tokens: 0, output_tokens: 0, total_tokens: 0}}`

This stage runs inside failover and affinity egress, so the client receives a synthetic reasoning item and input enters the snapshot as usual. HTTP `generate: false` bypasses this stage.

### 4.2 `websocket/lib/protocol.ts`

| Symbol | Value or behavior |
|---|---|
| `KEEP_ALIVE_EVENT_TYPE` | `floway:keep_alive` |
| `INTERRUPT_GRACEFUL_ACK_TIMEOUT_MS` | 1500 |
| `INTERRUPT_GRACEFUL_DRAIN_TIMEOUT_MS` | 5000 |
| `INTERRUPT_UPSTREAM_ABORT_WARNING_MS` | 5000 |
| `webSocketMessageText` | Text as supplied or nonfatal UTF-8 decoding with BOM removal for binary |
| `extractEventId(parsed)` | The object's string `event_id`, otherwise undefined |
| Create payload | Root fields except `type` and `event_id`. Treat `response` as an ordinary extra field |
| `tryParseInterruptControlMessage(message)` | Return only an object whose final `type` is `response.interrupt`, subject to the shortcuts below |
| `errorPayloadFromBufferedBody(body)` | Use the json value, `{message: text}` for nonempty text or bytes, otherwise `{}` |
| `errorPayloadFromOperationError(error)` | Use `error.error` for `protocol` and the preceding function for `raw` |
| `serverErrorEnvelope(error)` | `{type: 'internal_error', code: 'internal_error', message, provider_specific_fields: {name, stack?, cause}}` |
| `serializeWsJson(value, eventId?)` | When eventId exists and the value is an object, append `event_id` (replace in place if present), then call `JSON.stringify` |
| `buildWsErrorFrame(status, error, retryAfter?)` | `{type: 'error', status, error, headers}`. Without retryAfter, `headers` is undefined and omitted from serialization. Otherwise use `{'retry-after': retryAfter}` |

Above 65536 binary bytes or 65536 UTF-16 text units, queue the original frame without decoding for control detection. At or below the limit, inspect the message text. If the first member has literal key `"type"` and a nonempty double-quoted value containing neither backslash nor quote, allow JS whitespace around structural tokens and skip parsing for values other than `response.interrupt`, even before a duplicate key. Otherwise parse with raw numbers, including reordered or escaped keys. Queue all non-controls and syntax failures as ordinary turns.

`formatWebSocketJsonParseError` handles parse rejection. `validateWebSocketCreateFrame` extracts a string `event_id` (including empty) before shape checks. Failures have status 400 and type `invalid_request_error`.

| Condition | code | message |
|---|---|---|
| JSON syntax error (eventId undefined) | `invalid_request_error` | `WebSocket message must be valid JSON: <cause message or string>` |
| Non-object or missing string `type` | Same as above | `WebSocket message must be a JSON object with a string type.` |
| `type` differs from `response.create` | Same as above | `Unsupported WebSocket event type '<type>'.` |
| Canonicalization fails | `error.code ?? 'invalid_request_error'` | Original message plus `param` |

Canonicalize the payload source with `stream: true` forced. Nested-only requests fail with `missing_required_parameter`, param `model`, message `Missing required parameter: 'model'.` With a valid model and missing or invalid input use param `input` and message `OpenAI Responses input must be a string or an array.` On success return `{ok: true, eventId, modelId, payload}`.

`normalizeErrorBody(body, status)` takes the object `body.error` as source, falling back to the body if it is an object and otherwise `{}`. Return `{...source, type, code, message}`. For `type` use a string `source.type`, otherwise `server_error` for status ≥ 500 and `invalid_request_error` for lower statuses. For `code` use a string `source.code` or default to type. For `message` use the string value or default to `OpenAI Responses request failed with status <status>.`

`createDownstreamSequence()` initializes `shift = 0` and `next = 0`.

- `renumber(event)` leaves the event unchanged if `sequence_number` is missing or not a safe integer. Otherwise add `shift` to its original value and set `next` to the new value plus one.
- `take()` returns `next` and increments `shift` and `next` by one each. Use this to insert gateway frames.

### 4.3 Session stage

`createWebSocketSessionStage` creates `openaiResponsesWebSocketSessionStage` with name `gateway:openai-responses-websocket:session` and upgrade response header `x-reasoning-included: true`. Each connection holds the following state.

- `wsSession` holds connection memory.
- `terminalResponseIds` is a grow-only set of response IDs for turns ending with `turn.terminal` true. This includes `response.failed` and turns with only error events and excludes turns ending in exceptions.
- `pendingControlTasks` tracks interrupt handlers in progress.
- `activeTurn` has type `ActiveOpenAIResponsesTurnState` and shape `{responseId, created, interrupted, terminal, requestInterrupt?, cancelUpstream?}`.
- `turnQueue` queues turns for serial execution.

`onMessage(message)` returns synchronously without blocking receipt of messages.

- For an interrupt, start `handleInterruptMessage` immediately without queuing. Unless the connection has aborted, report exceptions with `emitWsError(500, serverErrorEnvelope(error))`.
- Queue other messages in `turnQueue`. Release the queued frame immediately on abort, otherwise on consumption or at exit if unconsumed. Otherwise generate a fresh `responseId` before authentication and parsing, set the turn as `activeTurn` and run `runOpenAIResponsesWebSocketTurn`. On completion clear `activeTurn` and register the ID if `terminal` is true. Report exceptions as above without affecting later turns.

Messages of type `response.create` received during a turn wait in arrival order, leaving the active turn in place. Only an interrupt can end it early.

In `handleInterruptMessage(message)` all error frames carry the message's `event_id` if it is a string.

1. If `reauthenticate()` fails, call `emitWsError(failure.status, {type: 'authentication_error', code: failure.reason, message})`.
2. If `response_id` is missing, empty or not a string, or if `mode !== 'discard_partial_items'`, return 400 with type and code `invalid_request_error` and message `response.interrupt requires response_id and mode='discard_partial_items'.`
3. Ignore the message without replying if the ID is in `terminalResponseIds` or identifies the current turn and it is already `interrupted` or `terminal`.
4. If no turn is active, the ID differs, the turn is not yet `created` or `requestInterrupt` is missing, return 400 with type `invalid_request_error`, code `response_not_found` and message `The response to interrupt is not active on this connection.`
5. Otherwise call `requestInterrupt(event_id)`.

`onClose` calls `activeTurn.cancelUpstream` if the connection has aborted, then waits for `turnQueue` and all control tasks to finish, ignoring errors. The host separately awaits post-turn work.

### 4.4 `runOpenAIResponsesWebSocketTurn`

1. Reauthenticate with the original key before consuming the message. On failure send the authentication error without `event_id` or dump and stop.
2. Take `startedAt = Date.now()`, create graceful interrupt control and await [beginJsonTurn](gateway-data-plane-hosts.md#json-turns) with fresh auth, original message, `OPENAI_RESPONSES_PAYLOAD_SPILL_SCHEMA`, start time and control. Report parse rejection without `event_id`.
3. Validate the parsed frame. Send validation errors outside dump accounting. Release the raw frame and pre-canonical value before hydration. Only after validation remember a non-nullish `previous_response_id`.
4. Call `resolveSessionInput(payload, services, wsSession)`. On failure send `normalizeErrorBody(error, status)` and retain the status for archival. Before creating the committer or routing even a warmup, check `hasExpiredBlobs` on hydrated input only. On expiry mark a gateway dump error, evict the previous local snapshot and send a correlated 400 `invalid_request_error` with code `websocket_connection_limit_reached` and message `Responses websocket connection limit reached. Create a new websocket connection to continue.` Close outbound cleanly. Other validation and session errors leave the connection open.
5. After creating the committer, set `resourceSources = {request: await extractResponseResourceRequestDefaults(payload, turnServices.fileStore), createdAt: floor(startedAt / 1000), stored: store.writesDurableState}`.
6. Run the turn pipeline with `{'inbound.http.headers': ctx.headers, modelId, payload: hydratedPayload, action: 'generate'}`.
7. On exception, tear down and stop silently if the connection has aborted. Otherwise send an error frame using `panicHttpStatus(error)` and `serverErrorEnvelope`, call `dump.failed(error)` and retain the status for archival.
8. On an error response, tear down. For `aborted` stop silently without status. For `transport` throw its Error and proceed to step 10. Otherwise send `normalizeErrorBody(errorPayloadFromOperationError(error), status)` with the upstream `retry-after` and retain the status for archival.
9. On success open the stream and follow 4.5.
10. The outermost catch reports as in step 7 without teardown. On every exit after a successful begin, call `finish` with the archive status, undefined for validation rejection or an aborted operation. This also retires unreferenced packs.

`failTurn(status, error, retryAfter?)` calls `evictPreviousSnapshot()` before sending the error frame. `evictPreviousSnapshot` removes the snapshot from connection memory only when the API key is known and the request includes `previous_response_id`. The repo copy remains intact. After failed continuation, memory-only context is therefore unavailable.

`cancelTurnCall` runs only once. `teardownTurnCall` cancels before calling `reader.discard()` so upstream I/O sees the abort first. `turn.cancelUpstream` invokes the teardown function.

### 4.5 `websocket/lib/stream.ts`

`UTF8_ENCODER` counts bytes. `emitWsJson(ctx, value, eventId?, dump?)` serializes and calls `ctx.emit`. A false return indicates a closed connection and sets `stoppedByDownstream` during stream delivery. On success call `dump?.recordSentPayloadBytes(utf8Length)`. `emitWsError(ctx, status, error, eventId?, dump?, retryAfter?)` sends `buildWsErrorFrame`. All turn frames carry the `event_id` from `response.create`, except `response.interrupt.accepted`, which carries the interrupt message's `event_id`.

The `deliverWebSocketTurnStream` loop uses `createStreamKeepAliveWaiter` for keepalive (15 seconds).

1. If the connection has aborted, mark `stoppedByDownstream` and stop.
2. Wait for the next item. If reading throws, break out of the loop when the turn is already `interrupted`. Otherwise handle the exception.
3. Keep one pending read across keepalives. Ignore keepalive until the first nonterminal event has been forwarded. Then send `{type: 'floway:keep_alive', sequence_number: sequence.take()}` on keepalive.
4. On EOF set `completedNormally = true` and break.
5. On Err break if already `interrupted`. If the error is an abort or the connection has aborted, mark `stoppedByDownstream` and stop. Otherwise throw `operationStreamErrorToError`.
6. On forced interruption (`hardAborted`), break and discard the item.
7. If a terminal event has already arrived, discard the item and keep reading to EOF.
8. Pass lifecycle events through `applyOpenAIResponsesSessionEvent` and all events through `completeOpenAIResponsesEventResource`. Call `dump?.frame`.
9. Update state. `error` and `response.failed` set `sawSourceFailure`. Save `lastResponse` when `response` exists. `response.created` sets `turn.created`. `added` tracks an unfinished item if its ID is a string. `done` removes it from tracking and saves the completed item. `interrupted` removes it from tracking.
10. For a terminal event set `turn.terminal = true`, clear the graceful timer, save the event **without sending it yet** and continue reading.
11. Otherwise apply `sequence.renumber`, send the event and set `streamed = true`.

Unlike HTTP, WebSocket sends the terminal event only after upstream EOF. Metering has settled by then and the next turn can reuse the upstream connection.

After the loop, clear the timer and apply the following rules.

- **Interrupted without a terminal event**. Send `interrupt.accepted` if still pending and tear down. In output_index order send `{type: 'response.output_item.interrupted', response_id, item_id, output_index, sequence_number}` for each unfinished item. Call `commitInterrupted()` and finally send `response.incomplete`. Its `response` is `completeResponseResource({...lastResponse, id, object, model: lastResponse?.model ?? requestedModel, status: 'incomplete', output: completedItems, error: null, incomplete_details: {reason: 'interrupted'}}, {...sources, stored: true}, true)`. Here `store` is always true. Top-level event keys follow the order `type, sequence_number, response`. Order completed items by output index. Successful synthesis counts as normal completion. The result supports continuation via `previous_response_id`.
- **Neither a terminal event nor `sawSourceFailure`**. Throw `Error(OPENAI_RESPONSES_MISSING_TERMINAL_MESSAGE)`.
- **Terminal event received**. If interrupted, first send any pending `interrupt.accepted`. Then send the renumbered terminal event.
- **Error events only**. Do not synthesize a terminal event.

On exception, finish as `stoppedByDownstream` if the connection has aborted. Otherwise call `failTurn(500, serverErrorEnvelope(error))` and `dump?.failed(error)`.

In `finally`, release keepalive and timers, clear `requestInterrupt` and `cancelUpstream`, and tear down. A stream exception, `sawSourceFailure`, `stoppedByDownstream` or lack of normal completion marks the turn failed. Call `evictPreviousSnapshot()` on every failed turn.

The archive status describes delivery of this turn. The upstream WebSocket exchange can have a different status.

| Delivery outcome | Archive status |
|---|---:|
| Successful completion | 200 |
| `stoppedByDownstream` is true, the gateway [retained the upstream attempt](gateway-disconnect.md#attempt-lifetime), and `sawSourceFailure` is false | 499 |
| All other failures, including a downstream stop without retention | 500 |

For a 500 without a stream exception, call `dump?.failed('responses ws turn failed (stopped=<bool>, source-failed=<bool>)')`. The retained stop skips this diagnostic.

#### Interrupt state machine

`turn.requestInterrupt(eventId)` does nothing if the turn is already `interrupted` or `terminal` or has yet to become `created`. Otherwise set `interrupted` and call `gracefulInterrupt.trigger({onAccepted, onRejected})`.

| Case | Behavior |
|---|---|
| `trigger` returns false (unsupported upstream) | Escalate immediately |
| Request taken for processing | Unless already accepted or escalated, start a 1500 ms ACK timer and escalate on expiry |
| `onAccepted` | Clear the ACK timer, send `response.interrupt.accepted` and start a 5000 ms drain timer. Escalate on expiry. The upstream then supplies its own interrupted and terminal events with actual usage |
| `onRejected` | Escalate |

Both callbacks do nothing after escalation, on `terminal` or after connection abort.

Escalation (`escalateHardInterrupt`) runs at most once and skips `terminal` or an aborted connection. Clear timers, send accepted if still pending and call `cancelTurnCall()`. If the stream is still running after 5000 ms, issue only a warning via `console.warn('Floway: Responses WebSocket interrupt is still waiting for the upstream stream to stop after abort', {responseId, model, waitedMs})`.

`response.interrupt.accepted` has shape `{type, response_id, sequence_number: sequence.take()}` and occurs at most once per turn.

Ignore interrupts while waiting for EOF after reading a terminal event.

## 5. Concurrency and resources

- Turns run serially within a connection. Interrupts run concurrently with a turn and affect it only through callbacks on `activeTurn`.
- The stream consumer awaits all storage writes for a turn in order. No writes run in the background.
- After connection abort, stop sending frames and cancel the active upstream call. Turns that have begun stream delivery write a failure dump. Turns still waiting for a response end silently without a dump.
- In Go, a single goroutine should own turn delivery state. Send interrupt callbacks and timer events as messages to avoid races with the read loop.
