# libs/translate: OpenAI Chat Completions

Covers `libs/translate/src/protocols/openai-chat-completions/`. See `libs-translate-core.md` for the IR, composition, shared helpers and routes, `libs-translate-round-trip.md` for sidecars, `libs-protocols-openai-chat-completions.md` for wire types and the event accumulator, and `libs-json.md` for the JSON value model. This document uses their symbols without redefining them.

Contents: [1. Vector format](#1-vector-format), [2. as-source: Request to IR](#2-as-source-request-to-ir), [3. as-source: Round-trip](#3-as-source-round-trip), [4. as-source: IR to events](#4-as-source-ir-to-events), [5. as-target: IR to request](#5-as-target-ir-to-request), [6. as-target: Events to IR](#6-as-target-events-to-ir), [7. Errors and usage](#7-errors-and-usage), [8. Platform behavior](#8-platform-behavior)

General conventions:

- By default, emit optional fields only when present in the source. Where a table specifies “non-null”, treat null as absent too.
- Output object keys follow the listed field order.
- Readers and writers are lazy async generators. They read upstream only on demand and close the upstream iterator on exceptions or early returns.
- A warning calls `console.warn(message, object)` or writes a log entry in Go. It does not affect output.

## 1. Vector format

This section also applies to `libs-translate-openai-responses.md`. The directories are `internal/translate/protocols/openaichatcompletions/testdata/vectors/` and `internal/translate/protocols/openairesponses/testdata/vectors/`.

Additional markers beyond those in `docs/spec/README.md`:

| Marker | Meaning |
|---|---|
| `{"$absent": true}` | `IRAbsent` |
| `{"$lazyText": [chunk]}` | `LazyText`. A blob's `fileKey` is `text:<content>` or `base64:<base64>`. The test store returns the corresponding bytes |
| `{"$tagged": [tag, value]}` | `SidecarTaggedValue` |
| `{"$hole": true}` | Hole in a sparse array |
| `{"$read": {kind, valid, text, textFragmentIds}}` | `ReadFieldState` |
| `{"$emitted": {kind, emittedFieldId, text}}` | `EmittedFieldState` |

Record objects directly as JSON objects. Key order matters and comparisons respect it. Omit properties whose value is `undefined`. `warnings` records warning arguments for inspection only.

**Deterministic randomness.** Reset counters at the start of each scenario. Counting from zero, call n to `randomUUID` returns `<n in 8 hex digits>-0000-4000-8000-000000000000`. Random byte request n returns zero-filled bytes ending in the big-endian integer n. The clock stays at 1700000000123 milliseconds. Call n to the test codec's `encode` returns `sidecar-<n>`. `decode` looks up that string and returns `undefined` for unknown strings.

Ordinary functions use the README format. Scenario files:

| File | Description |
|---|---|
| `readOpenAI…Request` | `result` is `{request, turns}`. Each slot gives its `kind`. Assistant slots also give `assistantTurn` and `callIds`. `turns` holds the result of `toIRInputTurns()` or `error` if it throws |
| `readOpenAI…Events` | `args` is `[{"$stream": frames}, options]`. `result.$stream` contains records and `$error` is the terminal error. `pulledAt[i]` counts frames read by the time record i is yielded, and `pulled` is the total. `assistantTurns` records calls to `onAssistantTurn`. `fragments` contains the builder's final fragments |
| `writeOpenAI…Events` | `args` is `[{"$stream": records}, options]`. `options.fragments` contains preregistered fragments. `encodeSidecar` records each call's arguments. `placements` holds the result of `collectEmittedFieldPlacements` and `fragmentPlacements` captures the builder state at that point |
| `verifyOpenAI…TurnDigest` | `args` is `[turn, version]`. `material` is the JSON text fed into the hash, `digest` is its hash and `verified` is the verification result using that digest |
| `find…SidecarOccurrences` | Each entry's `withoutSidecar` has already been evaluated |
| `collect…TextPlacements` | Each map entry is recorded as `{part, fields}` |
| `route…` | `args` is `[payload, options]`. `result` is the trip's target or an input error. Optional fields include `blobReads` (blob keys in read order), `errors` (results of successive calls to `trip.error`, with `$undefined` indicating the original response is retained), `events` (`frames` gives upstream input and `sidecars` lists payloads passed to the codec in order), and `next` (the client's next request using the received turn and its result) |

Route files cover routes with this protocol as source or target. Routes between C and R are grouped by source. `routeOpenAIChatCompletionsVia…` goes in the chat directory and `routeOpenAIResponsesVia…` in the responses directory. Group `routeAnthropicMessagesVia…` and `routeGeminiGenerateContentVia…` by target.

## 2. as-source: Request to IR

### 2.1 conversation-turns.ts

`partitionOpenAIChatCompletionsTurns(messages)` returns an array of turns. Each `role: "assistant"` message becomes a separate `{role: "assistant", items: [message]}`, even for consecutive assistant messages. Merge other roles (including unknown roles) into the preceding client turn if adjacent, otherwise create `{role: "client", items}`. Retain message references.

### 2.2 input-to.ts: Entry point

`readOpenAIChatCompletionsRequest(payload)` returns a `SourceReading` without modifying the payload. The following steps run immediately in order, which also determines error precedence:

1. `openaiChatCompletionsInputContext(payload)`.
2. `openaiChatCompletionsRequestToIR(payload)`, processing settings, tools and tool_choice in that order.
3. Partition turns and record the index of each turn's first message in `messages`.

Defer message content conversion until `toIRInputTurns()`, so invalid content in assistant turns recoverable from sidecars causes no error. An assistant slot's `assistantTurn` is the original message. `callIds()` uses `openaiChatCompletionsCallIds(message)`, yielding one `function_call` for a non-null `undefined` followed by each `tool_calls[].id` in order.

`openaiChatCompletionsTurnToIR(turn, context, messageIndex)` maps an assistant turn to `{kind: "assistant", items: assistantItems(…)}` and concatenates the `clientItems` of each client message in order into a single client turn.

### 2.3 Context

`openaiChatCompletionsInputContext(payload)` returns `{callKinds, legacyIds}`.

`openaiChatCompletionsCallKinds(payload)` scans `tool_calls` in all assistant messages to map IDs to kinds. Only a `type` of exactly `custom` yields `custom`. Otherwise use `function`. The last duplicate ID wins. Scanning the entire history also assigns kinds to calls in sidecar-restored turns.

`legacyIds` has the same length as `messages`. Pair legacy calls lacking IDs by name and occurrence:

1. Initialize the occupied set with all `tool_calls[].id`.
2. Count assistant `function_call.name` and `function` message `name` separately. For each name, call k and result k share an ID, counting from zero.
3. Generate `legacy__<name>__<k>` on first use. If occupied, try suffixes `_1`, `_2` and so on. Add the chosen ID to the occupied set.
4. Positions for other messages contain `undefined`, as do assistant positions with null `function_call`.

Missing `messages` throws a native `TypeError` with `Cannot read properties of undefined (reading 'flatMap')`.

### 2.4 Message mapping

`textPartsToIR(value, {keepEmpty})` produces one text part, or an empty array for empty text when `keepEmpty` is false.

`clientItems(message, context, messageIndex)`:

| role | Result |
|---|---|
| `system`, `developer` | Message item with the same role. Text content produces one part, with empty text yielding empty `content`. Convert array elements individually to text parts. Null or missing content yields empty `content`. A part whose `type` differs from `text` raises E1 |
| `user` | User message item. Null, missing or empty string content yields one empty text part. Apply `userContentPart` to each array element. Empty arrays stay empty |
| `tool` | `tool_result` with `call_id`, `output` and `tool_kind`. A falsy `tool_call_id` (missing, null or empty string) raises E2. Emit `tool_kind` only for IDs in `callKinds` |
| `function` | `tool_result` with `call_id` from `legacyIds` and `output`. Null or missing content yields an empty output string. Omit `tool_kind` and `name` |
| Other | Raise E3 |

`toolResultContent(content)` passes text through and maps arrays to text parts using only `text` without checking `type`. Null content in a `tool` message throws a native `TypeError` (`reading 'map'`).

`userContentPart(part)`:

| part | IR |
|---|---|
| `text` | text |
| `image_url` | Image with `{source_kind: "url", url}`. Emit `detail` if present, including null |
| `input_audio` | Audio with `source_kind: "base64"` and the original data. `AUDIO_MEDIA_TYPES` maps `wav` to `audio/wav` and `mp3` to `audio/mp3`. Other formats use `audio/<format>` |
| `file` | File. Use `file_id` if present (`{source_kind: "file"}`), otherwise `file_data` (`{source_kind: "data"}`). Raise E4 if neither exists. Emit `filename` last if present |
| Other | Raise E5 |

`assistantItems(turn, context, messageIndex)` produces items in this order:

1. Content parts. Text content yields one text part, including empty text. Array elements with `type` equal to `text` yield text parts. Treat all others as refusals. Null or missing content yields no parts. Append a refusal part for a non-null message `refusal`.
2. Empty message check. This holds for an empty content array, or for null or missing content with null `refusal`, no tool calls and no `function_call`. If true, produce a message containing one empty text part. Otherwise produce a message item only if content parts exist.
3. For non-null `function_call`, emit a `function_call` item with the legacy ID as `call_id`.
4. For each entry in `tool_calls`, a `type` of `custom` yields `custom_tool_call` (`input`). All others yield `function_call` (verbatim `arguments`).

`reasoning`, `reasoning_text`, `reasoning_content`, `reasoning_details`, `audio` and `name` stay outside the IR. An empty content array with a tool call therefore yields an empty message before the call. With an empty content array and `refusal`, the refusal is lost.

All errors are `TranslateInputException`:

| ID | Message |
|---|---|
| E1 | `Invalid '<type>' content part in system or developer message. Only 'text' content parts are supported in system messages on this model.` |
| E2 | `Missing required field 'tool_call_id' on a 'tool' role message.` |
| E3 | `Invalid role '<role>'.`, or `Invalid role 'undefined'.` if missing |
| E4 | `A Chat Completions file part requires 'file_id' or 'file_data'.` |
| E5 | `Invalid '<type>' content part. Only 'text', 'image_url', 'input_audio', and 'file' are supported.` |

### 2.5 Tools and tool_choice

`openaiChatCompletionsToolsToIR(payload)` takes declarations from `tools`. If `tools` is null or missing, use `functions` and treat each entry as `{type: "function", function: <item>}`. Omit `tools` if there are no declarations. Take the choice from `tool_choice`. If null or missing, use `function_call`, keeping strings unchanged and treating objects as `{type: "function", function: <object>}`. A missing value means no choice. Omit `tool_choice` when there is no choice. Reading a null `function_call` when needed throws a native `TypeError` with `Cannot read properties of null (reading 'name')`.

`toolToIR(tool)`:

| wire | IR |
|---|---|
| `custom` | `type`, `name`, optional `description` and optional `format`. `{type:"text"}` means text. For `grammar`, take `grammar.definition` and `grammar.syntax`. Other formats yield `{type: "unrecognized", value: original format}`. Null format throws a native `TypeError` (`reading 'type'`) |
| Other | `type: "function"`, `name`, optional `description`, optional `parameters` and non-null `strict` |

`toolChoiceToIR(choice)`:

| choice | Result |
|---|---|
| `auto`, `none`, `required` | Unchanged |
| Other strings | Raise `Cannot translate OpenAI Chat Completions tool choice '<choice>'.` |
| `allowed_tools` | The mode must satisfy `isAllowedToolsMode` or raise `Cannot translate allowed_tools mode '<mode>'.`. Map each entry of `allowed_tools.tools` through `allowedToolSelectionToIR` |
| Other objects | `selectionToIR` maps `custom` to `custom.name` and `function.name` for all others. An unknown type without `function` throws a native `TypeError` (`reading 'name'`) |

`allowedToolSelectionToIR(selection)` requires `type` to be `function` or `custom` and the corresponding field to be an object with a string `name`. Otherwise raise `Cannot translate an allowed_tools selector that is not a function or custom tool.`. Tool declaration is not checked.

### 2.6 Settings

`openaiChatCompletionsSettingsToIR(payload)` first checks two fields for null:

- `Invalid 'prompt_cache_options': expected an object when present.`
- `Invalid 'user': expected a string when present.`

Output fields in order:

| IR | Source | Condition |
|---|---|---|
| `stream` | `payload.stream` is exactly true | Always |
| `temperature`, `top_p` | Same name | Present, including null |
| `stop` | Wrap a string in a singleton array or copy an array | Non-null |
| `seed` | Same name | Non-null |
| `max_visible_output_tokens` | `max_tokens` | Present, including null |
| `max_output_tokens` | `max_completion_tokens` | Present, including null |
| `output_format` | `response_format` | Present |
| `metadata` | Same name | Non-null |
| `store` | Same name | Present, including null |
| `service_tier` | Same name | Non-null |
| `parallel_tool_calls` | Same name | Present, including null |
| `reasoning_effort` | Same name | Non-null |
| `prompt_cache_key`, `prompt_cache_retention`, `prompt_cache_options`, `safety_identifier`, `user`, `logprobs`, `top_logprobs` | Same name | Present, including null. Keep the original `prompt_cache_options` reference and unknown fields |
| `verbosity` | Same name | Non-null |
| `choice_count` | `n` | Non-null |
| `presence_penalty`, `frequency_penalty` | Same name | Present, including null |

