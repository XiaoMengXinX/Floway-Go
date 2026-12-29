# upstreams/copilot: pipelines

See [upstreams-copilot-auth.md](upstreams-copilot-auth.md) for the overview, vector conventions, authentication stage and `createCopilotBuildHttpRequestStage`. For `copilotCaptureQuotaStage` see [upstreams-copilot-quota.md](upstreams-copilot-quota.md). For `rawModelFor` and hints see [upstreams-copilot-models.md](upstreams-copilot-models.md).

Dependencies

- `upstreams/core`: stages and `PROTOCOL_OPS`, `operationOk`, `protocolError`, `transportError`, `UpstreamContractError`, `decodeJsonObjectFromBufferedBody`, `formatBufferedBodySnippet`, plus functions from `opaque-trailer.ts`.
- `libs/pipeline`: `transformStream`, `defineStep` and header functions.
- `libs/protocols`: `serializeOpenAIImagesEditsRequest`, `fillEmptyNamespaceDescriptions`, `collectOpenAIResponsesTools`, `createRandomOpenAIResponsesItemId`, `isOpenAIResponsesCompactionItem`, `isOpenAIChatCompletionsErrorEvent`, `isFastServiceTier`, `parseBase64ImageDataUrl`, `isBase64ImageDataUrl`, `PROMPT_TOO_LONG_MESSAGE`, `DEFAULT_DECISION_PATHS`.
- `libs/translate`: `serializeDecisionRequest`. `libs/platform`: `fitWithin`, `dimensionsFromBytes`, `ImageProcessor`.
- `libs/json`: `unspillLazyText`, `isTextValue`, `isTextValueNonEmpty`, `decodeForgivingBase64`, `encodeBase64`, `encodeHex`, `readSafeJsonInteger`, `requireNonNegativeSafeJsonInteger`.

JavaScript behavior includes object spread and rest key order, object identity, RegExp, `TextDecoder` (fatal) and Set insertion order.

## 1. Overview

`copilotPipelines` has eight operations named `copilot:{slug}`. It omits `openaiCompletions`, `openaiAudioTranscriptions`, `geminiGenerateContent`, `geminiGenerateContentCountTokens`, `rerank` and `alphaSearch`. All requests use HTTP without WebSocket or session resumption. Pass `store` and `previous_response_id` through unchanged.

Stages appear outermost first. The common tail T consists of `copilotCaptureQuotaStage`, `readHttpResponseStage` and `sendHttpStage`.

| op | stage |
|---|---|
| Four standard operations | select-variant, authenticate, build, decode, T |
| `openaiChatCompletions` | select-variant, compress-images, authenticate, build, guard-whitespace, decode, T |
| `openaiResponses` | select-variant, compress-images, apply-item-id-membrane, authenticate, build, guard-whitespace, decode, T |
| `anthropicMessages` | handle-speed, select-variant, compress-images, normalize-thinking, normalize-beta, authenticate, build, attach-beta, apply-identity, rewrite-context-error, decode, T |
| `anthropicMessagesCountTokens` | select-variant, compress-images, normalize-beta, authenticate, build, attach-beta, decode, T |

Local checks and transformations precede authentication, so their failures send no requests.

Endpoints and bodies below use `model` for the selected raw ID.

| op | path | body |
|---|---|---|
| `openaiEmbeddings` | `/embeddings` | `{...payload, model}`, replacing string `input` with `[input]` |
| `openaiImagesGenerations` | `/v1/images/generations` | `{...payload, model}` |
| `openaiImagesEdits` | `/v1/images/edits` | `serializeOpenAIImagesEditsRequest(payload, model)` |
| `decision` | `decisionTarget.path`, default `DEFAULT_DECISION_PATHS[protocol]` | `serializeDecisionRequest(protocol, model, payload)` |
| `openaiChatCompletions` | `/chat/completions` | `{...prepared, model, stream: true}` |
| `openaiResponses` | `/responses` | Section 4 |
| `anthropicMessages` | `/v1/messages` | `{...wireBody, model, stream: true}` |
| `anthropicMessagesCountTokens` | `/v1/messages/count_tokens` | `{...payload, model}` |

Overwritten keys keep their positions. Append new keys in written order. `copilotOpenAIEmbeddingsBody` implements the embeddings `input` rule, leaving missing or differently shaped `input` unchanged. For `decision` without a target, `requireDecisionTarget` throws after obtaining the token.

