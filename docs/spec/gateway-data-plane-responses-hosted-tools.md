# gateway/data-plane OpenAI Responses hosted tools

This document covers `pipelines/chat/openai-responses/stages/run-hosted-tools/{index,web-search,image-generation}.ts`. When an upstream lacks support for hosted `web_search` or `image_generation`, the gateway rewrites them as function tools, executes them locally, and combines multiple upstream rounds into a single Responses response.

Dependencies include usage, errors, and shaping from [gateway-data-plane-responses.md](gateway-data-plane-responses.md), operation parsing and execution from [gateway-web-search.md](gateway-web-search.md), image bytes, the external image fetcher, and `sidecarCodecFactoryFor` from [gateway-data-plane-common.md](gateway-data-plane-common.md), `LazyText` from [libs-json.md](libs-json.md), and `subRequests` from the hosts spec. JSON repair follows the `jsonrepair` library’s behavior.

## 1. Terminology

- A **slot** is one hosted item corresponding to an intercepted function call.
- A **carrier** is the `reasoning` item preceding each slot. Its `encrypted_content` holds sidecar ciphertext containing the original function call and replay data. When the client sends it back, the gateway can reconstruct the call the model issued.
- A **round** is one upstream generate call.
- State `MergeState` persists across rounds. It holds `sequenceNumber` and `outputIndex` (next values starting at zero), `accumulatedOutput` (output_index to final item), `accumulatedUsage`, `lastSeenModel`, `synthesizedResponseId`, `upstreamResponseSnapshot`, and the first round’s echoed `tools`, `tool_choice` and `max_tool_calls`.

## 2. Stage

`runOpenAIResponsesHostedToolsStage` (`gateway:openai-responses:run-hosted-tools`) uses services `GatewayServices`, needs `model`, `payload`, and `action`, provides `payload`, reads and writes `response`, and can short-circuit `response`.

1. Run `prepareHostedToolsRequest`. For `inactive`, pass the original request to `next`. For `error`, short-circuit with 400.
2. When `action` is `compact`, pass the rewritten payload to `next` and return the response unchanged without executing tools.
3. If there are no hosted declarations (only history items need restoration), likewise call `next` and return unchanged.
4. Build the table with `toolName → dispatcher` and run the first round via `next`. Return error responses unchanged, preserving HTTP status and headers.
5. On success return `{...firstRes, response: operationOk(firstRoundHead, syntheticStream)}`. The stream retains the first round’s body. Later heads are invisible to the client.
6. Set `demoteForced = isForcedServerToolChoice(firstRound.tool_choice, dispatchers)` and `remainingToolCalls = readSafeJsonInteger(firstRound.max_tool_calls)`. A missing or invalid limit allows unlimited calls. Share one counter across rounds and hosted kinds. A reservation succeeds for unlimited calls or consumes one positive remaining call. At zero or below it fails without decrementing.

Subsequent rounds call `producer.next({...firstRoundRequest, payload})`, running persistent effort, collaboration, route-target, and metering again.

## 3. Request preparation

### 3.1 `prepareHostedToolsRequest`

`HOSTED_TOOL_REGISTRATIONS` contains `webSearchHostedTool` followed by `imageGenerationHostedTool`. Each registration returns `inactive`, `invalid-request`, or `active`.

1. Prepare each registration in order with the current payload. For `invalid-request` immediately return `openaiResponsesInputError({message, param, code: code ?? 'invalid_request_error', errorType?})`. Preserve null for `code`. An `active` result may supply a new payload with spilled fields restored. Declarations remain intact at this stage so array indices in error paths match the original request.
2. If none are active, return `inactive`.
3. For each active entry in order, perform the following steps.
   - Use `resolveServerToolName(baseToolName, tools, input, tool_choice)` to obtain `toolName`.
   - If the name changed, `tool_choice` is an object, and the client does not own the base name (current `tools` contains no tool with that name, no `namespace`, and type `function` or `custom` and `historicalClientCallableUsesName` is false), update `tool_choice` selectors of type `function` that select the base name without a namespace to use the new name. Process `allowed_tools` entry by entry. Retain the original value for echoing.
   - If a hosted declaration exists, apply `rewriteHostedDeclarations`.
   - Set `originalToolChoice` to the original value above, otherwise `hostedToolChoiceToRestore(choice, hosted, toolName)`.
4. Recursively materialize each rewritten declaration’s canonical top-level hosted tool with the request FileStore. Keep other lazy fields in the working payload. If `tool_choice !== undefined`, apply `rewriteHostedToolChoice`.
5. Set `replayCodec` to `sidecarCodecFactoryFor(auth).codecFor(SidecarDomain.OpenAIResponsesHostedToolCall)`.
6. Use `expandServerToolHistory(input, active, replayCodec)` as first-round input. Also return the unexpanded `canonicalInput` as the basis for subsequent rounds.

### 3.2 Names

`resolveServerToolName(base, tools, input = [], choice?)` collects occupied names from these sources.

- Tools in `tools` and input containers `additional_tools` and `tool_search_output` contribute names of `function` and `custom` tools, including members of `namespace` of the same types.
- Input `function_call` and `custom_tool_call` names.
- Object-valued `choice` (for `allowed_tools`, its `tools`) contributes string names of `function` and `custom` selectors. Exclude an unqualified selector named `base` of type `function` because it refers to the helper itself.

Use `base` if free. Otherwise try `<base>_2` through `<base>_1000` in order. If all are taken, throw `Error('Unable to resolve a free server tool function name for <base> within 1000 attempts')`.

`historicalClientCallableUsesName(name, input)` checks both input tool containers for an unqualified `function` or `custom` with the same name, or a call with the same name and `namespace === undefined`.

### 3.3 Declarations

`rewriteHostedDeclarations(payload, hosted, toolName)` processes `payload.tools` and both tool container types separately with `rewriteToolsForHostedShim`. Arrays without matches retain their references. If nothing matches anywhere, throw `Error('Hosted server-tool registration did not match any request tool')`. Return a new payload and the top-level `canonicalTopLevelHostedTool` (present only for a match in `payload.tools`) for echoing in the response.

`rewriteToolsForHostedShim(tools, hosted, toolName)` replaces multiple declarations of the same type with one function tool at the first declaration’s position, using the last declaration’s canonical form. Remove the remaining duplicates and preserve the order of other tools.

### 3.4 `tool_choice`

