# libs/translate: OpenAI Responses

Covers `libs/translate/src/protocols/openai-responses/`. See the introduction and Section 1 of `libs-translate-openai-chat-completions.md` for vector format and general conventions (“non-null”, “present”, key order and lazy generators). See `libs-translate-core.md` for IR, composition, shared helpers and routes, `libs-translate-round-trip.md` for sidecars, `libs-translate-lowering.md` for lowering, `libs-protocols-openai-responses-types.md` for wire types and `libs-protocols-openai-responses.md` for the event accumulator, item IDs and history conversion.

Contents: [1. as-source: Request to IR](#1-as-source-request-to-ir), [2. as-source: Round-trip](#2-as-source-round-trip), [3. as-source: IR to events](#3-as-source-ir-to-events), [4. as-target: IR to request](#4-as-target-ir-to-request), [5. as-target: Events to IR](#5-as-target-events-to-ir), [6. Errors and usage](#6-errors-and-usage), [7. Platform behavior](#7-platform-behavior)

Input payloads are always canonical. They omit `model` and contain an `input` array whose entries all have `type`.

## 1. as-source: Request to IR

### 1.1 Entry point

`readOpenAIResponsesRequest(canonical)` returns `SourceReading`. Run immediately in this order:

1. `rejectProgrammaticOpenAIResponsesPayload(canonical)`.
2. `openaiResponsesInstructionsToIR(instructions)`. A non-null, nonempty value yields a client turn containing only one `instruction` item as the first slot. Otherwise omit this slot.
3. `openaiResponsesSettingsToIR` then `openaiResponsesToolsToIR`.
4. Partition turns and record the index of each turn's first item in `input` as `startIndex`.

Defer item content conversion until `toIRInputTurns()`. An assistant slot's `assistantTurn` is an item array. `callIds()` uses `openaiResponsesCallIds(items)` to return each `function_call` and `custom_tool_call` item's `call_id` in order.

`partitionOpenAIResponsesTurns(input)` groups adjacent items of the same role into one turn. Items whose `type` differs from `agent_message` and which satisfy `isOpenAIResponsesAssistantInputItem(item)` are `assistant`. All others are `client`. Unlike Chat, adjacent assistant items merge into one turn. Client items such as `additional_tools` separate them.

`openaiResponsesTurnToIR(turn, startIndex)` returns exactly one IR turn. Retain an empty turn when all assistant items are dropped to preserve the boundary between surrounding client turns.

### 1.2 programmatic-tooling.ts

`rejectProgrammaticOpenAIResponsesPayload(payload)` collects `tools` and, for array `input`, the `additional_tools` and `tool_search_output` entries' `tools`. Check in order. Both errors are `TranslateInputException`:

| Condition | Message |
|---|---|
| Any tool satisfies `hasProgrammaticCaller` or `tool_choice` is an object with `type: "programmatic_tool_calling"` | `Programmatic OpenAI Responses tooling cannot be translated.` |
| Any tool satisfies `hasDeferredTool` | `Deferred OpenAI Responses tooling cannot be translated.` |

`hasProgrammaticCaller(tool)` requires an object with `type` equal to `programmatic_tool_calling`, an `allowed_callers` array containing `programmatic`, or a `tools` array with a recursively matching element. `hasDeferredTool(tool)` requires `defer_loading` exactly true or a recursive match. Non-objects return false.

`rejectProgramCaller(item)` raises an error when an item's `caller` key holds an object with `type: "program"`. The error is `Cannot translate <type> '<call_id>' with a program caller.`. If `call_id` is missing use `'undefined'`. A null item throws a native `TypeError` with `Cannot use 'in' operator to search for 'caller' in null`.

### 1.3 Assistant item

`assistantItems(items)` first applies `rejectProgramCaller` to each item, then proceeds as follows:

| type | IR |
|---|---|
| `message` | Message with content as below. Preserve empty arrays as empty content. A role other than `assistant` raises an error (unreachable after partitioning) with `Invalid assistant message role '<role>'.` |
| `reasoning` | Take nonempty text separately from `summary` and `content`. Drop the entire item if both are empty, otherwise emit the nonempty fields. `content` may be null or missing. Missing `summary` throws a native `TypeError` (`reading 'flatMap'`). Exclude `encrypted_content` and `id` from IR |
| `function_call` | `call_id`, `name`, string `namespace`, `arguments` |
| `custom_tool_call` | `call_id`, `name`, string `namespace`, `input` |
| Other | `unsupportedItem` |

`assistantContent(message)` produces one text part for text, including empty strings. In arrays, `input_text` and `output_text` yield text and `refusal` yields refusal. Other values raise `Cannot translate <type> assistant content.`

`unsupportedItem(item)` raises `Invalid input item: <JSON>`. Use compact JSON, preserve raw number spelling and recursively replace `LazyText` with the string `<lazy-text>`.

### 1.4 Client item

`clientItems(items, startIndex)` first applies `rejectProgramCaller` to each item, then proceeds as follows:

| type | IR |
|---|---|
| `message`, role `user` | User message via `userContent(content)` |
| `message`, role `system` or `developer` | Same-role message via `textPartsToIR(message)` |
| `message`, other roles | Raise `Invalid role '<role>' in input message.` |
| `agent_message` | Use the result of `lowerOpenAIResponsesAgentMessageContent(item)` as a user message. On failure raise an error with its `message` and `param` |
| `function_call_output` with null or missing `call_id` | Use the result of `lowerOpenAIResponsesStandaloneToolOutputContent(item, index in input)` as a user message. Handle failure as above |
| `function_call_output` | `{type: "tool_result", call_id, output, tool_kind: "function", is_error?}` |
| `custom_tool_call_output` | As above with `tool_kind: "custom"` |
| `additional_tools`, `tool_search_output` | Produce no item. Section 1.6 reads the declarations |
| Other | `unsupportedItem` |

Emit `is_error` as true only when `status` is exactly `incomplete`.

`userContent(content)` yields an empty array for empty text, one text part for nonempty text and applies `userContentPart` to each array element.

| part | IR |
|---|---|
| `input_text`, `output_text` | text |
| `input_image` | `{type: "image", image: imageMedia(part), detail?}`, including detail when non-null |
| `input_file` | `{type: "file", file: fileMedia(part), filename?}`, including filename when a string |
| `input_audio` | Use a Text `audio_url` with absent `file_id` as URL media, or a string `file_id` with absent `audio_url` as file media. Preserve empty strings and data URLs. Null counts as present. Otherwise raise `An OpenAI Responses input_audio requires audio_url or file_id.` |
| Other | An `undefined` element. The reader accepts it. The C target later throws a native `TypeError` with `Cannot read properties of undefined (reading 'type')` |

`imageMedia(part)` uses a Text `image_url` to produce `{source_kind: "url"}`, otherwise a string `file_id` to produce `{source_kind: "file"}`, otherwise raises `An OpenAI Responses input_image requires image_url or file_id.`

`fileMedia(part)` checks in order for `file_id` (string, `file`), `file_url` (Text, `url`) and `file_data` (Text, `data`), otherwise raises `An OpenAI Responses input_file requires file_id, file_url, or file_data.`

`textPartsToIR(message)` yields an empty array for empty text. Arrays accept only `input_text` and `output_text`, otherwise raise `Invalid '<type>' content part in <role> message. Only 'input_text' content parts are supported in <role> messages on this model.`

`toolResultContent(output)` passes text through. In function and custom tool arrays, handle `input_audio`, `input_image` and `input_file` as above. For all others take `text` as a text part.

### 1.5 Settings

`openaiResponsesSettingsToIR(payload)` in output order:

| IR | Source | Condition |
|---|---|---|
| `stream` | `stream` is exactly true | Always |
| `temperature`, `top_p`, `presence_penalty`, `frequency_penalty`, `max_output_tokens` | Same name | Present, including null |
| `output_format` | `text.format` | Non-null |
| `metadata`, `store`, `service_tier`, `parallel_tool_calls` | Same name | Present, including null |
| `reasoning_effort`, `reasoning_summary` | `reasoning.effort`, `reasoning.summary` | Non-null |
| `prompt_cache_key`, `prompt_cache_retention` | Same name | Present, including null |
| `prompt_cache_options` | Take only present `mode` and `ttl` | Present. Null throws a native `TypeError` (`reading 'mode'`) |
| `safety_identifier`, `user` | Same name | Present, including null |
| `logprobs` | For `include` use null for null, otherwise test membership of `message.output_text.logprobs` | `include` present |
| `top_logprobs` | Same name | Present, including null |
| `verbosity` | `text.verbosity` | Non-null |

When `text.format` is `json_schema` and `format.json_schema` is an object, spread all its fields first (supporting Chat's nested form), then set `type: "json_schema"` and override with the format's own string `name`, string `description`, object `schema` (including arrays) and present `strict` (preserving null). Spread keys retain their first positions. Other formats retain only `type`.

### 1.6 Tool declarations

`toolInventories(payload)` combines `tools` with the `input` array's `additional_tools` and `tool_search_output` entries' `tools` in order.

`toolGroupToIR(tool)`:

- `namespace` applies `toolToIR(child, tool.name)` to each child. Children other than function or custom raise `Cannot translate non-callable child in namespace '<name>'.`. For a nonempty group description and nonempty child description use `<group>\n\n<child>`. For an empty child description use the group's. If the group description is empty, keep the child's unchanged, including an empty string. A nonempty group with null child description yields `<group>\n\nnull`.
- `function`, `custom` use `toolToIR(tool)`.
- Other types raise `Cannot translate OpenAI Responses tool type '<type>'.`

`toolToIR(tool, namespace?)` emits `type`, `name`, `namespace?` and non-null `description`. For a missing namespace take the tool's own string `namespace`. Functions also include non-null `parameters` and `strict`. Custom tools also include `format` if present. Accept `text` or `grammar` with string `definition` and `syntax`. Others yield `unrecognized`. Null format throws a native `TypeError` (`reading 'type'`).

`latestDeclarations(tools)` deduplicates by `[type, namespace, name]`, keeping the first position and last contents.

`openaiResponsesToolsToIR(payload)` writes deduplicated declarations to `tools` when nonempty. For non-null `tool_choice` write the result of `toolChoiceToIR`. Convert `tool_choice` even without declarations.

### 1.7 tool_choice

`toolChoiceToIR(payload, choice, declarations)`:

| choice | Result |
|---|---|
| `auto`, `none`, `required` | Unchanged |
| Other strings | Raise `Cannot translate OpenAI Responses tool choice '<choice>'.` |
| `allowed_tools` | See below |
| `function`, `custom` | `selectionToIR`. Declaration is optional |
| Other types | Raise `Cannot translate OpenAI Responses tool choice type '<type>'.` |

Check `allowed_tools` in order:

1. If mode fails `isAllowedToolsMode` or `tools` is not an array, raise `Cannot translate malformed allowed_tools mode or tools array.`
2. Expand each selector into zero or more via `selectorOf`.
3. Each result must match a declaration by type, namespace and name or raise `Cannot translate allowed_tools selector '<name>' without a matching callable declaration.`
4. If mode is `required` and the result is empty, raise `Cannot translate required allowed_tools with an empty callable subset.`

`selectorOf(payload, selector, declarations)` when `type` differs from `namespace` returns `[selectionToIR(requireCallableSelector(selector), declarations)]`. For `namespace`:

- If `name` is not a string or keys other than `type` and `name` exist, raise `Cannot translate namespace selector extensions.`
- If no namespace declaration matches the name, raise `Cannot translate group selector '<name>' without a matching declaration.`
- Otherwise expand to all declarations in that namespace in declaration order.

`requireCallableSelector(selector)` (`allowed-tools.ts`) requires an object whose `type` is `function` or `custom` and whose `name` is a string, with no extra keys (even keys valued `undefined`). Otherwise raise `Cannot translate an allowed_tools selector that is not a function or custom tool.`. Return the original reference.

`selectionToIR(selection, declarations)` splits combined notation back into namespace and name, considering only declarations of the same type:

1. If an unnamespaced declaration matches the name, return the selection.
2. Find declarations satisfying `name === "<ns>.<tool>"` or `"<ns>__<tool>"`. If none match, return the selection.
3. If their identities differ, raise `Cannot translate ambiguous tool selector '<name>'.`
4. Return `{type, name, namespace}`.

## 2. as-source: Round-trip

### 2.1 Carrier

The sidecar is a reasoning item at the end of the turn. `createOpenAIResponsesSidecarItem(id, data)` returns `{type: "reasoning", id, summary: [], encrypted_content: data}` and the writer adds `status: "completed"`.

| Symbol | Behavior |
|---|---|
| `isOpenAIResponsesEncryptedReasoning(item)` | `reasoning` with a string `encrypted_content`, including an empty string |
| `findOpenAIResponsesSidecarOccurrences(turn)` | One entry per such item. `withoutSidecar()` returns a new array removing `encrypted_content` from that item. Remove the entire item if its `summary` is empty and `content` is null, missing or empty |
| `responsesMessageTextGroup(part)` | `input_text` and `output_text` use their own names as channels with field `text`. `refusal` uses channel `refusal` and field `refusal`. Others have no mapping |
| `responsesReasoningTextGroup(part)` | Channel `text`, field `text` |
| `collectOpenAIResponsesTextPlacements(turn)` | Register each message with array content by channel. Register reasoning `summary` and present `content` separately without merging them. Null `content` throws a native `TypeError` with `parts is not iterable` |

`collectOpenAIResponsesReplayContents(turn)` collects per item, preserving `LazyText`. Collect message text content or text merged by channel, merged reasoning `summary` text and merged `content` text (skip fields without parts), `arguments`, `input` and the `image_generation_call` item's Text `result`.

### 2.2 Digest material

`computeOpenAIResponsesTurnDigest` and `verifyOpenAIResponsesTurnDigest` both use `responsesTurnDigestMaterial(turn, version)`. Convert each item to material, then group and sort via `replayMaterialsByType`.

| version | Includes `status` | Grouping |
|---|---|---|
| 1, 2 | Yes | By `type` |
| 3 | Yes | `responsesToolCallBucket` |
| 4 | No | `responsesToolCallBucket` |

`responsesToolCallBucket(material)` groups both call kinds under `tool_call`, preserving their relative order. Other items use `type`.

Key order for `replayItemMaterial(item, includeStatus)` follows. Include `status` from `replayItemStatus` if present, including null:

| type | material |
|---|---|
| `reasoning` | `type, status?, summary, content`. The last two are strings merged by `concatenateResponseText`, defaulting to empty strings |
| `message` | `type, status?, content: responseMessageMaterials(content)`. Exclude role and phase |
| `function_call` | `type, status?, call_id, name, namespace?, arguments`, including namespace whenever present, even null |
| `custom_tool_call` | As above with `input` last |
| `image_generation_call` | `type, status?, result?` |
| Other | `type, status?` |

`responseMessageMaterials(content)` maps a string to `[["output_text", [{type: "output_text", text}]]]`, equivalent to one `output_text` part. For arrays, merge by channel, append `{type}` for each part without a text channel and group by type via `replayMaterialsByType`. An empty array yields `[]`.

Exclude `id`, `encrypted_content`, `annotations` and `phase` from the digest. Material uses fixed key order independent of item key order.

Complete examples for all versions use this turn:

```json
[{"status":"completed","input":"x","namespace":"n","name":"k","call_id":"1","type":"custom_tool_call","id":"i"},
 {"status":"completed","arguments":"{}","namespace":"n","name":"f","call_id":"2","type":"function_call"},
 {"content":[{"text":"c","type":"reasoning_text"}],"summary":[{"text":"s","type":"summary_text"}],"status":"incomplete","type":"reasoning"},
 {"content":[{"refusal":"r","type":"refusal"},{"text":"o","type":"output_text"}],"status":"completed","role":"assistant","type":"message","phase":"commentary"}]
```

Versions 1 and 2, digest `5bd8d9ed8a3fa182`:

```json
[["custom_tool_call",[{"type":"custom_tool_call","status":"completed","call_id":"1","name":"k","namespace":"n","input":"x"}]],["function_call",[{"type":"function_call","status":"completed","call_id":"2","name":"f","namespace":"n","arguments":"{}"}]],["message",[{"type":"message","status":"completed","content":[["output_text",[{"type":"output_text","text":"o"}]],["refusal",[{"type":"refusal","refusal":"r"}]]]}]],["reasoning",[{"type":"reasoning","status":"incomplete","summary":"s","content":"c"}]]]
```

Version 3, digest `3c59a2d1f8947c08`:

```json
[["message",[{"type":"message","status":"completed","content":[["output_text",[{"type":"output_text","text":"o"}]],["refusal",[{"type":"refusal","refusal":"r"}]]]}]],["reasoning",[{"type":"reasoning","status":"incomplete","summary":"s","content":"c"}]],["tool_call",[{"type":"custom_tool_call","status":"completed","call_id":"1","name":"k","namespace":"n","input":"x"},{"type":"function_call","status":"completed","call_id":"2","name":"f","namespace":"n","arguments":"{}"}]]]
```

Version 4, digest `6397fb5de4a7144d`:

```json
[["message",[{"type":"message","content":[["output_text",[{"type":"output_text","text":"o"}]],["refusal",[{"type":"refusal","refusal":"r"}]]]}]],["reasoning",[{"type":"reasoning","summary":"s","content":"c"}]],["tool_call",[{"type":"custom_tool_call","call_id":"1","name":"k","namespace":"n","input":"x"},{"type":"function_call","call_id":"2","name":"f","namespace":"n","arguments":"{}"}]]]
```

`verifyOpenAIResponsesTurnDigest.json` covers all four versions for each turn. Route vector entries named `sidecar v<version> …` check the entire restoration path. A digest from a version with different material causes a switch to IR.

## 3. as-source: IR to events

### 3.1 openaiResponsesSourceProtocol

| Member | Value |
|---|---|
| `name` | `openaiResponses` |
| `read` | `readOpenAIResponsesRequest` |
| `sidecarRecognition` | inspect, verify and collectCandidates from Section 2 |
| `writeError(error)` | `{body: openaiResponsesErrorEventOf(error)}`, leaving status unchanged |
| `writeEvents(payload, records, roundTrip)` | Generate the response ID first, then call the writer with `echoedTools` only for a nonempty filtered list of original top-level function, custom and namespace declarations in order. Pass non-null `echoedToolChoice` independently |

`createRandomOpenAIResponsesResponseId()` concatenates `resp_` with the first 24 characters of `randomUUID` after removing hyphens. Generate the ID when calling `writeEvents`, before any item IDs.

### 3.2 Output shape

`writeOpenAIResponsesEvents(records, options)`. Append `sequence_number` to each event, incrementing from zero. Emit no done frame.

Key order for `response(state, status, usage)`:

```
id, object: "response", created_at, model, status, output, usage, error: null,
incomplete_details, service_tier?, tools?, tool_choice?
```

`output` contains the `outputItem` of every opened unit plus the sidecar. `incomplete_details` is non-null only for status `incomplete`. Use `{reason: "content_filter"}` for finish reason `content_filter`, otherwise `{reason: "max_output_tokens"}`.

### 3.3 Output unit

Each output unit corresponds to one wire output item. Map IR structures to units as follows:

| IR | unit kind |
|---|---|
| reasoning, function_call, custom_tool_call item | One unit of the same name per item |
| Consecutive text and refusal parts in a message | One `message` unit |
| Image part in a message | One `image` unit separating text on either side |
| Audio part in a message | Convert directly to audio events without a unit. Also separates text |
| Empty message item | No unit |

Unit fields (`ResponsesOutputUnit`) include `path`, `parts` (ordered part paths), `contentOrdinals` (allocator for `content_index` starting at zero in part opening order), `annotationProgress`, `coordinateIndexes`, `pendingText` (text fragments arriving before opening), `opened`, `outputIndex`, `id`, `callId`, `status` and emitted state. Messages and reasoning use `contentState` and calls use `toolContentState`.

Global state includes `outputUnits` (in opening order, indexed by `output_index`), `pending` (`createIRUnitQueue`), `units` (`createIRUnitRegistry`), `messageUnits` (message item index to unit list), `logprobGroups`, `logprobOwners`, `partTypes`, `pendingEnds`, `nativeState` and `finishReason` initially set to `stop`.

### 3.4 Main loop

Input passes through `consumeIRRecords`. For each record:

| Order | Record | Action |
|---|---|---|
| 1 | `error` | Emit `openaiResponsesErrorEventOf(error)` (with `sequence_number`) and stop. Omit `response.failed` |
| 2 | Write `model` | Update model and continue |
| 3 | `start` | See below |
| 4 | Before start | Ignore. Items initialized before start remain unregistered |
| 5 | `choice_end` | See 3.8 |
| 6 | Other | In order, run `registerUnits`, register appended text, run `openPendingUnits`, process write events for open units, logprobs, `part_end`, `item_end`, audio deltas and `finish` |

On `start`, missing accumulated `model` throws `TypeError` with `Responses output requires an IR model before start`. Use `options.id` for the ID or the record's `id` if absent. Keep IDs starting with `resp_` and regenerate others. Resolve `created_at` from the record, options, then current time in seconds. Emit `response.created` and `response.in_progress` with status `in_progress` and the accumulated usage or null.

Later usage writes emit no events and appear only in the terminal event.

### 3.5 Registration

`registerUnits(record, state)` handles only initialization:

- For paths starting with `choices` and a nonzero index, throw `Error` with `Responses cannot represent multiple choices`.
- For `logprobs[g]`, if `textPartLogprobMetadata` returns a result, record the bidirectional mapping between part path and group. Ignore `choice` scope.
- For items, create and enqueue a unit when `initializedType` is reasoning or a call. Messages create none here.
- For parts other than text, refusal, image or audio, throw `TypeError` with `Responses part initialization requires a content part`. For text and refusal, create and enqueue a message unit if the message has none or the preceding part was neither text nor refusal. Otherwise join the last unit. Also register the part path with that unit. Images create image units. For audio record only the type.

Look up units via `units.forRecord` from the innermost path outward.

Emitted state is an array `nativeState` indexed by `output_index`. Messages use `{content?: [{text} or {refusal}]}` indexed by `content_index`, leaving holes for parts without text. Reasoning uses `{summary?: [{text}], content?: [{text}]}`, inserting keys on first text. Calls start with `{arguments}` or `{input}` upon opening. Images leave holes. Set the length to the unit count before computing the sidecar. Key order has no effect on the sidecar, as explained in the Chat specification 4.5.

**Text registration.** For appends to non-image units, immediately call `appendUnitText` if open. Otherwise use `provenanceSpanForAppend` to save fragments in `pendingText`. `appendUnitText` retrieves or creates emitted state by path, then calls `appendEmittedField`. Internal errors (unreachable with valid IR) are `Responses refusal state has the wrong kind`, `Responses text state has the wrong kind`, `Responses reasoning text requires a native part`, `Responses tool text requires an opened native field` and `Missing Responses pending text`.

### 3.6 Opening units

`openPendingUnits(state, collector)` opens units from the queue head until the first blocked unit, keeping wire items in IR order:

- Message, reasoning and image units can open immediately.
- For calls, an empty name throws `TypeError` with `Completed tool calls require a name`. If `collector.valueOrAbsent(call_id)` is `undefined` (ID pending and item still open), stop. All subsequent units wait too.

On opening, allocate `output_index` and put emitted state in `nativeState[output_index]` (a hole for images). First emit `response.output_item.added`, then events to replay current content:

| kind | added item | Replay events |
|---|---|---|
| message | `{type, id, role: "assistant", status: "in_progress", content: []}` | For each part emit `response.content_part.added`, one `delta` for nonempty text and one `annotation.added` per existing citation |
| reasoning | `{type, id, status, summary: [], content?: []}`, including content when the IR already has that field | Process `summary` before `content`, emitting `part.added` and nonempty `delta` per part |
| function_call | `{type, id, call_id, name, namespace?, arguments: "", status}` | `response.function_call_arguments.delta` if nonempty |
| custom_tool_call | `{type, id, call_id, name, namespace?, input: "", status}` | `response.custom_tool_call_input.delta` if nonempty |
| image | `{type: "image_generation_call", id, status, result: null}` | None |

Generate IDs in opening order via `createRandomOpenAIResponsesItemId(kind)`. When `call_id` is `IRAbsent`, generate an additional `fc_…` for the call ID after the item ID. Custom calls also use the `function_call` prefix. Omit null namespace. Register fragments during replay via `appendPendingText` (`replayTextProvenance`).

A single IR record can include initial structure such as a `reasoning` item's `summary: [""]`. Opening and replay therefore cover that record itself. Newly opened units emit no further write events for the same record (`justOpened`).

**Known defect to preserve.** If a unit's `part_end` or `item_end` has already been processed before opening, the corresponding done events never fire and `status` is missing. For example, a Chat upstream call never receives an `id` and text follows it. The message ends before the call and both open only when the call ends. Finally `finish` throws `TypeError` with `Responses output snapshot requires a terminal status`.

### 3.7 Events for open units

All events carry `item_id` and `output_index` in order `type, item_id, output_index, content_index or summary_index, …`. Reasoning events use `reasoningPartAdded`, `reasoningTextDelta`, `reasoningTextDone` and `reasoningPartDone`, choosing summary or content event names and index fields by field. `textOrRefusalPart(state, path)` selects the parts covered by the unit.

| Record | Event |
|---|---|
| initialize message part | `response.content_part.added` with part from `emptyContentPart`, either `{type: "output_text", text: "", annotations: [], logprobs: []}` or `{type: "refusal", refusal: ""}` |
| append text | `response.output_text.delta` with `delta` and `logprobs: []` |
| append refusal | `response.refusal.delta` |
| assign `annotations` or an element | Emit `response.output_text.annotation.added` per unprocessed IR citation with `annotation_index` equal to the number already emitted |
| initialize reasoning `summary[i]`, `content[i]` | `response.reasoning_summary_part.added` (`summary_index`, part `summary_text`) or `response.content_part.added` (`content_index`, part `reasoning_text`) |
| append reasoning | `response.reasoning_summary_text.delta` or `response.reasoning_text.delta` |
| append call | `response.function_call_arguments.delta` or `response.custom_tool_call_input.delta` |
| assign logprob token owned by an open message unit | `response.output_text.delta` with `delta: ""` and `logprobs: [token]`, preserving the token. Failure to satisfy `isIRTokenLogprob` throws `TypeError` with `Responses logprob token requires a token`. Refusal logprobs also use this event |
| Other | None. Renaming an open call appears only in done |

**Citation conversion.** `convertAnnotation` requires `source_kind` of `url` or `search_result`, non-null `source` and a present `output_text_range` to produce `{type: "url_citation", url, title: source_label ?? source, start_index, end_index}`, converting ranges via `utf16RangeToCodePoints`. Drop others. In `annotationProgress`, `seen` counts processed IR entries and `emitted` counts emitted entries. Shortening or replacing the IR list leaves prior emissions intact. Process only entries beyond `seen`. The done snapshot always recomputes from the final list, so it may differ.

**part_end:**

| part | Event |
|---|---|
| text | `response.output_text.done` (`text` and `logprobs` with all tokens for this part), then `response.content_part.done` |
| refusal | `response.refusal.done` (`refusal`), then `response.content_part.done` |
| image | Set status to `completed` and emit `response.output_item.done` |
| audio | `response.audio.done` for data and `response.audio.transcript.done` for a transcript when present |

The done part (`contentPart`) is `{type: "output_text", text, annotations, logprobs}` or `{type: "refusal", refusal}`.

Audio deltas use `response.audio.delta` or `response.audio.transcript.delta` with only `delta`. Audio events omit `item_id` and their content stays outside the response's `output`.

**item_end** (for all opened non-image units of this item):

1. For a function_call whose record lacks `status` and whose `arguments` is not a complete JSON object (`isCompleteJSONObject`), enqueue in `pendingEnds` without emitting done. Defer the decision to `choice_end`.
2. For reasoning, process `summary` then `content`, emitting `…_text.done` and `…part.done` per part.
3. For custom calls emit `response.custom_tool_call_input.done` with `input`. For functions emit `response.function_call_arguments.done` with `arguments` and `name`.
4. Set status to `incomplete` if the record's status is `incomplete`, otherwise `completed`. Emit `response.output_item.done`.

When a message item contains multiple message units, close them all in order at item end. The first message's done event can therefore follow events for a later image.

`outputItem(state, unit)` supplies the done item:

| kind | Shape |
|---|---|
| message | `{type, id, role: "assistant", status, content}` |
| image | `{type: "image_generation_call", id, status, result, output_format?}`. `IMAGE_OUTPUT_FORMATS` maps `image/png` to `png`, `image/jpeg` to `jpeg` and `image/webp` to `webp`. Omit other formats |
| reasoning | `{type, id, status, summary: [{type: "summary_text", text}], content?: [{type: "reasoning_text", text}]}` |
| custom_tool_call | `{type, id, call_id, name, namespace?, input, status}` |
| function_call | `{type, id, call_id, name, namespace?, arguments, status}` |

Use final accumulated name and namespace and the `call_id` determined at opening.

### 3.8 choice_end and finish

On `choice_end`, a nonzero choice throws `Responses cannot represent multiple choices`. Record `finishReason`, then process `pendingEnds` in insertion order:

1. `parseJSONObjectUnlessTruncated(arguments, finishReason === "length" ? truncated : complete)`. Malformed non-truncated arguments throw a JSON `SyntaxError` or `TypeError` with `Tool arguments require a JSON object` here.
2. `response.function_call_arguments.done`.
3. Set status to `incomplete` for length or `completed` otherwise, then emit `response.output_item.done`.

`finish`:

1. An empty `choices` array throws a native `TypeError` with `Cannot read properties of undefined (reading 'refusal_details')`.
2. If `refusal_details.category` is `cyber` or `bio`, emit `response.failed` with response status `failed` and `error` set to `{code: "<category>_policy", message}`, then stop. If explanation is null or empty after trimming, use `The upstream declined this request under the <category> policy category.` as the message, otherwise use explanation. Omit the sidecar.
3. For IR status `completed` and finish reason `content_filter`, set final status to `incomplete`. Otherwise use IR status.
4. Compute `outputItem` for all units and obtain the digest. Run `toOpenAIResponsesInputAssistantTurn` and await `encodeSidecar(0, …)`.
5. For sidecar item `{type: "reasoning", id, summary: [], encrypted_content, status: "completed"}`, emit `response.output_item.added` then `response.output_item.done` with identical item content and `output_index` equal to the unit count.
6. Emit `response.completed` or `response.incomplete` with the sidecar in `output` and final usage or null.

Internal checks unreachable with valid IR, all throwing `TypeError`, for reference:

- `Responses output unit has no item ID`
- `Responses output unit has no output index`
- `Responses output unit has no item index`
- `Responses content unit requires a message item`
- `Responses message output supports only text and refusal parts`
- `Responses logprob group <n> is missing`
- `Responses image unit requires a message item`
- `Responses image unit requires an image part`
- `Responses image unit can only complete`
- `Responses reasoning unit requires a reasoning item`
- `Responses tool unit has no call ID`
- `Responses tool unit has the wrong IR item`
- `Responses pending function unit requires a function item`

Another `Error` has message `Responses tool opening requires a tool unit`. Corresponding unreachable reader checks throw `TypeError` with `Responses image state is invalid`, `Responses audio state is invalid` or `Responses content part state is invalid`, and `Error` with `Responses metadata did not establish response identity`.

## 4. as-target: IR to request

### 4.1 openaiResponsesTargetProtocol

`name` is `openaiResponses`. There is no `unspillLazy`. `readError` is `readOpenAIResponsesErrorBody`.

`write(request, turns)` runs `assignCallIds(turns, callsOf, {maxGeneratedCallIdLength: RESPONSES_MAX_CALL_ID_LENGTH})` with the constant set to 64, limiting only generated IDs, then `openaiResponsesPayloadFromSegments`. Context is `undefined`. IR reaching this point has no namespaces, so skip flat name allocation and root schema rewriting. `callsOf(piece)` gives `{callId, name}` for both call kinds in restored turns.

`openaiResponsesPayloadFromSegments(request, turns)` expands restored turn items unchanged and passes IR segments through `openaiResponsesConversationFromIR(turns, leading)`. The result contains the header, `input` and optional `instructions`. `readEvents` ignores context and passes frames and the reader to Section 5.

### 4.2 Conversation

`openaiResponsesConversationFromIR(turns, leading)` returns `{instructions?, input}`. Only when `leading` is true and the segment's very first client item is `instruction`, promote it to `instructions` by concatenating its text, possibly yielding an empty string. Empty turns have no effect. An assistant turn stops promotion. Promote at most one item per segment.

`clientItem(item)`:

| IR | wire |
|---|---|
| `instruction` | `{type: "message", role: "system", content}` |
| message, `system`, `developer` | Same role |
| message, `user` | See below |
| `tool_result` | `function_call_output`, or when `tool_kind` is `custom` use `custom_tool_call_output`, with shape `{type, call_id, output, status?}` |

For the first two cases use text for exactly one part, otherwise an array of `input_text` parts (empty for no parts). For user content use text for exactly one text part, an empty string for no parts, otherwise an array of `userContent` results.

Always write `status` for functions, using `is_error` to choose `incomplete` when true and `completed` otherwise. For custom tools write it only if `is_error` is present.

`toolResultOutput(output)` preserves text and converts arrays element by element, keeping empty arrays empty.

`assistantItems(items)` converts one to one in order:

| IR | wire |
|---|---|
| message | `{type, role: "assistant", content}`. If all parts are empty text (including zero parts), content is an empty string. Otherwise use an array of `output_text` and `refusal` parts. `output_text` has only `text` as payload |
| reasoning | `{type, id?, summary: [{type: "summary_text", text}], content?}`, with an empty array when summary is absent |
| function_call | `{type, call_id, name, arguments: arguments ?? "{}", status: "completed"}` |
| custom_tool_call | `{type, call_id, name, input, status: "completed"}` |

### 4.3 Content

`inputContent(media, detail)` yields `{type: "input_image", …, detail?}` and `fileContent(media, filename)` yields `{type: "input_file", …, filename?}`. Include detail and filename when non-null.

| source_kind | image | file |
|---|---|---|
| `url` | `image_url` | `file_url` |
| `file` | `file_id` | `file_id` |
| `data` | `image_url` preserves data URLs, otherwise prepend `data:application/octet-stream;base64,` | `file_data` unchanged |
| `base64` | `image_url` is a data URL with default MIME `application/octet-stream` | `file_data` is a data URL when `media_type` exists, otherwise verbatim |

`userContent(item)` maps text to `input_text`. For user and tool audio, emit `input_audio` in place. Apply the image rules above with `audio_url` in place of `image_url`, preserving `file_id` and lazy data. Audio has no detail field.

`documentContent(document)`:

- For a media source with title and context both null or missing, use a single `fileContent` with the document's cache.
- Otherwise emit `documentOpening` as `input_text`, then the body (file for media, `input_text` for text, individual conversions with each part's own cache for content, applying `documentImage` first for images), then `DOCUMENT_CLOSE_TAG` as `input_text` with the document's cache.

`withDocumentCache(part, cache)` leaves missing cache unchanged, appends `prompt_cache_breakpoint: null` for null and `prompt_cache_breakpoint: {mode: "explicit"}` otherwise. Drop `ttl`.

### 4.4 Header

`openaiResponsesHeaderFromIR(request)` uses order settings, `stream: true`, `tools`, `tool_choice`. With no tools omit both tool fields, even for `required`.

`toolFromIR(tool)` maps functions to `{type, name, description?, parameters, strict}` with `strict` defaulting to false and custom tools to `{type, name, description?, format?}` with flat grammar `{type, definition, syntax}`, first applying `requireKnownCustomToolFormat`. `normalizeParameters(schema)` returns `{type: "object", properties: {}}` for missing input. If `type` is `object` and `properties` is absent, append `properties: {}`. Otherwise retain the original reference.

`toolChoiceFromIR(choice)` preserves strings, maps `allowed_tools` to `{type, mode, tools: [{type, name}]}` and maps selectors to `{type, name}`.

`openaiResponsesSettingsFromIR(settings)` in output order. Emit all fields when present, preserving null:

| wire | IR |
|---|---|
| `max_output_tokens` | `max_output_tokens`, falling back to `max_visible_output_tokens` if absent |
| `temperature`, `top_p`, `presence_penalty`, `frequency_penalty`, `metadata` (copy), `store`, `service_tier`, `parallel_tool_calls` | Same name |
| `reasoning` | `{effort?, summary?}` if at least one field exists. For effort use `reasoning_effort`, otherwise convert `reasoning_budget` via `reasoningEffortForBudget` |
| `prompt_cache_key`, `prompt_cache_retention`, `prompt_cache_options` (copy), `safety_identifier`, `user` | Same name |
| `include` | Map `logprobs` null to null, true to `["message.output_text.logprobs"]` and false to `[]` |
| `top_logprobs` | Same name |
| `text` | `{verbosity?, format?}` if at least one field exists |

`json_schema` uses format `{type, name: name ?? "response", schema, description?, strict?}`. For missing schema `requireSchema` raises `Cannot translate json_schema response format without a schema.`. Other formats yield `{type}`. Drop `stop`, `seed`, `top_k`, `choice_count` and `reasoning_budget_dynamic`.

### 4.5 assistant-turn.ts

`openaiResponsesLazyRestoreSchema` is defined as follows:

```
items: { fields: {
  content: { text, items: { fields: { text, refusal } } }
  summary: { items: { fields: { text } } }
  input: true
} }
```

`arguments` is excluded.

`toOpenAIResponsesInputAssistantTurn(turn, state)` applies `toOpenAIResponsesInputItem` to each item, removes null results and aligns state by source index. The resulting state length equals the item count. Source holes remain holes. Shallow-copy state for converted items (different references), otherwise reuse the reference.

Referenceable fields (`OpenAIResponsesItemRule`, all text) include message `content` (a string or part `text` and `refusal`), reasoning `summary[].text` and `content[].text`, function_call `arguments` and custom_tool_call `input`. Other items have no state.

## 5. as-target: Events to IR

`readOpenAIResponsesEvents(frames, {roundTrip})`. Produce only choice 0. Call `drain` only after processing each event. If processing throws, discard that event's records.

### 5.1 Stream state machine

| State | Event | Action |
|---|---|---|
| Any | done frame | `Error` with `Responses done arrived without a terminal response` |
| Any | EOF | `Error` with `Responses stream ended without a terminal response` |
| Any | Any event | Pass to `createOpenAIResponsesEventAccumulator` first. Its errors take precedence |
| Any | `error` | Yield an `error` record (`openaiResponsesErrorFromEvent`) and stop |
| Any | `response.failed` with error code other than `bio_policy` or `cyber_policy` | Yield an `error` record (`openaiResponsesErrorFromFailed`) and stop. For null `error` use `{message: "Response failed due to unknown error."}` |
| Before start | Event without a `response` key | `Error` with `Responses event arrived before the initial response envelope` |
| Any | Has a `response` key | Run `responseMetadata` and start if needed. For `response.completed`, `response.incomplete` or `response.failed` run 5.5 and stop reading upstream |
| Started | Other | Follow 5.3 |

`responseMetadata(response)` in order:

1. Require strings for `id` and `model`, otherwise throw `TypeError` with `Responses response envelope requires an id` or `Responses response envelope requires a model` respectively.
2. Record both on first encounter and assign `model`. A subsequent model change throws `TypeError` with `Responses response model changed from <old> to <new>`. Allow and ignore ID changes.
3. Assign string `service_tier`.
4. For non-null `usage` run `ir.usage(usageToIR(usage))`.

To start, call `ir.choice(0)` then emit `start`. Use the first response ID as `id`. If `created_at` is readable as a safe integer, write `created`. Record order is model, service_tier, usage, choice, start.

### 5.2 Item state

`items` is keyed by `output_index`. `ResponsesItemState` contains `outputIndex`, `id`, `type`, `namespace?` (at opening), `item?` (IR handle), `parts` (`content_index` to part state), `reasoning` (one target list each for `summary` and `content`), `logprobs`, `closed`, `fieldState` and `toolText?`.

`openItem(outputIndex, item)`:

1. A duplicate index throws `Error` with `Duplicate Responses output_item.added at index <i>`.
2. A non-string `itemId(item)` throws `TypeError` with `Responses output items require an id`. A null item throws a native `TypeError` first.
3. `irItemSeed(item)` maps `message` and `image_generation_call` to empty messages and `function_call` and `custom_tool_call` to `{type, call_id?, name, namespace?, arguments or input: ""}`, preserving null namespace. Other types (including reasoning) have no seed. Create the IR item immediately if a seed exists.
4. Initialize `fieldState` to `{content: []}` for messages, `{summary: []}` for reasoning and `{}` for calls. Store in `outputState[outputIndex]`. Leave holes for other types.
5. Calls set `hasTools`.

Number IR items in opening order, which may differ from `output_index`. Keep items without IR representations (such as `web_search_call`) only in the native turn and ignore their events.

`requireItem(outputIndex)` throws `Error` with `Responses event arrived before its output item at index <i>` for unknown items or `Responses event arrived after output item <i> closed` for closed items.

`requireNonNegativeIndex(label, value)` is `requireNonNegativeSafeJsonInteger(value, "Responses <label>")` with labels `output_index`, `content_index`, `summary_index`, `annotation_index`, `start_index` and `end_index`.

### 5.3 Event dispatch

| Event | Action |
|---|---|
| `response.output_item.added` | `openItem` then `reconcileItem` |
| `response.output_item.done` | `requireItem`, `reconcileItem`, `closeItem` |
| Four audio events | See 5.6 |
| Other events with an `output_index` key | Run `requireItem`. Apply the next table only if `item` exists or the type is reasoning. Check item existence even for unknown types |
| Other | Ignore |

| Event | Action |
|---|---|
| `response.content_part.added`, `.done` | Run `reconcilePart(state, content_index, part)`. For done on a message, end the part. Ignore items other than message or reasoning |
| `response.reasoning_summary_part.added`, `.done` | For `summary[summary_index]` run `reconcileAppend(part.text)` |
| `response.output_text.delta` | Run `ensureOutputTextPart(…, [])`, append nonempty deltas and, if `logprobs` exists, run `appendLogprobs` |
| `response.output_text.done` | Same ensure, then `reconcilePartText(text)`. If `logprobs` exists, run `reconcileLogprobs`. Leave the part open |
| `response.refusal.delta`, `.done` | Run `ensureRefusalPart`, then append or `reconcileAppend(refusal)` |
| `response.output_text.annotation.added` | The part must already be output_text, otherwise throw `TypeError` with `Responses output-text annotation requires an output-text part`. Run `reconcileAnnotation` |
| `response.function_call_arguments.delta`, `response.custom_tool_call_input.delta` | Run `ensureToolText`. A mismatch with the item type throws `TypeError` with `Responses tool delta does not match its native item`. Append if nonempty |
| Corresponding `.done` | On mismatch raise `Responses tool completion does not match its native item`. Run `reconcileAppend` |
| `response.reasoning_summary_text.delta`, `.done` | Run `ensureReasoningText(summary, summary_index)`, then append or reconcile |
| `response.reasoning_text.*`, `response.reasoning.*` | As above with `content` and `content_index` |

Never check `item_id`. Appending after part end triggers the collector's `output IR write targets a closed part: …`.

### 5.4 Creation and reconciliation

Reconcile snapshots (full values in added, done and terminal events) with streamed content. Only completion is allowed.

**`reconcileAppend(target, snapshot)`** returns the final text:

| Order | Condition | Result |
|---|---|---|
| 1 | Snapshot is not a string | `TypeError` with `Responses text snapshot must be a string at <path JSON>` |
| 2 | Empty snapshot and nonempty current value | Keep the current value |
| 3 | Equal | Unchanged |
| 4 | No current value | Initialize to an empty string, then append |
| 5 | Snapshot lacks the current value as a prefix | `TypeError` with `Responses snapshot cannot replace streamed text at <path JSON>` |
| 6 | Empty current value | Append with provenance |
| 7 | Other | Invalidate and detach field state. Append the suffix without a fragment ID. The field becomes literal in the sidecar |

Path JSON is the absolute IR path encoded as compact JSON.

**`reconcileAssign(target, snapshot)`** ignores `undefined` snapshots. Assign if no current value exists. Leave unchanged if `deepEqual` matches, otherwise throw `TypeError` with `Responses snapshot conflicts with streamed value at <path JSON>`.

**`appendTextAtom(target, text)`** calls `appendReadField` when field state exists and includes the resulting ID. Otherwise omit the ID.

| Function | Behavior |
|---|---|
| `ensureToolText(state)` | A missing item or non-call throws `TypeError` with `Responses tool text requires a tool item`. Create field state and target on first use |
| `ensureReasoningText(state, field, index)` | A non-reasoning item throws `TypeError` with `Responses reasoning text requires a reasoning item`. On first use create IR item `{type: "reasoning"}`. Use `ensure` to set the field to `[]`. An index greater than the existing count throws `Responses <field> index is not contiguous`. On equality initialize to an empty string |
| `ensureMessagePartSlot(state, index, create)` | A non-message item throws `Responses content part requires a message item`. An index gap throws `Responses content indexes must be contiguous`. Create when the index equals the existing count |
| `createMessageTextProvenance(owner, index, path)` | Create field state for the part and attach it to `content[index]` |
| `ensureOutputTextPart(state, index, annotations)` | New parts use `{type: "text", text: "", annotations?: []}`. Omit the annotations key for an `undefined` argument. A different existing part type throws `Responses content part type changed from <old> to output_text` |
| `ensureRefusalPart(state, index)` | As above with `… to refusal` |
| `reconcilePartText(part, snapshot)` | Run `reconcileAppend` and maintain `part.text` and the coordinate index. If the result lacks the old value as a prefix, throw `Responses output text state cannot move backwards` (unreachable) |

A reasoning item containing only encrypted content therefore produces no IR item. The first readable text determines the reasoning item's IR position, potentially after a message with a higher `output_index`.

**`reconcilePart(state, index, part)`**:

- Message: For `output_text` reconcile text, `annotations` and `logprobs` in order. For `refusal` reconcile text. Other types throw `TypeError` with `Responses message cannot contain <type>`.
- Reasoning: Reconcile `reasoning_text` into `content`. Others throw `Responses reasoning cannot contain <type>`.
- Ignore other items.

**`reconcileItem(state, item)`** first calls `validateSnapshotIdentity`. Check in order, all throwing `TypeError`:

- `Responses output item type changed from <old> to <new>`
- `Responses output item id changed from <old> to <new>`
- `Responses output item namespace changed from <old> to <new>`, calls only, displaying missing values as `undefined`

Then:

| type | Action |
|---|---|
| reasoning | Require an array `summary` or raise `Responses reasoning snapshot requires summary`. Reconcile `summary` entry by entry, then `content` if present |
| message | Require an array `content` or raise `Responses message snapshot requires content`. Run `reconcilePart` per entry. A length below the existing part count causes no error |
| function_call | Reconcile `call_id` and `name` by assignment and `arguments` by append |
| custom_tool_call | Reconcile `call_id`, `name` and `input` |
| image_generation_call | Ignore null `result`. On first use create an image part with `media_type` set to `image/<output_format>` for a non-null format. Subsequently reconcile `data` and `media_type`. `output_format` may arrive late |
| Other | Ignore |

**`closeItem(state, snapshot)`**:

1. End the IR item if present. When snapshot `status` is `incomplete`, include that status in the record. Otherwise omit status and let the writer determine argument completeness.
2. Truncate field state to the snapshot's `content` and `summary` lengths. Delete `content` if missing from a reasoning snapshot.
3. Mark closed.

**Citations.** `annotationToIR(coordinateIndex, annotation)`:

| wire | IR |
|---|---|
| `url_citation` | `source_kind: "url"` with url as source, title as label and range converted from code points |
| `file_citation` | `document` with file_id as source and filename as label |
| `container_file_citation` | As above plus a range |
| `file_path` | `document` with file_id as source |
| Other | Drop |

Range errors are `TextCoordinateIndex`'s `RangeError`. Unlike the Chat reader, this reader never clamps ranges. Build the index on first use and check it via `assertUTF16Length`.

`reconcileAnnotation(part, text, nativeIndex, annotation)` handles individual events. `annotationOrdinals` maps native indexes to IR indexes. Dropped and null entries occupy native indexes without IR indexes:

- A new index must equal the existing count, otherwise throw `TypeError` with `Responses annotation indexes must be contiguous`.
- Repeated indexes must agree on whether a projection exists, otherwise raise `Responses annotation changed projection at index <i>`.
- If projected, first ensure `annotations` exists, then run `reconcileAssign`.

`reconcileAnnotations(part, text, annotations)` handles snapshots. Ignore missing snapshots and reconcile converted lists entry by entry. When there are no individual events, register mappings from the snapshot. Registration assigns an IR index to every non-null entry, including dropped types. This differs from individual event handling and matters only for annotation events arriving after a snapshot.

**Logprobs.** On first use `ensureLogprobGroup` calls `ensure` for the choice's `logprobs` and creates a `text_part` group with an index incremented across the stream. `appendLogprobs` appends and `reconcileLogprobs` reconciles entry by entry from zero. Ignore empty and missing lists, so `logprobs` is absent without tokens.

`deepEqual(left, right)` uses `Object.is`. Raw numbers equal only raw numbers with identical spelling. Compare arrays in order and objects by key set and values, ignoring key order.

### 5.5 Terminal

1. Get `nativeAccumulator.result()`. Non-null `output` that is not an array throws `TypeError` with `Responses terminal envelope output must be an array`.
2. For empty or null `output` use closed snapshots of known items in ascending index order. Any unclosed item throws `Error` with `Responses terminal envelope omitted output indexes: <index>`.
3. Process by array index. For unknown items run `openItem`. For closed items run `validateSnapshotIdentity` and compare against the closing snapshot. Differences throw `TypeError` with `Responses terminal snapshot conflicts with closed output item <i>`. For open items run `reconcileItem` and `closeItem`.
4. A known item with index at least the array length throws `Error` with `Responses terminal envelope omitted output indexes: <comma-and-space-separated indexes>`.
5. For audio, every field that received a delta requires done, otherwise throw `Error` with `Responses audio stream ended without its done event`. End the audio item.
6. Map `cyber_policy` to `cyber` and `bio_policy` to `bio`. Set `refusal_details` to `{category, explanation: error.message}`.
7. Build the native turn from terminal output and `outputState`, then call `onAssistantTurn(0, …)`.
8. Emit `choice_end`, choosing the reason in order. A policy yields `content_filter`. For `response.incomplete`, if `incomplete_details.reason` is `content_filter`, use that same reason, otherwise `length`. Any prior call yields `tool_calls`. Default to `stop`.
9. Emit `finish`. For `response.incomplete` use `incomplete`, otherwise `completed` (including policy failures).

`closedSnapshotEqual(left, right)` compares two reasoning items after excluding `encrypted_content` via `deepEqual`. Otherwise use `deepEqual` directly. The native turn uses the terminal version.


### 5.6 Audio

`response.audio.delta` maps to `data` and `response.audio.transcript.delta` to `transcript`. The first delta creates a separate message item and `{type: "audio", audio: {}}` part. Use `ensure` to initialize the field to an empty string before appending. `response.audio.done` and `response.audio.transcript.done` only record completion and have no effect without deltas. End the item only at terminal. Exclude audio from the native turn.

### 5.7 Read state and sidecar order

`outputState` is an array indexed by `output_index`. `referenceAssistantTurn` traverses it, determining the order and indexes of `referencedContentHashes`:

| item | state | Key insertion order |
|---|---|---|
| message | `{content: [part state]}` with part state `{text: text state}` or `{refusal: text state}` indexed by `content_index` | Insert `content` at opening as an empty array |
| reasoning | `{summary: [{text: text state}], content?: [{text: text state}]}` | Insert `summary` at opening as an empty array, so it always precedes `content` even if content text arrives first. Insert `content` when creating its first part |
| function_call | `{arguments: text state}` | Insert on first argument processing, already triggered by `output_item.added` reconciliation |
| custom_tool_call | `{input: text state}` | As above |
| Other | hole | |

- Traverse in ascending `output_index` order, then ascending part index order, independent of arrival order and IR item order.
- At terminal set the array length to the output length. Then `toOpenAIResponsesInputAssistantTurn` removes items excluded from replay and realigns indexes.
- Fields invalidated by `invalidateReadField` stay in state but are always literal and receive no hash.

Each item in `targetTurn` retains upstream terminal item key order (when terminal `output` is empty use the `output_item.done` item), subject only to conversion by `toOpenAIResponsesInputItem` without reordering.

For example, let `output` contain reasoning (summary and content), a message (text and refusal), a custom call and a function call in order, with sufficiently long texts. Traversal order is summary, content, text, refusal, input, arguments. For a Chat client, summary and content merge into one `reasoning_text` and share one hash with distinct ranges, leaving only five hashes. See `routeOpenAIChatCompletionsViaOpenAIResponses.json` route vector entries named `state order: …`.

## 6. Errors and usage

| Symbol | Behavior |
|---|---|
| `openaiResponsesErrorEventOf(error)` | `{type: "error", message, code?, param?, provider_specific_fields?}` with `errorDetailsOf(error, ["message","code","param"])` last, so it includes the IR `type` |
| `responsesTransportFields(envelope)` | When `type` is `error` use `["type", "sequence_number"]`, otherwise empty |
| `readOpenAIResponsesErrorBody(body)` | Return `undefined` for non-JSON objects. Run `unwrapErrorEnvelope(body, transportFields)` then `extractStandardIRError` and require a message |
| `openaiResponsesErrorFromEvent(event)` | Treat non-objects as empty objects. Unwrap as above, then run `irErrorFromStandardWire` |
| `openaiResponsesErrorFromFailed(error)` | Treat non-objects as empty objects. Unwrap without transport fields |

`usageToIR(usage)` matches Chat. Check each non-null value using its IR field name as label in order of `input_tokens`, `output_tokens`, `total_tokens`, `input_tokens_details.cached_tokens`, cache creation (`cache_creation_input_tokens`, falling back to `cache_write_tokens` if null or missing), `output_tokens_details.reasoning_tokens`, input `audio_tokens`, `text_tokens`, `image_tokens`, output `audio_tokens` and `text_tokens`. When input exists check via `splitInclusiveInputTokens`.

`usageFromIR(usage)` emits `{input_tokens, output_tokens, total_tokens, input_tokens_details?, output_tokens_details?}`. The first two fields default to zero and total defaults to their sum. Details are `{cached_tokens?, cache_write_tokens?}` and `{reasoning_tokens}` respectively. Omit empty details. Drop modality counts without checking them. Check in order of input, output, reasoning, cached, cache creation and total.

## 7. Platform behavior

| Behavior | Used in |
|---|---|
| V8 native `TypeError` and JSON `SyntaxError` text | Malformed wire data and tool arguments. The vectors are authoritative |
| Missing values interpolate as `undefined` | Namespace change, program caller and similar messages |
| Compact `JSON.stringify` | `unsupportedItem`, IR paths, deduplication keys, digest |
| `Object.is` | `deepEqual` treats NaN values as equal and 0 and −0 as distinct |
| Whitespace set of `String.prototype.trim` | Determining whether policy explanations are empty |
| Sparse arrays | `outputState`, `nativeState` |
| Object spread preserves positions of overwritten keys | `json_schema` merging |
| CSPRNG, `randomUUID`, system clock | Item IDs, response IDs, `created_at` |

Dependencies from other modules include core's `createIRBuilder`, `consumeIRRecords`, `createIRUnitQueue`, `createIRUnitRegistry`, `createIRUnitIndexAllocator`, `isIRItemPath`, `isIRPartPath`, `TextCoordinateIndex`, `isCompleteJSONObject`, `parseJSONObjectUnlessTruncated`, `assignCallIds`, `segmentTurns` and error, data URL and document helpers, round-trip's `appendReadField`, `invalidateReadField`, `appendEmittedField`, `replayMaterialsByType`, `provenanceSpanForAppend`, `replayTextProvenance` and text group and digest constructors, both lowering content functions and protocols' `createOpenAIResponsesEventAccumulator`, `createRandomOpenAIResponsesItemId`, `toOpenAIResponsesInputItem`, `isOpenAIResponsesAssistantInputItem`, `splitInclusiveInputTokens` and `eventFrame`.