### Select-variant

All select-variant stages call `rawModelFor`. If the raw ID differs from `model.upstreamModelId`, replace request `model` with a shallow copy updating `upstreamModelId`. Otherwise retain the original reference.

| stage name | endpoint | hints |
|---|---|---|
| `copilot:{slug}:select-variant` (`createCopilotSelectVariantStage(op)`, four standard operations) | Operation itself | None |
| `copilot:openai-chat-completions:select-variant` | `openaiChatCompletions` | `reasoningEffort`: `reasoning_effort`, treating empty or `none` as absent (`chatReasoningEffort`). Ignore `service_tier` |
| `copilot:openai-responses:select-variant` | `openaiResponses` | `fast`: `isFastServiceTier(service_tier)`. `reasoningEffort`: `reasoning.effort` with the same rules (`openaiResponsesReasoningEffort`), omitted for compact |
| `copilot:anthropic-messages:select-variant` | `anthropicMessages` | `context1m`: `anthropicBeta` contains `CONTEXT_1M_BETA`. `reasoningEffort`: `output_config.effort`. `fast`: `speed === "fast"` |
| `copilot:anthropic-messages-count-tokens:select-variant` | `anthropicMessages` | As above without `fast` |

Anthropic effort retains `none`. `createAnthropicSelectVariantStage({name, allowFast})` creates both Anthropic stages `copilotAnthropicMessagesSelectVariantStage` and `copilotAnthropicMessagesCountTokensSelectVariantStage`. The other two are `copilotOpenAIChatCompletionsSelectVariantStage` and `copilotOpenAIResponsesSelectVariantStage`.

## 2. Image compression

`createCopilotCompressImagesStage({name, compress})` replaces the payload with the result of `compress(payload, model.upstreamModelId, services.imageProcessor, services.fileStore)`. Its name is `copilot:{slug}:compress-images`. Both Anthropic operations share `copilotAnthropicMessagesCompressImagesStage` named `copilot:anthropic-messages:compress-images`. The host supplies `services.imageProcessor`.

### common/lib/image-compression.ts

- `compressBase64ImageToWebp(base64, calculator, processor)`: apply `decodeForgivingBase64` and get dimensions with `dimensionsFromBytes`. Use `calculator(dimensions)` as target for recognized images, otherwise null. Encode the result of `processor.compressToWebp(bytes, target)` as standard base64.
- `compressImageDataUrlToWebp(url, …)` returns the original URL when `parseBase64ImageDataUrl` is null, otherwise `data:image/webp;base64,{result}`.
- `memoize` shares in-flight computations and failures by input string. It constructs `memoizedDataUrlCompressor` and `memoizedBase64Compressor` for the lifetime of one stage execution.

Invalid base64 or processor failure fails the entire request with the original error. Process all images concurrently.

`targetSizeForOpenAIResponsesChat(modelId)` returns the calculator for `fitWithin`.

| model id | caps |
|---|---|
| Starts with `gemini` | `maxLongEdge` 2048 |
| Starts with `gpt-4o`, matches `/^gpt-4\.1(?!-?(?:mini\|nano))/` or starts with `gpt-5-mini` | `maxLongEdge` 2048, `maxShortEdge` 768 |
| Otherwise | `maxLongEdge` 2048, `maxArea` 2560000 |

`claudeImageCaps(modelId)` uses `HIGH_RES_CLAUDE_CAPS` (`maxLongEdge` 2576, `maxArea` 3588000) for versions 4.7 and later, otherwise `STANDARD_CLAUDE_CAPS` (1568, 1176000).

`parseClaudeVersion` obtains the version by first applying `stripClaudeDateSuffix` and then matching `CLAUDE_VERSION_PATTERN`: `/^claude-[a-z]+-(\d+)(?:[.-](\d{1,3}))?(?=-|$)/`. Missing minor defaults to 0 and a mismatch gives null. `isVersionAtLeast(version, major, minor)` returns false for null.

### Scope

| Function | Compression targets |
|---|---|
| `compressAnthropicInlineImages` | In message content of any role, where `source.type` equals `base64` compress `image` and equivalent images in array `tool_result.content`. Rewrite as `source: {type: "base64", media_type: "image/webp", data}`, retaining other block fields |
| `compressChatCompletionsInlineImages` | In content arrays of any role, `image_url` parts where `image_url.url` satisfies `isBase64ImageDataUrl`. Replace only `url`, retaining `detail` and other fields |
| `compressResponsesInlineImages` | In `message` content and `function_call_output` and `custom_tool_call_output` output arrays, process `input_image` where `image_url` satisfies `isBase64ImageDataUrl`. Replace only `image_url` |