- `rewriteHostedToolChoice(choice, active)` preserves null and strings. For `allowed_tools`, rewrite selectors whose `namespace` is undefined and whose type belongs to an entry’s `hostedTypes` to `{...selector, type: 'function', name: toolName}`. Return unchanged if nothing changes. For other hosted types replace the choice with `{type: 'function', name: toolName}`, discarding original fields.
- `hostedToolChoiceToRestore(choice, hosted, toolName)` returns the choice if it selects a hosted type directly, if `allowed_tools` contains an unqualified hosted type, or if mode is `required` and it contains a selector named `toolName` of type `function`. Otherwise return undefined.
- `isForcedServerToolChoice(choice, dispatchers)` matches `'required'`, a `function` whose name appears in the table, or `allowed_tools` with mode `required` containing an unqualified `function` whose name appears in the table.
- `restoreEchoedToolChoice(choice, active)` returns the first entry’s `originalToolChoice` value where present, otherwise choice.
- `restoreEchoedTools(tools, active)` preserves `undefined`. An explicit `null` raises `TypeError: Cannot read properties of null (reading 'map')` and `{}` raises `TypeError: tools.map is not a function`. A null array element fails when reading `type`. Replace an unqualified `function` whose name matches an entry’s `toolName` with its canonical declaration if available. Preserve everything else.

### 3.5 History expansion

`isHostedToolCallPayload(v)` requires an object with `v === SERVER_TOOL_REPLAY_VERSION` (1), a string `type`, and a `functionCall` object with `type: 'function_call'` and string fields `call_id`, `name`, `arguments`, and `status`.

`isCallBatchItem(item)` matches `function_call` or `custom_tool_call`.

`expandServerToolHistory(items, active, codec)` emits items failing `isOpenAIResponsesAssistantInputItem` directly. Consecutive assistant items form a turn. Process each turn as follows.

1. For string `encrypted_content` on `reasoning` items, run `codec.decode` concurrently. An undefined result indicates ordinary reasoning, which stays in content. If a defined result fails `isHostedToolCallPayload`, throw `TypeError('Invalid hosted-tool replay data')`. Remove the rest from content and append them in order to `replays`.
2. Process content in order. If the current entry in `replays` matches the item’s type, pair them and advance. Otherwise the item has no replay.
3. Query each active entry’s `expandHistoryItem(item, {data} | undefined)` in order and use the first defined result.
   - For `callSource: 'replay'`, use the original function call.
   - For `callSource: 'synthesized'`, use `{type: 'function_call', call_id, name: toolName, arguments, status: 'completed'}`.
   - Emit the function call and buffer `{type: 'function_call_output', call_id, output}` and the `feedback` message.
4. For unexpanded items other than `isCallBatchItem`, flush all buffered content before emitting the item. Emit other unexpanded items directly.
5. Flush remaining buffered content at the end of the turn.

Parallel calls thus stay adjacent, with outputs following the entire batch. Hosted calls in consecutive rounds also merge into one batch if no message or ordinary reasoning intervenes. All calls precede all outputs. Carrier pairing depends only on order and type, regardless of ID.

## 4. Processing a round

### 4.1 `deferHostedCallBatch(reader, dispatchers)`

Once a call with `namespace === undefined` and a registered name produces a `function_call` event of kind `added`, buffer that event and all subsequent `function_call` and `custom_tool_call` events by output_index. On a terminal event, `error` event, Err, or EOF, emit groups in order of first appearance before emitting the current event. If reading throws, flush buffered content before rethrowing. Other items (including native hosted calls) continue to stream live. Without a valid `output_index`, exclude the `added` event.

Calls in a round therefore reach subsequent processing together before the terminal event, one complete call at a time.

### 4.2 `consumeTurnStreaming`

Native hosted types include `file_search`, `image_generation`, `code_interpreter`, `mcp` and their `_call` forms, plus `web_search_call`, `web_search`, `web_search_2025_08_26`, `web_search_preview` and `web_search_preview_2025_03_11`. Include `tool_search` and `tool_search_call` unless `execution` is exactly `client`. Include `shell` and `shell_call` only with an object `environment` whose `type` differs from `local`, including a missing type.

Track dispatched slots, server and client calls, rejections, answer output, usage and terminal status separately for each round. Rewrite every outgoing event’s `sequence_number` with `merge.sequenceNumber++`. Per-round state maps upstream indices to downstream indices and item IDs and tracks intercepted calls.

| Event | Handling |
|---|---|
| Err | Immediately return `terminalStatus: {kind: 'stream-error', error}` |
| `response.queued`, `response.created` | A nonempty string `model` updates `lastSeenModel`. Save the snapshot. If no model has ever been seen, throw `Error('Server-tool shim cannot synthesize an OpenAI Responses envelope because upstream \`response.created\` did not report a \`model\` field.')`. Emit `syntheticPrologueResponse` only in the first round with status `queued` or `in_progress`. |
| `response.in_progress` | Emit only in the first round as above. Leave the snapshot unchanged. |
| `error` | Record and emit, then continue reading. |
| Three terminal types | `captureTerminalEvent` without emission |
| `output_item.added`, `function_call` with registered name | Intercept by name alone. Buffer indexed events without allocating a downstream index |
| `output_item.added`, other | For a native hosted item attempt one reservation in processing order. Forward even on failure. Every item except `reasoning` counts as answer output, even with empty content. `function_call` and `custom_tool_call` also set `sawClientToolCall`. Allocate a downstream index. For `message` without a nonempty ID, assign `msg_…`. Emit the event. |
| `output_item.done`, intercepted | See below |
| `output_item.done`, other | Ignore without a matching `added`. Use the ID registered at `added` if available. Only a nonempty string counts as an initial client call ID. Other values leave later `item_id` and `done` IDs intact. Emit and record in `accumulatedOutput`. |
| `function_call_arguments.delta`, `.done` | Buffer for intercepted indices. Otherwise apply `rewriteOutputIndex` and emit. Drop if the index is invalid or absent. |
| Other event with an intercepted call’s index | Buffer |
| Type `ping` or `keepalive` | Drop |
| Other | Apply `rewriteOutputIndex` and emit. For events with `item` and a type ending in `.added` or `.done`, record in `accumulatedOutput`. Emit unchanged if `output_index` is absent. |

`rewriteOutputIndex(event, openItems, openItemIds, merge)` returns null without a valid `output_index`. Allocate a new downstream index for unknown upstream indices. Replace a string `item_id` if the index has a registered ID.

`syntheticPrologueResponse(state, id, model, active, status)` uses `{...snapshot, id, object: 'response', model, output: [], status, error: null, incomplete_details: null}`, then restores `tools` and `tool_choice` if present. Throw `Error('Server-tool shim cannot synthesize an OpenAI Responses prologue envelope before an upstream response snapshot is captured.')` if there is no snapshot.

