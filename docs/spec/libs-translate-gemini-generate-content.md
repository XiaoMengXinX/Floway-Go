# libs/translate: gemini-generate-content

This specification covers `libs/translate/src/protocols/gemini-generate-content/`, including all code for Gemini GenerateContent as the source (client protocol) and target (upstream protocol). The Go package is `internal/translate/protocols/geminigeneratecontent`.

For IR types, `composeTranslation`, call IDs, tool names, envelopes, `TextCoordinateIndex` and other shared helpers, see `libs-translate-core.md`. For sidecars, provenance and digests, see `libs-translate-round-trip.md`. For `unwrapCustomToolInput`, see `libs-translate-lowering.md`. For wire types, part kinds, terminal detection and the native accumulator, see `libs-protocols-gemini-generate-content.md`.

The **vector format** follows section 1 of `libs-translate-anthropic-messages.md`. The same conventions apply to optional fields, non-null values and `throw input`.

Contents: [1. service-tier.ts](#1-service-tierts), [2. Source entry point](#2-source-entry-point), [3. Request to IR](#3-request-to-ir), [4. schema.ts](#4-schemats), [5. Source round trip](#5-source-round-trip), [6. IR to client stream](#6-ir-to-client-stream), [7. Source usage and errors](#7-source-usage-and-errors), [8. Target entry point](#8-target-entry-point), [9. IR to request](#9-ir-to-request), [10. Upstream stream to IR](#10-upstream-stream-to-ir), [11. Target usage and errors](#11-target-usage-and-errors), [12. Platform behavior](#12-platform-behavior)

## 1. service-tier.ts

| Function | Behavior |
|---|---|
| `generateContentServiceTierToIR(tier)` | Missing input gives absence. Map `standard` to `default` and preserve other values, including empty strings |
| `generateContentServiceTierFromIR(tier)` | Null or missing input gives absence. If `isFastServiceTier` is true, return `priority`. Map `default` to `standard` and preserve other values |

## 2. Source entry point

`geminiGenerateContentSourceProtocol`:

| Member | Value |
|---|---|
| `name` | `geminiGenerateContent` |
| `read` | `readGeminiGenerateContentRequest` |
| `sidecarRecognition` | `inspect` uses `findGeminiGenerateContentSidecarOccurrences`, `verify` uses `verifyGeminiGenerateContentTurnDigest` and `collectCandidates` uses `collectGeminiGenerateContentReplayContents` |
| `geminiGenerateContentSourceProtocol.writeError(error, status)` | `{status: e.code, body: {error: e}}`, where `e` is `geminiGenerateContentErrorFromIR(error, status)` |
| `geminiGenerateContentSourceProtocol.writeEvents(payload, records, roundTrip)` | `writeGeminiGenerateContentEvents(records, {includeThoughts, roundTrip})`, setting `includeThoughts` only when `generationConfig.thinkingConfig.includeThoughts` is literally true |

### conversation-turns.ts

`isGeminiFunctionResponseContent(content)` requires nonempty `parts`. Each part's `geminiGenerateContentPartKind` must be `function_response` or null (signature only), with at least one `function_response`. Any other kind returns false immediately without inspecting later parts. Invalid parts propagate the kind function's `Error` unchanged.

`partitionGeminiGenerateContentTurns(contents)` assigns content to the assistant when `role` is `model` and the content fails the preceding function-response test. All other content belongs to the client. Merge adjacent entries of the same class. Thus pure function responses with `role: "model"` count as client content. Partitioning runs eagerly in `read`, where invalid parts in `model` content raise an ordinary `Error` outside the input-error mechanism.

## 3. Request to IR

### 3.1 readGeminiGenerateContentRequest(payload)

Compute settings and then tools immediately, then partition. Treat null or missing `contents` as empty. Use nonempty `geminiGenerateContentSystemToIR(systemInstruction)` as the first client slot. Create one slot per remaining turn and convert lazily. Content indices continue across turns and serve only to generate reasoning IDs.

`geminiGenerateContentSystemToIR(content)` wraps `systemParts(content)` in a single `instruction` item, returning absence if there is no text. `systemParts` takes `geminiGenerateContentText(content)` and returns one text part for any non-null value, including empty text.

`geminiGenerateContentCallIds(turn)` takes one entry per part containing `functionCall`. A missing or empty `id` gives an absent entry.

Text helpers

| Function | Behavior |
|---|---|
| `geminiGenerateContentPartText(part)` | Return `text` if it is Text, otherwise null. Ignore `thought` |
| `geminiGenerateContentThoughtText(part)` | Return Text when `thought` is literally true and Text exists, otherwise null |
| `geminiGenerateContentVisibleText(part)` | Return null if `thought` is literally true, otherwise follow the first row |
| `geminiGenerateContentText(content)` | Join all part text, including thoughts, with `concatTextValues`. Return null if there are no text parts |

### 3.2 geminiGenerateContentSettingsToIR(payload)

First, if `geminiGenerateContentWantsImageOutput(payload)` is true, `throw input` with `Cannot translate Gemini GenerateContent responseModalities requiring 'IMAGE' to a chat target.`

| IR field in output order | Source |
|---|---|
| `stream` | Always true |
| `temperature`, `top_p`, `top_k` | `temperature`, `topP`, `topK` if non-null |
| `stop` | Copy non-null `stopSequences` |
| `seed` | If non-null |
| `max_output_tokens` | `maxOutputTokens` if non-null |
| `output_format` | When `geminiResponseSchema(config)` exists, use `{type: "json_schema", schema, name: "gemini_response"}`. Otherwise if `responseMimeType` is `application/json`, use `{type: "json_object"}` |
| `service_tier` | `generateContentServiceTierToIR(serviceTier)` |
| `choice_count` | `candidateCount` if non-null |
| `presence_penalty`, `frequency_penalty` | If non-null |
| `reasoning_effort` | See below |
| `reasoning_budget` | Original value if numerically positive |
| `reasoning_budget_dynamic` | True if numerically negative |

`geminiGenerateContentReasoningEffortToIR(thinkingConfig)` converts `thinkingLevel`. Map `MINIMAL`, `LOW`, `MEDIUM`, `HIGH` and `MAX` to their lowercase names. Map `XHIGH` and `EXTRA_HIGH` to `xhigh`. Treat `THINKING_LEVEL_UNSPECIFIED`, null and missing values as absent. Preserve all others, including empty strings and case variants.

Use that result for effort. If absent and the numeric budget is zero, use `none`. An empty effort string is never replaced with `none`.

If the converted level exists and is nonempty while `thinkingBudget` is non-null, `throw input` with `Unable to submit request because thinking_budget and thinking_level are not supported together.` This check precedes schema processing. A nonnumeric budget such as a string produces no fields but still participates in the check.

Omit `includeThoughts`, `responseLogprobs`, `logprobs`, `safetySettings`, `cachedContent` and `labels` from IR.

### 3.3 toolsToIR(payload)

1. Check each tool group in order. For any present key other than `functionDeclarations`, even with a null value, `throw input` with `Cannot translate Gemini GenerateContent tool '<key>'.`, using the first offending key in enumeration order. Concatenate all `functionDeclarations`, treating null as empty.
2. Convert each declaration to `{type: "function", name, description?, parameters?}` with `parameters` from `geminiFunctionParameters(declaration)`. Drop `response` and `behavior`.
3. Map `toolConfig.functionCallingConfig.mode` as follows.

| Mode | No restriction list | Nonempty `allowedFunctionNames` |
|---|---|---|
| `NONE` | `none` | `none` |
| `AUTO` | `auto` | `auto` |
| `VALIDATED` | `auto` | `{type: "allowed_tools", mode: "auto", tools}` |
| `ANY` | `required` | `{type: "allowed_tools", mode: "required", tools}` |
| Other or missing | Absent | Absent |

`tools` is the deduplicated list with each entry shaped as `{type: "function", name}`. Do not check declarations.

With no declarations, omit `tools`. If the choice is also the string `required`, omit `tool_choice`.

### 3.4 turnToIRTurns(turn, contentIndex)

Each turn produces exactly one IR turn.

For assistant content with missing or empty `parts`, produce one empty text message. Convert other content with `assistantItems(content, contentIndex)` and concatenate in order.

For client content, `role` must be `user`, null or missing. Also allow `model` or `function` when `isGeminiFunctionResponseContent` is true. Otherwise `throw input` with `"<role>" is not a supported content role.` Empty `parts` produces a user message with empty content. Use `userParts` for other cases.

`userParts(content)` processes each part by kind.

| Kind | Action |
|---|---|
| null | Ignore |
| `text` | Accumulate a text part, preserving empty text. Ignore non-Text values such as null. `thought` has no effect |
| `inline_data` | Accumulate `inlinePart(part)` |
| `function_response` | End the current user message and produce `tool_result` |
| Other | `throw input` with `"<kind>" parts are not supported in user content.` |

A `tool_result` is `{type, name, call_id?, output}`. Use `id` whenever present as `call_id`, including an empty string. For `output`, if `parts` is absent use `JSON(response)`. Otherwise use an array starting with a text part containing `JSON(response)` followed by each `functionResponsePart`.

`assistantItems(content, contentIndex)` removes parts of null kind before assigning indices.

| Kind | Action |
|---|---|
| `text`, thought with nonempty text | End the current message and add `{type: "reasoning", id: "gemini_reasoning_<content index>_<part index>", summary: [text]}`. The part index is its position after removing signature-only parts |
| `text`, empty thought | Ignore without interrupting the message |
| `text`, otherwise | Accumulate a text part, preserving empty text |
| `function_call` | End the current message and add `{type: "function_call", call_id?, name, arguments}`. Emit `call_id` whenever `id` exists, including empty strings. Set `arguments` to `JSON(args)`. Omit it for absent `args` and use `null` for null |
| Other, including `inline_data` and `function_response` | `throw input` with `"<kind>" parts are not supported in model content.` |

Conflicting or unrecognized parts cause the kind function to throw an ordinary `Error` outside the input-error mechanism.

`geminiGenerateContentInlineData(part)` classifies by exact, case-sensitive `mimeType` except for audio. It returns null if `inlineData` is absent.

| mimeType | kind |
|---|---|
| `GEMINI_GENERATE_CONTENT_SUPPORTED_IMAGE_MIME_TYPES` includes `image/jpeg`, `image/png`, `image/gif` and `image/webp` | `image` |
| `application/pdf` | `pdf` |
| Lowercased MIME starts with `audio/` before trimming (`isAudioMimeType`) | `audio` |
| Other, including `image/bmp` | `other` |

`inlinePart(part)` maps `image` to an image part and `pdf` and `other` to file parts, all with media `{source_kind: "base64", media_type, data}`. Map `audio` to `{type: "audio", audio: {source_kind: "base64", media_type, data}}`, preserving the original MIME and parameters. For `inlineData: null`, `throw input` with `Expected inline data.`

`functionResponsePart(part)` uses the same media classification for each attachment after the serialized response text.

## 4. schema.ts

`types` maps `STRING`, `NUMBER`, `INTEGER`, `BOOLEAN`, `ARRAY`, `OBJECT` and `NULL` to their lowercase names. `integerConstraints` lists `minItems`, `maxItems`, `minLength`, `maxLength`, `minProperties` and `maxProperties` in order.

`geminiSchemaToJsonSchema(schema)` converts Google Schema to JSON Schema without mutating the input.

1. First copy all fields except `type`, `nullable`, `properties`, `items`, `anyOf` and `propertyOrdering`, preserving original order and value identity. Then add `type`, `properties`, `items` and `anyOf` in that order.
2. Convert `type` if listed in the table, otherwise keep it unchanged. Omit the key if absent.
3. Recursively convert members of `properties`. Enumerate existing names from `propertyOrdering` first, deduplicated, then remaining members in original order. **Integer-like names also follow this order** without moving ahead by numeric value. Members outside `propertyOrdering` follow the original JavaScript order. Discard `propertyOrdering` itself.
4. Recurse into `items` and `anyOf`, processing `anyOf` entry by entry.
5. Process the six constraints in order. Each present value must match `/^\d+$/` after string conversion. Otherwise `throw input` with `Gemini Schema <key> must be a non-negative integer.` Replace it in place with a JSON integer, stripping leading zeros and using a raw number outside the safe integer range. Null fails the match.
6. When `nullable` is literally true, wrap the result in `{anyOf: [result, {type: "null"}]}`. Fields such as `description` remain inside.

Leave the contents of `default`, `example` and `enum` unchanged. The baseline uses a Proxy for step 3. Go's `jsonx.Object` must represent this order without moving integer keys ahead or supply an explicit key order during serialization.

`jsonSchemaObject(schema)` maps true to `{}` and false to `{not: {}}`. Keep JSON objects unchanged, preserving identity. For other values, `throw input` with `The target protocol requires an object JSON Schema.`

In `geminiFunctionParameters(declaration)`, if `parameters` is non-null and `parametersJsonSchema` exists, `throw input` with `Gemini parameters and parametersJsonSchema are mutually exclusive.` For present `parametersJsonSchema`, including null, use `jsonSchemaObject`. For non-null `parameters`, use `geminiSchemaToJsonSchema`. Otherwise return absence.

`geminiResponseSchema(config)` follows the same rules for `responseSchema` and `responseJsonSchema`, with error `Gemini responseSchema and responseJsonSchema are mutually exclusive.`

## 5. Source round trip

The carrier is any part's `thoughtSignature`. `createGeminiGenerateContentSidecarPart(data)` returns `{thoughtSignature: data}`.

`geminiVisibleTextGroup(part)` assigns parts whose `thought` is not literally true and whose `text` exists to channel `visible` and field `text`.

`geminiTurnDigestMaterialV1(turn)` returns `{contents: [...]}`. It ignores the version argument. Versions v1, v2, v3 and v4 produce identical material byte for byte. Each content entry contributes one item in fixed key order independent of wire order. Both `inlineData` and `functionCall` always exist and may be empty arrays.

| Key | Contents |
|---|---|
| `text` | Concatenated visible text. Omit the key if no visible text parts exist. Use `""` for empty text alone |
| `inlineData` | For each part with `inlineData`, use `{mimeType, data, audioTranscription?}`, taking the last field from `audioTranscription.text` |
| `functionCall` | For each part with `functionCall`, use `{id?, name, args?}`. If present, `args` must be a JSON object. Null raises `TypeError` with `Expected a JSON object` |

Preserve part order within arrays. Omit `id` only if absent, preserving empty strings and null. Within `args`, preserve native key order and original number spelling. Without `inlineData`, ignore `audioTranscription`. Example

```json
{"contents":[{"text":"xy","inlineData":[{"mimeType":"audio/wav","data":"D1","audioTranscription":"S"}],"functionCall":[{"name":"g"},{"id":"i","name":"f","args":{"z":1,"a":2}}]}]}
```

No content gives `{"contents":[]}`. Content with no parts or only thoughts gives `{"inlineData":[],"functionCall":[]}`.

Thought text, `thoughtSignature` and the relative order of different part kinds do not affect the digest. Hiding thoughts therefore preserves replay when the client did not request them.

Build `computeGeminiGenerateContentTurnDigest` and `verifyGeminiGenerateContentTurnDigest` using `createTurnDigestComputer` and `createTurnDigestVerifier` respectively with this material.

`findGeminiGenerateContentSidecarOccurrences(turn)` lists in order each part whose `thoughtSignature` is a possibly empty string. `withoutSidecar()` removes `thoughtSignature` from that part. Remove the part if no keys remain, then remove its content entry if no parts remain.

`collectGeminiGenerateContentReplayContents(turn)` first takes the merged visible text for each content entry, then collects `inlineData.data`, `audioTranscription.text` and JSON-object `functionCall.args` in part order.

`collectGeminiGenerateContentTextPlacements(turn)` processes content with `parts` to collect a `TextPlacementIndex`. Channels are independent per content entry.

## 6. IR to client stream

`writeGeminiGenerateContentEvents(records, options)` yields `eventFrame`. `options` includes `roundTrip` and optional `includeThoughts`, `id` and `parseToolArguments`.

### 6.1 Frame

Each non-error frame starts with `responseId` and `modelVersion` followed by `candidates` or `usageMetadata`. `modelVersion` tracks changes to the IR `model`. Each part gets its own frame.

```json
{"responseId":"…","modelVersion":"…","candidates":[{"index":0,"content":{"role":"model","parts":[PART]}}]}
```

Send each frame to the native accumulator (`createGeminiGenerateContentEventAccumulator`) first. For thoughts when `includeThoughts` is not true, the accumulator receives full content and the client receives `{text: "", thought: true}`. Each chunk still gets its own frame.

### 6.2 State

| State | Scope | Description |
|---|---|---|
| Unit queue | Choice | FIFO in IR creation order |
| unit registry | stream | |
| Next part index and last part kind | Choice | Match part positions in the accumulator |
| Part field state | Choice | Array indexed by part index |
| Text segment | Choice and part, also indexed by IR path | `{source path, sourceStart, sourceEnd, partIndex, targetStart}` in UTF-16 units |
| Pending text | Choice | List in arrival order recording unit, path, provenance span and whether the text is a thought |

`occupyPart` reuses the previous part index only for visible text immediately following visible text. Everything else, including consecutive thoughts, gets a new index.

### 6.3 Main loop

1. On `error`, yield `{error: geminiGenerateContentErrorFromIR(error)}` without `responseId` and stop. This also applies before `start`.
2. On a string write to `model`, update `modelVersion`.
3. On `start`, missing `state.model` raises `TypeError` with `GenerateContent output requires an IR model before start`. Use `options.id` for the ID or `record.id` if the option is absent. Use a random UUID if the result is absent or empty. Emit no frame.
4. Before `start`, ignore the record.
5. Register units for items `reasoning` and `function_call` and parts `text`, `refusal`, `audio` and `image`. `custom_tool_call` raises `TypeError` with `GenerateContent cannot represent custom tool calls`.
6. Record provenance spans for appends to audio `data` and function call `arguments`.
7. Open waiting units for each choice (6.4).
8. On appends to text, refusal, audio `transcript` or reasoning, emit a text part if the unit is open (include `thought: true` for reasoning). Otherwise queue the text. Records never contain empty appends.
9. On `item_end` or `part_end`, remove the unit from the registry. It remains queued and opens normally later.
10. On `choice_end`, follow section 6.5.
11. On `finish` with `usage`, emit `usageMetadata` using `usageFromIR(usage)` plus optional `serviceTier`. Without usage, emit nothing and lose the service tier.

`ping` produces no frame.

### 6.4 Opening a unit

For each choice with a queue, repeatedly check the head.

| Unit | Condition | Result |
|---|---|---|
| `text`, `refusal` | Always | Open without a part |
| `image` | Not yet closed | Wait |
| `image` | Closed | `inlineData` part |
| `audio` | Not yet closed | Wait |
| `audio` | Closed with `data` | `inlineData` part with `audioTranscription: {text}` added if a transcript exists |
| `audio` | Closed with only `transcript` | Open and emit the transcript as ordinary visible text |
| `reasoning` | Has `summary` or `content` | Open without a part |
| `reasoning` | Neither | Wait until closed, then open without a part |
| `function_call` | Not yet closed | Wait |
| `function_call` | Processing the closing `item_end` with `status` equal to `incomplete`, or processing a `finish_reason` of `length` on `choice_end` | Discard without emitting a part, even if `arguments` contains complete JSON |
| `function_call` | `arguments` is not a complete JSON object and neither this choice's `choice_end` nor `finish` is being processed | Wait |
| `function_call` | Otherwise | Parse `arguments` with `parseToolArguments` or the default parser, propagating errors unchanged. Emit a `functionCall` part |

Missing media type on `inlineData` raises `TypeError` with `GenerateContent inline data requires a MIME type`.

`functionCall` uses the key order `name`, `id` (when `call_id` is a string), `args`. Omit `IRAbsent` or missing IDs. Emit even an empty name.

After dequeuing a unit, emit its own part first. Then drain pending text from the front until reaching an entry whose unit has yet to open. This preserves text arrival order and prevents text from overtaking earlier waiting media or calls. When emitting audio as `inlineData`, first remove its transcript from pending text.

Function calls therefore emit only in full, never as partial `args`. Each call blocks all later content in the same choice until completion. A call with invalid JSON blocks until `choice_end`, then throws unless the finish reason is `length`.

### 6.5 choice_end

1. Get the candidate's parts from the accumulator, defaulting to an empty list. The source turn is `[{role: "model", parts}]`.
2. Field state is `[{parts: [...]}]` with a parts array matching the parts length. Visible text leaves use `{text}`. Media uses `{inlineData: {data}}` followed by `audioTranscription: {text}` when a transcript exists. Calls use `{functionCall: {args}}` of kind json with text `JSON(args)`. Replay provenance when it matches the original `arguments` exactly. Thoughts have no state. Allocate emitted field IDs in creation order, data before transcript for media.
3. Compute the digest, call `encodeSidecar(choice, …)` and emit a `{thoughtSignature: data}` part.
4. Emit a terminal candidate without `content`.

Terminal candidate key order

| Key | Condition | Value |
|---|---|---|
| `finishMessage` | Non-null `refusal_details.explanation` | That text |
| `index` | Always | Choice index |
| `finishReason` | Always | Map `length` to `MAX_TOKENS`, `content_filter` to `SAFETY` and all others (including `tool_calls`) to `STOP`. Omit the original category |
| `groundingMetadata` | At least one chunk | `{groundingChunks, groundingSupports}` |
| `logprobsResult` | Non-null `logprobs` | Concatenate tokens across all groups and pass through `logprobsResult` |

For grounding, process only citations on text parts with `output_text_range`, in item, part and annotation order. Add one chunk per citation without deduplication. Intersect the range with each segment of that text and add a support for every nonempty intersection.

`{groundingChunkIndices: [chunk index], segment: {partIndex, startIndex, endIndex, text}}`

`partIndex` is the output part index, counting thoughts, calls and media. `startIndex` and `endIndex` are UTF-8 byte offsets within that part's text. `text` is the corresponding text. Interruptions by other content produce multiple supports. Clip ranges extending beyond the text. Without an intersection only the chunk remains. Splitting a surrogate pair raises `RangeError` with `output IR range is outside text or splits a surrogate pair`.

In `groundingChunk(citation)`, when `source_kind` is `url` use `{web: {uri, title?}}`. Otherwise use `{retrievedContext: {uri?, title?, text?, pageNumber?}}`, taking fields in order from non-null `source`, non-null `source_label`, `source_text` and `source_page_range.start_one_based`.

`logprobsResult(tokens)` returns `{chosenCandidates: [{token, logProbability}], topCandidates: [{candidates: [{token, logProbability}]}]}` with arrays of equal length. Without top logprobs, `candidates` is an empty array.

In a normal stream, each choice has a series of part frames, one sidecar frame and one terminal frame. Choices may interleave. An optional usage frame comes last. There is no `done` frame.

Internal checks such as `GenerateContent text segments must remain contiguous` and `Missing GenerateContent pending field` are unreachable.

## 7. Source usage and errors

### usageFromIR(usage)

Validate as in `requireNonNegativeSafeJsonInteger(value, IR field name)`. Check input, output, reasoning and cached counts in order, then `splitInclusiveOutputTokens(output, reasoning)`, each modality and finally the total.

| Wire field in output order | Value |
|---|---|
| `promptTokenCount` | `input_tokens_inclusive`, defaulting to 0 |
| `candidatesTokenCount` | Output minus reasoning |
| `totalTokenCount` | `total_tokens`, defaulting to input plus output |
| `cachedContentTokenCount` | If present |
| `thoughtsTokenCount` | `reasoning_tokens` if present |
| `promptTokensDetails` | If nonempty, list `AUDIO`, `IMAGE` and `TEXT` in order, each as `{modality, tokenCount}` |
| `candidatesTokensDetails` | If nonempty, list `AUDIO` and `TEXT` in order |

Drop `cache_creation_input_tokens`. There is no check that cached tokens stay within input tokens.

### geminiGenerateContentErrorFromIR(error, httpStatus?)

Returns `{code, status, message, details?}`. For `code`, use the first matching condition.

| Condition | Code |
|---|---|
| Present `httpStatus` without context overflow | `httpStatus` |
| `error.code` is `rate_limit_exceeded` or `type` is `rate_limit_error` | 429 |
| `error.code` is `invalid_prompt`, `content_policy_violation` or `moderation_blocked`, or `type` is `invalid_request_error`, or context overflow | 400 |
| `type` is `authentication_error` | 401 |
| `type` is `permission_error` | 403 |
| `type` is `not_found_error` | 404 |
| `type` is `overloaded_error` | 503 |
| Otherwise | 500 |

Set `status` to `googleRpcStatusForHttpStatus(code)`, defaulting to `UNKNOWN` for unmapped codes such as 529. Preserve `message` even for context overflow. When `errorDetailsOf(error, ["message"])` exists, set `details` to `[{"@type": "type.googleapis.com/google.protobuf.Struct", value: that object}]`.

## 8. Target entry point

On `geminiGenerateContentTargetProtocol`, `name` is `geminiGenerateContent`, `unspillLazy` is `{nonCanonicalDataUrls: "all", toolResultText: true}` and `readError` is `readGeminiGenerateContentErrorBody`.

`geminiGenerateContentTargetProtocol.write(request, turns, options)`:

1. Call `assignCallIds(turns, restoredCallsOf, {onMatch})` and record the call matched to each result.
2. Run `allocateToolNames` then `envelopeRootToolSchemas`.
3. Number all calls in conversation order, sharing a sequence between restored and IR calls consistent with `MatchedCall.order`. Obtain the rewritten wire name of each IR call.
4. Build a `GeminiGenerateContentMatchedCall` for each result with shape `{name, wireId?, order}`. For restored matches, `name` is the native name and `wireId` exists only for a nonempty native ID. For IR matches, `name` is the wire name and `wireId` is the call ID.
5. Call `geminiGenerateContentPayloadFromIR(request, turns, matched call table)`. The table uses result object identity as its key. Step 2 preserves client items.

Context is `{customToolNames, originalToolNames, fallbackModel?, envelopedFunctionToolNames}`, taking `fallbackModel` from options. `geminiGenerateContentTargetProtocol.readEvents(frames, context, roundTripReader)` passes both to `readGeminiGenerateContentEvents`.

`restoredCallsOf(piece)` extracts every `functionCall` from the restored turn, matching `sourceCallIds` entry by entry.

| Condition | Result |
|---|---|
| Different counts | `Error` with `Authenticated round-trip call IDs do not match restored Gemini GenerateContent function calls` |
| Nonempty native `id` | The source ID must match or the operation raises `Error` with `Authenticated round-trip call ID does not match restored Gemini GenerateContent wire call ID`. Return `{callId, name, wireId}` |
| No native ID | `{callId?: source ID, name}` |

`geminiGenerateContentLazyRestoreSchema` is `{items: {fields: {parts: {items: {fields: {text: true, inlineData: {fields: {data: true}}}}}}}}`.

The rest of `assistant-turn.ts` defines types. A native turn is an array of `{role: "model", parts}`. See section 8 of the round-trip specification for referenceable fields.

## 9. IR to request

### 9.1 geminiGenerateContentPayloadFromIR(request, turns, matchedToolResults)

First call `requireStreaming`, then compute tools, toolConfig, generationConfig, service tier and conversation. Errors surface in that order. Payload keys follow table order.

| Key | Condition and value |
|---|---|
| `systemInstruction` | `{parts}` if system parts are nonempty |
| `contents` | Always |
| `tools` | `[{functionDeclarations}]` if declarations exist |
| `toolConfig` | If `toolConfigFromIR` returns a result |
| `generationConfig` | If any field exists |
| `serviceTier` | Omit when `service_tier` is `auto`, otherwise use `generateContentServiceTierFromIR` |

Omit `stream` from the payload.

`toolFromIR(tool)` returns `{name, description?, parametersJsonSchema?}`. Functions use `parameters` and custom tools use `buildCustomToolInputSchema(format)`. Drop `strict`.

`toolConfigFromIR(choice, tools)` returns `{functionCallingConfig: {mode, allowedFunctionNames?}}` according to the following table.

| Choice | With tools | Without tools |
|---|---|---|
| Absent | Absent | Absent |
| `auto` | `AUTO` | Absent |
| `none` | `NONE` | Absent |
| `required` | `ANY` | `ANY` |
| Selector | `ANY`, `[name]` | Same as left |
| `allowed_tools` auto, empty list | `NONE` | Absent |
| `allowed_tools` required, empty list | `throw input` as described below | Same as left |
| `allowed_tools` covering exactly all declarations | `AUTO` for auto, `ANY` for required | Absent for auto, next row for required |
| Other `allowed_tools` | `VALIDATED` for auto, `ANY` for required, with deduplicated names | Absent for auto, `ANY` with the list for required |

Compare coverage using the deduplicated set of `type:name` pairs. Its size must match the declaration count. Extra undeclared entries disqualify the list. The empty-list error is `Gemini GenerateContent cannot require a tool call from an empty allowed_tools list.`

### 9.2 generationConfigFromIR(settings)

| Wire field in output order | Rule |
|---|---|
| `maxOutputTokens` | First non-null value among `max_output_tokens` and `max_visible_output_tokens` |
| `temperature`, `topP` | If non-null |
| `topK`, `stopSequences`, `seed` | If present. Copy `stop` |
| `candidateCount` | `choice_count` if present |
| `presencePenalty`, `frequencyPenalty` | If non-null |
| `responseLogprobs`, `logprobs` | When `logprobs` is literally true, emit `responseLogprobs: true` and non-null `top_logprobs` |
| Result of `outputFormatConfig` | See below |
| `thinkingConfig` | See below |

Omit the entire object if no fields exist.

`outputFormatConfig(format)` maps `json_schema` to `{responseMimeType: "application/json", responseJsonSchema: schema}`. For a missing schema, `throw input` with `Cannot translate json_schema response format without a schema.` For `json_object`, emit only `responseMimeType`. Other formats give an empty object.

In `thinkingConfigFromSettings(settings)`, set `includeThoughts` when `reasoning_summary` exists according to whether its value differs from `omitted`. Otherwise leave it unspecified. Use the first matching row.

| Condition | Result |
|---|---|
| Present `reasoning_budget` with numeric value zero (including raw) | `{thinkingBudget: 0}` |
| Present `reasoning_budget` | `{thinkingBudget: original value, includeThoughts: specified value or true if unspecified}` |
| `reasoning_effort` is `none` | `{thinkingBudget: 0}` |
| Present `reasoning_effort` | `{thinkingLevel: thinkingLevelFromEffort(effort), includeThoughts: specified value or true if unspecified}` |
| `reasoning_budget_dynamic` is true | `{thinkingBudget: -1, includeThoughts: specified value or true if unspecified}` |
| Present `reasoning_summary` | `{includeThoughts}` |
| Otherwise | Absent |

`thinkingLevelFromEffort(effort)` maps `minimal`, `low`, `medium`, `high`, `xhigh` and `max` to uppercase names and leaves other values unchanged.

### 9.3 buildConversation(turns, matchedToolResults)

Returns `{systemParts, contents}`. Track `hoisting` (initially true) and a pending empty model boundary.

For restored turns, set hoisting to false. Concatenate parts across all content entries and append them as model parts, preserving part identity and signatures.

For assistant turns, set hoisting to false and append `assistantParts(items, previous content is model and contains functionCall)`.

For nonempty model parts, `appendModelContent` merges them into the trailing model content or creates a new model entry, then clears the pending boundary. For empty parts, set a pending boundary only if the last entry is not model content.

Process each client turn's items in order.

| Item | Action |
|---|---|
| `tool_result` | Set hoisting to false and call `buildToolResult` |
| `instruction`, `system` or `developer` message | Add to systemParts while hoisting, otherwise to this turn's user parts. Drop empty text parts. After `instruction`, set hoisting to false |
| User message | Set hoisting to false and add `userMessageParts(item)` |

A turn with neither results nor user parts emits nothing and leaves the pending boundary intact. Otherwise resolve any pending boundary by first inserting `{role: "model", parts: [{text: ""}]}`. Sort results by ascending call `order` and produce the following entries.

1. If results exist, create one user content entry containing only `functionResponse` parts.
2. If more content follows, create a separate user content entry with lifted parts in the same order followed by user parts.

Keep adjacent user entries separate. Discard any pending boundary at the end.

`userMessageParts(item)` converts text to `{text}`, audio, images and files via `mediaPart` and documents via `documentParts`. Use `[{text: ""}]` for empty content.

`assistantParts(items, hasPriorFunctionCall)`:

| item | part |
|---|---|
| Message | One `{text}` per part, using refusal text for refusals. Use `{text: ""}` for empty content |
| Reasoning | None |
| function call | `{functionCall: {id: call_id, name, args}}` |
| Custom tool call | Same as above with `args` set to `{input}` |

Also add `thoughtSignature: "skip_thought_signature_validator"` (`SKIP_THOUGHT_SIGNATURE_VALIDATOR`) to the first call in the current model content. Google accepts this value in place of a missing signature. Skip it if an earlier call exists, including a restored call.

`parseFunctionCallArguments(text)` maps absent input, whitespace and JSON null to `{}`. Keep JSON objects as they are, including raw numbers. Other values and syntax errors give `{raw_arguments: text}`.

### 9.4 Media and documents

`DEFAULT_BINARY_MEDIA_TYPE` is `application/octet-stream`. `inlineBlob(data, mediaType)` returns `{mimeType: mediaType or default, data}`. `dataURLPart(value)` parses a data URL to produce `{inlineData}`.

`mediaPart(media)`:

| `source_kind` | part |
|---|---|
| `url` | Use `dataURLPart` for data URLs, otherwise `{fileData: {mimeType?, fileUri: url}}` without scheme validation |
| `data` | Use `dataURLPart` for data URLs, otherwise `inlineData` with the default media type |
| `base64` | `inlineData` |
| `file` | `throw input` with `Cannot translate a file id reference to Gemini GenerateContent; send the content inline or by URL.` |

`documentParts(document)` emits `{text: documentOpening(document)}`, the document contents and `{text: "</document>"}`. Media yields one `mediaPart`, text yields one `{text}` and nested content converts entry by entry, checking images first with `documentImage`. Drop `citations` and `cache_control`.

### 9.5 buildToolResult(item, matchedToolResults)

Returns `{responsePart, liftedParts, order}`. `responsePart` has shape `{functionResponse: {id?: wireId, name, response, parts?}}`.

For Text `output`, set `response` to `wrapFunctionResponseText(output, isError)`. For arrays, proceed as follows.

- Collect and concatenate text.
- Convert audio, images and files with `mediaPart`. Put `inlineData` results into `functionResponse.parts` and lift `fileData` results.
- Lift entire documents, including tags.

When any content is lifted, `liftedParts` begins with `{text: "<noun> from tool call <wireId or name if absent>:"}`. Choose the noun and verb as follows.

| Lifted kinds | Noun | Verb |
|---|---|---|
| Multiple kinds | `Attachments` | `are` |
| Audio only | `Audio output` | `is` |
| Images only | `Image output` | `is` |
| Files only | `File output` | `is` |
| Documents only | `Document output` | `is` |

Process nonempty concatenated text with `wrapFunctionResponseText`. Otherwise set `response` to `{output: placeholder}` or, for is_error, `{error: placeholder}`. The placeholder is `<noun> <verb> attached in the following user content.` or `""` when nothing was lifted.

`wrapFunctionResponseText(text, isError)`:

| Text | Non-error | Error |
|---|---|---|
| JSON object | Object itself | Object itself if it has an `error` key, otherwise `{error: object}` |
| Other | `{output: original text}` | `{error: original text}` |

Test for the `error` key with `in`, equivalent to an own-key check on ordinary JSON objects. A remaining `LazyText` raises `TypeError` with `Gemini functionResponse tool output contains spilled LazyText; unspill before writing`. The normal route has already expanded it in `unspillIRLazyTurns`.

## 10. Upstream stream to IR

For `readGeminiGenerateContentEvents(frames, options)`, `options` contains the context fields and `roundTrip`.

### 10.1 Per-frame processing

| Input | Action |
|---|---|
| `done` | Run `finishStream`, stop and close the input |
| Error event (`isGeminiGenerateContentErrorEvent`) | Yield an `error` record with payload `geminiGenerateContentErrorFromEvent(event)` and stop. This can precede `start` |
| Other event | See below |
| End of input | Run `finishStream` |

Process ordinary events as follows.

1. Process metadata. For a nonempty string `modelVersion`, write `model`. Otherwise, before start, use nonempty `fallbackModel`. If neither exists before start, throw `TypeError` with `Gemini GenerateContent stream arrived before a non-empty model`. For non-null `usageMetadata`, write usage followed by `service_tier` if a string, converting it with `generateContentServiceTierToIR`. The first event then produces `start`, including an ID only for nonempty `responseId` in the `id` field.
2. When `promptFeedback.blockReason` satisfies `isGeminiGenerateContentPromptBlockReason`, get or create candidate 0's state, write `refusal_details: {category: blockReason, explanation: blockReasonMessage or null}`, end that choice with `content_filter`, run `finishStream` and stop. Ignore `candidates` in the same event.
3. Process `candidates` in order, treating null as empty.
4. Yield all records from this event.

`finishStream` throws `Error` with `GEMINI_GENERATE_CONTENT_MISSING_TERMINAL_MESSAGE` if no choice exists or any choice remains unfinished. Otherwise emit `finish`. If any choice ended with `length`, use `incomplete`, otherwise `completed`. An exception discards records still pending in this operation, for example when a prompt block arrives while another candidate remains unfinished.

### 10.2 Candidate

Default missing `index` to 0. Otherwise validate with the label `Gemini candidate index`. Map wire indices in first-appearance order to sequential IR choice indices starting at 0. The two indices can differ.

Test `finishReason` with `isGeminiGenerateContentTerminalFinishReason` for terminal status. `FAILED_OUTPUT_FINISH_REASONS` contains `MALFORMED_FUNCTION_CALL`, `UNEXPECTED_TOOL_CALL`, `TOO_MANY_TOOL_CALLS`, `MISSING_THOUGHT_SIGNATURE` and `MALFORMED_RESPONSE`.

Processing order

1. For a failure reason with no parts in this candidate and a first occurrence of its index, emit the failure error and stop without creating a choice.
2. Get or create the choice.
3. Process parts individually (10.3).
4. For present `groundingMetadata`, follow section 10.5.
5. For non-null `logprobsResult`, follow section 10.6.
6. For a failure reason, emit the failure error and stop.
7. For a terminal reason, call `mapFinishReason`. If the result is `content_filter`, first write `refusal_details: {category: finishReason, explanation: finishMessage or null}`. Then end the choice.

The failure error is `{message: "GenerateContent ended the response with <reason>", type: "api_error", code: <reason>}`. For nonempty `finishMessage`, append `: <finishMessage>` to the message.

`mapFinishReason(reason, hasToolCalls)`:

| Reason | Result |
|---|---|
| `MAX_TOKENS` | `length` |
| `CONTENT_FILTER_FINISH_REASONS` includes `SAFETY`, `RECITATION`, `BLOCKLIST`, `PROHIBITED_CONTENT`, `SPII`, `IMAGE_SAFETY`, `IMAGE_PROHIBITED_CONTENT` and `IMAGE_RECITATION` | `content_filter` |
| `STOP` after any call | `tool_calls` |
| Other, including `LANGUAGE`, `OTHER` and unknown values | `stop` |

To end a choice, close any open reasoning and message items with `incomplete` for length or `completed` otherwise. Call `onAssistantTurn(choice, [{role: "model", parts}], [{parts: state}])` and then emit `choice_end`. The state array has the same length as parts.

Content arriving after a choice ends causes an IR write failure with `output IR write targets a closed choice: <path>`. Empty parts, signatures and repeated finish reasons cause no write. The reader suppresses duplicate `choice_end` records but calls `onAssistantTurn` again and updates the reason used for `finish` status.

### 10.3 Part

First add each part to native parts with `appendGeminiGenerateContentPart` and obtain its index. Test the following conditions in order and stop at the first match. The logical index serves only as the grounding `partIndex`.

| Part | Action |
|---|---|
| `thought` is literally true | End the text part. Increment the logical index once per run of consecutive thoughts. Empty text and signature-only parts do not interrupt a run. For nonempty text, end the message and use the current reasoning item (creating `{type: "reasoning", summary: [""]}` if needed), appending to `summary[0]`. Other thought fields such as `functionCall` remain only in the native turn |
| `text` is a string | Ignore empty text. Otherwise end reasoning, ensure a message item and text part exist, and append. Allocate a logical index when creating a text part |
| `functionCall` | See below |
| `inlineData` | See below |
| Other data field present | End the text part and increment the logical index |
| Only metadata such as a signature | No action |

Consecutive visible text belongs to one IR text part even when signatures separate native parts. An untranslated part ends the text part but leaves the message item open. Each native text part has its own field state, reused by subsequent chunks of that part.

For `functionCall`, end reasoning and the message.

1. If `name` is not a nonempty string, raise `TypeError` with `Gemini GenerateContent functionCall requires a non-empty name`.
2. Set `call_id` to a nonempty string `id` or otherwise `IRAbsent`.
3. Treat null or absent `args` as `{}`. Require a JSON object or raise `TypeError` with `Expected a JSON object`.
4. If the name appears in `originalToolNames`, restore the original `name` and `namespace`.
5. For names in `customToolNames`, create `custom_tool_call`. If `args` has no keys, use empty input. Otherwise use `unwrapCustomToolInput(JSON(args))`. Append nonempty input. If it matches `args.input`, attach a fragment with state `{functionCall: {args: {input: state}}}`.
6. Otherwise create `function_call`. For names in `envelopedFunctionToolNames`, append `unwrapToolArguments(JSON(args)).json`. Otherwise append `JSON(args)`. If `args` exists and either there is no envelope or the unwrapped value is an object, attach a fragment with state `{functionCall: {args: state}}` or `{functionCall: {args: {arguments: state}}}`.
7. Immediately end the item with `completed`.

In step 6, `args: null` gets JSON state while its native value remains null. When the source writer encodes the sidecar, `referenceAssistantTurn` therefore throws `TypeError` with `Expected a JSON object` and the stream ends in error. The `stream null call args` vector captures this baseline behavior.

For `inlineData`, end the text part and increment the logical index. Lowercase the MIME type for classification. A prefix of `audio/` or the presence of `audioTranscription` indicates audio. Otherwise a prefix of `image/` indicates an image. Other data stays untranslated and leaves reasoning open. For translated data, end reasoning and add to the current message item.

- For audio, create `{type: "audio", audio: {media_type: original value, data: "", transcript?: ""}}`, then separately append nonempty data and transcript, each with a fragment. Include the `transcript` key whenever transcription exists, even if empty. State includes the nonempty entries among `{inlineData: {data}}` and `{audioTranscription: {text}}` in that order.
- For images, create `{type: "image", image: {data, media_type}}` without field state.

End either part immediately.

### 10.4 Field state and targetTurn key order

These rules determine the order and bytes of `referencedContentHashes` in the sidecar. `readGeminiGenerateContentEvents` produces the following state.

| Object | Keys in insertion order |
|---|---|
| Root | Array of length one containing `{parts}` |
| `parts` | Array in ascending native part index order with holes at unregistered positions |
| Visible and thought text | `text` |
| Audio | `inlineData` then `audioTranscription`, each present only for nonempty content. Their respective values are `{data}` and `{text}` |
| Function call | `functionCall` with value `{args}`. `args` is a JSON leaf for ordinary calls, `{arguments: json leaf}` for enveloped calls and `{input: text leaf}` for custom calls |

Only audio has two keys. Even when `audioTranscription` comes first on the wire, process `inlineData.data` first. Otherwise traversal follows native part order. Images and untranslated parts have no state.

In `targetTurn`, each content entry has keys `role` and `parts` in order. Each part and its nested objects preserve upstream wire key order, including the relative order within `functionCall` of `args` and `name`. Consecutive mergeable text already forms a single part. References replace only values.

The emitted state in 6.5 (`inlineData` and `audioTranscription` for media, one key otherwise) serves only to locate positions by `emittedFieldId`. Its key order and ID allocation do not affect the sidecar. The source writer registers no emitted state for thoughts, so reasoning text in a Gemini source sidecar is always literal regardless of upstream protocol.

Vectors such as `state order inline data before transcript` (Gemini to Gemini with transcription first on the wire) and other `state …` entries record the full sidecar. `sidecar version N restores` verifies restoration across all four versions.

### 10.5 Grounding

`groundingMetadata` is a cumulative snapshot. Reprocess all supports on every update, deduplicate by citation content and append only new citations.

`applyGroundingMetadata(choice, metadata)` returns immediately if there are no chunks. For each support, proceed as follows.

1. Use `resolveGroundingTarget` to identify the text run. Skip the support if no run matches.
2. For each entry in `groundingChunkIndices`, require a safe integer index, an existing chunk and a result from `groundingChunkToCitation`. Otherwise skip that entry.
3. If the run has closed and never had a citation, log a warning and stop processing this support.
4. Otherwise compute the range once per support. If available, append `output_text_range` to the citation. Use compact JSON for the citation as the key and skip existing keys.
5. For an open run, add to its list. For a closed run, log a warning and stop processing this support.

Finally, for each run with additions, write the full current list to `annotations`.

The warning is `Dropping Gemini GenerateContent grounding citation for closed text part` with `{choice, partIndex}`, where `partIndex` is the original support value or 0.

`resolveGroundingTarget(choice, segment)`:

1. Default missing `partIndex` to 0. Negative values and values other than safe integers yield no result.
2. For a nonzero value, select the run with that logical index and use base 0. No match yields no result.
3. For zero, return no result if there are no runs. For a single run, select it with base 0.
4. For multiple runs, measure byte offsets relative to all visible text concatenated. If `endIndex` is unusable, `startIndex` is present but unusable, or end ≤ start, select the last run with base 0. Otherwise select the run containing startByte, using the UTF-8 length preceding it as the base. Beyond all text, select the last run with its starting offset as the base.

`utf8ByteRangeToUTF16(choiceIndex, run, baseByte, startByte, endByte)`:

- If end ≤ start, return no result without warning.
- Subtract the base and clip to the run's UTF-8 length. If the end exceeds that length, warn with `Clamping Gemini GenerateContent grounding range to streamed text` for a nonempty clipped range or `Dropping Gemini GenerateContent grounding range outside streamed text` otherwise, attaching `{choice, startByte, endByte, availableBytes: base + run length}`.
- Return no result for an empty clipped range. Otherwise call `utf8RangeToUTF16`. Offsets inside a character, negative starts and lone surrogates in the text propagate errors unchanged and terminate the stream.

Default missing `startIndex` to 0. If present but not a safe integer, or if `endIndex` is unusable, keep the citation without a range. `ensureRunIndex(run)` builds a `TextCoordinateIndex` for the run on first use and extends it as text arrives. Use text available at processing time for ranges because the text part may still grow.

`groundingChunkToCitation(chunk)`:

| chunk | citation |
|---|---|
| `web.uri` is a nonempty string | `{type: "source_citation", source_kind: "url", source, source_label?}` with the label taken from `title` whenever present, including null |
| Present `retrievedContext` | `{type, source_kind: "document", source_label?, source_page_range?, source?, source_text?}`. For a positive safe integer `pageNumber` of n, use range `{start_one_based: n, end_one_based_exclusive: n + 1}`. Count `uri` and `text` only if nonempty strings. If both are missing, return no result |
| Other, such as `maps` or `image` | No result |

### 10.6 Logprobs

Empty or absent `chosenCandidates` has no effect. Process entries in order, skipping any whose `token` is not a string or whose `logProbability` is not a JSON number. Apply the same filter to `topCandidates[i].candidates` and emit `top_logprobs` if nonempty.

Before the first valid token, create `logprobs: [{scope: "choice", tokens: []}]`. Write tokens in order to `["logprobs", 0, "tokens", n]`, with n continuous across the entire choice. Each entry is `{token, logprob, top_logprobs?}`, preserving raw numbers.

## 11. Target usage and errors

### usageToIR(usage)

Validate before writing, treating null as absent. All validation labels use IR field names.

| Order | IR field | Value |
|---|---|---|
| 1 | `input_tokens_inclusive` | `promptTokenCount` plus `toolUsePromptTokenCount` if either is present |
| 2 | `cached_input_tokens` | `cachedContentTokenCount` |
| 3 | `total_tokens` | `totalTokenCount` |
| 4 | `output_tokens_inclusive` | `candidatesTokenCount` plus `thoughtsTokenCount` if either is present |
| 5 | `reasoning_tokens` | `thoughtsTokenCount` |
| 6 | Each modality | `collectModalityCounts` |

Finally, when an input total exists, check it with `splitInclusiveInputTokens(input, cached, absent)`. A cached count exceeding that total raises `RangeError`.

`INPUT_MODALITIES` maps `AUDIO`, `IMAGE` and `TEXT` to `input_audio_tokens`, `input_image_tokens` and `input_text_tokens` respectively. `OUTPUT_MODALITIES` maps `AUDIO` and `TEXT` to `output_audio_tokens` and `output_text_tokens` respectively.

`collectModalityCounts(details, mapping, result)` sums each entry's `tokenCount`. Skip unmapped modalities and null counts without validation. Both `promptTokensDetails` and `toolUsePromptTokensDetails` contribute to input. `candidatesTokensDetails` contributes to output. Ignore `cacheTokensDetails`.

### error.ts

`googleRpcErrorType(status)`:

| status | type |
|---|---|
| `INVALID_ARGUMENT`, `FAILED_PRECONDITION`, `OUT_OF_RANGE` | `invalid_request_error` |
| `UNAUTHENTICATED` | `authentication_error` |
| `PERMISSION_DENIED` | `permission_error` |
| `NOT_FOUND` | `not_found_error` |
| `ALREADY_EXISTS`, `ABORTED` | `conflict_error` |
| `RESOURCE_EXHAUSTED` | `rate_limit_error` |
| `UNAVAILABLE` | `overloaded_error` |
| `INTERNAL`, `DEADLINE_EXCEEDED`, `UNKNOWN`, `DATA_LOSS`, `UNIMPLEMENTED`, `CANCELLED` | `api_error` |
| Other | Absent |

`stringOf(value)` returns the value if it is a string, otherwise absence.

`googleRpcErrorToIR(source, envelopeDetails, requireMessage)`:

1. Take a string `message` or otherwise a string `msg`. If `requireMessage` is true and neither exists, return absence.
2. Infer the type from `status` first. If that fails and `code` is a safe integer (raw accepted), use `googleRpcStatusForHttpStatus(code)` and look up the resulting status in the table.
3. If `code` is not a safe integer and no type was inferred, use `extractStandardIRError` instead. A string `code` then becomes the IR `code`.
4. Otherwise return, in order, `message` (default `""`), `type` (prefer a string `source.type`, otherwise use the inferred value if any), `param` (string or null) and `provider_specific_fields`. Build the extension with `mergeErrorExtensions(source, represented fields, envelopeDetails)`. Represented fields are the message key used, explicit `type` and `param`. Numeric `code` and `status` therefore retain their names in the extension, and IR lacks `code`.

`readGeminiGenerateContentErrorBody(body)` first extracts the sole element of a length-one array. Return absence unless the result is a JSON object. After `unwrapErrorEnvelope`, convert with `requireMessage` set to true.

`geminiGenerateContentErrorFromEvent(event)` treats non-objects as `{}` without unpacking arrays. With `requireMessage` set to false, it always returns a result.

## 12. Platform behavior

| Behavior | Used for |
|---|---|
| UTF-16 lengths and slicing, UTF-8 offset conversion | Text segments and grounding |
| `JSON.stringify` compact output, key order and original number spelling | Arguments, citation deduplication and digests |
| Character set of `String.prototype.trim` | Whitespace detection in `parseFunctionCallArguments` |
| Regex `\d` matches only ASCII digits | Schema constraints |
| Stable sorting | Tool result order |
| `in` and own properties | `wrapFunctionResponseText` |

Inputs violating declared types produce the following errors, which propagate as ordinary errors.

| Input | Error |
|---|---|
| Null response part | `TypeError` with `Cannot read properties of null (reading 'thought')` |
| Response with `inlineData: null` | `TypeError` with `Cannot read properties of null (reading 'mimeType')` |
| Request part with multiple data fields | `Error` with `Gemini generateContent part sets conflicting content fields: text, functionCall.` |
| Request part without recognizable content | `Error` with `Gemini generateContent part has no recognized content. Keys present: (none).` |