- Copy-on-write: return the original payload without images. Unchanged messages, items and parts keep their references.
- Expand LazyText image data with `unspillLazyText`, sharing reads by blob within a request.
- Ignore Anthropic input `media_type` when deciding eligibility. Skip remote URLs.
- `isImageUrlPart`, `collectImageBlocks`, `rewriteImageBlock` and `rewriteMessageImages` implement the respective traversals and rewrites.

`compressResponsesInlineImages` marks the resulting part with the compressed URL (`compressedImageUrl`, non-enumerable, excluded from serialization and lost on shallow copy). When the same part object reenters with `image_url` still equal to that value, skip repeated lossy compression. Go uses an internal marker excluded from serialization. `compressResponsesPayload` returns the original payload for unchanged input.

## 3. OpenAI Chat Completions

`copilotOpenAIChatCompletionsPipeline`. `prepared = attachCacheControlMarkers(splitGeminiToolCallContent(payload, model))` with headers `deriveOpenAIChatCompletionsWireHeaders(prepared.messages)`.

### splitGeminiToolCallContent(payload, modelId)

Apply only to model IDs starting with `gemini` and containing an eligible message. Otherwise return the original payload. `shouldSplitAssistantMessage` requires role `assistant`, nonempty array `tool_calls` and content consisting of nonempty text (string or LazyText) or a nonempty array.

`splitAssistantMessage` replaces it with two messages.

1. `{role: "assistant", content, name?}`, including `name` only when defined.
2. A shallow copy of the original message with `content` set to null, retaining other fields including `reasoning_opaque`.

The split preserves content that Copilot's Gemini conversion would discard when paired with `tool_calls`.

### attachCacheControlMarkers(payload)

Mark the following messages with `copilot_cache_control: {type: "ephemeral"}` (`selectCacheMarkerIndexes`).

- From the start take up to two (`COPILOT_CONTEXT_CACHE_SYSTEM_MARKER_LIMIT`) eligible messages with role `system`.
- From the end take up to two (`COPILOT_CONTEXT_CACHE_NON_SYSTEM_MARKER_LIMIT`) eligible messages with other roles, including `developer`.

Eligibility (`isCacheMarkerEligible`) requires nonempty text or a nonempty content array. Without eligible messages return the original payload. Otherwise copy only marked messages.

### Header

| Header | Value |
|---|---|
| `x-initiator` | If the last message has role `assistant` or `tool` use `agent`, otherwise `user`. Empty lists use `user` |
| `copilot-vision-request` | If any message content array contains `image_url` use `true` |

### copilotOpenAIChatCompletionsGuardWhitespaceStage

Named `copilot:openai-chat-completions:guard-whitespace`. Return failures unchanged. On success use `transformStream` to check each event (`isWhitespaceExceeded`).

- Skip error events.
- For every `delta.tool_calls` entry of each choice, accumulate nonempty `function.arguments` keyed by `{choice.index}:{toolCall.index}`.
- Validate indices with `requireNonNegativeSafeJsonInteger` using labels `Chat Completions choice index` and `Chat Completions tool call index`. Invalid indices throw `RangeError` and end the stream with a panic.
- On overflow suppress the event and terminate with `err({kind: "incomplete", message})` and message `Copilot tool call arguments contained excessive consecutive whitespace, indicating a degenerate response.` (`WHITESPACE_ABORT_MESSAGE` in this file).

### checkWhitespaceOverflow(text, currentCount)

Return `{count, exceeded}`. For each character increment count for CR, LF or TAB, leave it unchanged for spaces and reset it to zero otherwise. When count first exceeds `MAX_CONSECUTIVE_WHITESPACE` (20) immediately return `{count, exceeded: true}`. Empty or space-only text leaves count unchanged and never triggers overflow, even above 20.

The baseline uses four regular expressions `COUNTED_WHITESPACE_TEST`, `NON_WHITESPACE_TEST`, `SPACE_GLOBAL` and `COUNTED_WHITESPACE_SPAN` equivalent to this character loop. Go can loop directly.

## 4. OpenAI Responses

`copilotOpenAIResponsesPipeline`.

### Request