`captureUpstreamSnapshot` saves the latest response, updating the echoed `tool_choice` and `max_tool_calls` at each first-round capture. For prologue and terminal tools, restore the first non-nullish round-one `tools` (including `[]`), falling back to the current snapshot’s `tools` even when null. Prologue choice comes from the current snapshot. `captureTerminalEvent` returns `{status, usage}`. `failed` and `incomplete` also record the model if none is known. `completed` does not.

**Intercepted call handling for `done`**

1. If the type differs from `function_call` or the name, `call_id`, or `id` differs from `added`, throw `Error('Upstream changed a server-tool function identity before closing its call.')`.
2. A final `namespace !== undefined` (including null) means client work and answer output. Allocate one index. Emit `added` from the final item with `arguments: ''` and `status: 'in_progress'`, then buffered events and `done`, using that index and consistent ID. Record the final item.
3. Check the current round’s rewritten `tool_choice` against the original dispatcher map. Missing, null and strings except `none` allow dispatch. A `function` choice requires the exact rewritten name. `allowed_tools` requires a `tools` array containing a `function` selector with that name regardless of mode or selector namespace. Other choices deny dispatch.
4. Only if allowed, attempt one reservation per call regardless of slot count. On denial or exhaustion mark a rejection and suppress the entire call without allocating indices, parsing arguments or starting work.
5. Run `parseServerToolArguments`, invoke the dispatcher and set `sawServerToolCall`. Allocate consecutive carrier and result indices per slot. Emit the carrier’s `added` (`{type: 'reasoning', id: 'rs_…', summary: []}`), then `serverToolStartFrames`.

Dispatch starts web searches immediately, allowing multiple searches in one round to run concurrently. Image operations begin only when `run()` is consumed and run serially.

`parseServerToolArguments(json)` treats the empty string as `{}`. Apply `jsonrepair`, then `parseJSONWithRawNumbers`. Return null on failure or a non-object result.

**At the end of the round**

1. If the signal is aborted and no terminal event arrived, return `stream-error` containing `abortedStreamErrorFromSignal(signal)`.
2. If no terminal event arrived, the target’s completeness stage normally converts this to an `incomplete` Err, so the last two cases arise only when using this stage alone. For an error event return `{kind: 'error'}`. If no model has ever been seen, return `bare-error-pre-shell` with error `{message: 'Upstream stream ended without a terminal event (no response.created observed)', code: 'server_error'}`. Otherwise return `failed` with error `{message: 'Upstream stream ended without a terminal event.', code: 'server_error'}`.
3. If intercepted calls remain open, switch to `failed` with message `Upstream emitted <label> without closing shim call items at upstream output_index <i, j>.` and code `server_error`. The label is `response.<kind>`, `an error event`, or `a pre-shell bare error`. A missing model here triggers the error in the section 4.2 table.

### 4.3 Frame helpers

| Symbol | Behavior |
|---|---|
| `createMergeState()` | Initial state with `synthesizedResponseId` equal to `resp_shim_` followed by 32 hex digits |
| `materializeAccumulatedOutput(state)` | Items in ascending output_index order |
| `stampServerToolEvent(merge, index, id, event)` | `{...event, output_index, item_id, sequence_number}` |
| `attachServerToolItemId(item, id)` | `{...item, id}` |
| `serverToolStartFrames` | `output_item.added` (startItem), then each startEvent |
| `serverToolEndFrames` | Each endEvent, then `output_item.done`. Record the item in `accumulatedOutput`. |
| `abortedStreamErrorFromSignal(signal)` | `{kind: 'aborted', reason?}` |

### 4.4 `materializeServerToolItems(slots, merge, codec)`

Process slots in order, finishing each before starting the next.

1. Consume `slot.run()` and emit intermediate events with the slot’s index and ID.
2. For an aborted result emit Err `{kind: 'aborted', reason?}` and return true. The caller ends the stream.
3. Otherwise encode the carrier as `{v: 1, type: resultItem.type, functionCall, data?}`. Emit the carrier’s `output_item.done` and record it in `accumulatedOutput`, then emit `serverToolEndFrames`.

Tool failure produces an item with `status: 'failed'` that the model can see in the next round. The stream continues.

## 5. Loop

After each round cancel its `next` call before discarding the reader. Add the round’s usage to `accumulatedUsage`. Then apply these rules in order.

| Case | Behavior |
|---|---|
| `stream-error` with an abort, an aborted signal, or no model ever seen | Emit the Err and stop |
| `stream-error`, other | Emit an error event followed by a `failed` terminal event and stop |
| Aborted signal | Emit an aborted Err and stop |
| `failed` | Materialize any server calls first, then emit a `failed` terminal event with the upstream error |
| `incomplete` | As above with terminal `incomplete` and upstream `incomplete_details` |
| `error` | Materialize any server calls and stop without emitting a terminal event |
| `bare-error-pre-shell` | Emit a `failed` terminal event. In practice the missing model triggers the error in 5.1. |
| `completed` with neither server nor client work, a rejection and no answer this round | Emit `error` with the next `sequence_number`, `code: 'server_error'`, `param: null` and message `Upstream model only invoked disallowed hosted tools and produced no answer.` Then emit `response.failed` with that error |
| Other `completed` without server calls | Emit a `completed` terminal event |
| `completed` with server calls | Materialize and stop if aborted |
| The round also had client calls | Then emit a `completed` terminal event and return control to the client without starting another round |
| Server calls only | Start the next round |

The error event for `stream-error` is `{type: 'error', code: 'server_error', message: 'Upstream stream failed mid-response: <openaiResponsesStreamErrorMessage>', param: null, provider_specific_fields: {name, stack?, cause}, sequence_number}`.

**Next-round payload** uses `expandServerToolHistory([...canonicalInput, ...accumulatedOutput])` for input, decoding all carriers again. Take the remaining fields from the current payload and remove `max_tool_calls`.

- At exhaustion filter `tools` at the root and inside `additional_tools` and `tool_search_output` in expanded input. Drop native hosted types and `function` declarations with undefined namespace and a string name in the dispatcher map. Preserve order, empty arrays and unrelated fields. Apply the same filter independently to `allowed_tools.tools`. Keep a surviving subset with `mode: 'auto'` and other choice fields intact, or use `'none'` for an empty subset. For all other choices use `'auto'` if any declaration survives at either level, otherwise `'none'`.
- Otherwise, if `remainingToolCalls` has a value, set `max_tool_calls` again. When `demoteForced` is true, change `allowed_tools` to use `mode: 'auto'` and other choices to `'auto'`. Preserve the original choice when unforced.

Increment `iterationCount` by one. Emit an aborted Err if the signal is already aborted.

Handle the next round’s `next` result as follows.

- On exception cancel and rethrow unchanged as a stream panic.
- If the signal is aborted on completion, cancel and emit an aborted Err.
- For an error response matching `aborted`, emit an aborted Err.
- For an error response matching `transport`, throw its Error as a stream panic.
- For other error responses emit the event from `errorEventFromOperationError` with a sequence number, then a `failed` terminal event.

