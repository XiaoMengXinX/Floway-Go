# libs/protocols/src/anthropic-messages behavior specification

The Go package is `internal/protocols/anthropicmessages`. See `libs-protocols-anthropic-messages-types.md` for wire type declarations and the SSE grammar, `StreamResult`, `ProtocolStreamError`, frame types, `captureExtras`, and vector extension format in `libs-protocols-common.md`.

Additional vector field for this package: `generateAnthropicId` uses `random` for the 12 bytes returned by the random source.

## Dependencies

| Source | Symbols |
|---|---|
| `common` | `decodeTargetStreamFrames`, `streamOk`, `captureExtras`, `sseFrame` and types `ProtocolFrame`, `BufferedHttpBody`, `DecodedProtocolError`, `OpenWire` |
| `libs/json/shared` | `isJsonObject`, `parsePartialJSONWithRawNumbers`, `requireNonNegativeSafeJsonInteger`, `cloneJsonValue`, `encodeHex` and types `MaybeRaw`, `TextValue` |

`requireNonNegativeSafeJsonInteger(value, label)` accepts a Number or raw number and returns a regular Number. On failure it throws `RangeError` with message `<label> must be a non-negative safe integer: <description>`. Describe raw numbers using their original text and other objects as `[object Object]` or `[object Array]`. For remaining values use JavaScript `String()`, for example `null`, `undefined`, `true`, `1.5`. Strings are rejected and described by their contents without quotes. This is called “token count validation” below.

`cloneJsonValue` deep-copies objects and Arrays, preserving raw numbers. `parsePartialJSONWithRawNumbers` parses potentially truncated JSON as specified in `libs/json/shared`.

## Small functions and constants

| File | Symbol | Behavior |
|---|---|---|
| beta-header.ts | `parseAnthropicBetaHeader(raw)` | Return an empty list for null, `undefined`, or an empty string. Otherwise split on `,`, apply JavaScript `trim()` to each segment, and drop empty segments. Preserve order, duplicates, and case. See the common specification for the `trim()` character set |
| constants.ts | `ANTHROPIC_MESSAGES_FALLBACK_MAX_TOKENS` | `32768`. The gateway supplies this `max_tokens` when the payload omits it and the model specifies no output limit. Client values remain unchanged |
| constants.ts | `ANTHROPIC_MESSAGES_WEB_SEARCH_ERROR_CODES` | In order: `too_many_requests`, `invalid_tool_input`, `max_uses_exceeded`, `query_too_long`, `request_too_large`, `unavailable` |
| context-window-error.ts | `PROMPT_TOO_LONG_MESSAGE` | `prompt is too long: your prompt is too long. Please reduce the number of messages or use a model with a larger context window.` |
| context-window-error.ts | `buildPromptTooLongBody()` | UTF-8 bytes of compact JSON with keys ordered `type: "error"`, `error: {type: "invalid_request_error", message: PROMPT_TOO_LONG_MESSAGE}`. Allocate anew each time |
| id.ts | `generateAnthropicId(prefix)` | The prefix is `msg` or `req`. Return `<prefix>_` followed by 12 cryptographically random bytes encoded as 24 lowercase hex digits |
| to-sse.ts | `anthropicMessagesProtocolFrameToSSEFrame(frame)` | `done` returns null. An event returns `sseFrame(compact JSON, event.type)`. If `type` is missing, the result omits `event`. `type` may have any type. See `libs-protocols-misc.md` section 2 |

The opening words of `PROMPT_TOO_LONG_MESSAGE`, `prompt is too long`, must remain unchanged. Claude Code performs a case-insensitive substring match on `error.message` and triggers auto-compaction on a match without checking `error.type` or HTTP status.

## error.ts

| Type | Fields |
|---|---|
| `AnthropicErrorDetail` | `type: string`, `message: string`, open to other fields |
| `AnthropicErrorDetailEx` | Adds `provider_specific_fields?: object` for Floway diagnostics |
| `AnthropicErrorBody`, `AnthropicErrorBodyEx` | `type: "error"`, `error` containing the corresponding detail, `request_id?: string`, open to other fields |

- `isAnthropicErrorBody(value)`: A JSON object whose `type` is exactly `error`, whose `error` is a JSON object, and whose `error.type` and `error.message` are strings (possibly empty).
- `decodeAnthropicError(body)`: If `kind` is `json` and the value satisfies the preceding rule, return `{error: body.value}` with object identity preserved. Otherwise return null.

## stream.ts