For `response_format`, `json_schema` yields `type` and optional `name`, `description`, `schema` and `strict` (preserving null), all from the `json_schema` subobject. Other formats retain only `type`. A null `response_format` or missing `json_schema` subobject throws a native `TypeError`.

Other request fields (`audio`, `modalities`, `logit_bias`, `prediction`, `web_search_options`, `stream_options`, etc.) stay outside the IR. Section 4 reads `stream_options` directly.

## 3. as-source: Round-trip

### 3.1 Carrier

Store the sidecar in the assistant message's `reasoning_details`. `createOpenAIChatCompletionsSidecarDetails(data)` returns `[{type: "reasoning.encrypted", data, format: "unknown", index: 1}]`.

| Symbol | Behavior |
|---|---|
| `reasoningFields` | `reasoning`, `reasoning_text`, `reasoning_content` in that order |
| `reasoningDetails(turn)` | Return `reasoning_details` if it is an array, otherwise an empty array |
| `findOpenAIChatCompletionsSidecarOccurrences(turn)` | One entry per detail whose `type` is `reasoning.encrypted` and whose `data` is a string. `withoutSidecar()` returns a shallow copy of the turn with that entry removed from `reasoning_details`. Keep the key even if the array becomes empty |
| `chatCompletionsTextGroup(part)` | Text parts use channel `text` and field `text`. Others use channel `refusal` and field `refusal` |
| `collectOpenAIChatCompletionsTextPlacements(turn)` | For array content, merge by channel and register `TextPlacementIndex`. Otherwise empty |

`collectOpenAIChatCompletionsReplayContents(turn)` collects present text in the following order, preserving `LazyText` and empty strings. Take string content or array content merged by channel in first-seen channel order, then `refusal`, the three reasoning fields, the `reasoning.summary` detail's `summary`, `function_call.arguments`, and each tool call's `function.arguments` or `custom.input`.

### 3.2 Digest material

`computeOpenAIChatCompletionsTurnDigest` is built by `createTurnDigestComputer` using V2. `verifyOpenAIChatCompletionsTurnDigest` is built by `createTurnDigestVerifier` using `chatTurnDigestMaterialV1` for version 1 and `chatTurnDigestMaterialV2` for versions 2, 3 and 4.

Both use key order `content?, refusal?, function_call?, tool_calls?, reasoningText, reasoningDetails` with different inclusion rules:

| Key | V1 | V2 |
|---|---|---|
| `content`, `refusal` | Present, including null | Non-null |
| `function_call` | Emit null for null, `{name, arguments}` for non-null, omit if missing | Non-null |
| `tool_calls` | Present, including empty arrays | Nonempty array |

Values:

- `messageContentMaterial(content)` keeps strings and null unchanged. Arrays yield at most two entries `[{type: "text", text}, {type: "refusal", refusal}]` with merged text per channel, text first.
- `toolCallMaterial(call)` yields `{type: "function", id, name, arguments}`. When `type` differs from `function`, use `{type: "custom", id, name, input}`.
- `reasoningTextMaterial(turn)` emits `{field, value}` for each own reasoning field of the turn, including null and empty strings.
- `reasoningDetailsMaterial(turn)` processes each entry. For `reasoning.summary` with string `summary`, use `{type, summary}`. For another string `type`, use `{type}`. Otherwise use `{}`.

Remove the carrier before verification. The writer computes the digest before emitting the carrier, so the carrier has no effect. Previously emitted `reasoning.summary` details contribute to the digest. Extensions such as `extra_content`, `annotations` and `audio` are excluded. Material uses fixed key order independent of message key order.

Complete examples for all versions follow. The message keys are deliberately shuffled:

```json
{"reasoning_details":[{"summary":"s","type":"reasoning.summary"}],"reasoning_content":"c","tool_calls":[{"function":{"arguments":"{}","name":"f"},"type":"function","id":"1"}],"reasoning_text":"t","function_call":{"arguments":"1","name":"g"},"reasoning":"r","refusal":"n","content":[{"refusal":"x","type":"refusal"},{"text":"y","type":"text"}],"role":"assistant"}
```

All four versions use the following material and digest `ca2e45ee01456108`:

```json
{"content":[{"type":"text","text":"y"},{"type":"refusal","refusal":"x"}],"refusal":"n","function_call":{"name":"g","arguments":"1"},"tool_calls":[{"type":"function","id":"1","name":"f","arguments":"{}"}],"reasoningText":[{"field":"reasoning","value":"r"},{"field":"reasoning_text","value":"t"},{"field":"reasoning_content","value":"c"}],"reasoningDetails":[{"type":"reasoning.summary","summary":"s"}]}
```

For `{"role":"assistant","content":null,"refusal":null,"function_call":null,"tool_calls":[]}`:

| Version | material | digest |
|---|---|---|
| 1 | `{"content":null,"refusal":null,"function_call":null,"tool_calls":[],"reasoningText":[],"reasoningDetails":[]}` | `f0d00ff28fe45f4d` |
| 2, 3, 4 | `{"reasoningText":[],"reasoningDetails":[]}` | `5e58951fb8b784ee` |

`verifyOpenAIChatCompletionsTurnDigest.json` covers all four versions for each turn. Route vector entries named `sidecar v<version> …` check the entire restoration path. A digest from a version with different material causes a switch to IR.

## 4. as-source: IR to events

### 4.1 openaiChatCompletionsSourceProtocol

| Member | Value |
|---|---|
| `name` | `openaiChatCompletions` |
| `read` | `readOpenAIChatCompletionsRequest` |
| `sidecarRecognition` | inspect, verify and collectCandidates from Section 3 |
| `writeError(error)` | `{body: {error: openaiChatCompletionsErrorFromIR(error)}}`, leaving status unchanged |
| `writeEvents(payload, records, roundTrip)` | Call the writer below. `continuousUsageStats` is true when both `stream_options.include_usage` and `continuous_usage_stats` are exactly true |

### 4.2 Chunk

`writeOpenAIChatCompletionsEvents(records, options)`. `options` contains `roundTrip` and optional `id`, `created`, `audioMetadata(choice)` and `continuousUsageStats`. The route supplies none of `id`, `created` or `audioMetadata`.

Each event has this shape:

```
id, object: "chat.completion.chunk", model, created, choices, usage?, service_tier?
```