In the outermost finally block, cancel all active calls (including sub-requests) before discarding all readers.

### 5.1 Errors and terminal events

`errorEventFromOperationError(error)` throws the underlying Error for `transport`. For `protocol` use `{...error body, type: 'error'}`. Spread `raw` the same way when the body is a JSON object. Otherwise use `{type: 'error', code: 'server_error', message, param: null}`, choosing the message in order from serialized non-object JSON, nonempty verbatim text, `formatBufferedBodySnippet` for nonempty bytes, then `Upstream returned HTTP <status>`.

`responseErrorFromEvent(event)` takes the object-valued `error` or the fields remaining after removing `type` and `sequence_number`. If `code` is a string, return `{...payload, code, message}`, otherwise null. Thus a null `code` in an upstream error results in a null terminal `error`.

`SYNTHESIZED_TERMINAL_FRAME` maps `completed`, `failed`, and `incomplete` to `response.<kind>` and the corresponding status of the same name.

`synthesizeTerminalEnvelope(state, kind, active)`

- Without a model throw `Error('Server-tool shim cannot synthesize an OpenAI Responses terminal envelope before upstream \`response.created\` reports a model.')`. Without a snapshot throw `Error('Server-tool shim cannot synthesize an OpenAI Responses terminal envelope before upstream \`response.created\` is captured.')`.
- Build `response` from the latest snapshot, removing `tool_choice` and `max_tool_calls`. Set `id: synthesizedResponseId`, `object`, `model: lastSeenModel`, `status`, and `output: accumulatedOutput`. Include available `tools` (restored), `tool_choice` (restored first-round echo), `max_tool_calls` (first-round echo), and `usage` (cumulative). For `failed` also set `error`. For `incomplete` also set `incomplete_details`.
- Other kinds retain the snapshot’s existing `error` and `incomplete_details`.

Usage sums all rounds. Sub-requests (images and alpha search) record usage through their own metering and contribute nothing to response usage.

### 5.2 Sub-request

`openSubRequest(entry, req)` runs and registers the call with `producer.run(entry, req, services.subRequestServices())`. On success return `{response, release}`. `release` cancels idempotently. On exception release before rethrowing. `runSubRequest` releases immediately after receiving the response and applies only to buffered results. Sub-requests omit `dump`, `outboundWebSocket`, and `gracefulInterrupt`.

## 6. Web search

### 6.1 Constants and declarations

| Symbol | Value or behavior |
|---|---|
| `WEB_SEARCH_HOSTED_TYPES` | Set of `WEB_SEARCH_HOSTED_TYPE_NAMES` values from the [protocol spec](libs-protocols-openai-responses.md) |
| `SHIM_TOOL_NAME` | `web_search` |
| `ALPHA_SEARCH_SETTING_KEYS` | `user_location`, `search_context_size`, `filters`, `image_settings`, `allowed_callers`, `external_web_access` |
| `MAX_DOMAIN_LIST_ENTRIES` | 100 |
| `MAX_MALFORMED_WIRE_DUMP_CHARS` | 1024 |
| `ITERATION_CAP` | 30 |
| `isHostedWebSearchTool(tool)` | Type belongs to the set |
| `recognizeWebSearchTool(raw)` | Default `search_context_size` to `DEFAULT_SEARCH_CONTEXT_SIZE`, `search_content_types` to `['text']`, and `return_token_budget` to `'default'`. Treat null as missing. |
| `alphaSearchSettingsFromHosted(tool)` | Copy defined fields in the key order above. If tool is undefined, use `{}`. Use the original declaration without defaults. |

`formatUserLocation(loc)` joins nonempty `city`, `region` (if different from city), and `country` with `, `. If `timezone` is present, append ` (timezone: <tz>)` or use just `(timezone: <tz>)` if the preceding text is empty.

For `buildShimFunctionTool(canonical, name)` see `web-search-tool.json` for the full schema and description. Compare byte for byte, including the required key order. If any of the four location fields is nonempty, append ` Default user location: <location>. Use this as the default when the user asks about local information without specifying a location.` to the description.

`extractFilters(tool)` copies truthy `allowed_domains` and `blocked_domains` (including empty arrays). For truthy `user_location` copy the non-null values of its four fields. Set `maxResults = maxResultsForContextSize(size)`. Throw `Error("Unvalidated web_search search_context_size '<size>'")` for an invalid size other than undefined. Section 6.2 validation accepts null but this function rejects it, so `search_context_size: null` yields HTTP 500 with message `Unvalidated web_search search_context_size 'null'`.

### 6.2 Validation

`validateHostedEntry(tool)` returns the first error `{message, param}` or null.

| Condition | message | param |
|---|---|---|
| Non-null invalid `search_context_size` | `web_search tool search_context_size must be one of 'low' \| 'medium' \| 'high'; got <JSON>.` | `tools[].search_context_size` |
| Non-null `filters` that is not an object | `web_search tool filters must be an object; got <array or typeof>.` | `tools` |
| A non-null domain list that is not an array | `web_search tool filters.<field> must be an array of strings; got <typeof>.` | `tools` |
| More than 100 entries | `web_search tool filters.<field> accepts at most 100 entries; got <n>.` | `tools` |
| Invalid entry | Message from `validateDomainListEntry` | `tools` |

Check `allowed_domains` before `blocked_domains`. `validateDomainListEntry(raw)` returns `Expected string, got <null or typeof>.` for non-strings. For strings empty after trimming, matching `/^https?:\/\//i` or `/[\s/?#@:]/`, or yielding null from `normalizeDomainEntry`, return `Invalid domain '<raw>'` (no period).

`prepareToolsForShim(tools, paths?)` validates each hosted declaration and returns filters from the last. For paths starting with `input[` set param to the path, using `search_context_size` errors’ specific path `<path>.search_context_size`. Top-level declarations retain the literal `tools[].search_context_size`.

### 6.3 `webSearchHostedTool`

1. If the target is `openaiResponses` and `openaiResponsesWebSearch !== 'shim'`, return inactive. Always enable translated targets.
2. Return inactive if there are no hosted declarations and input contains no `web_search_call`.
3. Run `prepareToolsForShim`. Failure gives `invalid-request` without a code, resulting in `invalid_request_error`.
4. Read `localWebSearch.loadConfig()` and propagate failures. Apply `passthroughAlpha = config.passthroughOpenAiSearch.enabled`.
5. When `include` is an array, `web_search_call.results` determines whether items include `results` and `web_search_call.action.sources` determines the session’s `includeSearchActionSources`.
6. Allocate one `sessionId` (UUID) and one local session (`apiKeyId`, filters, signal) per request. Subsequent rounds share both, including the page cache.
7. Return active. Include a dispatcher only when hosted declarations exist.