```
wireBody = stripImageGenerationFromPayload(stripServiceTier(fillEmptyNamespaceDescriptions(payload)))
```

| action | input | stream |
|---|---|---|
| `generate` | `wireBody.input` | true |
| `compact` | Append `{type: "compaction_trigger"}` (`COMPACTION_TRIGGER`) | false |

The body is `{...wireBody, input, stream, model}`. Copilot has no compact endpoint, so both go to `/responses`.

`stripServiceTier(payload)` removes key `service_tier` whenever present regardless of value, otherwise returning the original reference.

`stripImageGenerationFromPayload(payload)`:

1. If `tools` is an array remove entries where `type` equals `image_generation`. On change delete key `tools` if nothing remains, otherwise write the new list.
2. In input apply the same filtering to `additional_tools` and `tool_search_output` field `tools`, allowing empty arrays.
3. On change rebuild the payload by excluding `tools` from original keys, then writing `tools` if present followed by `input`. `input` retains its original position and `tools` moves to the end.
4. Adjust `tool_choice` according to the new payload.

| Condition in order | Result |
|---|---|
| Object with `type` equal to `image_generation` | If `collectOpenAIResponsesTools` is empty remove `tool_choice`, otherwise use `none` |
| `type` is `allowed_tools` and filtering leaves the count unchanged | Unchanged |
| Same type, empty after filtering and `mode` is `auto` | `none` |
| Same type, otherwise | Replace its `tools`, possibly empty |
| Value `required`, tools removed this time and none remain | Remove `tool_choice` |
| Otherwise | Unchanged |

The first row applies regardless of tool removal. `isImageGenerationTool` and `isImageGenerationToolChoice` inspect only `type`. Return the original reference when unchanged.

`deriveOpenAIResponsesWireHeaders(input)` uses input after appending the trigger.

| Header | Value |
|---|---|
| `x-initiator` | If the last item exists and its `role` is absent, null, empty string or `assistant` use `agent`, otherwise `user` |
| `copilot-vision-request` | If any `message` content or `function_call_output` or `custom_tool_call_output` output is an array containing `input_image` use `true` (`itemHasImage`) |

### Item ID membrane

Copilot item IDs are unstable and replaying encrypted state requires the original ID. Membrane exposes locally generated IDs to clients, appends the original ID to encrypted content and restores it on replay.

`copilotOpenAIResponsesItemIdMembraneStage` named `copilot:openai-responses:apply-item-id-membrane` applies `restoreInputItemIds(payload)` on requests. For successful responses use `transformStream` per event, applying `generate` with `normalizeStreamEvent` and `compact` with `normalizeCompactionStreamEvent`. Maintain separate state per stream. Exceptions end the stream with a panic.

#### item-id-carrier.ts

| Function | Behavior |
|---|---|
| `wrapCopilotItemId(value, id)` | Empty ID throws `TypeError`: `Cannot carry an empty Copilot item id`. After `decodeOpaqueValue(value)` use UTF-8 JSON `{"version":1,"origin":…,"id":…}` (compact with fixed key order) as the trailer for `appendOpaqueTrailer`. JSON exceeding 65535 bytes throws `RangeError`: `Copilot item id metadata exceeds the 2-byte length marker` |
| `unwrapCopilotItemId(value)` | If `splitOpaqueTrailer(value)` is null return `{kind: "foreign", value}`. Parse the trailer with fatal UTF-8 decoding and JSON, validate via `parseData` then apply `encodeOpaqueValue(original, origin)`. Return `{kind: "owned", value: original value, version, origin, id}` on success. Any failure returns foreign with the original value |

`textEncoder` and `fatalTextDecoder` are shared stateless UTF-8 codecs. The latter strips a leading BOM.

`parseData` requires an object with exactly three keys. `version` must be 1, `origin` one of `raw`, `base64` and `base64url`, and `id` a nonempty string. Key order and whitespace are unrestricted. `1.0` also counts as 1.

#### Output items

`COPILOT_OUTPUT_ITEM_POLICIES`:

| Type | Prefix | Encrypted field |
|---|---|---|
| `message` | `msg` | |
| `reasoning` | `rs` | `encrypted_content` |
| `function_call` | `fc` | |
| `custom_tool_call` | `ctc` | |
| `web_search_call` | `ws` | |
| `tool_search_call` | `tsc` | |
| `tool_search_output` | `tso` | |
| `program` | `cm` | `fingerprint` |
| `program_output` | `cmo` | |
| `agent_message` | `amsg` | In content parts of type `encrypted_content`, field `encrypted_content` |
| `compaction` | `cmp` | `encrypted_content` |
| `shell_call` | `sh` | |
| `shell_call_output` | `sho` | |
| `apply_patch_call` | `apc` | |