- `choices` typically contains `[{index, delta, finish_reason: null}]`.
- When `continuousUsageStats` is true and `choices` is nonempty, append `choices` after `usage` with the latest accumulated usage, or null if unavailable.
- `tierFields(tier)` emits the current accumulated `service_tier` if present.
- Before yielding, pass each choice's chunk to its own `createOpenAIChatCompletionsEventAccumulator` for sidecar generation.

### 4.3 State

| State | Description |
|---|---|
| `metadata` | `{id, model, created}` |
| `started` | Whether `start` has arrived |
| `startedChoices`, `tools` | Started choices and their tool index allocators (`createIRUnitIndexAllocator`, starting at zero per choice) |
| `itemTypes`, `partTypes` | Paths to types |
| `logprobRefusal` | Logprob group to refusal membership |
| `startedAudio`, `pendingTranscripts` | Audio parts that have emitted data and transcript fragments preceding data |
| `outputStates` | Emitted field state per choice |
| `usage` | Latest result of `usageFromIR` |

Input passes through `consumeIRRecords`, whose errors precede the following processing. The collector applies each record first, so accumulated values below include that record.

`ensureChoice(choice)` emits `delta: {role: "assistant", content: ""}` on first encounter.

### 4.4 Transition table

Match in order. After the first match, advance to the next record unless marked “continue”:

| Order | Record | Action |
|---|---|---|
| 1 | `error` | Emit `{error: openaiChatCompletionsErrorFromIR(error)}` and stop. Omit `[DONE]`. Also applies before `start` |
| 2 | Write `model` | Update `metadata.model` and continue. Subsequent chunks use the new value |
| 3 | Write any `usage` path | Recompute `usage` and continue |
| 4 | `start` | See below |
| 5 | `started` is false | Ignore |
| 6 | initialize `choices[c]` | `ensureChoice` |
| 7 | Write under `choices[c]` | Run `ensureChoice` first, then follow 4.5 |
| 8 | `item_end` | Release the tool index for a call item |
| 9 | `part_end` | Handle audio only, see 4.6 |
| 10 | `choice_end` | See 4.7 |
| 11 | `finish` | If usage has accumulated, emit a chunk with `choices: []`, `usage` and `service_tier?`, placing usage before the tier. Then emit the done frame |
| 12 | Other | Ignore |

On `start`, missing accumulated `model` throws `TypeError` with `ChatCompletions output requires an IR model before start`. For `id` use `options.id`, falling back to the record's `id` if missing. For a missing or empty result use `chatcmpl-<randomUUID>`. Resolve `created` from the record, options, then current time in whole seconds rounded down. Run `ensureChoice` for existing accumulated choices in ascending index order. Items and text written before `start` are never replayed. Valid readers never produce that order.

### 4.5 Writes within a choice

| Record | Action |
|---|---|
| initialize item | If `isIRItem` fails, throw `TypeError` with `ChatCompletions item initialization requires an item`. Record the type. For calls, allocate the next index and emit `toolCallStart` |
| initialize message content part | Record the type without emitting an event. An unrecognized `partType` throws `ChatCompletions part initialization requires a content part` |
| initialize logprob group | Unrecognized `logprobMetadata` throws `ChatCompletions logprob initialization requires a group`. The owner of `text_part` must be text or refusal, otherwise throw `Text-part logprobs require a text or refusal owner`. Record whether it is a refusal. Use false for `choice` scope |
| append part `text` | `{content: value}` |
| append part `refusal` | `{refusal: value}` |
| append audio `data`, `transcript` | See 4.6 |
| append reasoning `summary[i]`, `content[i]` | `{reasoning_text: value}`, merging both into the same field |
| append call `arguments`, `input` | `{tool_calls: [{index, function: {arguments: value}}]}` or `{index, custom: {input: value}}` |
| assign call `name`, `call_id` | Re-emit `toolCallStart` with the current accumulated name and call_id |
| assign `logprobs[g].tokens[i]` | One separate chunk with `choices: [{index, delta: {}, logprobs, finish_reason: null}]` |
| Other (`namespace`, `annotations`, `refusal_details`, container initialization) | Emit no event |

`toolCallStart(choice, itemIndex, item, ordinal)` yields `{index, id, type: "function", function: {name}}` or `{index, id, type: "custom", custom: {name}}`. If accumulated `call_id` is missing or `IRAbsent`, use `<chunk id>_<choice>_<item index>` as the ID. Emit again when the actual call_id arrives. Clients use the later value.

A logprob token must satisfy `isIRTokenLogprob` or throw `TypeError` with `ChatCompletions logprob token requires a token`. Emit `{token, logprob, bytes?, top_logprobs?}` with alternatives `{token, logprob, bytes?}`. Preserve null `bytes`. The `logprobs` object always has both `content` and `refusal`. For refusals use `{content: null, refusal: [token]}`, otherwise reverse the two values.

For text appends, register the emitted field before yielding. Take fragment IDs from the record's `referencePieceIds`. Maintain one state each for `content`, `refusal` and `reasoning_text` (`textState`), plus one per tool index (`toolState`). Allocate `emittedFieldId` on first use.

Emitted state has shape `{content?, refusal?, reasoning_text?, tool_calls?: [{function: {arguments}} or {custom: {input}}]}` with text states as leaves. Insert keys when a field first receives nonempty text (or an audio transcript or `refusal_details.explanation`). Leave holes for indexes without input in the `tool_calls` array. `collectEmittedFieldPlacements` produces only a map keyed by `emittedFieldId`, so emitted state key order has no effect on the sidecar. The target reader's read state determines sidecar order. See 6.8 and the Responses specification 5.7.

Internal checks unreachable with valid IR include `TypeError` with `ChatCompletions tool state kind changed at ordinal <n>`, `ChatCompletions audio delta requires an audio part`, `ChatCompletions tool delta requires a tool item`, `ChatCompletions tool metadata requires a tool item` or `ChatCompletions logprob token requires a group`, and `Error` with `Missing ChatCompletions pending transcript` or `Missing Chat Completions choice <index> at choice_end`.

### 4.6 Audio

| Event | Condition | Action |
|---|---|---|
| `transcript` append | This part has emitted no data yet | Use `provenanceSpanForAppend` to record in `pendingTranscripts` without emitting |
| `transcript` append | Data already emitted | `{audio: {transcript: value}}` |
| `data` append | Missing `audioMetadata` | Throw `Error` with `ChatCompletions audio requires replay ID and expiry metadata` |
| `data` append | First | `{audio: {id, expires_at, data: value, transcript: full accumulated text or ""}}`, discarding pending fragments |
| `data` append | Subsequent | `{audio: {data: value}}` |
| audio `part_end` | No data emitted and a transcript exists | Emit the full text once as `{content: full text}` and register it via `replayTextProvenance` in the `content` state. Emit even an empty string |

The route supplies no `audioMetadata`, so upstream audio data terminates the entire stream with the error above.