`DecodeAnthropicMessagesStreamOptions` includes optional `signal` and `onSseFrame`.

`decodeAnthropicMessagesStream(frames, options?)` decodes with `decodeTargetStreamFrames` using `protocol: "Anthropic Messages"` and `malformedJsonEventName: "message"`, passing the signal and `onSseFrame`. It skips raw frames.

| Decoding result | Behavior |
|---|---|
| Failure | Yield it and terminate |
| `done` | Terminate without yielding |
| `sse-json` | Yield `{ok: true, value: data}`. Terminate if `data.type` is `message_stop` or `error` |

Only the JSON `type` determines termination. The SSE event name is used only in parse error messages. Event shapes are unchecked and unknown types are yielded as usual. The caller decides how to handle EOF without `message_stop`. Early termination closes the source and stops reading.

## to-result.ts

`ANTHROPIC_MESSAGES_MISSING_TERMINAL_MESSAGE`: `Anthropic Messages stream ended without a message_stop event.`

`collectAnthropicMessagesProtocolEventsToResult(frames)` passes frames through `anthropicMessagesEventsUntilTerminal` (local) to `reassembleAnthropicMessagesEvents`:

1. Skip `done` frames and keep reading.
2. Pass each event to the reassembler before checking its type. Stop reading and close the source after `message_stop` or `error`.
3. If the source ends without either event, throw `Error` with the constant above as its message, even if the content is complete.

An `error` event throws inside the reassembler. If only `message_stop` arrives without `message_start`, the error is `Messages stream ended without message_start`. Reassembly failure also closes the source. Source exceptions propagate unchanged.

## usage.ts

### Types

`AnthropicMessagesUsage` represents full wire usage. Required fields must be present but may be null. The last three are optional.

| Field | Type |
|---|---|
| `input_tokens`, `output_tokens` | num |
| `cache_creation` | `{ephemeral_1h_input_tokens: num, ephemeral_5m_input_tokens: num}` or null |
| `cache_creation_input_tokens`, `cache_read_input_tokens` | num or null |
| `inference_geo` | string or null |
| `output_tokens_details` | `{thinking_tokens: num}` or null |
| `server_tool_use` | `{web_fetch_requests: num, web_search_requests: num}` or null |
| `service_tier` | `standard`, `priority`, `batch`, another string, or null |
| `iterations?` | `AnthropicMessagesUsageIteration[]` or null |
| `fallback_credit?` | `{status}` or null |
| `speed?` | `standard`, `fast`, another string, or null |

num means Number or raw number.

| Type | Relationship to the table above |
|---|---|
| `AnthropicMessagesUsageDelta` | Only fields from `usageDeltaKeys`. `input_tokens` may be null |
| `AnthropicMessagesUsageDeltaEx` | Delta plus optional `cache_creation` (both TTL fields may be absent or the entire value may be null), `service_tier`, `speed`, `inference_geo`. Sources include upstreams sending full usage and metadata Floway emits at the end of a stream |
| `AnthropicMessagesCacheCreationUsage` | `cache_creation_input_tokens?: num`, `cache_creation?` (both TTL fields may be absent) |
| `AnthropicMessagesUsageSnapshot` | Internal billing representation with regular Numbers throughout. `output_tokens` is required. Optional fields: `input_tokens`, `cache_read_input_tokens`, `cache_creation_input_tokens`, `cache_creation`, `output_tokens_details`, `service_tier`, `speed`, `iterations` |

Snapshots represent absent values by omitting keys. The sole null exception is `iterations: null`, indicating that the upstream explicitly reported no iterations.

### Functions

| Symbol | Behavior |
|---|---|
| `cloneAnthropicMessagesUsageIterations(iterations)` | Return null for null, otherwise a deep copy |
| `createAnthropicMessagesUsage(input, output)` | Nine required fields in key order `input_tokens`, `output_tokens`, `cache_creation`, `cache_creation_input_tokens`, `cache_read_input_tokens`, `inference_geo`, `output_tokens_details`, `server_tool_use`, `service_tier`. The last seven are null. No validation |
| `usageDeltaKeys` | In order: `input_tokens`, `output_tokens`, `cache_read_input_tokens`, `cache_creation_input_tokens`, `output_tokens_details`, `server_tool_use`, `iterations`, `fallback_credit` |
| `toAnthropicMessagesUsageDelta(usage)` | Key order: `input_tokens`, `output_tokens`, `cache_creation_input_tokens`, `cache_read_input_tokens`, `output_tokens_details`, `server_tool_use`, followed by `iterations` and `fallback_credit` when present. Preserve nulls, omit missing keys, copy values by reference, and discard other fields |
| `toAnthropicMessagesUsageDeltaEx(usage)` | Append non-null `cache_creation`, `service_tier`, `speed`, `inference_geo` in order to the previous row's result |
| `present(value)`, local | Neither null nor `undefined` |
| `optionalWireTokenCount(name, value)`, local | Return `undefined` for null or missing values. Otherwise apply token count validation with name as the label |
| `toSnapshotCacheCreation(c)`, local | Validate 5m then 1h. Keep only present, non-null keys in 5m, 1h order. May return an empty object |
| `toSnapshotOutputDetails(d)`, local | If `thinking_tokens` is null or missing, return `undefined`. Otherwise return an object containing only that field |
| `optionalNonNegativeInteger(name, value)`, local | Only `undefined` returns `undefined`. Null fails validation |