- `copilotOutputItemType(item)` maps all three compaction spellings to `compaction`. Look up other types by own key. Unknown types throw `TypeError`: `Unsupported Copilot OpenAI Responses output item type '{type}'`.
- `createPublicItemId(type)`: `{prefix}_{16 random bytes in lowercase hex}`.
- `mapCarrierValues(item, transform)` transforms string values of encrypted fields and returns a shallow copy. Return the original item for types without encrypted fields, unknown types or non-string values. For `program` skip type checks on `fingerprint`. A missing value throws native `TypeError`: `Cannot read properties of undefined (reading 'length')`.
- `carrierValueCount(item)` counts these string values.

`normalizeObservedItem(item, publicId)` validates type first. Without encrypted values replace only `id`. With encrypted values require a nonempty original string `id` or throw `TypeError`: `Copilot OpenAI Responses {item.type} item has replay state but no upstream id`. Then wrap each encrypted value and replace `id`. An item may carry different original IDs across events. Wrap each using the value at that event.

#### Events

`createStreamItemIdState()` maps `output_index` to `{type, publicId, added}`. `trackObservedItem` generates a public ID on first seeing the index. Subsequent observations must have the same type or throw `TypeError`: `Copilot OpenAI Responses output_index {i} changed type from {previous type} to {item.type}`.

`normalizeItemLifecycleEvent(event, state, filter)` handles events as follows.

| Event | Handling |
|---|---|
| `response.output_item.added` | Validate `output_index` (`requireNonNegativeSafeJsonInteger` with label `Copilot OpenAI Responses output_index`), register and replace the item. Duplicate added throws `TypeError`: `Copilot OpenAI Responses emitted output_item.added twice for output_index {i}` |
| `response.output_item.done` | As above, allowing missing prior added |
| `response.queued`, `created`, `in_progress`, `completed`, `incomplete`, `failed` | Return the original event for empty `output`. Otherwise register and replace each item using its array index |
| Otherwise | null |

Items and events outside the filter pass through unchanged.

`normalizeStreamEvent(event, state)` proceeds as follows after the table returns null.

1. Return `error` events unchanged.
2. Types in `ITEM_ID_EVENT_TYPES` (48, see `constants.json`) require `item_id`.
3. For types in `NO_ITEM_ID_EVENT_TYPES` (`response.shell_call_command.added`, `.delta`, `.done`) return unchanged if key `item_id` is absent.
4. Unknown types with own key `item` or `response` throw `TypeError`: `Unsupported Copilot OpenAI Responses stream event type '{type}'`. Return unchanged without key `item_id`.
5. Non-string `item_id`: `TypeError`, `Copilot OpenAI Responses event '{type}' {reason}` with reason `is missing item_id` for category 2 and `carries an invalid item_id extension` otherwise.
6. If `output_index` is not a nonnegative safe integer (`readSafeJsonInteger`, accepting raw number `0.0`), use the same prefix with `carries item_id without output_index` for category 2 and `carries an invalid item_id extension` otherwise.
7. Unregistered index (`trackedAt`): `TypeError`, `Copilot OpenAI Responses event references output_index {i} before output_item.added`.
8. Return a shallow copy replacing `item_id` with the public ID. Ignore the original `item_id` value for matching.

`normalizeCompactionStreamEvent(event, state)` applies `normalizeItemLifecycleEvent` only to compaction items. Other items and events pass through unchanged because retained messages already have locally generated IDs.

#### Input

`restoreInputItemIds(payload)` returns a new payload applying `restoreInputItem` to each input item. Unwrap encrypted fields, leaving foreign values unchanged. Collect original owned IDs. If none retain the item's original `id`. For exactly one distinct ID set `id` to it. Multiple distinct IDs throw `TypeError`: `Copilot OpenAI Responses item carries conflicting upstream ids`.

### copilotOpenAIResponsesGuardWhitespaceStage

Named `copilot:openai-responses:guard-whitespace` and restricted to successful `generate` responses. For `response.function_call_arguments.delta` accumulate by `output_index` (label `OpenAI Responses output_index`) using `checkWhitespaceOverflow(delta)`.