### 4.7 choice_end

Run in order. Each step may emit a chunk:

1. **Citations.** Concatenate all text parts in item and part order. Skip annotations whose `source_kind` is `document`, whose `source` is null or which lack `output_text_range`. Shift remaining ranges into the concatenated text and convert to code points via `TextCoordinateIndex.utf16ToCodePoints` to obtain `{type: "url_citation", url_citation: {start_index, end_index, title: source_label ?? source, url: source}}`. Emit `{annotations: [...]}` once if there are results. Invalid ranges throw `output IR range is outside text or splits a surrogate pair`. Build the index only at the first valid citation.
2. For non-null `refusal_details.explanation`, emit `{refusal: explanation}` and register it in the `refusal` state without a fragment. Omit `category`.
3. If this choice's accumulated `reasoning_text` is nonempty, emit `{reasoning_details: [{type: "reasoning.summary", summary: full text, format: "unknown", index: 0}]}`.
4. Get the message from this choice's accumulator, compute the digest, use `toOpenAIChatCompletionsInputAssistantTurn` to obtain the turn and state, await `encodeSidecar` and emit `{reasoning_details: <carrier>}`.
5. Emit a chunk with `delta: {}` and `finish_reason` set to the IR finish reason.

Each choice finishes independently without waiting for others. Both `length` and `content_filter` also write sidecars.

## 5. as-target: IR to request

### 5.1 openaiChatCompletionsTargetProtocol

`name` is `openaiChatCompletions`. `unspillLazy` is `{nonCanonicalDataUrls: "audio"}`. `readError` is `readOpenAIChatCompletionsErrorBody`.

`write(request, turns)`:

1. `assignCallIds(turns, callsOf, {onMatch})` with no ID length limit. When a result matches a restored legacy call, record it in `legacyResults`, mapping result objects by identity to call names.
2. `allocateToolNames`.
3. `envelopeRootToolSchemas`.
4. The payload is `openaiChatCompletionsPayloadFromSegments(request, turns, legacyResults)`.
5. The context is `{originalToolNames, envelopedFunctionToolNames}`.

The last two steps copy turn containers while preserving result item identity, so `legacyResults` lookups still work.

`callsOf(piece)` for non-null `function_call` first yields `{name, callId?, legacy: true}`, then `{callId, name}` for each tool call.

`legacySourceCallId(piece)` computes the source ID of a legacy call. Remove each modern ID from `sourceCallIds` as a multiset using `tool_calls[].id`. Return the sole remaining value (possibly `undefined`) if all modern IDs were consumed. Otherwise throw `Error` with `Authenticated round-trip call IDs do not match restored Chat Completions tool calls`. Without `function_call` this function never runs and the check is skipped.

`readEvents` passes the context and reader to Section 6.

### 5.2 segmented-request.ts

`openaiChatCompletionsPayloadFromSegments(request, turns, legacyCallNames)` uses `segmentTurns`, placing restored turns directly in `messages` and processing others with `openaiChatCompletionsConversationFromIR`. The result contains header fields followed by `messages`. Client message merging stops at restored turn boundaries.

### 5.3 Conversation

`openaiChatCompletionsConversationFromIR(turns, legacyCallNames)` concatenates results turn by turn.

`assistantMessage(items)` combines the entire assistant turn into at most one message:

| Field | Value |
|---|---|
| `role` | `assistant` |
| `content` | Concatenate text across messages. With no text parts and at least one tool call or reasoning item, use null. Otherwise use the concatenation, possibly empty |
| `refusal` | Concatenate refusal parts if present |
| `reasoning_text` | If reasoning text exists, concatenate `summary` then `content` per item |
| `tool_calls` | If nonempty. Use `{id, type, function: {name, arguments: arguments ?? "{}"}}` for functions and `{id, type, custom: {name, input}}` for custom tools |

Without message items, tool calls or reasoning text, emit no message. Relative order across items is lost.

`clientMessages(items, legacyCallNames)` produces three sections:

1. All results in order. For results in `legacyCallNames` use `{role: "function", name, content}` and `{role: "tool", tool_call_id, content}` for others.
2. One `{role: "user", content: attachment part[]}` if there are lifted attachments.
3. Remaining items in order. See below for `user`. Map `instruction` to role `system` and retain the roles of `system` and `developer`. Use the text itself for exactly one part, an empty string for none and a text part array for multiple parts.

User text before a result therefore moves after it.

`openaiChatCompletionsToolResultContent(callId, output)` returns `{content, lifted}`. Pass text through. For arrays, concatenate text parts and lift audio, images, files and documents into separate parts. Without lifted parts, content is the concatenated text. Otherwise:

- noun: Use `Attachments` for multiple attachment kinds. For a single kind use `Audio output` for audio, `Image output` for images, `File output` for files or `Document output` for documents.
- Use `<noun> is attached in the following user message.` for content if the text is empty, otherwise use the text.
- Prepend `{type: "text", text: "<noun> from tool call <callId>:"}` to the lifted parts.

Omit `is_error`.

`userContent(item)` returns the concatenated string if all parts are text (including zero parts), otherwise a part array:

| IR part | wire |
|---|---|
| text | text |
| image | `imageUrlPart` produces `{type: "image_url", image_url: {url, detail?}}`, including detail when non-null |
| file | `filePart` produces `{type: "file", file: {file_id or file_data, filename?}}`, including filename when non-null |
| document | `documentParts` expands into multiple parts with `documentOpening` text, content and `DOCUMENT_CLOSE_TAG` text. Drop cache_control and citations |
| audio | `{type: "input_audio", input_audio: {data, format}}` |

Media:

| source_kind | image | file |
|---|---|---|
| `url` | Original URL | Raise F2 |
| `data` | Keep data URLs unchanged, otherwise prepend `data:application/octet-stream;base64,` | Unchanged |
| `base64` | Data URL with default MIME `application/octet-stream` | Data URL if `media_type` exists, otherwise verbatim (`dataUrl`) |
| `file` | Raise F1 | `file_id` |

For user and lifted audio, pass through base64 data. Decode data URLs in `url` and `data` with the shared parser. Use F4 for missing base64 MIME, F5 for remote URLs, F6 for bare data, F7 for file references and F8 for data URLs without MIME. `audioFormat(mediaType)` trims and lowercases the substring before the first semicolon and maps `audio/wav` to `wav` and both `audio/mpeg` and `audio/mp3` to `mp3`. Other values raise F3 with the original MIME.