The dispatcher sets `commands` to parsed arguments or `{}` and passes `response_length` if valid. It calls `planShimSlot` and produces one slot.

- Use startItem `{type: 'web_search_call', status: 'in_progress'}` and startEvents `response.web_search_call.in_progress` and `response.web_search_call.searching`.
- `run()` waits for the result. Return aborted if the result or signal is aborted. Use item `{type, status, action}`, adding `results` when needed. Status is `failed` or `completed`. Include `response.web_search_call.completed` in endEvents even on failure. Use the full IR as replayData.

### 6.4 `planShimSlot`

The item ID is `synthesizeWebSearchCallId()` (`ws_…`). Apply the first matching rule.

| Condition | Result |
|---|---|
| `iterationCount > 30` | Completed with `schemaErrorIr('tool budget exhausted', 'Tool call budget exhausted', <T1>)` |
| Malformed arguments or no operation | Completed with `schemaErrorIr('malformed shim call arguments', 'Malformed arguments', 'Error: arguments must be a JSON object with sub-property arrays (search_query[], open[], find[]).')` |
| `passthroughAlpha` | `executeAlphaSearchViaSubRequest` |
| `assertLocalWebSearchSupport` throws `UnsupportedLocalWebSearchFeatureError` | Completed with `unsupportedLocalWebSearchFeatureIr({type: 'search', query: command keys joined with ", "}, message)` |
| Other exceptions from that function | Failed, or aborted if the signal is aborted |
| Multiple operations, all searches without `error` | `runBackendSearchMulti` |
| Other multiple operations | Completed with `schemaErrorIr('ambiguous shim call', 'Ambiguous tool call', <T2>)` |
| Single operation | `startBatchFetch` followed by `executeOperationToIr` |

T1 — ``Web search iteration limit (30) reached. Further web_search calls in this response will return this same error. Summarize what you have already learned, and continue the task using other available tools (shell, file inspection, prior knowledge) or directly answer based on what you've gathered.``

T2 uses `<name>` for the actual tool name — ``Error: ambiguous `<name>` tool call — each function_call maps to one web_search_call. Multiple `search_query` entries are fine (they collapse into one search). For `open`/`find`, or any mix of kinds, split into one call per `open[]` entry, `find[]` entry, or `search_query[]` batch.``

Error IRs have status `completed`. Only execution exceptions produce `failed`. `iterationCount` starts at one, so the limit applies from round 31 onward. Parallel calls in the same round count together.

`settleSlot(run, action, signal)` starts immediately and returns a function retrieving the same Promise. Return aborted immediately if already aborted at entry, or override the result with aborted if the signal is aborted at completion. Convert `UnsupportedLocalWebSearchFeatureError` to a completed unsupported IR. Convert other exceptions to `failed` with `executionErrorIr(action, message)`. Handle synchronous and asynchronous exceptions identically to avoid unhandled rejections.

`derivePlannedWebSearchAction(parsed, commands)` uses the first operation. For search use `{type: 'search', query: all search queries joined with " | ", queries}`, for open use `{type: 'open_page', url?}` (omit the URL key if empty), for find use `{type: 'find_in_page', url, pattern}`, and otherwise use `{type: 'search', query: command keys joined with ", "}`.

Helper `errorMessage(e)` uses the Error message or `String(e)`. `abortedResolution(signal)` is `{kind: 'aborted', reason?}` and `executionErrorIr(action, message)` is `{action, results: [], outputText: 'Error: web_search failed: <message>'}`.

### 6.5 `executeAlphaSearchViaSubRequest`

Return aborted immediately if the signal is aborted. Run `subRequests.alphaSearch` with empty headers and payload `{id: sessionId, input: currentPayload.input, commands, settings}`.

| Result | resolution |
|---|---|
| `aborted` | aborted |
| Signal aborted | aborted |
| `transport` | failed with the nested Error’s message |
| Error body’s `error.name` is `UNSUPPORTED_LOCAL_WEB_SEARCH_FEATURE_ERROR_NAME` | ok with unsupported IR |
| Other error | failed with message `error.message`, falling back to `OpenAI search upstream returned HTTP <status>: <original text>` |
| Success with a non-json body | failed, `OpenAI search upstream returned a non-JSON success body` |
| Missing string `output` | failed, `OpenAI search upstream response must include an output string` |
| Success | ok with `outputText: output`. Set `results` to `[]` for empty output and `[{type: 'text_result', url: '', title: 'OpenAI search output', snippet: output}]` otherwise. |

`parseAlphaUpstreamError(error)` takes the `protocol` response’s `error.error` or the object-valued `error` in a raw JSON object. Return undefined unless `message` is a string. Otherwise return `{message, name?}`. For the original text use `JSON.stringify` for protocol and json, verbatim text for text, `formatBufferedBodySnippet` for nonempty bytes, and the empty string otherwise.

### 6.6 History

- `isWebSearchReplayIr(v)` requires an object with `action !== undefined` and an array `results`.
- `synthesizeReplayCallId()` — `shortId('cc_replay')`.
- `actionToShimCallArgsJson(action)` maps search to `{"search_query":[{"q":…}]}` (`actionSearchQueries`), `open_page` to `{"open":[{"ref_id": url ?? ""}]}`, and `find_in_page` to `{"find":[{"ref_id","pattern"}]}`. Other types yield no result and arguments become undefined.

`expandWebSearchCall(item, replay?)`

1. With replay, if `isWebSearchReplayIr` fails, throw `TypeError('Invalid web search replay data')`. If `data.action` deeply equals the item’s `action`, return replay with output `renderWebSearchCallOutput(data)`. Otherwise proceed as if replay were absent.
2. Without `action`, use synthesized with arguments `{}` and output ``A prior web_search_call item in the conversation history was malformed (no `action` field). Original wire item: <item JSON truncated to 1024>``.
3. Otherwise use synthesized with arguments reconstructed from the action and output `Prior search results were not preserved in the conversation history. Call web_search again if you need them.`.

## 7. Image generation

### 7.1 Constants