On overflow log a warning, suppress the original event, emit `{type: "error", message: "Tool call arguments contained excessive whitespace, indicating a degenerate response.", code: "api_error"}` (`whitespaceAbortErrorEvent`) and end with normal EOF. Unlike chat completions this emits a protocol error event instead of an err entry. Skip `custom_tool_call_input`.

### Compact response

The decode stage is `createDecodeOpenAIResponsesStage({name: "copilot:openai-responses:decode-protocol-response", compact: decodeCopilotCompactionResult})`.

`decodeCopilotCompactionResult(body, {req, head})`:

1. If `decodeJsonObjectFromBufferedBody` fails return `transport` with head.
2. If `output` is not an array return `transport` with head, `UpstreamContractError` and message `Copilot compaction response ({status}) missing output array: {snippet}` including `status`, `contentType`, `bodySnippet` and `headers`.
3. Otherwise `ok(compactionResponse(req.payload.input, body))`. `req.payload.input` excludes the trigger.

`compactionResponse(input, generated)`:

1. Traverse input backward considering only items where `type` is `message` and role belongs to `RETAINED_ROLES` (`user`, `assistant`, `developer`, `system`) (`isRetainedMessage`).
2. `normalizeContent` converts strings to `[{type: "input_text", text}]`. In arrays change `output_text` to type `input_text`, retaining other fields. Leave other parts unchanged.
3. Estimate each `input_text` as `ceil(UTF-8 byte count / 4)` (`APPROX_BYTES_PER_TOKEN`) tokens and other parts as zero. Count at least one token per message.
4. Stop when adding a message would exceed 64000 (`RETAINED_BUDGET_TOKENS`) and at least one message is retained. Always keep the newest. Stop at the first message that does not fit without searching for shorter earlier messages.
5. Retain items as `{type: "message", id, status, role, content, phase?}`. Generate `id` anew with `createRandomOpenAIResponsesItemId("message")`, default `status` to `completed`, include `phase` only when defined and drop other fields.
6. Keep every compaction item in `generated.output` without a count limit. If none exist throw `Error`: `Copilot's compaction trigger turn returned no compaction output item` and fail the entire run.
7. Return `{...generated, object: "response.compaction", output: [retained items in original order, ...compaction item]}`.

`encoder` is a shared UTF-8 encoder. ID generation runs newest to oldest. This order lies outside the contract.

## 5. Anthropic Messages

`copilotAnthropicMessagesPipeline` and `copilotAnthropicMessagesCountTokensPipeline`.

### copilotAnthropicMessagesHandleSpeedStage

Named `copilot:anthropic-messages:handle-speed`.

1. Empty `rawModelsForEndpoint(model, "anthropicMessages")` throws with the same text as `rawModelFor`.
2. If `speed === "fast"` and `copilotModelSupportsFastVariant` is false, short-circuit with `protocolError(400, …)`, error `{type: "error", error: {type: "invalid_request_error", message}}` and message ``'{model.id}' does not support the `speed` parameter.``, without headers or `dialStartedAt`.
3. On success with `speed === "fast"` set each `message_start` field `message.usage.speed` to `fast`. Copilot responses omit this field.

### copilotAnthropicMessagesNormalizeThinkingStage

Named `copilot:anthropic-messages:normalize-thinking`. Copilot disconnects after prolonged silence, so always request summaries and hide them according to client preference.

`resolveAnthropicMessagesDownstreamThinkingDisplay(body, modelId)`: when `thinking.type` is `enabled` or `adaptive` inspect `display`. If defined, use `isAnthropicMessagesThinkingDisplay` to validate it. Return `omitted`, `summarized` and `full` unchanged. Return undefined for invalid values including null. Otherwise use `omitted` for version 4.7 or later and `summarized` for older versions.

`promoteAnthropicThinkingDisplay(body, modelId)` returns `{body, shouldExposeOmitted}`. With thinking enabled apply these rules.

| Client display | Sent display | `shouldExposeOmitted` |
|---|---|---|
| `omitted` | `summarized` | true |
| `summarized` | `summarized` | false |
| `full` | Unchanged | false |
| Invalid | Unchanged | false |

With thinking disabled keep the original body reference and return false for the flag. `modelId` is the selected raw ID.