### anthropicMessagesUsageSnapshot(usage?)

`undefined` returns `{output_tokens: 0}`. Otherwise validate and convert, using each field name as its label. Validation order: `output_tokens` (required, missing or null also fails), `input_tokens`, `cache_read_input_tokens`, `cache_creation_input_tokens`, `thinking_tokens`, `ephemeral_5m_input_tokens`, `ephemeral_1h_input_tokens`.

Output key order: `output_tokens`, `input_tokens`, `cache_read_input_tokens`, `cache_creation_input_tokens`, `cache_creation`, `output_tokens_details`, `service_tier`, `speed`, `iterations`. Omit null or missing fields. Keep `cache_creation: {}` as an empty object and preserve empty strings for `service_tier` and `speed`. Keep `iterations` unless it is `undefined` and deep-copy it when non-null. Do not check consistency between `cache_creation` and `cache_creation_input_tokens`.

### mergeAnthropicMessagesUsageSnapshot(current, delta)

Return a new object without modifying the input. Counts are cumulative, so new values replace previous values directly and may decrease.

| Delta field | Missing | null | Present and non-null |
|---|---|---|---|
| `output_tokens` | `RangeError` | `RangeError` | Replace |
| Other counts, `output_tokens_details`, `service_tier`, `speed` | Keep | Keep | Replace |
| `cache_creation` | Keep unless null in `current`, in which case delete | Delete | Replace entirely after `toSnapshotCacheCreation` |
| `iterations` | Keep | Keep | Replace with a deep copy, even for an empty Array |

Validate the 5m and 1h fields of `cache_creation` first, then `output_tokens`, `input_tokens`, `cache_read_input_tokens`, `cache_creation_input_tokens`, `thinking_tokens`. Existing keys retain their positions except that `cache_creation` always moves after the remaining fields of current. Append new keys in order `cache_creation`, `service_tier`, `speed`, `output_tokens`, `input_tokens`, `cache_read_input_tokens`, `cache_creation_input_tokens`, `output_tokens_details`, `iterations`.

### splitAnthropicMessagesCacheCreationTokens(usage)

Split cache creation into `{cacheWrite, cacheWrite1h}`, where `cacheWrite` is the 5m tier. Validate `cache_creation_input_tokens` (flat), 5m, then 1h using field names as labels.

| flat | 5m | 1h | `cacheWrite` | `cacheWrite1h` | Error condition |
|---|---|---|---|---|---|
| Absent | Any | Any | 5m or 0 if missing | 1h or 0 if missing | None |
| Present | Present | Present | 5m | 1h | Sum differs from flat: A |
| Present | Present | Absent | 5m | flat minus 5m | 5m exceeds flat: B |
| Present | Absent | Present | flat minus 1h | 1h | 1h exceeds flat: B |
| Present | Absent | Absent | flat | 0 | None |

- A: `RangeError`, `cache creation TTL counts must sum to cache_creation_input_tokens`
- B: `RangeError`, `cache creation TTL counts exceed cache_creation_input_tokens`

A null or missing `cache_creation` is equivalent to both TTL fields being absent. Count fields reject null. Callers must remove nulls first.

## reassemble.ts

### Predicates and constants

- `isAnthropicMessagesErrorEvent(value)`: Same conditions as `isAnthropicErrorBody`.
- `KNOWN_MESSAGE_KEYS` (local): `id`, `type`, `role`, `content`, `model`, `stop_reason`, `stop_details`, `stop_sequence`, `usage`. `container` and `diagnostics` are excluded and treated as extras.
- `KNOWN_BLOCK_KEYS_BY_TYPE` (local):