| Symbol | Value |
|---|---|
| `SHIM_TOOL_NAME`, `DEFAULT_IMAGE_MODEL` | `image_generation`, `gpt-image-2` |
| `IMAGE_ITERATION_CAP` | 10 executions per response |
| `MAX_RATE_LIMIT_RETRIES`, `RETRY_CAP_MS` | 2, 60000 |
| `MAX_REMOTE_IMAGE_TOTAL_BYTES` | 52428800 |
| `ALLOWED_SIZES` | `1024x1024`, `1024x1536`, `1536x1024`, `auto` |
| `ALLOWED_QUALITIES` | `low`, `medium`, `high`, `auto` |
| `ALLOWED_BACKGROUNDS` | `transparent`, `opaque`, `auto` |
| `ALLOWED_OUTPUT_FORMATS` | `png`, `jpeg` |
| `ALLOWED_MODERATIONS` | `auto`, `low` |
| `ALLOWED_ACTIONS` | `generate`, `edit`, `auto` |
| `ALLOWED_INPUT_FIDELITY` | `high`, `low` |
| `KNOWN_TOOL_FIELDS` | `type`, `model`, `size`, `quality`, `background`, `output_format`, `output_compression`, `moderation`, `partial_images`, `input_fidelity`, `input_image_mask`, `action` |
| `RETRYABLE_IMAGE_ERROR_CODES` | `EngineOverloaded`, `server_error`, `image_generation_server_error`, `image_generation_failed` |

Error messages list set members in the order shown.

### 7.2 Declaration validation

`isHostedImageGenerationTool` and `recognizeImageGenerationTool` use type `image_generation` without supplying defaults.

`invalidValue(param, value, allowed)` — message `Invalid value: <JSON>. Supported values are: 'a', 'b'.`, code `invalid_value`.

`integerInRange(value, param, min, max)` treats null as absent. For a value that is not a safe integer use `Invalid value: <JSON>. Expected an integer in [<min>, <max>].` (`invalid_value`), for a value too small use `Invalid value: <n>. Expected an integer >= <min>.` (`integer_below_min_value`), and for a value too large use `… <= <max>.` (`integer_above_max_value`).

`validateHostedImageGenerationEntry(tool, toolPath)` checks in order and returns the first failure with param `<toolPath>.<field>`.

1. For an unknown key with a defined value, return `Unknown parameter: '<path>'.`, `unknown_parameter`.
2. If `model` is non-null but fails the nonempty string requirement, return `Invalid value: <JSON>. Expected a non-empty model id.`.
3. Each non-null value of `size`, `quality`, `background`, `output_format`, `moderation`, `action`, or `input_fidelity` must belong to its set.
4. Require `output_compression` in [0, 100] and `partial_images` in [0, 3].
5. For non-null `input_image_mask`, apply these rules.
   - For a non-object return `invalidValue(…, ['{ image_url }'])`.
   - A nonempty string `file_id` produces `fileIdError` with message `Floway cannot resolve input_image_mask.file_id; remove file_id and provide image_url alone.`, param `….input_image_mask.file_id`, and code `unsupported_image_source`.
   - Without a nonempty `image_url`, return `fileIdError` if available, otherwise follow the first rule above.
   - For `http(s)://`, register a remote source and defer reporting `fileIdError` until the download succeeds.
   - Otherwise decode. On failure return `image_generation input_image_mask.image_url must contain valid base64 image data.` with param `….input_image_mask.image_url`. Report `fileIdError` only after successful decoding.
   - Process `LazyText` according to `inspectLazyInlineImage`. Throw `Error('Unspilled LazyText required in image_generation input_image_mask.image_url')` if unspilling is still required.

Include only fields with values in config. `model` defaults to `gpt-image-2` and `action` defaults to `auto`.

`prepareImageGenerationConfig(tools, paths = tools[<i>])` validates every declaration and returns the last declaration’s config. Without declarations use `{message: 'No image_generation tool present.', param: 'tools', code: 'unknown_parameter'}`.

The result of `buildImageGenerationFunctionTool` is independent of declaration contents. See vector `image-generation-tool.json`. `outputFormatMime(f)` maps `jpeg` and `webp` to `image/<f>` and everything else to `image/png`.

### 7.3 Source resolution

`ImageSource` is eager (bytes, mimeType) or lazy (`lazyBase64`, `byteLength`, mimeType). `RemoteImageSource` is `{wireUrl, invalidUrlParam, afterMaterializationError?}`. `isRemoteImageSource` distinguishes them by the `wireUrl` key.

| Symbol | Behavior |
|---|---|
| `parseDataUrlHeader(header)` | Require at least six characters, case-insensitive prefix `data:`, and suffix `,`. Otherwise return null. In the middle portion, text before the first `;` gives the MIME type. If the lowercase text after the last `;` equals `base64`, set `isBase64`. Without `;` the flag is false. |
| `splitLazyDataUrlTail(lazy, first, comma)` | `LazyText` after the comma, omitting an empty initial segment |
| `tryLazyImageSource(lazy, mime)` | null if `strictBinaryLazyBase64DecodedByteLength` is null, otherwise a lazy source |
| `lazySourceKey(lazy)` | Each chunk’s `i:<text>` or `b:<fileKey>\0<encoding>\0<rawByteLength>` joined with U+0001 |
| `decodeInlineImage(url, fallback = 'image/png', cache?)` | Accept data URLs or raw base64. Return null for `http(s)://`, non-base64 data URLs, or failure of `decodeForgivingBase64`. Cache by `mime\0payload`, including failures. |
| `decodeInputImageDataUrl(url, cache)` | Require a data URL. Failure reasons are `invalid_format`, `unsupported_mime` (non-image MIME type, including the original text), `missing_base64_separator`, and `invalid_base64`. Check MIME before base64. |

`inspectLazyInputImageUrl(lazy)` returns `lazy`, `error`, or `unspill`. No chunks gives `invalid_format`. For an initial blob, `base64-binary` gives `invalid_format` and utf8 requires unspilling. An initial segment starting with `http(s)://` requires unspilling. If it lacks a comma, unspill if the second chunk is a utf8 blob, otherwise return `invalid_format`. Then check the header as above. If `tryLazyImageSource` fails, unspill.

`inspectLazyInlineImage(value, fallback)` similarly returns `lazy`, `invalid`, or `unspill`. No chunks means invalid. An initial `http(s)://` segment requires unspilling. For a `data:` prefix check the comma and base64, using the header MIME type or the fallback if unrecognized. Otherwise try directly with the fallback.

`inputImagesOf(item, i)` examines `message` items’ `content` and both tool output types’ `output` when these fields are arrays. Collect `input_image` entries with path `input[<i>].content[<j>]` or `….output[<j>]`.

`createImageSourceInspector()` returns `inspectImageSourcesWithCache` with a shared decoding cache so later rounds reuse decoded results. Collect sources in input order and return `{sources, issue?}`.