| ID | Message |
|---|---|
| F1 | `Cannot translate file_id-only image content to OpenAI Chat Completions.` |
| F2 | `Cannot translate a file URL to OpenAI Chat Completions.` |
| F3 | `Cannot translate audio MIME type '<type>' to OpenAI Chat Completions.` |
| F4 | `Cannot translate untyped audio to OpenAI Chat Completions.` |
| F5 | `Cannot translate a remote audio URL to OpenAI Chat Completions.` |
| F6 | `Cannot translate untyped audio data to OpenAI Chat Completions.` |
| F7 | `Cannot translate file_id-only audio content to OpenAI Chat Completions.` |
| F8 | `Cannot translate an untyped audio data URL to OpenAI Chat Completions.` |

### 5.4 Header

`openaiChatCompletionsHeaderFromIR(request)` uses field order settings, `stream: true` (`requireStreaming`), `stream_options: {include_usage: true, continuous_usage_stats: true}`, `tools`, `tool_choice`.

With no tools, omit `tools` and keep `tool_choice` only if exactly `required`.

`toolFromIR(tool)` emits `{type, function: {name, description?, parameters?, strict?}}` for functions, omitting missing strict, and `{type, custom: {name, description?, format?}}` for custom tools, with `{type: "grammar", grammar: {definition, syntax}}` for grammar. First apply `requireKnownCustomToolFormat` to custom tools. `normalizeParameters(schema)` returns a shallow copy when `type` is `object` and `properties` is missing, appending `properties: {}`, otherwise the original reference.

`toolChoiceFromIR(choice)` preserves strings, maps `allowed_tools` to `{type, allowed_tools: {mode, tools}}` and maps selectors to `{type: "function", function: {name}}` or `{type: "custom", custom: {name}}`.

`openaiChatCompletionsSettingsFromIR(settings)` in output order:

| wire | IR | Condition |
|---|---|---|
| `max_completion_tokens` | `max_output_tokens`, falling back to `max_visible_output_tokens` if absent | Present. An explicit null in the first field stays null |
| `temperature`, `top_p`, `stop` (copy), `seed`, `metadata` (copy, preserving null), `store`, `service_tier` | Same name | Present |
| `parallel_tool_calls` | Same name | Non-null |
| `reasoning_effort` | `chatReasoningEffort` uses `reasoning_effort`, otherwise converts `reasoning_budget` via `reasoningEffortForBudget` | Present |
| `prompt_cache_key`, `prompt_cache_retention`, `prompt_cache_options` (copy), `safety_identifier`, `user`, `logprobs`, `top_logprobs`, `verbosity` | Same name | Present |
| `n` | `choice_count` | Present |
| `presence_penalty`, `frequency_penalty` | Same name | Present |
| `response_format` | `output_format` | Present |

`json_schema` yields `{type, json_schema: {name: name ?? "response", description?, schema?, strict?}}`. Missing schema causes no error. Other formats yield `{type}`. Drop `top_k`, `reasoning_summary` and `reasoning_budget_dynamic`. `fallbackMaxOutputTokens` is unused.

### 5.5 assistant-turn.ts

`openaiChatCompletionsLazyRestoreSchema` is defined as follows:

```
fields:
  content: { text, items: { fields: { text, refusal } } }
  refusal, reasoning, reasoning_text, reasoning_content: true
  tool_calls: { items: { fields: { custom: { fields: { input: true } } } } }
```

`function.arguments` is excluded and always restored as an ordinary string.

`toOpenAIChatCompletionsInputAssistantTurn(outputTurn, outputState)` returns `{turn: toOpenAIChatCompletionsInputAssistantMessage(outputTurn), state: outputState (shallow copy)}`.