| block type | known keys |
|---|---|
| `text` | `type`, `text`, `citations` |
| `tool_use`, `server_tool_use` | `type`, `id`, `name`, `input` |
| `thinking` | `type`, `thinking`, `signature` |
| `redacted_thinking` | `type`, `data` |
| `compaction` | `type`, `content`, `encrypted_content` |
| `web_search_tool_result` | `type`, `tool_use_id`, `content` |
| `fallback` | `type`, `from`, `to`, `trigger` |

- `FALLBACK_BLOCK_KNOWN` (local): Only `type`, used for other block types.

### createAnthropicMessagesEventAccumulator()

Returns `AnthropicMessagesEventAccumulator` containing `accept(event)`, `contentBlock(index)`, `result()`. Initially `id` and `model` are empty strings, usage is unset, all three stop fields are null, and there are no blocks or extras.

`accept` dispatches on `event.type`, ignoring unknown or missing types and `ping`:

| Event | Action |
|---|---|
| `message_start` | Take `id`, `model`, `stop_details` from message. Set usage to a shallow copy of message.usage or an empty object if absent. Use `captureExtras` to accumulate message fields outside `KNOWN_MESSAGE_KEYS`. Ignore the message's `content`, `stop_reason`, `stop_sequence` |
| `content_block_start` | Validate index with label `Anthropic content_block_start index`. Create a block at that index, replacing any existing block |
| `content_block_delta` | Validate index with label `Anthropic content_block_delta index`. Apply the delta to that block if it exists, otherwise ignore it |
| `content_block_stop` | Validate index with label `Anthropic content_block_stop index`. Run `finalizeToolUseInput` on that block |
| `message_delta` | See “message_delta” |
| `message_stop` | Run `finalizeToolUseInput` on each block in ascending index order |
| `error` | Throw `Error` with the full event as cause. If `isAnthropicMessagesErrorEvent` holds, the message is `<error.type>: <error.message>`, otherwise `Upstream SSE error: <compact event JSON>` |

A repeated `message_start` replaces id, model, stop_details, and usage, preserves blocks and `stop_reason`, `stop_sequence`, and continues accumulating extras. A missing index has no default of 0.

A failed `accept` leaves changes in place and the accumulator remains usable for subsequent calls.

### Block processing

`createBlockAccumulator` (local): Use `captureExtras` to collect fields outside the known keys as extras, storing them only when nonempty. Then initialize state:

- `text`: Take only `type`, `text`, `citations`. `normalizeAnthropicMessagesTextCitations` (local) converts null or missing citations to an empty list and otherwise copies the list.
- `tool_use`, `server_tool_use`: Keep all fields plus internal accumulated and parsed input text, both initially empty.
- Other types: Shallow-copy all fields.

`applyBlockDelta` (local): Ignore type mismatches and unknown deltas.

| Delta | Applicable block | Action |
|---|---|---|
| `text_delta` | `text` | Append `text`, treating null or missing as an empty string |
| `citations_delta` | `text` | Append `citation` |
| `input_json_delta` | `tool_use`, `server_tool_use` | Append `partial_json` to the input text, treating null or missing as an empty string |
| `thinking_delta` | `thinking` | Append `thinking`, treating null or missing as an empty string. Discard `estimated_tokens` |
| `signature_delta` | `thinking` | Replace `signature`. If absent, mark the field missing but retain its key position for later writes |
| `compaction_delta` | `compaction` | Replace `content` directly, including null. If absent, mark it missing while retaining its key position. Replace `encrypted_content` when present, including null, otherwise keep it |

`mcp_tool_use` rejects `input_json_delta` and retains the initial `input` in the output.

If the starting block lacks `text` or `thinking`, JavaScript concatenation produces text beginning with `undefined`. Null values produce the prefix `null`, for example `undefineda`. Vectors cover this behavior.

If `text_delta.text`, `thinking_delta.thinking`, `input_json_delta.partial_json`, or the initial `text` or `thinking` receiving an append is a raw number, `accept` throws `TypeError` with message `Cannot convert object to primitive value` and leaves the block unchanged. `signature` is assigned directly, preserving raw number text.

`finalizeToolUseInput` (local) handles only the two tool block types. It does nothing if accumulated and parsed text match, so blocks that never received a nonempty delta keep their initial `input`. Otherwise parse with `parsePartialJSONWithRawNumbers`. On success set `input` and record the parsed text. On failure the error propagates from `accept`, leaving `input` and the parsed text unchanged, so another stop fails again. Parsing is independent of `stop_reason`. Truncated JSON retains completed fields. Whitespace-only text fails with `Unexpected end of JSON input`.