| Case | Result |
|---|---|
| Both `image_url` and `file_id` present | native, `Mutually exclusive parameters: '<path>'. Ensure you are only providing one of: 'file_id' or 'image_url'.`, param path, `mutually_exclusive_parameters` |
| `http(s)://` | Remote source with `invalidUrlParam` set to `<path>.image_url` |
| Invalid data URL | native, `inputImageDecodeError('<path>.image_url', …)` |
| Only `file_id` | Record the first gateway issue and continue with `Floway cannot use file IDs as edit sources; provide an inline image data URL or set image_generation.action to 'generate'.`, param `<path>.file_id`, and `unsupported_image_source` |
| Neither | native, `Missing mutually exclusive parameters: '<path>'. Ensure you are providing exactly one of: 'file_id' or 'image_url'.`, `missing_mutually_exclusive_parameters` |
| `image_generation_call` with nonempty `result` | Decode with fallback `outputFormatMime(output_format)`. Failure produces invariant issue `Stored image_generation_call at input[<i>] contains invalid result bytes.`. |

Native and invariant issues stop collection immediately. A `LazyText` requiring unspilling throws `Error('Unspilled LazyText required in image_generation <path>.image_url')` or `… input[<i>].result`.

`inputImageDecodeError(path, failure)` — `invalid_format` maps to `invalidRemoteUrlError(path)`. Otherwise use ``Invalid '<path>'. Expected a base64-encoded data URL with an image MIME type (e.g. 'data:image/png;base64,aW1nIGJ5dGVzIGhlcmU='), but got <detail>``. The detail is `a value without the ';base64' separator.`, `unsupported MIME type '<mime>'.` or `an invalid base64-encoded value.`. Use path as param and code `invalid_value`.

`resolveImageOperation(config, {sources, issue})`

1. For native return the error. For invariant throw `Error(message)`. For gateway return the error unless action is `generate`.
2. Sources or a mask establish editing context. An explicit `edit`, or `auto` with context, resolves to `edit`. Otherwise use `generate`.
3. If `edit` is required but context is absent, return `{message: "ImageGenTool action 'edit' requires an image, mask, or previous context", errorType: 'image_generation_user_error', param: 'input', code: null}`.
4. For `edit` with only a mask, use the mask itself as the source. For `generate` use empty sources.

Error `errorType` defaults to `invalid_request_error`.

### 7.4 Remote images

In `createRemoteImageMaterializer(fetcher, signal)`, `inputs(sources)` downloads sources serially in order, returning on the first failure. Use `mask(source)` for the mask. `cached(source)` looks up results by `wireUrl` and throws `Error('image_generation live source invariant violated after request validation: remote image URL was not materialized')` if absent. The fetcher deduplicates identical URLs. Count each returned bytes object once by identity. A total exceeding 50 MiB gives `aggregate-too-large`. Determine MIME from content alone. `supportedImageMimeFromBytes` requires `dimensionsFromBytes` to read dimensions successfully before using `sniffImageMimeFromPrefix`. Ignore Content-Type.

All failures from `remoteInputError(source, failure)` have code `invalid_value`.

| failure | message | param |
|---|---|---|
| `invalid-url` | `invalidRemoteUrlError` — `Invalid '<param>'. Expected a valid URL, but got a value with an invalid format.` | `source.invalidUrlParam` |
| `invalid-image`, `empty-body` | `INVALID_REMOTE_IMAGE_MESSAGE` | `input` |
| `timeout` | `REMOTE_IMAGE_TIMEOUT_MESSAGE` | `url` |
| `http-error`, `invalid-redirect` | `Error while downloading file. Upstream status code: <status>.` | `url` |
| Other | `Error while downloading file.` | `url` |

- `INVALID_REMOTE_IMAGE_MESSAGE` — `The image data you provided does not represent a valid image. Please check your input and try again with one of the supported image formats: ['image/jpeg', 'image/png', 'image/gif', 'image/webp'].`
- `REMOTE_IMAGE_TIMEOUT_MESSAGE` — `Unable to download content from the provided URL before the timeout. Check that the URL is publicly accessible and responds promptly, or upload the file and provide a file_id instead.`
- `REMOTE_MASK_ERROR` handles mask failures other than `invalid-url` with `There was an issue with your request. Please check your inputs and try again` and null param and code.

### 7.5 `imageGenerationHostedTool`

1. Return inactive for target `openaiResponses` with `openaiResponsesImageGeneration !== 'shim'`. Also return inactive without declarations or `image_generation_call`.
2. `unspillLazyFields` always reads `image_generation_call.revised_prompt`. With declarations, also read fields for which `inspect…` returns `unspill` (`input_image.image_url` and `image_generation_call.result`), plus the entire mask object. Images that can stay lazy require no file reads here.
3. Without declarations provide only `expandHistoryItem`.
4. Run `prepareImageGenerationConfig`, `inspectSources(input)`, and `resolveImageOperation`. On failure return `invalid-request`.
5. Download all remote sources (even for action `generate`), then the mask. Report `afterMaterializationError` after downloading the mask.
6. Return active. Accumulate `imageDispatchCount` across the whole response.

The dispatcher takes the string `prompt` argument as the prompt, defaulting to an empty string. It checks sources again using the current round’s input and determines the action, so images generated in earlier rounds become sources for later edits. Throw `Error('image_generation live source invariant violated after request validation: <message>')` if this check fails. Once the count reaches 10, return failure without incrementing it. The ID is `synthesizeImageGenerationCallId()` (`ig_…`). The startEvents are `response.image_generation_call.in_progress` and `.generating`.

The limit error has type `image_generation_error`, code `tool_call_budget_exhausted`, and message `Image generation budget (10 attempts) reached for this response. Summarize and finish without another image.`.

### 7.6 Executing `runImageSubRequestWithRetries`

1. If the signal is aborted, return aborted.
2. For edits run `prepareEditRequest` then `buildEditsRequest`. Otherwise run `buildGenerationsPayload`. Use a stream when `partial_images` exceeds zero.
3. In each iteration call `openSubRequest` for `openaiImagesEdits` or `openaiImagesGenerations` with empty headers and `modelId` set to `config.model`. Release at the end of each iteration regardless of outcome.
   - For a successful stream use `consumeImageStream`. For successful JSON use `extractImageOutcomeFromResult`.
   - For `aborted` or an aborted signal return aborted. For `transport` use `imageServerErrorTerminal`.
   - For 429 with fewer than two retries so far, wait and retry. Otherwise use `imageOutcomeFromOperationError`.
4. Wait for `min(parseRetryAfterMs(headers) ?? backoff, 60000)` with `backoff = 1000 * 2^retry * (1 + random * 0.25)`. The wait supports abort.
5. On any exception return aborted if the signal is aborted, otherwise `imageServerErrorTerminal`.

`parseRetryAfterMs(headers)` checks `retry-after-ms` then `x-ms-retry-after-ms`. Use `Number(raw)` in milliseconds if finite and positive. Then try `retry-after`, multiplying positive numbers by 1000. Otherwise apply `Date.parse` and subtract the current time, accepting only positive results. Return null if none qualify.

