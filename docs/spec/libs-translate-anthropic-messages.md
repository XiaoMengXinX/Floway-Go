# libs/translate: anthropic-messages

This specification covers `libs/translate/src/protocols/anthropic-messages/`, including all code for Anthropic Messages as the source (client protocol) and target (upstream protocol). The Go package is `internal/translate/protocols/anthropicmessages`.

For IR types, `composeTranslation`, call IDs, tool names, envelopes and shared helpers, see `libs-translate-core.md`. For sidecars, provenance and digests, see `libs-translate-round-trip.md`. For `buildCustomToolInputSchema` and `unwrapCustomToolInput`, see `libs-translate-lowering.md`. For wire types, see `libs-protocols-anthropic-messages-types.md`. For the native accumulator and usage functions, see `libs-protocols-anthropic-messages.md`.

Contents: [1. Vector format](#1-vector-format), [2. Source entry point](#2-source-entry-point), [3. Request to IR](#3-request-to-ir), [4. Source round trip](#4-source-round-trip), [5. IR to client stream](#5-ir-to-client-stream), [6. Source usage and errors](#6-source-usage-and-errors), [7. Target entry point](#7-target-entry-point), [8. IR to request](#8-ir-to-request), [9. Upstream stream to IR](#9-upstream-stream-to-ir), [10. Target usage and errors](#10-target-usage-and-errors), [11. Platform behavior](#11-platform-behavior)

An optional field has no output key if absent from the source. “Non-null” means present and distinct from null. `throw input` means to throw `TranslateInputException`, which the trip entry point converts to an `input-error` result. Other errors propagate unchanged.

## 1. Vector format

Both protocols in `internal/translate/protocols/{anthropicmessages,geminigeneratecontent}/testdata/vectors/` use the same format. The following markers supplement those in `docs/spec/README.md`.

| Marker | Meaning |
|---|---|
| `{"$json": text}` | JSON value containing no other markers. Compare key order and the original spelling of numbers |
| Plain objects and arrays | Contain nested markers. Restore each member individually. Key order matters here too |
| `{"$absent": true}` | `IRAbsent` |
| `{"$lazyText": [chunk]}` | `LazyText` |
| `{"$tagged": [tag, value]}` | `SidecarTaggedValue` |
| `{"$stream": [...], "$error"?}` | As an argument, yield the elements in order and then throw `$error` if supplied. As a result, record the elements yielded and any subsequent error |

Generation omits object members whose value is `undefined`.

Common additional fields

| Field | Meaning |
|---|---|
| `warnings` | Warning logs in order, each represented by its argument list. Absence means no warnings. Go verifies them with an injectable logger |
| `take` | The consumer stops after taking n elements |
| `observed.pulls` | Entry i counts outputs already delivered when input i is requested. An extra entry records the request that reaches end of input. This verifies streaming delivery and rules out buffering all reads before writing. It is meaningful only when the consumer takes one element at a time |
| `observed.closed` | The input closed before its natural end |

Scenario files

| File | Format |
|---|---|
| `readAnthropicMessagesRequest`, `readGeminiGenerateContentRequest` | `result` is `{request, turns}`. Each turn slot records `kind` and either `irTurns` (the result of calling `toIRInputTurns()`) or `error`. Assistant slots also include `assistantTurn` and `callIds` |
| `<protocol>TargetProtocol.write` | `args` is `[request, turns, options]`, with turns from `resolveReading` (possibly including restored turns). `result` is `{payload, context}` |
| `read<Protocol>Events` | `args` is `[frames, context]`. `assistantTurns` records calls to `onAssistantTurn` in order. `fieldState` flattens the state tree into leaves in traversal order, with `path` locating each leaf in the turn. `fragments` lists all fragments registered by the builder |
| `write<Protocol>Events` | `args` is `[records, options]`. `fragments` lists the builder's initial fragments for use by `referencePieceIds` in records. `encodeSidecar` is a stub returning `SC<choice>`. `sidecars` records its arguments, with `contentState` flattened and `placements` taken from `collectEmittedFieldPlacements`. `fragmentPlacements` lists the builder's final registrations. `options.parseToolArgumentsSuffix` indicates that the injected parser appends this suffix to the text before calling ordinary `JSON.parse` |
| `routeAnthropicMessagesViaGeminiGenerateContent`, `routeGeminiGenerateContentViaAnthropicMessages` | End-to-end scenarios described below |
| `composeTranslation.<source>.<target>` | Same format, using `composeTranslation` to pair the source and target of one protocol. The baseline exports no such route. These vectors verify both sides in isolation from other protocols |
| `usageToIR` (Anthropic) | `args[0]` is a sequence of usage values sharing one `counts` object. `result` corresponds entry by entry. `counts` gives the final state |
| `messagesTurnDigestMaterialV1`, `geminiTurnDigestMaterialV1` | `args` is `[turn, version]` for versions 1 through 4. `result.material` is the exact text passed to `hash8`. `digest` is its result. `matchesCurrent` indicates whether `verify` at that version accepts the current result of `compute` |
| `find…SidecarOccurrences` | Each entry has already had `withoutSidecar` called |
| `collect…TextPlacements` | Flattened to `{item, part, field, enclosingText, offset}` |
| `apply…CacheBreakpoint` | `result` gives the first argument after mutation |

In end-to-end files, `args` is `[payload, options]`, `sidecars` maps preloaded codec handles to payloads, and `blobs` holds the file store contents. `result` is an input error or `{type: "trip", target}`. A thrown exception appears as `error`. `errors` lists each `trip.error(status, body)` result. `stream` contains `input`, `result`, `observed`, `warnings` and `encodedSidecars` (handles and payloads encoded during this run). The test codec generates handles of the form `sc-<first 6 hex digits of SHA-256 of the vector name>-<zero-based sequence number>`.

Generation uses a fixed random source with 12 bytes from `01` through `0c` and UUID `00000000-0000-4000-8000-000000000001`. These are needed only when upstream supplies no response ID.

The two OpenAI protocol specifications cover combinations involving OpenAI protocols.

## 2. Source entry point

`anthropicMessagesSourceProtocol`:

| Member | Value |
|---|---|
| `name` | `anthropicMessages` |
| `read` | `readAnthropicMessagesRequest` |
| `sidecarRecognition` | `inspect` uses `findAnthropicMessagesSidecarOccurrences`, `verify` uses `verifyAnthropicMessagesTurnDigest` and `collectCandidates` uses `collectAnthropicMessagesReplayContents` |
| `writeError` | `anthropicMessagesErrorEnvelope` ignores the status argument |
| `anthropicMessagesSourceProtocol.writeEvents` | `writeAnthropicMessagesEvents(records, {roundTrip})` ignores the original payload |

### Tool changes on the Chat Completions route

The Go route processes `tool_addition` and `tool_removal` blocks in `system` messages before reading the request. Each block must carry a named `tool_reference` to a declared client tool (type omitted or `custom`). Invalid references report the original `messages.<i>.content.<j>.tool` path.

The last change for each name determines availability. With at least one change, untouched tools with `defer_loading: true` stay hidden. With no changes, the ordinary reader receives the original request. The route keeps declaration order, removes the change blocks and drops messages emptied by that removal. Historical calls and results keep their original IDs even after a tool becomes unavailable.

### conversation-turns.ts

`partitionAnthropicMessagesTurns(messages)` groups consecutive `assistant` messages into an assistant turn and consecutive remaining messages into a client turn. It returns `[{role: "assistant" or "client", items}]` and preserves item identity. Every role other than `assistant` belongs to the client. Conversion validates `role`.

## 3. Request to IR

### 3.1 readAnthropicMessagesRequest(payload)

Returns `SourceReading` as follows.

1. Build `request.settings` with `anthropicMessagesSettingsToIR`, then merge the `anthropicMessagesToolsToIR` outputs `tools` and `tool_choice`. Both conversions run immediately, so settings errors surface first.
2. Use `anthropicMessagesSystemToIR(payload.system)` as the first client slot if nonempty.
3. Create a slot for each turn from `partitionAnthropicMessagesTurns(payload.messages)`. Conversion is lazy. An assistant slot calls `toIRInputTurns` only if no native turn was restored.

Message indices in errors start at the first entry of `messages` and continue across turns.

`anthropicMessagesCallIds(turn)` collects the IDs of `tool_use` blocks in order from messages with array content, using each block's `id`. It excludes `server_tool_use`.

### 3.2 anthropicMessagesSettingsToIR(payload)

Output keys follow table order.

| IR field | Source | Rule |
|---|---|---|
| `stream` | `stream` | True only for literal true. False causes the target's `requireStreaming` to throw |
| `temperature`, `top_p`, `top_k` | Same names | Preserve non-null values, including raw numbers |
| `stop` | `stop_sequences` | Copy if non-null, preserving empty arrays |
| `max_output_tokens` | `max_tokens` | If non-null |
| `output_format` | `output_config.format` | If `type` is `json_schema`, emit `{type: "json_schema", name: "messages_response", schema, strict: true}`. Ignore other formats |
| `service_tier` | `serviceTierToIR` | |
| `metadata` | `metadataToIR` | |
| `parallel_tool_calls` | `tool_choice.disable_parallel_tool_use` | Negate if non-null |
| `reasoning_effort` | `reasoningEffortToIR` | |
| `reasoning_budget` | `thinking.budget_tokens` | When `thinking.type` is `enabled`. Omit the key if the value is absent |
| `reasoning_budget_dynamic` | `thinking.type` | True for `adaptive` |

- `reasoningEffortToIR` returns non-null `output_config.effort` unchanged, including an empty string. Otherwise, if `thinking.type` is `disabled`, return `none`. In all other cases the result is absent.
- `serviceTierToIR` maps `speed` of `fast` to `FAST_SERVICE_TIER` (`priority`). A value of `standard` yields absence even with `service_tier` present. Otherwise use non-null `service_tier`.
- `metadataToIR` returns absence for missing input. Process members in key order, skipping nulls. For a non-string member, `throw input` with `Cannot translate Anthropic Messages metadata field '<key>' to a string metadata value.` Omit the result if no members remain.

Other fields such as `cache_control`, `container` and `context_management` do not enter the IR.

### 3.3 anthropicMessagesToolsToIR(payload)

`tools` retains only entries whose `type` is absent or `custom`. Discard all others, including hosted tools and `type: null`. `toolToIR` emits `{type: "function", name, description?, parameters: input_schema, strict?}`. Preserve `description` and `strict` whenever present, including null. `input_schema` retains its identity.

Convert non-null `tool_choice` with `toolChoiceToIR(choice, declarations)`.

| `choice.type` | Result |
|---|---|
| `auto`, `none` | Same name |
| `any` | `required` |
| Other, including unknown types | Select by `choice.name`. If absent from the filtered declarations, `throw input` with `Anthropic Messages tool_choice names an undeclared tool: <name>`, rendering a missing name as `undefined`. Otherwise return `{type: "function", name}` |

With no declarations, omit `tools`. If the result is also `required`, omit `tool_choice` too.

### 3.4 anthropicMessagesSystemToIR and textPartsToIR

`textPartsToIR(content)` returns an empty list for empty Text and one text part for other Text. Map array entries to `{type: "text", text}`, dropping `cache_control` and `citations` but keeping empty text. For a block other than `text`, `throw input` with `Only text system content is supported.`

`anthropicMessagesSystemToIR(system)` produces no instruction for missing input or an empty converted list. Otherwise it returns a client turn containing a single `instruction` item.

### 3.5 Turn conversion

`anthropicMessagesTurnToIR(turn, firstMessageIndex)`:

- Client turn. Convert each message with `clientItems` and concatenate the results in order into one client turn, possibly with no items. If `role` is neither `user` nor `system`, `throw input` with `messages.<i>.role: role '<role>' is not supported on this model`.
- Assistant turn. Convert each message with `assistantSegments`. Each segment produces an assistant turn with assistant items followed by a client turn with server results. Omit either side if empty. Keep assistant turns from different messages separate.

`clientItems(message, messageIdx)`:

- `system` produces one `{type: "message", role: "system", content: textPartsToIR(...)}`, possibly with an empty content list.
- `user` with Text content produces one user message. Empty text gives an empty content list.
- `user` with array content accumulates blocks until a `tool_result` block ends the accumulated user message and produces a `tool_result` item. An empty array produces no items.

A `tool_result` item has keys in the order `type`, `call_id` (from `tool_use_id`), `output` and `is_error` (only for literal true). Derive `output` from `toolResultPart`. Use `""` for an empty list, the text itself for a single text part and the part list otherwise.

`toolResultPart(content)` returns an empty list for absent input and one text part for Text, including an empty string. Process arrays entry by entry.

| block | part |
|---|---|
| `text` | text |
| `image` | Image via `imageMedia` |
| `document` | Document via `documentFromBlock` |
| Consecutive `search_result` blocks | One text part containing compact JSON for the array of blocks. Before reading, recursively materialize only direct `search_result` children in array content of user `tool_result` blocks, including extensions. Share a request promise cache, resolve siblings concurrently in order, reuse unchanged objects and propagate failures. Sibling text and `mcp_tool_result` stay untouched. Emit at the next different block or at the end |
| Other | Text containing compact JSON for the block |

`userContentPart(block, at)` converts `text`, `image` and `document` to the corresponding parts, dropping `cache_control` and `citations`. For other types, `throw input` with `messages.<i>.content.<j>.type: '<type>' content blocks are not supported in user content.`

`imageMedia(source)`:

| `source.type` | `IRInputMedia` |
|---|---|
| `base64` | `{source_kind: "base64", media_type, data}` |
| `url` | `{source_kind: "url", url}` |
| `file` | `{source_kind: "file", file_id}` |
| Other | No value. The part lacks `image` |

`documentFromBlock(block)` produces `{source, title?, context?, citations?, cache_control?}`. Preserve all four optional fields whenever present, including null.

| `source.type` | `IRInputDocument.source` |
|---|---|
| `base64` | media, `{source_kind: "base64", media_type, data}` |
| `url` | media, `{source_kind: "url", url, media_type: "application/pdf"}` |
| `file` | media, `{source_kind: "file", file_id}` |
| `text` | `{source_kind: "text", media_type, text: data}` |
| `content` | `{source_kind: "content", content}`. Text becomes one text part. Convert array entries individually as text (keep `cache_control` and `citations`) or image (keep `cache_control` and `transformations`). For other entries, `throw input` with `'<type>' document content block is not supported.` |

### 3.6 assistantSegments(message, messageIdx)

Returns `{segments: [{assistant, serverResults}]}`. Text content yields a single segment with one assistant message, preserving empty text as an empty text part. For array content, process entries as follows and then end the current segment.

| block | Action |
|---|---|
| `text` | Accumulate as a text part, including empty text |
| `thinking` | Ignore empty thinking without interrupting text. Otherwise end the current message and add `{type: "reasoning", summary: [thinking]}` |
| `redacted_thinking` | Ignore without interrupting text |
| `tool_use`, `server_tool_use` | End the current message and add `{type: "function_call", call_id: id, name, arguments: JSON(input)}`. If `input` is absent, omit `arguments` |
| Types in `SERVER_TOOL_RESULT_TYPES` | End the current message, add `tool_result` and immediately end the segment |
| Other | `throw input` with `messages.<i>.content.<j>.type: '<type>' assistant content blocks are not supported on this model` |

Two empty sides produce no segment, so an empty array or a message containing only `redacted_thinking` produces no turns.

`SERVER_TOOL_RESULT_TYPES` contains `web_search_tool_result`, `web_fetch_tool_result`, `code_execution_tool_result`, `bash_code_execution_tool_result`, `text_editor_code_execution_tool_result` and `tool_search_tool_result`. `isServerToolResult(block)` tests type membership.

A server result is `{type: "tool_result", call_id: tool_use_id, output: JSON(content), is_error?}`. Set the error flag when `content` is a non-array object whose `type` is a string ending in `_error`. In that case `is_error` is true.

## 4. Source round trip

The carrier is the `redacted_thinking` block's `data`. `createAnthropicMessagesSidecarBlock(data)` returns `{type: "redacted_thinking", data}`.

`anthropicMessagesTextGroup(part)` assigns a `text` block to channel `text` and field `text`, and a `thinking` block to channel `thinking` and field `thinking`. Other blocks do not participate.

### 4.1 Digest material

`messagesTurnDigestMaterialV1(turn)` maps each message through `messageTurnDigestMaterialV1` to form an array. It ignores the version argument. Versions v1, v2, v3 and v4 produce identical material byte for byte.

`messageTurnDigestMaterialV1(message)` first builds a list of material entries with `type` and then groups them using `replayMaterialsByType`.

1. For string content, use only `{type: "text", text: content, citations: []}`.
2. Otherwise process content in order. Map `tool_use` to `{type, id, name, input}`, passing `input` through `requireJSONObject`. Skip `text` and `thinking`. For every other block record only `{type}`, omitting the contents.
3. If any `text` blocks exist, append `{type: "text", text: concatenated text, citations: array of cited_text values from each text block's citations in order}`.
4. If any `thinking` blocks exist, append `{type: "thinking", thinking: concatenated thinking}`.

Text segmentation, `signature` and the relative order of different block types do not affect the digest. For example, a single text value `Hi` produces the JSON `[[["text",[{"type":"text","text":"Hi","citations":[]}]]]]`.

`computeAnthropicMessagesTurnDigest` is `createTurnDigestComputer(messagesTurnDigestMaterialV1)` and `verifyAnthropicMessagesTurnDigest` is the corresponding result of `createTurnDigestVerifier`.

Material objects have a fixed key order independent of wire order.

| type | Key order |
|---|---|
| `text` | `type`, `text`, `citations` |
| `thinking` | `type`, `thinking` |
| `tool_use` | `type`, `id`, `name`, `input`. Within `input`, preserve native key order and the original spelling of numbers |
| Other | `type` |

A missing `cited_text` becomes null in `citations`. Sort groups by type in ascending UTF-16 order, preserving occurrence order within each group. Each group is `[type, material[]]`. For example, a message containing `tool_use`, `thinking`, `text`, `redacted_thinking`, `thinking` and `text` in that order gives the following result.

```json
[[["redacted_thinking",[{"type":"redacted_thinking"}]],["text",[{"type":"text","text":"xy","citations":["c1"]}]],["thinking",[{"type":"thinking","thinking":"T1T2"}]],["tool_use",[{"type":"tool_use","id":"t","name":"f","input":{"a":1}}]]]]
```

No messages yield `[]`. A message with empty content contributes an `[]` entry, giving `[[]]`.

### 4.2 Other functions

- `findAnthropicMessagesSidecarOccurrences(turn)` lists, in message and block order, all blocks whose `data` is a possibly empty string and whose type is `redacted_thinking`. `withoutSidecar()` removes only that block, retaining an empty array if the message becomes empty. Other messages retain their identity.
- `collectAnthropicMessagesReplayContents(turn)` takes Text content directly for each message. Otherwise collect merged text in channel first-appearance order, then in block order collect each citation's `cited_text` and, where `input` is a JSON object, each `tool_use` block's `input`.
- `collectAnthropicMessagesTextPlacements(turn)` collects a `TextPlacementIndex` for messages with array content. Channels are independent per message.

## 5. IR to client stream

`writeAnthropicMessagesEvents(records, options)` yields a sequence of `eventFrame` values. `options` includes `roundTrip`, optional `id` (response ID override) and optional `parseToolArguments(text)`. The route never sets the last two.

Helpers and constants

| Symbol | Behavior |
|---|---|
| `unitKind(value)` | Return the object's `type` if it is one of `text`, `refusal`, `audio`, `image`, `reasoning`, `function_call` or `custom_tool_call`. Otherwise return absence |
| `isPartKind(kind)` | `text`, `refusal`, `audio`, `image` |
| `TRANSLATED_THINKING_SIGNATURE` | `AA==` |
| `outputTextKind(unit, record)` | Classify appends as `text` (text part `text`, refusal `refusal` or audio `transcript`), `thinking` (reasoning `summary` or `content`) or `input` (function call `arguments`). Other appends, such as audio `data`, have no classification |

### 5.1 State

| State | Description |
|---|---|
| `id`, `model` | Values used by `message_start`. Later model changes produce no output |
| `started` | |
| `finishReason` | Initially `end_turn` |
| Units and pending queue | Each unit has `path`, `kind`, `opened`, optional emitted text state and pending provenance spans keyed by append path |
| Block index | Assign consecutive indices from 0 in opening order, without reuse |
| `nextBlockIndex` | Highest index ever opened plus one |
| `pendingBlockStop` | One deferred `content_block_stop` |
| Native accumulator | `createAnthropicMessagesEventAccumulator()` receives every generated event except `error` immediately upon generation, before any deferred emission |

### 5.2 Main loop

Process each element of `consumeIRRecords` in this order.

1. On `error`, yield `{type: "error", error: anthropicMessagesErrorFromIR(error)}` and stop. This also applies before `start`.
2. On a string write to `model`, update `model`.
3. On `start`, if `state.model` is absent, throw `TypeError` with `Messages output requires an IR model before start`. Use `options.id` for the ID or `record.id` if the option is absent. If the result is missing or empty, use `generateAnthropicId("msg")`. Yield `message_start` as in section 5.6.
4. Before `start`, ignore the record. Items created before `start` and subsequent appends to them produce no output.
5. For a write to `choices` at a nonzero index, throw `Error` with `Messages cannot represent multiple choices`.
6. On `ping`, yield `{type: "ping"}`.
7. On `choice_end`, throw the same error for any choice other than 0. Record the finish reason using the table below. For validation only, run `parseJSONObjectUnlessTruncated(arguments, truncated if finish_reason is length else complete, parseToolArguments)` for each function call. This completes processing of the record.
8. Register new units, record provenance and open waiting units (5.3).
9. For an append whose unit is open, yield the corresponding delta.
10. On `part_end` or `item_end`, close the unit (5.4).
11. For a write to `usage` or any of its fields, yield an intermediate `message_delta` with all four `delta` fields null and the full current usage.
12. On `finish`, follow section 5.5.

| IR `finish_reason` | `stop_reason` |
|---|---|
| `length` | `max_tokens` |
| `tool_calls` | `tool_use` |
| `content_filter` | `refusal` |
| `stop` | `end_turn` |

In step 11, IR writes usage field by field, so one upstream usage update produces multiple `message_delta` events. The initial `initialize` also produces an all-zero event. Every intermediate state must pass `usageFromIR`. An invalid intermediate state raises `RangeError` even if the final state is valid, for example when total input decreases before cached input. Writing `service_tier` produces no event.

### 5.3 Opening a unit

On `initialize` for an item or part, register and enqueue a unit for `reasoning` and `function_call` items and all four part kinds. `custom_tool_call` raises `TypeError` with `Messages cannot represent custom tool calls`. A `message` item itself is not a unit.

For appends to unopened units, record the span from `provenanceSpanForAppend`. Always record appends to `arguments`, even after opening. For open text or thinking units, call `appendEmittedField` directly with the record's fragment ID.

Repeatedly check the queue head until the queue empties or the head must wait.

| Unit | Condition | Result |
|---|---|---|
| `text`, `refusal` | Always | `{type: "text", text: "", citations: []}` |
| `audio` | Has `transcript` | Same as above |
| `audio` | No `transcript` | Wait until closed, then discard |
| `image` | Always | Discard |
| `reasoning` | Has `summary` or `content` | `{type: "thinking", thinking: "", signature: ""}` |
| `reasoning` | Neither | Wait until closed, then discard |
| `function_call` | Empty `name` | Throw `TypeError` with `Completed tool calls require a name` |
| `function_call` | Unknown `call_id` and unit not yet closed | Wait |
| `function_call` | Otherwise | `{type: "tool_use", id, name, input: {}}`. If `call_id` is `IRAbsent` or still absent at closure, use `<message id>_<item index>` as the ID |

On opening, assign an index and generate `content_block_start` followed by at most one delta containing the text accumulated so far.

- Text-like units emit `text_delta` and replay provenance by span.
- Thinking concatenates all `summary` entries followed by all `content` entries into one `thinking_delta`. This order can differ from arrival order. Subsequent appends emit in arrival order.
- Function calls emit `input_json_delta` containing accumulated `arguments`. Suppress it when `parseToolArguments` is supplied.

Empty text produces no delta. Before each `content_block_start`, yield `pendingBlockStop` if pending.

A waiting queue head blocks output from all later units. Already open units can keep growing in parallel, so several blocks may be open simultaneously.

A blocked unit never opens on its own append record, so steps 8 and 9 cannot emit the same text twice.

### 5.4 Closing a unit

For an open unit, proceed as follows.

1. Handle a function call according to parser availability.
   - With `parseToolArguments`, parse the complete `arguments` and require a JSON object. Emit one `input_json_delta` containing compact JSON for the result. Ignore `status`.
   - Otherwise, skip parsing if the `item_end` record's `status` is `incomplete`. In all other cases call `parseJSONObject(arguments)` and propagate any error unchanged.
2. For reasoning, yield `signature_delta` with value `AA==`.
3. Generate `content_block_stop` and pass it to the accumulator.
4. For a function call, build emitted JSON state using compact JSON for the parsed result. If parsing was skipped, use the block's `input` from the accumulator (the partial parse). Replay provenance by span if the text matches `arguments` exactly. Otherwise register text without provenance.
5. If the index is less than `nextBlockIndex - 1`, yield the stop immediately. Otherwise save it as `pendingBlockStop` to emit before the next block opens or at the end.

Deferral lets the sidecar block close before the last block (5.5).

Finally remove the unit from the registry. **If the unit closes while blocked, only remove it from the registry.** It still opens from the queue later and emits its start and accumulated content, but never emits `signature_delta` or `content_block_stop`. A function call also lacks emitted state. The sidecar source digest uses `input: {}`, so the digest mismatches on replay. The `… closed while blocked` vector captures this baseline behavior.

### 5.5 finish

1. Get the accumulator's `result()`. The source turn is `{role: "assistant", content}`. Pass each `tool_use` block's `input` through `requireJSONObject`.
2. The emitted state is `{content: [...]}`. The array has the same length as content and uses block indices. Leaves are `{text}`, `{thinking}` or `{input}`.
3. Compute `computeAnthropicMessagesTurnDigest([turn])` and use `collectAnthropicMessagesTextPlacements([turn])` when calling `encodeSidecar(0, ...)`.
4. At index `nextBlockIndex`, yield `content_block_start` for the sidecar's `redacted_thinking` block, immediately followed by its `content_block_stop`.
5. Yield `pendingBlockStop` if pending.
6. Yield the final `message_delta`. Set `stop_reason` to the recorded value, `stop_sequence` and `container` to null, and `stop_details`, when `refusal_details` exists, to `{type: "refusal", category, explanation}` or otherwise null. Include full `usage`.
7. Yield `message_stop`.

Continue pulling records to detect extra records. Ignore the `finish` record's `status`. Even with no content, emit the sidecar at index 0.

Normal stream order

```
message_start
( message_delta(intermediate usage) | ping
| content_block_start(i) content_block_delta(i)* [signature_delta(i)] content_block_stop(i) )*   different i values may interleave
content_block_start(n, redacted_thinking) content_block_stop(n)
content_block_stop(n-1)
message_delta(final) message_stop
```

### 5.6 Event fields

`message_start.message` has keys in this order: `id`, `type: "message"`, `role: "assistant"`, `model`, `content: []`, `stop_reason: null`, `stop_sequence: null`, `stop_details: null`, `container: null`, `usage`.

`message_delta` is `{type, delta: {stop_reason, stop_sequence, stop_details, container}, usage}`. Block events use the key order `type`, `index`, then `content_block` or `delta`.

Every usage value is the complete object from `usageFromIR(state.usage or {})`. When `state.service_tier` is exactly `fast`, append `speed: "fast"`. For any other string, including `priority`, write `service_tier`.

Omit IR `annotations`, `logprobs`, images, audio data and the function call's `namespace`.

Internal checks such as `Missing pending Messages text`, `Missing Messages text content state`, `Missing Messages thinking content state` and `Messages cannot defer more than one content block stop` guard invariants and are unreachable.

## 6. Source usage and errors

### usageFromIR(usage)

Validate with `requireNonNegativeSafeJsonInteger(value, IR field name)` in this order: `input_tokens_inclusive`, `output_tokens_inclusive`, `cached_input_tokens`, `cache_creation_input_tokens` (default missing counts to 0), then `splitInclusiveInputTokens` and finally `reasoning_tokens`. Set the result on the nine fields of `createAnthropicMessagesUsage`.

| Wire field | Value |
|---|---|
| `input_tokens` | Total input minus cached and creation tokens |
| `output_tokens` | `output_tokens_inclusive` |
| `cache_read_input_tokens`, `cache_creation_input_tokens` | Null if the IR field is absent, otherwise its value, including 0 |
| `output_tokens_details` | Null if `reasoning_tokens` is absent, otherwise `{thinking_tokens}` |
| Remaining fields | null |

There is no check that reasoning tokens stay within output tokens.

### error.ts

`MESSAGES_ERROR_TYPES`: `invalid_request_error`, `authentication_error`, `permission_error`, `not_found_error`, `rate_limit_error`, `api_error`, `overloaded_error`.

`messagesError(error, contextExceeded)` returns `{type, message, provider_specific_fields?}`.

- If the context limit is exceeded, set `type` to `invalid_request_error` and `message` to `PROMPT_TOO_LONG_MESSAGE`.
- Otherwise keep `type` if listed above, defaulting to `api_error` for missing or unlisted types. Keep `message` unchanged.
- `provider_specific_fields` is `errorDetailsOf(error, represented fields)`. Represented fields include `message` and, when the output type matches the original, `type`. Thus any replaced original type, `code` and `param` go into the extension. A context overflow discards the original message.

For streams, `anthropicMessagesErrorFromIR(error)` checks `isContextExceededError` and calls the function above. `anthropicMessagesErrorEnvelope(error)` returns `{body: {type: "error", error}}` with an additional `status: 400` for context overflow.

## 7. Target entry point

On `anthropicMessagesTargetProtocol`, `name` is `anthropicMessages`, `unspillLazy` is `{nonCanonicalDataUrls: "all"}` and `readError` is `readAnthropicMessagesErrorBody`.

`anthropicMessagesTargetProtocol.write(request, turns, options)`:

1. Call `assignCallIds(turns, callsOf)` without a length limit. `callsOf(piece)` extracts each `tool_use` and `server_tool_use` block's `{callId: id, name}` from restored turns. Non-array content gives an empty list.
2. `allocateToolNames`.
3. `envelopeRootToolSchemas`.
4. `anthropicMessagesPayloadFromSegments(request, turns, {fallbackMaxOutputTokens})`.

The returned context is `{customToolNames, originalToolNames, envelopedFunctionToolNames}`, with the last field taken from `names` in step 3. `anthropicMessagesTargetProtocol.readEvents(frames, context, roundTripReader)` passes the context and reader to `readAnthropicMessagesEvents`.

`anthropicMessagesLazyRestoreSchema` is `{fields: {content: {text: true, items: {fields: {text: true, thinking: true}}}}}`.

The rest of `assistant-turn.ts` defines types. A native turn is `{role: "assistant", content: block[]}`. See section 8 of the round-trip specification for referenceable fields and state shapes. Here the only state key is `content`, with at most one leaf per block, so traversal follows block order.

## 8. IR to request

### 8.1 anthropicMessagesPayloadFromSegments(request, turns, options)

Process each segment from `segmentTurns(turns)`. Append restored turns unchanged to `messages`. Convert IR segments with `anthropicMessagesConversationFromIR(turns, leading)` and append system and messages separately. Assemble the payload in key order, starting with header fields, followed by `messages` and then `system` if nonempty. Finally run the three cache breakpoint functions in sequence. The message function considers only messages outside restored turns. Restored turns are never modified.

### 8.2 cache-breakpoints.ts

`ephemeralCacheControl()` returns a fresh `{type: "ephemeral"}`. Each function mutates in place, adding at most one breakpoint and replacing any existing `cache_control` at that position.

| Function | Position |
|---|---|
| `applyLastSystemCacheBreakpoint(system)` | Last block |
| `applyLastToolCacheBreakpoint(tools)` | Last tool whose `type` is absent, empty or `custom` |
| `applyLastMessageCacheBreakpoint(messages)` | Scan messages backwards. For Text content, including an empty string, replace content with `[{type: "text", text, cache_control}]` and stop. Otherwise scan backwards for the first `text`, `image`, `tool_use` or `tool_result` block. If none exists, continue to the preceding message |

`document` and `thinking` are ineligible. Missing or empty input has no effect.

### 8.3 anthropicMessagesHeaderFromIR(request, options)

Key order is the result of `anthropicMessagesSettingsFromIR` followed by `max_tokens` (retain its position if already in settings), `stream`, `tools` and `tool_choice`.

- For `max_tokens`, take the first non-null value among `max_output_tokens`, `max_visible_output_tokens`, `options.fallbackMaxOutputTokens` and `ANTHROPIC_MESSAGES_FALLBACK_MAX_TOKENS` (32768).
- `stream`: `requireStreaming(settings)`.
- For nonempty `tools`, apply `toolFromIR` to each tool.
- For `tool_choice`, run `toolChoiceForTools` then `toolChoiceFromIR`. With tools present, non-null `parallel_tool_calls` and a result other than `none`, append `disable_parallel_tool_use: !parallel`. Use `{type: "auto"}` as the base if there is no choice.

Errors surface in order of tool choice, streaming and tools.

`toolFromIR(tool)` returns `{type: "custom", name, description?, input_schema, strict?}`. For `input_schema`, functions use `parameters`, defaulting to `{type: "object", properties: {}}` if missing. Custom tools use `buildCustomToolInputSchema(format)`. `isObjectSchema(schema)` requires `schema.type` to be `"object"`. Otherwise `throw input` with `Anthropic Messages function tools require an object input schema.` Keep `strict` whenever present for functions only.

`toolChoiceForTools(choice, tools)` returns the choice unchanged for nonempty tools. With no tools, preserve the three strings, map mode `auto` on `allowed_tools` to `none` and omit everything else.

`toolChoiceFromIR(choice, tools)`:

| Choice | Result |
|---|---|
| `auto`, `none` | `{type}` |
| `required` | `{type: "any"}` |
| selector | `{type: "tool", name}` without checking declarations |
| `allowed_tools`, required, exactly one tool | `{type: "tool", name}` |
| `allowed_tools`, auto, zero tools | `{type: "none"}` |
| `allowed_tools` covering all declarations (compare by `type:name` and allow extra undeclared entries) | `{type: "any"}` for required, `{type: "auto"}` for auto |
| Other `allowed_tools` | `throw input` with `Anthropic Messages cannot express an allowed_tools <mode> subset of <n> tools.`, where n counts selectors including duplicates |

### 8.4 anthropicMessagesSettingsFromIR(settings)

| Wire field in output order | Rule |
|---|---|
| `max_tokens` | First non-null value among `max_output_tokens` and `max_visible_output_tokens` |
| `temperature`, `top_p` | If non-null |
| `top_k` | If present |
| `stop_sequences` | Copy `stop` if present |
| `thinking` | See below |
| `output_config` | When at least one of `effort` and `format` exists |
| `speed` or `service_tier` | For non-null `service_tier`, if `isFastServiceTier` is true use `speed: "fast"`, otherwise keep the original `service_tier` |

For `thinking`, use the first matching rule. If `reasoning_budget_dynamic` is true, use `{type: "adaptive"}`. If `reasoning_budget` exists, numeric zero (including raw `0.0`) gives `{type: "disabled"}` and any other value gives `{type: "enabled", budget_tokens: original value}`. If `reasoning_effort` is `none`, use `{type: "disabled"}`. Otherwise omit the field.

`output_config` contains, in order, `effort` (if present and different from `none`, retaining empty strings) and `format: {type: "json_schema", schema}` (when `output_format.type` is `json_schema` and `schema` exists).

Silently drop other settings such as `metadata`, `seed`, `choice_count` and the `json_object` format.

### 8.5 anthropicMessagesConversationFromIR(turns, leading)

Returns `{messages, system}`. Initialize `hoisting` to `leading`.

An assistant turn sets `hoisting` to false. Empty `assistantBlocks(items)` produces no message, but surrounding client turns still yield separate messages. For exactly one empty text block, content is `""`. Otherwise use the block array.

For a client turn, process items in order, collecting tool results and trailing segments.

| Item | Action |
|---|---|
| `instruction` or a `system` or `developer` message while hoisting | Add text blocks to top-level `system`. After `instruction`, set hoisting to false. Role messages leave it unchanged |
| Same items outside hoisting | Add a `{role: "system", content}` segment, using `""` for empty content |
| `tool_result` | Set hoisting to false and add `{type, tool_use_id, content: toolResultContent(output), is_error?}` to tool results. Emit `is_error` only when true |
| User message | Set hoisting to false. Merge blocks from `userContent` into the immediately preceding user segment if adjacent, otherwise create one |

Move all tool results to the front of this turn. Prepend them to the first segment if it is a user segment, otherwise insert a new user segment first. Each segment becomes a message. A user segment with exactly one text block uses its text as content. Other user segments use the block array.

Hoisting therefore spans consecutive client turns until an instruction, user message, tool result or assistant turn intervenes.

### 8.6 Content conversion

`systemContent(content)` emits `{type: "text", text}` for each part, preserving empty text.

`userContent(item)` handles text, image (`imageBlock`), file (`mediaDocumentBlock`) and document (`documentBlock`). An empty result becomes one empty text block. For user and tool audio, `throw input` with `Cannot translate an audio part to Anthropic Messages.` For `base64` or `url` with explicit `media_type`, use `Cannot translate an audio part of MIME type '<media_type>' to Anthropic Messages.` For unknown types, `throw input` with `Invalid '<type>' content part.` Drop `detail` and `filename`.

`toolResultContent(output)` keeps Text unchanged. Convert array entries using the same functions, returning `""` for an empty result.

`imageBlock(media)` is `{type: "image", source: imageSource(media)}`.

| `source_kind` | `imageSource` | `mediaDocumentBlock` field `source` |
|---|---|---|
| `url`, data URL | `{type: "base64", media_type, data}` | Same as left |
| `url`, other | For scheme `http` or `https`, use `{type: "url", url}`. Otherwise `throw input` with `Messages image input requires an http or https URL, got '<url>'.`, rendering lazy values as `<lazy-text>` | `{type: "url", url}` without scheme validation. Drop `media_type` |
| `file` | `{type: "file", file_id}` | Same as left |
| `data`, `base64` | `{type: "base64", media_type, data}` | Same as left |

`inlineMedia(media)` keeps `base64` unchanged. Parse `data` if it is a data URL, otherwise treat it as raw data with no media type. `requiredMediaType(media)` defaults to `application/octet-stream` when absent.

`documentBlock(document)` is `{type: "document", source}` followed by the present fields among `title`, `context`, `citations` and `cache_control` in order. For `source`, media follows the table above, text uses `{type: "text", media_type, data}` and content uses `{type: "content", content}`. Text parts emit `type`, `text`, `citations` and `cache_control` in order. Image parts emit `type`, `source`, `transformations` and `cache_control` in order. Emit only present fields.

`assistantBlocks(items)`:

| item | block |
|---|---|
| Message with empty content | One empty text block |
| Message | One text block per part, using refusal text for refusals |
| Reasoning | None if `summary` is absent. Otherwise use `{type: "thinking", thinking: concatenated summary, signature: ""}`. Ignore `content` |
| Function call | `{type: "tool_use", id: call_id, name, input}`. If `arguments` is missing, set `input` to `{}`. Otherwise use `parseArguments` |
| custom tool call | `{type: "tool_use", id, name, input: {input}}` |

`parseArguments(text)` parses with `parseJSONWithRawNumbers`, accepting non-object results. Any parse failure, including an empty string, gives `{raw_arguments: text}`.

## 9. Upstream stream to IR

`readAnthropicMessagesEvents(frames, options)` yields IR records. `options` includes optional `customToolNames`, `originalToolNames` and `envelopedFunctionToolNames`, plus `roundTrip`.

### 9.1 State and per-frame processing

State includes the builder, open blocks (index to block state), all block states, the native accumulator, `started`, `finishReason` (initially `stop`) and `inputCounts`.

For each frame, proceed as follows.

1. On `done`, throw `Error` with `Messages done arrived without message_stop`.
2. Pass events other than `error` to the accumulator first. It therefore raises most structural errors in indices and usage, such as `Anthropic content_block_start index must be a non-negative safe integer: -1`.
3. Process as in section 9.2.
4. Yield the records accumulated in the builder.
5. After processing `message_stop`, stop and close the input.

If step 2 or 3 throws, yield none of this frame's records. If input ends without `message_stop`, throw `Error` with `Messages stream ended without message_stop`. Ignore unknown event types.

### 9.2 Event handling

| Event | Action |
|---|---|
| `message_start` | Duplicate events raise `Error` with `Duplicate Messages message_start`. A non-string `message.id` raises `TypeError` with `Messages message_start requires an id`. A non-string `model` raises `TypeError` with `Messages message_start requires a model`. Empty strings are valid. Create choice 0, write `model`, call `assignUsage` and then `start(id)` |
| `content_block_start` | Before start, raise `Error` with `Messages content_block_start arrived before message_start`. Call `openBlock` |
| `content_block_delta` | No open block at this index raises `Error` with `Messages delta arrived before content_block_start`. Ignore all deltas for untranslated blocks. See 9.4 |
| `content_block_stop` | No open block raises `Error` with `Messages content_block_stop arrived before content_block_start`. See 9.5 |
| `message_delta` | Before start, raise `Error` with `Messages message_delta arrived before message_start`. Call `assignUsage`. If `stop_reason` is `compaction`, raise `TypeError` with `Cannot translate Messages compaction stop`. For `refusal`, write `refusal_details: {category, explanation}` from `stop_details`, using null for missing values. A non-null stop reason updates `finishReason` |
| `message_stop` | See 9.6 |
| `error` | Yield an `error` record with payload `anthropicMessagesErrorFromEvent(event)` and stop. This may be the first frame |
| `ping` | Emit a `ping` record, even before `message_start` |

| `stop_reason` | `finish_reason` |
|---|---|
| `max_tokens`, `model_context_window_exceeded` | `length` |
| `tool_use` | `tool_calls` |
| `refusal` | `content_filter` |
| Other, including `end_turn`, `stop_sequence`, `pause_turn` and unknown values | `stop` |

The last non-null value wins. Null leaves the existing value unchanged.

`assignUsage(usage)` calls `builder.usage(usageToIR(usage, inputCounts))`, creating a `usage` object even for an empty result. Then if `speed` is `fast`, write `service_tier: "fast"`. Otherwise write `service_tier` if it is a string.

### 9.3 openBlock

An already open block at the same index raises `Error` with `Duplicate Messages content_block_start at index <i>`. Reusing an index after closure creates a new item.

| block type | IR |
|---|---|
| `fallback` | Set `model` to `to.model` without creating an item |
| `text` | Message item containing one text part. If initial `citations` is absent, omit `annotations`. Preserve null and convert arrays to a list of convertible citations. Use nonempty initial `text` as the first append |
| `thinking` | `{type: "reasoning", summary: [""]}` followed by an append for nonempty initial text |
| `tool_use` | See below |
| `UNTRANSLATED_BLOCK_TYPES` | No item. Retain content only in the native turn |
| Other | `TypeError` with `Cannot translate Messages content block <type>` |

`UNTRANSLATED_BLOCK_TYPES`: `redacted_thinking`, `server_tool_use`, `web_search_tool_result`, `web_fetch_tool_result`, `code_execution_tool_result`, `bash_code_execution_tool_result`, `text_editor_code_execution_tool_result`, `tool_search_tool_result`, `container_upload`.

Classify `tool_use` by wire name. Membership in `customToolNames` gives custom, otherwise membership in `envelopedFunctionToolNames` gives enveloped, otherwise function. If `originalToolNames` has an entry, substitute its `name` and optional `namespace`. The item is `{type: "custom_tool_call", call_id: id, name, namespace?, input: ""}` or `{type: "function_call", call_id: id, name, namespace?, arguments: ""}`.

Each translated block gets its own item. Adjacent text blocks stay separate.

### 9.4 Delta

Empty text deltas produce no records and register no fragments.

| Delta | Action |
|---|---|
| `text_delta` | Append to the text part with a fragment |
| `thinking_delta` | Append to `summary[0]` with a fragment |
| `signature_delta` | No action. Retain in the native turn |
| `input_json_delta` | For custom and enveloped calls, accumulate in `wrappedInput` without emitting. For functions, append to `arguments` with a fragment |
| `citations_delta` | A non-text block raises `TypeError` with `Messages citation requires a text block`. Ignore an absent conversion result. If no list exists yet (initially absent or null), set `annotations` to `[citation]`. Otherwise write at the next index |
| Other | `TypeError` with `Cannot translate Messages delta <type>` |

The IR collector reports delta and block type mismatches without a separate check. For example, a text block receiving `thinking_delta` produces `Missing output IR path: ["choices",0,"items",0,"summary"]`.

`messagesCitationToIR(citation)`:

| Field | Value |
|---|---|
| `source_label` | For search types (`web_search_result_location` and `search_result_location`), use `title`. Otherwise use `document_title`. Emit if non-null |
| `source_page_range` | Only for `page_location` with both pages safe integers (raw accepted). Populate `{start_one_based, end_one_based_exclusive}` directly from `start_page_number` and `end_page_number` |
| `source_text` | `cited_text` if a nonempty string |
| Source | For `web_search_result_location` use `url`, for `search_result_location` use `source`, otherwise use non-null `file_id` |

Key order is `type: "source_citation"`, `source_label`, `source_page_range`, `source_kind`, `source`, `source_text`. For `source_kind`, map `web_search_result_location` to `url` and always emit the citation. Map `search_result_location` to `search_result` and other types to `document`. For the latter two kinds, include the source if present. If only `source_text` exists, include just the text. If neither exists, return absence. Never generate `output_text_range`.

### 9.5 content_block_stop

Remove the block from the open set. Stop here for blocks without an item.

For a function that never received a nonempty `input_json_delta`, append `JSON(native block input)` without a fragment ID. Native `input` must be an object or the operation raises `TypeError` with `Expected a JSON object`.

For enveloped calls use `wrappedInput`, falling back to `JSON(native input)` when empty. Run `unwrapToolArguments` and append its `json`. Only when `objectArgument` is true, register a fragment with field state `{input: {arguments: state}}`.

For custom calls use `wrappedInput` as the wrapped value. If empty, use an empty string when native `input` has no keys, otherwise its JSON. Obtain the input from `unwrapCustomToolInput(wrapped)` and skip empty appends. On strict equality with native `input.input`, register a fragment with field state `{input: {input: state}}`. Otherwise (format mismatch or truncation), append without a fragment.

Then call `item.end()` without `status`, even when `max_tokens` truncated the tool input. With Messages upstream, only the `choice_end` reason `length` can express truncation. A source writer requiring argument parsing at `item_end` will therefore fail on truncated arguments.

Emit function `arguments` verbatim from upstream without rejecting invalid JSON here. However, the accumulator parses partial input at stop. Completely unparseable text such as whitespace alone raises `SyntaxError` with `Unexpected end of JSON input` in step 2.

### 9.6 message_stop

Before start, raise `Error` with `Messages message_stop arrived before message_start`. If any blocks remain open, raise `Error` with `Messages message_stop arrived with open content blocks`.

1. The native turn is `{role: "assistant", content}` with content from the accumulator's `result()` compacted in ascending index order. Each `tool_use` block's `input` must be an object. Include only `role` and `content`.
2. Field state is `{content: [...]}`. Sort all block states by ascending index and align with content, leaving holes for missing field states. For reused indices, take the last block.
3. `onAssistantTurn(0, turn, state)`.
4. Call `choice_end(finishReason)` and then `finish(incomplete for length, otherwise completed)`.

### 9.7 Field state and targetTurn key order

These rules determine the order and bytes of `referencedContentHashes` in the sidecar. Each state object produced by `readAnthropicMessagesEvents` has just one key.

| Object | Key |
|---|---|
| Root | `content`, an array in ascending block index order with holes at unregistered positions |
| `text` block | `text` |
| `thinking` block | `thinking` |
| `tool_use`, function | `input` with a JSON leaf |
| `tool_use`, enveloped | `input` with value `{arguments: json leaf}` |
| `tool_use`, custom | `input` with value `{input: text leaf}` |

Traversal follows final content order independently of block arrival order and fragment IDs. Text and thinking blocks that received no text, functions with arguments supplied by initial `input` and untranslated blocks have no state. Their values are always written literally.

In `targetTurn`, root keys are `role` and `content`. A `text` block uses `type`, `text`, `citations` and then any unknown fields. Other blocks preserve key order from `content_block_start`, replacing `input` in place. References replace values without changing positions.

The emitted state in 5.5 (root `content` and leaves `text`, `thinking` and `input`) serves only to locate positions by `emittedFieldId`. Its key order and ID allocation do not affect the sidecar.

In route and `composeTranslation` files, the `state order …` and `state nested …` vectors record the full sidecar. Reordering changes the hash table or indices. `sidecar version N restores` verifies restoration across all four versions.

## 10. Target usage and errors

### usageToIR(usage, counts)

`counts` has shape `{input?, cacheRead?, cacheWrite?}` and is shared within a stream because the three mutually exclusive Messages counts may arrive in different events and IR needs their sum. Null or missing `usage` returns an empty object. Validate every count with `requireNonNegativeSafeJsonInteger`.

1. Update counts from non-null `input_tokens` and `cache_read_input_tokens`, using wire field names as labels.
2. If `cache_creation_input_tokens` or `cache_creation` is non-null, pass the non-null values to `splitAnthropicMessagesCacheCreationTokens` to compute the sum and update `cacheWrite`.
3. If any of those counts occur in this update and `counts.input` is known, set `input_tokens_inclusive` to the sum of all three and check it with `splitInclusiveInputTokens`.
4. Then write `output_tokens_inclusive`, `cached_input_tokens`, `cache_creation_input_tokens` and `reasoning_tokens` (from `output_tokens_details.thinking_tokens`) in order, only for non-null values in this update. Use IR field names as labels.

Result keys follow write order. Cache counts arriving before `counts.input` is known still appear without a total. Updates already made to counts survive failure.

### error.ts

`messagesTransportFields(envelope)` checks whether `envelope.type` is `error`. If so, return `["type"]`. Otherwise return an empty list.

`readAnthropicMessagesErrorBody(body)` returns absence for anything other than a JSON object. After `unwrapErrorEnvelope(body, transport fields)`, call `extractStandardIRError(source, details, {requireMessage: true})`. A missing message yields absence.

`anthropicMessagesErrorFromEvent(event)` unwraps the same way (treat non-objects as `{}`) and calls `irErrorFromStandardWire`. It always returns a result, using an empty string for a missing message.

Outer fields such as `request_id` go into `provider_specific_fields`.

## 11. Platform behavior

| Behavior | Used for |
|---|---|
| `JSON.stringify` compact output, key order and original number spelling | Tool arguments, search results and digests |
| UTF-16 length | Provenance ranges |
| `JSON.parse` error text | `parseJSONObject`, see `libs-json.md` |
| Object identity | Excluding restored messages and building `TextPlacementIndex` |
| Key order on spread | Payload and usage retain the positions of existing keys |

Inputs violating declared types produce the following V8 errors. They propagate as ordinary errors outside the input-error mechanism.

| Input | `TypeError` text |
|---|---|
| Missing `messages` | `messages is not iterable` |
| Message with null `content` | `Cannot read properties of null (reading 'entries')` |
| `system: null` | `Cannot read properties of null (reading 'map')` |
| `metadata: null` | `Cannot convert undefined or null to object` |
| `tool_choice: null` | `Cannot use 'in' operator to search for 'disable_parallel_tool_use' in null` |