`finalizeContentBlock` (local) returns a new object:

- `text`: `type`, `text`, `citations`, setting `citations` to null for an empty list, then overlay extras.
- Tool blocks: Shallow-copy without internal fields, then overlay extras.
- Other blocks: Shallow-copy, then overlay extras.

Non-`text` blocks preserve original key order and unknown fields with null values. `text` blocks use fixed key order, append unknown fields, and discard unknown fields with null values.

### message_delta

Execute in this order:

1. If `delta.stop_reason` is present and non-null, replace it.
2. If `delta` contains the key `stop_details`, replace it even when null.
3. If `delta` contains the key `stop_sequence`, do the same.
4. Capture extension members from `delta`, then from the outer event, using the same accumulation rules as `message_start`. Exclude the standard message keys in both places and exclude `delta` itself from the outer event.
5. If `message_start` has yet to arrive, throw `Error` with message `Messages message_delta arrived before message_start`. The preceding updates remain in effect.
6. `applyAnthropicMessagesUsageDelta` (local): In `usageDeltaKeys` order, write non-null values from `usage` into accumulated usage. Replace entire objects and deep-copy `iterations`. Skip null or missing usage.
7. If `usage.cache_creation` is present, set it to null when null. Otherwise call `splitAnthropicMessagesCacheCreationTokens` with the delta's `cache_creation` and the non-null `cache_creation_input_tokens` from accumulated usage. Store the result as `{ephemeral_5m_input_tokens, ephemeral_1h_input_tokens}`. On failure step 6 remains in effect and step 8 is skipped.
8. Replace `usage.service_tier`, `speed`, `inference_geo` in order when non-null.

Extension capture preserves fields such as `container`, `context_management`, and `input_transformations` without changing typed stop fields or usage.

Counts pass through unchanged, including raw numbers. Only values involved in step 7 undergo validation. Ignore usage fields outside `usageDeltaKeys`.

### contentBlock and result

`contentBlock(index)` returns the block's `finalizeContentBlock` result or `undefined` if absent. It requires no prior `message_start` and never triggers input parsing, so reads before block stop return the initial `input`.

`result()` without `message_start` throws `Error` with message `Messages stream ended without message_start`. It does not require `message_stop`. Otherwise it returns an object with keys in this order:

`id`, `type: "message"`, `role: "assistant"`, `content`, `model`, `stop_reason`, `stop_details`, `container: null`, `diagnostics: null`, `stop_sequence`, `usage`, then overlay message extras. Extras overwrite `container` and `diagnostics` in place. Append remaining extras at the end.

`content` follows ascending index order with gaps removed. Each call returns fresh outer and block objects, but `usage` is a live reference to accumulated usage and changes with subsequent `message_delta` calls. A text block's nonempty `citations` also references the internal list. Callers must copy these values for snapshots.

The reference implementation stores blocks in a JavaScript Array. Blocks with index at least 4294967295 are accessible through `contentBlock` but absent from `result()` and skipped by `message_stop`. Go should use a sparse structure sorted by index and must avoid allocating memory based on the maximum index.

### reassembleAnthropicMessagesEvents(events)

Call `accept` for each event and return `result()` when the source ends. `message_stop` is optional and processing continues after it. Close the source on `accept` failure. Source exceptions propagate unchanged.

## Invalid shapes

The following inputs violate the declared types and cause the reference implementation to fail with `TypeError`:

| Input | Message |
|---|---|
| Null event | `Cannot read properties of null (reading 'type')` |
| `message_start` missing `message` | `Cannot read properties of undefined (reading 'id')` |
| `content_block_start` missing `content_block` | `Cannot read properties of undefined (reading 'type')`. For null, `undefined` becomes `null` |
| `content_block_delta` missing `delta` with an existing block | `Cannot read properties of undefined (reading 'type')`. Ignore if the block is absent |
| `message_delta` missing `delta` | `Cannot read properties of undefined (reading 'stop_reason')`. For null, `undefined` becomes `null` |
| Block type matching a JavaScript `Object.prototype` member name such as `constructor`, `toString`, `__proto__` | `knownKeys.has is not a function` |

The last case arises from using a plain object as a lookup table. The 12 member names are `constructor`, `__defineGetter__`, `__defineSetter__`, `hasOwnProperty`, `__lookupGetter__`, `__lookupSetter__`, `isPrototypeOf`, `propertyIsEnumerable`, `toString`, `valueOf`, `__proto__`, `toLocaleString`.