`prepareEditRequest(sources, config, imageProcessor, fileStore)` processes the mask alongside the sources if it is not already among them, mapping results back by object identity. Missing results cause internal errors `Missing prepared image edit source` and `Missing prepared image edit mask`.

`prepareEditSources` processes sources concurrently. For lazy sources cache each 12-byte prefix read by `lazySourceKey`, sharing in-flight reads. Use `readLazyBase64PrefixBytes` with the request file store. Sniff eager sources directly. Fall back to declared MIME if detection fails. When `editSupportedMime` supports the type, use the original source, keeping lazy sources lazy. Otherwise convert to WebP with `imageProcessor.compressToWebp(bytes, null)`, sharing work by effective MIME and a namespaced digest. For a single binary blob, share the conversion by effective MIME and `textHash` before fetching full bytes. A missing hash raises `External lazy-text image blob missing textHash: <fileKey>`. Other sources use SHA-256 of the materialized bytes. Preserve input order.

`buildGenerationsPayload(prompt, config, stream)` uses key order `prompt, n: 1, size, quality, output_format, background, moderation, output_compression`, appending `stream: true, partial_images` for streams. Omit `model` and `input_fidelity`.

`buildEditsRequest(…)` returns `{images, mask?, parameters}`. Use the parameter order above with `output_compression` followed by `input_fidelity`. Filenames are `image_<i>.<ext>` and `mask.<ext>`. `preparedToUploadedFile` provides `lazyBase64` and `byteLength` for lazy sources and `bytes` for eager ones.

`consumeImageStream(reader, signal)`

- For partial events emit `{type: 'response.image_generation_call.partial_image', partial_image_index (default 0), partial_image_b64 (default empty string), …echo}`.
- Save results from completed events. Record error events and continue reading to EOF, ignoring subsequent events.
- On Err return aborted with the reason for aborts. Other errors produce a retryable failure with message `openaiResponsesStreamErrorMessage` and code `server_error`.
- At EOF return aborted if the signal is aborted. Otherwise check in order for an error, no image (`Image backend stream ended without a completed image.`), then success.

The following helpers handle results.

| Symbol | Behavior |
|---|---|
| `extractEcho(source)` | Take only `output_format` (png, jpeg), `quality` (low, medium, high), `background` (transparent, opaque), and string `size` in that order |
| `isRetryableImageError(code, type?)` | Any member of the set matches |
| `imageOutcomeFromOperationError(error)` | From object-valued `error` take string `type`, string or null `code`, and string `message`. Default type to `image_generation_error`, code to `server_error` for status ≥ 500 and null otherwise (also for explicit null), and message to `Image backend returned HTTP <status>`. |
| `extractImageOutcomeFromResult(result)` | `data[0].b64_json`. If absent, fail with `Image backend response did not contain image bytes.` and code `server_error`. |
| `imageErrorFromStreamEvent(event)` | Fields from `event.error` with default code `server_error`, type `image_generation_error`, and message `Image backend stream reported an error.` |
| `imageTerminal(prompt, action, outcome)` | See below |
| `imageServerErrorTerminal(prompt, action, e)` | Use `server_error` for type and code. Use the Error message or `String(e)` for message. |
| `abortedSlotReturn(signal)` | `{aborted: true, reason?}` |
| `imageReplayInputs(item)` | `{action, revised_prompt, size, quality, output_format, background}`, defaulting to undefined |

A successful item is `{type, status: 'completed', action, result: b64, revised_prompt: prompt, …echo}` with endEvent `response.image_generation_call.completed`. A failed item is `{type, status: 'failed', result: null, revised_prompt: prompt, error: {message, code, type, param: null}}` without `action` or an endEvent. Use `imageReplayInputs(item)` for replayData, excluding the image.

### 7.7 History

`expandImageGenerationCall(item, replay?)`

1. Throw `TypeError('Invalid image generation replay data')` if replay data is not an object.
2. Use nonempty `item.id` as the ID, otherwise generate a new `ig_…`.
3. For output, if `status` is `failed` use `{"ok":false,"error":{"type","code","message","retryable"}}` with default type `image_generation_error`, code `server_error` (preserve null), and message `Image generation failed.`. Otherwise use `{"ok":true,"status":"completed","id":…}`.
4. On non-failure with nonempty `result`, feedback is one user message containing `input_text` `Generated image:` and `input_image`. Set `image_url` to `data:<mime>;base64,<result>` (preserve an existing data URL) and use `detail: 'auto'`. Keep `LazyText` lazy.
5. If replay data deeply equals `imageReplayInputs(item)`, use the original call. Otherwise use synthesized with `call_id` set to `cc_from_<id>` and arguments `{"prompt": revised_prompt ?? ''}`.

`imageReplayInputs` always produces all six keys. Write keys lacking values to the sidecar as undefined (CBOR `f7`) and read them back unchanged. Both sides then have identical key sets for comparison and missing fields compare equal to missing fields. Omitting these keys during encoding breaks subsequent comparisons and compatibility with existing sidecars. Null and undefined differ.

## 8. Cancellation and failure summary

| Event | Client result |
|---|---|
| First-round HTTP error | Original error and headers |
| Later HTTP error | `error` event followed by `response.failed`, retaining completed items in `output` |
| Stream interrupted in any round | `error` event followed by `response.failed` |
| Transport error or stage panic in a later round | Stream panic. The encode stage emits `internal_error` and `response.failed`. |
| Tool execution failure | Hosted item `status: 'failed'`. The loop continues. |
| Downstream cancellation | Cancel upstream calls and sub-requests. End the stream as aborted without writing a snapshot. |

## 9. Malformed input outcomes

Hosted tool preparation reads client-provided structures directly. With either hosted shim enabled, these inputs yield HTTP 500 with native error text. See `scenario-hosted-edge.json`.

| Input | message |
|---|---|
| `tools: [null]` | `Cannot read properties of null (reading 'type')` |
| `tools` is a string | `(payload.tools ?? []).map is not a function or its return value is not iterable` |
| `additional_tools` lacks `tools` | `Cannot read properties of undefined (reading 'map')` |
| `search_context_size: null` | `Unvalidated web_search search_context_size 'null'` |

Other permissive cases include passing an array-valued `tool_choice` or an `allowed_tools` missing `tools` or containing non-object selectors upstream unchanged. Treat non-array `include` as absent. A string `max_tool_calls` does not count toward the limit and is removed from the payload starting in round two. With `max_tool_calls: 0` the first round starts with no available reservations. If a historical `web_search_call` has an unknown `action.type`, the synthesized function call’s `arguments` is undefined and omitted during serialization.