On `shouldExposeOmitted` and success use `omitThinkingTextFromEvent` on each event. For type `thinking` in `content_block_start` set `thinking` to an empty string and retain other fields. Drop `thinking_delta`. Leave other events including `signature_delta` unchanged.

### copilotAnthropicMessagesNormalizeBetaStage

Named `copilot:normalize-anthropic-beta` and shared by both operations. `normalizeCopilotAnthropicBeta(anthropicBeta, body)` proceeds as follows.

1. Retain values in `ALLOWED_ANTHROPIC_BETAS` and deduplicate in order: `interleaved-thinking-2025-05-14` (`INTERLEAVED_THINKING_BETA`), `context-management-2025-06-27` (`CONTEXT_MANAGEMENT_BETA`), `advanced-tool-use-2025-11-20`.
2. If the client supplied no betas (empty array), thinking is `enabled` and `budget_tokens` is truthy, append interleaved-thinking.
3. When `context_management` is defined (including null) append context-management unless already included.

Unsupported client betas prevent step 2. Earlier variant selection uses original betas, so `context-1m-2025-08-07` can select a 1M variant even though it never goes outbound.

### Request body

Messages uses `wireBody = stripEagerInputStreaming(stripCacheControlExtensions(applyTopLevelCacheControl(stripKnownSpeed(payload).body)))`. count_tokens skips these four steps and sends `speed`, `cache_control` and `stream` unchanged.

| Function | Behavior |
|---|---|
| `stripKnownSpeed(body)` | Remove `speed` for `fast` or `standard` and retain other values. Return `{body, stampFast}` |
| `applyTopLevelCacheControl(body)` | See below |
| `stripCacheControlExtensions(body)` | See below |
| `stripEagerInputStreaming(body)` | If any tool has key `eager_input_streaming` remove it from all tools |

`applyTopLevelCacheControl` returns the original reference if top-level `cache_control` is absent (undefined). Null counts as present. Otherwise delete the top-level field and search backward from the last message.

- For string or LazyText content replace with a single `{type: "text", text, cache_control}` and stop, even for empty text.
- For array content search backward for blocks of type `text`, `image`, `tool_use` or `tool_result` (`isCacheableBlock`). At the first match add `cache_control` only if undefined, then stop. Without a match continue to the preceding message.

`stripCacheControlExtensions` examines `system[]`, `tools[]`, message content blocks and `tool_result.content[]`. From their `cache_control` remove `scope` and `ttl` (`stripExtensionsFromBlock`, `stripExtensionsFromContentBlock`). Leave `cache_control` unchanged for non-objects or when both keys are absent. If empty after removal delete the entire `cache_control`. Return the original reference when unchanged (`mapIfChanged`). Otherwise write `system`, `tools` and `messages` back in place. Null `tools` throws native `TypeError`: `Cannot read properties of null (reading 'map')`.

### Header

`deriveAnthropicMessagesWireHeaders(payload, wireBody)` uses the payload before rewriting.

| Header | Value |
|---|---|
| `x-initiator` | When `classifyAnthropicCompact(payload)` is non-null use `agent`, otherwise `deriveAnthropicInitiator(wireBody.messages)` |
| `copilot-vision-request` | For `anthropicMessagesHaveImage(wireBody.messages)` use `true` |
| `x-interaction-type` | For classification `compact-request` use `conversation-compaction` |

`deriveAnthropicCountTokensWireHeaders(body)` has only the first two entries. `x-initiator` takes `deriveAnthropicInitiator` directly.

`deriveAnthropicInitiator(messages)`: if the last message is not from the user (including an empty list) return `agent`. For non-array content return `user`. If any block differs from `tool_result` return `user`, otherwise (including empty arrays) `agent`.

`anthropicMessagesHaveImage(messages)` detects `image` in a content array or `tool_result.content` arrays containing `image` regardless of source type.

`classifyAnthropicCompact({messages, system})` identifies automatic Claude Code compaction and resumption in order.

1. `isCompactLastMessage`: last message text contains `COMPACT_TEXT_ONLY_GUARD`, `COMPACT_SUMMARY_PROMPT_START` and any of `COMPACT_MESSAGE_SECTIONS`: `compact-request`.
2. `isAutoContinueLastMessage`: text starts with any of `COMPACT_AUTO_CONTINUE_PROMPT_STARTS`: `auto-continue`.
3. `isCompactSystemPrompt`: system text or any system block starts with any of `COMPACT_SYSTEM_PROMPT_STARTS` (`startsWithCompactSystemPrompt`): `compact-request`.
4. null.