Referenceable fields (`OpenAIChatCompletionsAssistantRule`, all text) include `content` (a string or array parts' `text` and `refusal`), `refusal`, the three reasoning fields, `function_call.arguments`, `tool_calls[].function.arguments` and `tool_calls[].custom.input`.

## 6. as-target: Events to IR

`readOpenAIChatCompletionsEvents(frames, options)`. `options` contains `roundTrip` and optional `originalToolNames` and `envelopedFunctionToolNames`. All writes go through `createIRBuilder`, so builder and collector errors surface here. Call `drain` only after processing each frame. If processing throws, discard all records already produced by that frame.

### 6.1 Stream state machine

| Frame | Action |
|---|---|
| done | Call `finish()` and stop reading upstream |
| Has an `error` key whose value is neither null nor an empty string | Yield an `error` record (`openaiChatCompletionsErrorFromEvent`) and stop. This check precedes `choices` and ignores other content in the same chunk |
| No `choices` key | Ignore |
| Other | Follow the steps below |
| EOF | `finish()` |

Process a chunk:

1. For a nonempty string `model`, assign `model` and set `hasModel`. An unchanged value produces no record.
2. Assign `service_tier` if it is a string, including an empty string.
3. For non-null `usage`, run `usageToIR`. If the stream has yet to start and lacks a model, throw `TypeError` with `ChatCompletions usage arrived before a non-empty model`. Otherwise call `ir.usage`.
4. If the stream has yet to start and this chunk has a model, produce `start`. Include `id` for a nonempty string and `created` if readable as a safe integer.
5. Process `choices` in order. A non-iterable value throws a native `TypeError` with `chunk.choices is not iterable`.

The first chunk with a model always produces `start`, even without content. Earlier prompt filter frames lacking a model are ignored if they have no content.

Calling `finish()` before start throws `Error` with `ChatCompletions stream ended without a response`. If any established choice remains open, throw `Error` with `ChatCompletions choice <index> ended without finish_reason` for the first in creation order. Otherwise produce `finish`. If any choice ended with `length`, set status to `incomplete`, otherwise `completed`. A stream with no choices can finish normally with an empty IR `choices` array.

### 6.2 readChoice

1. Validate `index` via `requireNonNegativeSafeJsonInteger` with label `ChatCompletions choice index`.
2. Treat a non-JSON-object `delta` as an empty delta. Compute `hasContent = hasDeltaContent(delta) || hasLogprobContent(entry)`.
3. For an ended choice, warn with `Ignoring ChatCompletions content for a closed choice` if content exists and return. Skip delta type validation here.
4. A non-null `delta` that is not an object throws `TypeError` with `ChatCompletions choice delta must be an object`.
5. Pass to the choice's accumulator (`choices` contains only this entry with its original `index`). Native errors and `Chat Completions tool call index …` errors surface here first.
6. Establish choice state. If `reasoningField` is unset, set it via `chatReasoningField(delta)` to the first string field among `reasoning`, `reasoning_text` and `reasoning_content`, including empty strings. For the rest of the choice read only that field. Retain ignored aliases in the native turn.
7. A nonempty string `finish_reason` marks a terminal choice. Return if there is neither content nor a terminal signal.
8. Before start, throw `TypeError` with `ChatCompletions content arrived before a non-empty model`.
9. Call `ir.choice(index)`. A gap in indexes throws `output IR choice index is out of sequence: <index>`.
10. Process `readReasoning`, `readMessage`, `readLogprobs` (for non-null `logprobs`), each tool call and legacy `function_call` in order. For a terminal choice call `endChoice`.

Content checks:

| Symbol | Condition |
|---|---|
| `isDelta(value)` | JSON object |
| `hasDeltaContent(delta)` | The delta's own reasoning field is nonempty, `content` or `refusal` is a nonempty string, `audio` is non-null, `annotations` is a nonempty array, `tool_calls` is an array with some entry containing content, or `function_call` exists and has content |
| `hasToolCallContent(call)` | `id` is a nonempty string or `custom ?? function ?? call` has a nonempty string in `name`, `arguments` or `input` |
| `hasLogprobContent(entry)` | The `content` or `refusal` logprob list is nonempty |

### 6.3 Opening and closing items

Chat infers item boundaries from field changes. Each choice can have at most one open message and one open reasoning item, plus multiple open tools.

| Incoming content | Close first | Open |
|---|---|---|
| Reasoning text | Message (`completed`) | `{type: "reasoning", summary: [""]}`, writing to `summary[0]` |
| Text, refusal, audio | Reasoning | Message and matching part. At most one part per kind in a message, in first-seen order |
| New tool index | `currentTool` (unless custom), message, reasoning | Tool. Wait for a name before producing the item |
| Terminal | Message, all tools, all items | |

Interleaved text leaves tools open. `closeMessage(status)` and `closeReasoning` end items after the builder ends their parts. Reasoning always ends as `completed`.

`messagePart(kind)` creates `{type, text: ""}` for text, `{type, refusal: ""}` for refusal and `{type, audio: {}}` for audio. Also register text and refusal as current logprob owners. Owners still point to the old parts after message closure.

`readMessage` processes `content`, `refusal`, `audio` and `annotations` in order. Empty strings produce no records. For present audio `data` and `transcript`, first `ensure` an empty string and then append. Null throws `output IR append requires a string value`. Keep `audio.id` and `expires_at` only in the native turn.

`appendText` also tracks the concatenated text of all text parts in this choice as `textContent` and segments `[part, start, end)` for citation conversion.

### 6.4 Citations

`applyAnnotations(choice, annotations)`. Each delta's list replaces the previous list on the open message.

1. On first use, build a coordinate index from existing `textContent` using `TextCoordinateIndex.codePointsToUTF16`. Extend it as text arrives.
2. Read each `url_citation.start_index` and `end_index` via `readSafeJsonInteger`. If either is unreadable, start is negative or end precedes start, throw `RangeError` with `Invalid code-point range`. Cap both end and start at the current code point count.
3. Consider only text parts in the open message. Intersect each citation with each part's range. Each nonempty intersection yields `{type: "source_citation", source_kind: "url", source: url, source_label: title, output_text_range}` with a part-relative range. One citation may span multiple parts.
4. If a part has results or previously received citations, assign the entire `annotations` array, possibly empty.
5. Warn for incompletely retained citations with `Dropping ChatCompletions citation outside open text` if nothing remains, otherwise `Clamping ChatCompletions citation to open text`. An in-bounds zero-length citation produces neither warning nor result.

Drop citations arriving before text without buffering. Skip validation of annotation `type`. Missing `url_citation` throws a native `TypeError` (`reading 'start_index'`).

### 6.5 Logprob

`readLogprobs` first calls `ensure` to set the choice's `logprobs` to `[]` even for empty lists. Process `content` then `refusal`, skipping empty or null lists. Missing corresponding owners throw `TypeError` with `ChatCompletions logprobs require a matching text part`. Allocate one group per owner part in first-seen order, initialize it to `{scope: "text_part", item_index, content_index, tokens: []}` and assign tokens individually unchanged.

### 6.6 Tool call

`ChatToolState` contains `item?`, `id?`, `name` (initially empty), `pendingInput`, `pendingTextFragmentIds`, `fieldState?`, `kind` (`function`, `custom`, `enveloped`), `callIdAssigned` and `emittedName?`. Treat legacy `function_call` as a function call at index −1 after `tool_calls` in the same delta.

`readToolCall(choice, call)`:

1. Validate `index` via `requireSafeJsonInteger` with label `ChatCompletions tool call index`.
2. If the item at this index has closed, warn with `Ignoring ChatCompletions update for a closed tool call` and return. The native turn still includes the fragment.
3. For a new index, close as in 6.3, create state and set it as `currentTool`. Closing a function or enveloped `currentTool` without a name throws `TypeError` with `Completed tool calls require a name`.
4. `fn = custom ?? function`. Overwrite `id` whenever present, including null. Overwrite `fn.name` when present and different from the empty string, including null.
5. `fragment = fn.arguments ?? fn.input`. For a nonempty string register the read field (`appendReadField`) to obtain a fragment ID.
6. Before item creation determine the kind. A `type` of `custom` or a `custom` field means custom. Keep an existing custom kind. Otherwise use enveloped if the name is in `envelopedFunctionToolNames`, function otherwise. Kind is fixed after item creation.
7. If the item does not yet exist and a fragment is present, append to `pendingInput` and the pending IDs. For a null fragment append the literal `null`.
8. Proceed by state:

| State | Action |
|---|---|
| No item, name still empty | Wait |
| No item, name available | Create `function_call` or `custom_tool_call` with `call_id?`, `namingOf(name)` and empty `arguments` or `input`. For index −1 set `call_id` to `IRAbsent`. Omit it when `id` is unknown. For non-enveloped calls append pending input once with all pending IDs if any |
| Existing item | In order, if the name differs from the emitted name, assign `name` and `namespace` (null if absent). If `id` exists and `call_id` has yet to be written, assign it. Append nonempty non-enveloped fragments. Add enveloped fragments to `pendingInput` |

`namingOf(flatName)` uses the entry in `originalToolNames` of shape `{name, namespace?}`, defaulting to `{name: flatName}`.

Write `call_id` only once and ignore subsequent changes. Null `id` or `name` throws `output IR value must be a string: <path>` on item creation or rename. Once `call_id` has been written, a null ID has no effect.

`closeTool(tool, status)` throws `TypeError` with `Completed tool calls require a name` for a missing item and returns for an already closed item. For a buffered enveloped call append `unwrapToolArguments(buffer).json` without fragment IDs. Then end the item.

Function and enveloped tools close at the next new tool index. Custom tools stay open until terminal. A new index checks only `currentTool`, the most recently created tool.

### 6.7 endChoice

1. Set status to `finish_reason === "length" ? "incomplete" : "completed"`.
2. Close the message, close all tools in first-seen tool index order, then end remaining items (open reasoning). Already ended items retain their status.
3. Retrieve the accumulator's message. Errors such as incomplete audio metadata surface here.
4. Rebuild `tool_calls` state if present. Take tools with nonnegative indexes in ascending index order, using each tool's `fieldState` or `undefined` for tools without input. Compact native `tool_calls` in ascending index order too.
5. `onAssistantTurn(choice, turn, state)`.
6. Call `ir.choice(index).end(reason)`, replacing `function_call` with `tool_calls`. Keep other strings unchanged without validating their values.
7. Mark as ended.

In step 3 a missing choice in the accumulator throws `Error` with `Missing Chat Completions choice <index> at choice_end`. This is unreachable.

### 6.8 Read state and sidecar order

`referenceAssistantTurn` traverses read state in key order, determining the order and indexes of `referencedContentHashes`. Each choice's read state starts as `{}`. Insert keys as follows and keep their positions fixed:

| Key | Insertion time | Value |
|---|---|---|
| One of `reasoning`, `reasoning_text`, `reasoning_content` | First nonempty text in the selected field | Text state |
| `content` | First nonempty text | Text state |
| `refusal` | First nonempty text | Text state |
| `tool_calls` | First `tool_calls` element, even without name or input | Array, see below |
| `function_call` | First nonempty `arguments` | `{arguments: text state}` |

- Insert keys in arrival order, independent of turn field order. Earlier deltas take precedence. Within one delta follow the table from top to bottom. Empty strings and null cause no insertion.
- `tool_calls` elements are `{function: {arguments: text state}}` or `{custom: {input: text state}}`. Entries without input are `undefined` and skipped during traversal. During streaming use wire indexes. At `endChoice` compact in ascending wire index order to align with the turn's `tool_calls`. Traversal therefore follows ascending indexes regardless of arrival order.
- The shallow copy made by `toOpenAIChatCompletionsInputAssistantTurn` preserves key order.
- Enveloped tool fragments have no output placement, so the corresponding fields are always literal.

The accumulator separately determines key order for the turn itself (the sidecar's `targetTurn`). Use `role, content, refusal, audio?, function_call?, tool_calls?, reasoning_text?, reasoning_opaque?, reasoning_items?, reasoning_details?` followed by extension fields (including `reasoning` and `reasoning_content`). Conversion moves `audio` to the end with only `id`. Empty `content` is null and `refusal` is always present.

For example, if a single delta contains `reasoning`, `content`, `refusal`, custom tool input and `function_call`, with sufficiently long text in each, hash in order of reasoning, content, refusal, tool input and function_call arguments. If `refusal`, `content` and `reasoning_text` arrive in three successive deltas, the order is refusal, content, reasoning. See `routeOpenAIResponsesViaOpenAIChatCompletions.json` route vector entries named `state order: …`. Each uses distinct texts so key order changes affect `sidecars`.

## 7. Errors and usage

| Symbol | Behavior |
|---|---|
| `openaiChatCompletionsErrorFromIR(error)` | `{message, type?, code?, param?, provider_specific_fields?}`, with `errorDetailsOf(error, ["message","type","code","param"])` last |
| `readOpenAIChatCompletionsErrorBody(body)` | Return `undefined` for non-JSON objects. After `unwrapErrorEnvelope(body)` run `extractStandardIRError` and require a message, returning `undefined` if missing |
| `openaiChatCompletionsErrorFromEvent(error)` | Strings yield `{message: error}`. Treat other non-objects as empty objects. Run `unwrapErrorEnvelope` then `irErrorFromStandardWire`. Default a missing message to an empty string |

`usageToIR(usage)` checks each non-null value via `requireNonNegativeSafeJsonInteger(value, IR field name)` in this order:

| IR | wire |
|---|---|
| `input_tokens_inclusive` | `prompt_tokens` |
| `output_tokens_inclusive` | `completion_tokens` |
| `total_tokens` | `total_tokens` |
| `cached_input_tokens` | `prompt_tokens_details.cached_tokens` |
| `cache_creation_input_tokens` | `prompt_tokens_details.cache_creation_input_tokens`, falling back to `cache_write_tokens` if null or missing |
| `reasoning_tokens` | `completion_tokens_details.reasoning_tokens` |
| `input_audio_tokens`, `input_text_tokens`, `input_image_tokens` | From `prompt_tokens_details` take `audio_tokens`, `text_tokens` and `image_tokens` |
| `output_audio_tokens`, `output_text_tokens` | From `completion_tokens_details` take `audio_tokens` and `text_tokens` |

When input exists, call `splitInclusiveInputTokens` last solely to check that cache does not exceed input.

`usageFromIR(usage)` emits `{prompt_tokens, completion_tokens, total_tokens, prompt_tokens_details?, completion_tokens_details?}`. The first two fields default to zero and `total_tokens` defaults to their sum. Omit empty details. The respective key orders are `cached_tokens, cache_creation_input_tokens, audio_tokens, image_tokens, text_tokens` and `reasoning_tokens, audio_tokens, text_tokens`. Cache writes use the nonstandard key `cache_creation_input_tokens`. Recheck values in order of input, output, cached, cache creation, reasoning, input audio, output audio, input image, input text, output text and total.

## 8. Platform behavior

| Behavior | Used in |
|---|---|
| Missing fields interpolate as `undefined` | E3 and other error messages |
| V8 native `TypeError` text | Malformed wire data. Messages include reference variable names such as `chunk.choices is not iterable`, `annotations.map is not a function`, `message.content.map is not a function` and `value is not iterable`. The vectors are authoritative |
| Adding null to a string yields the text `null` | Null custom input |
| Object identity as key | `legacyResults`, `TextPlacementIndex` |
| Sparse arrays | Tool state |
| UTF-16 lengths and code point conversion | Citations |
| `randomUUID`, system clock | Chunk `id`, `created` |

Dependencies from other modules include core's `createIRBuilder`, `consumeIRRecords`, `createIRUnitIndexAllocator`, `TextCoordinateIndex`, `assignCallIds`, `allocateToolNames`, `segmentTurns`, `envelopeRootToolSchemas`, `unwrapToolArguments` and error and document helpers, round-trip's `appendReadField`, `appendEmittedField`, `collectTextGroups`, `collectTextValueGroups`, `collectTextPlacementIndex`, `provenanceSpanForAppend`, `replayTextProvenance` and digest constructors, and protocols' `createOpenAIChatCompletionsEventAccumulator`, `toOpenAIChatCompletionsInputAssistantMessage`, `isOpenAIChatCompletionsTerminalFinishReason`, `splitInclusiveInputTokens`, `eventFrame` and `doneFrame`.