`lastUserMessageText(message)` returns empty text for non-user roles and strings unchanged. For arrays take `text` blocks, discard those starting with `<system-reminder>` and empty ones, then join with two newlines. Treat LazyText as absent for matching.

| Constant | Value |
|---|---|
| `COMPACT_TEXT_ONLY_GUARD` | `CRITICAL: Respond with TEXT ONLY. Do NOT call any tools.` |
| `COMPACT_SUMMARY_PROMPT_START` | `Your task is to create a detailed summary of the conversation so far` |
| `COMPACT_MESSAGE_SECTIONS` | `Pending Tasks:`, `Current Work:` |
| `COMPACT_SYSTEM_PROMPT_STARTS` | `You are a helpful AI assistant tasked with summarizing conversations`, `You are an anchored context summarization assistant for coding sessions.` |

`COMPACT_AUTO_CONTINUE_PROMPT_STARTS`:

1. `This session is being continued from a previous conversation that ran out of context. The summary below covers the earlier portion of the conversation.`
2. `Continue if you have next steps, or stop and ask for clarification if you are unsure how to proceed.`
3. `The previous request exceeded the provider's size limit due to large media attachments. The conversation was compacted and media files were removed from context.`

### copilotAnthropicMessagesApplyIdentityStage

Named `copilot:anthropic-messages:apply-identity` and used only for messages after build. The stage uses payload `metadata.user_id` (strings only, defaulting to empty for absent or empty values) and `model.upstreamModelId` to call `applyAnthropicClaudeCodeIdentityHeaders(headers, upstreamModelId, userId)`.

1. `parseUserIdMetadata(userId)` yields `{safetyIdentifier, sessionId}`.
2. For non-null `sessionId` apply `setHeader("x-interaction-id", deriveSessionInteractionId(sessionId))`.
3. `useClaudeCodeProxy` is `!isClaudeAgentIdentityRejected(upstreamModelId) && safetyIdentifier !== null && sessionId !== null`. If true apply `setHeader("user-agent", CLAUDE_AGENT_USER_AGENT)`, `deleteHeader("copilot-integration-id")`, `setHeader("openai-intent", "messages-proxy")` and `setHeader("x-interaction-type", "messages-proxy")` in order. Leave other headers unchanged.

`parseUserIdMetadata(userId)` returns `{safetyIdentifier, sessionId}` with null for missing values. Empty userId gives all nulls. Otherwise proceed as follows.

- Take the first capture from legacy patterns `user_([^_]+)_account` and `_session_(.+)$` (`.` excludes line terminators). Skip JSON parsing if both are non-null.
- Otherwise parse as a JSON object (arrays, non-objects and parse failures yield null). Accept only nonempty string fields without trimming.
- `safetyIdentifier` takes legacy safety, JSON `device_id` then JSON `account_uuid` in order. `sessionId` takes legacy session then JSON `session_id`. Legacy matches operate on raw text regardless of overall format validity.

`isClaudeAgentIdentityRejected(upstreamModelId)` converts the upstream ID to `copilotPublicModelId` and returns true for equality with `claude-opus-4-8` or prefix `claude-opus-4-8-`. The rejection set `UPSTREAM_REJECTS_CLAUDE_AGENT_IDENTITY` is `{'claude-opus-4-8'}`.

`deriveSessionInteractionId(sessionId)` takes the first 16 bytes of SHA-256 over UTF-8, sets UUID v4 version and variant bits and emits lowercase output. For example `sess-1` gives `abe633f3-a47a-4758-974e-abe9160daf36`.

### copilotAnthropicMessagesRewriteContextErrorStage

Named `copilot:anthropic-messages:rewrite-context-error` and used only for messages. `rewriteAnthropicContextWindowError(error)` returns a new error in the following cases (`isAnthropicContextWindowError`), otherwise null.

- `protocol`: `error.error.message` or `error.error.type` contains `Request body is too large for model context window` or `context_length_exceeded` (`isContextWindowErrorText`, case-sensitive).
- `raw`: `formatBufferedBodySnippet(body)` (at most 1024 code units) contains either.

The new error is `protocol` with `head` set to `{status: 400, headers: original headers}` and error `{type: "error", error: {type: "invalid_request_error", message: PROMPT_TOO_LONG_MESSAGE}}`. This message triggers automatic compaction in Claude Code.
