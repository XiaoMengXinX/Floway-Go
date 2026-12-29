# gateway/data-plane Gemini GenerateContent routes

This covers `gateway/data-plane/src/pipelines/chat/gemini-generate-content` except `stages/run-hosted-tools`, namely `:generateContent`, `:streamGenerateContent` and `:countTokens`. See [gateway-data-plane-gemini-hosted-tools.md](gateway-data-plane-gemini-hosted-tools.md) for Google Search and URL Context and [gateway-data-plane-chat-scenarios.md](gateway-data-plane-chat-scenarios.md) for Go packages, wiring and vector formats.

Dependencies

- [gateway-data-plane-common.md](gateway-data-plane-common.md) supplies `create*Stage` factories, `geminiRpcErrorPayload`, `internalGeminiRpcErrorPayload`, `renderGeminiHostError`, metering, affinity, `executePairwiseTranslation` and `reshapeTranslatedCountTokens`.
- [libs-protocols-gemini-generate-content.md](libs-protocols-gemini-generate-content.md) covers the accumulator, completion, modality checks, `mergeGeminiGenerateContentLogprobsResult`, key set constants and SSE encoding.
- `libs/protocols/common` supplies `googleRpcHttpStatusCode`, `captureExtras`, `splitInclusiveInputTokens` and frame constructors.
- `libs/translate` supplies `routeGeminiGenerateContentVia{OpenAIChatCompletions,AnthropicMessages,OpenAIResponses}` and the [images](libs-translate-images.md) functions `parseGeminiGenerateContentImageRequest`, `routeCanonicalImageViaOpenAIImagesGenerations`, `routeCanonicalImageViaOpenAIImagesEdits` and `openAIImagesResultToProtocolFrames`.
- `pipelines/image/common` supplies `imageTargetPicker`, `IMAGE_GENERATION_TARGET_PREFERENCE`, `IMAGE_EDIT_TARGET_PREFERENCE` and `executeImageResponseTranslation`. `pipelines/image/openai-images` supplies `prepareOpenAIImagesEditsUploadFromInline` and both targets.
- [upstreams-core-shared.md](upstreams-core-shared.md) covers `hasChatEndpoint`, `hasImageEndpoint` and `modelSupportsTextOutput`.
- `libs/json` and `libs/pricing` supply numeric and text helpers.

Relevant JavaScript behavior includes WHATWG URL parsing, `decodeURIComponent`, object key order, `Map` insertion order and object identity (`WeakSet`).

## 1. Pipeline

### 1.1 geminiGenerateContentRoute

`gateway:gemini-generate-content:action` has one branch stage that routes by URL action. `renderHostError` is `renderGeminiHostError(() => 500)`. All panics produce 500, including upstream dial failures.

`routeGeminiGenerateContentActionStage` (`gateway:gemini-generate-content:route-action`) needs `inbound.http.url` and `inbound.http.method`. Both branches consume both keys.

| action | Branch | Keys provided |
|---|---|---|
| `generateContent` | `generate` | `modelId`, `stream: false` |
| `streamGenerateContent` | `generate` | `modelId`, `stream: true` |
| `countTokens` | `countTokens` | `modelId` |
| Other | Short-circuit with 404, `Unknown Gemini model action: <action>` | |

URL parse failures and unknown actions both call `dump?.error("gateway")`, use `geminiRpcErrorPayload` as the body and take the status from `error.code`. Query parameters such as `alt` have no effect.

### 1.2 geminiGenerateContentGeneratePipeline

`gateway:gemini-generate-content` takes request keys `inbound.http.headers`, `inbound.http.body`, `modelId` and `stream`.

| Order | Stage | Notes |
|---|---|---|
| 1 | `parseGeminiGenerateContentHttpStage` | 2.2 |
| 2 | `encodeHttpStage` | Shared |
| 3 | `encodeGeminiGenerateContentResponseStage` | 6.3 |
| 4 | `createInboundEarlyStreamStage` | `toErrorEvent` is `operationErrorToGeminiGenerateContentErrorEvent` |
| 5 | `collectGeminiGenerateContentStreamStage` | 6.2 |
| 6 | `createStampResponseIdStage` | The ID is the base64url encoding of 16 random bytes. Set `responseId` on each event, retaining the key position if present or appending it otherwise. Return error events by original reference |
| 7 | `createResolveCandidatesStage` | `kind: "generation"`. `supports` is `hasChatEndpoint` or `hasImageEndpoint` |
| 8 | `filterGeminiGenerateContentCandidatesStage` | 3.2 |
| 9 | `createUnwrapAffinityStage` | `unwrapGeminiGenerateContentAffinity` |
| 10 | `applyTranslationDumpStage`, `runFailoverStage` | Shared. Subsequent stages run once per attempt |
| 11 | `createProjectAffinityIngressStage` | `projectGeminiGenerateContentAffinityIngress` |
| 12 | `stampGeminiGenerateContentAffinityEgressStage` | 4.3 |
| 13 | `runGeminiGenerateContentHostedToolsStage` | Documented separately |
| 14 | `suppressGeminiGenerateContentThoughtsStage` | 6.1 |
| 15 | `routeGeminiGenerateContentTargetStage` | 3.3 |

Errors are `geminiGenerateContentMissingModelError`, `geminiGenerateContentUnsupportedModelError("generate")` and `geminiGenerateContentRoutingUnavailableError`.

The hosted tool loop repeatedly calls `next` from step 14 onward. Each round runs translation and metering separately and records one usage entry. Affinity egress surrounds the loop, so signing runs once for the entire loop.

### 1.3 target

`geminiGenerateContentTarget` (`gateway:gemini-generate-content:target`)

1. `createRecordMeteringStage("geminiGenerateContent")` sets `operation` to `chat` when `geminiGenerateContentWantsImageOutput(payload)` is false. Otherwise `hasGeminiGenerateContentInlineInputImages` selects `image_edit` or `image_generation`. `measureStreamingTiming` is true when the request does not ask for images. `isFirstOutputToken` is `isGeminiGenerateContentFirstOutputToken`, `isInBandError` is `isGeminiGenerateContentErrorEvent` and usage uses `geminiGenerateContentUsageOptions`.
2. `shapeGeminiGenerateContentRequestStage`
3. `createEnforceStreamCompletenessStage` uses `GEMINI_GENERATE_CONTENT_MISSING_TERMINAL_MESSAGE` and `createGeminiGenerateContentStreamCompletenessTracker`.
4. `createDispatchUpstreamStage` returns 400 for unsupported operations with `Upstream kind '<kind>' does not support operation 'geminiGenerateContent'.`

`geminiGenerateContentCountTokensTarget` (`gateway:gemini-generate-content-count-tokens:target`) includes steps 1, 2 and 4. Metering specifies only `operation: "chat"`. The unsupported operation message is `Upstream kind '<kind>' does not support operation 'geminiGenerateContentCountTokens'.`

### 1.4 geminiGenerateContentCountTokensPipeline

`gateway:gemini-generate-content-count-tokens`

1. `parseGeminiGenerateContentCountTokensHttpStage`
2. `encodeHttpStage`
3. `encodeGeminiGenerateContentCountTokensResponseStage` (`gateway:gemini-generate-content-count-tokens:encode-protocol-response`) sets `wrapNonJson(text, status)` to `geminiRpcErrorPayload(status, text.trim() || "Upstream token counting request failed.")`.
4. `createResolveCandidatesStage` uses `supports` to check only `geminiGenerateContentCountTokensTargetPicker.canServe`, ignoring output modality. The unsupported model error is `geminiGenerateContentUnsupportedModelError("countTokens")`.
5. unwrap affinity, `applyTranslationDumpStage`, `runFailoverStage`, project affinity
6. `routeGeminiGenerateContentCountTokensTargetStage`

This pipeline omits the hosted tools stage. The translation branch rewrites its own request.

## 2. Request parsing

### 2.1 lib/parse-http.ts

`parseGeminiGenerateContentUrl(url)`

1. Parse relative to `http://localhost` and take `pathname`.
2. Find the first `/models/` and take everything after it. Parse failure, a missing marker or an empty suffix yields 404 `Missing Gemini model action.`
3. Apply `decodeURIComponent`, keeping the original text on failure.
4. Split at the last `:` into model and action. A missing, leading or trailing colon yields 404 `Unknown Gemini model action: <decoded text>`.
5. Strip one leading `models/` from the model. An empty result yields the same error.

The model may contain `/` and `:`.

`parseGeminiJsonObjectBody(body)` reports `Gemini generateContent request body must be valid JSON.` for invalid JSON and `Gemini generateContent request body must be a JSON object.` for a non-object.

### 2.2 parse stage

| Stage | name | payload |
|---|---|---|
| `parseGeminiGenerateContentHttpStage` | `gateway:gemini-generate-content:parse-http` | Shallow copy without `model` |
| `parseGeminiGenerateContentCountTokensHttpStage` | `gateway:gemini-generate-content-count-tokens:parse-http` | `extractCountTokensPayload(body)` |

Both stages need and consume `inbound.http.body` and provide `payload`. On body errors call `dump?.error("gateway")` and short-circuit with 400 `geminiRpcErrorPayload`.

`extractCountTokensPayload` uses `generateContentRequest` if it is an object, ignoring other top-level fields. Otherwise use the body itself. Remove `model`. If `contents` is not an array (`isGeminiContents`), set it to `[]`. `:generateContent` forwards requests with missing `contents` unchanged to native upstreams.

## 3. Target selection

### 3.1 geminiGenerateContentTargetPicker

`findGeminiGenerateContentTarget(model, payload)` returns a target or null.

| Request | Rule |
|---|---|
| Image output, no inline input images | `geminiImageGenerationTargetPicker` uses `imageTargetPicker("geminiGenerateContent", IMAGE_GENERATION_TARGET_PREFERENCE)` |
| Image output with inline input images | `geminiImageEditTargetPicker` uses the same picker with `IMAGE_EDIT_TARGET_PREFERENCE` |
| Other | Null if `modelSupportsTextOutput(model)` is false. Otherwise `geminiGenerateContentChatTargetPicker` tries `geminiGenerateContent`, `openaiChatCompletions`, `anthropicMessages` and `openaiResponses` in order |

`canServe` tests for a non-null result. On null, `pick` throws `Error("geminiGenerateContentTargetPicker.pick called on an unroutable candidate — filter via canServe first")`. Candidate filtering, hosted tools, thought filtering, affinity and routing use the same picker for consistent decisions.

`isGeminiOpenAIImageTarget(target)` matches `openaiImagesGenerations` or `openaiImagesEdits`.

### 3.2 filterGeminiGenerateContentCandidatesStage

`gateway:gemini-generate-content:filter-candidates` uses services `GatewayServices`, needs `candidates` and `payload`, provides `candidates` and can short-circuit with `response`.

Keep candidates satisfying `canServe` in their original order. If none remain, call `dump?.error("gateway")` and short-circuit with 400. `<id>` is the first candidate's model ID.

| Request | message |
|---|---|
| No image output requested | `Model <id> is an image generation model; set generationConfig.responseModalities to include "IMAGE".` |
| Input images present | `Model <id> does not support image editing via the Gemini generateContent endpoint.` |
| Other | `Model <id> does not support image generation via the Gemini generateContent endpoint.` |

### 3.3 routeGeminiGenerateContentTargetStage

`gateway:gemini-generate-content:route-target` is a branch that needs `model` and `payload` and can short-circuit with `response`.

Chat targets

| Target | Behavior |
|---|---|
| `self` | Original request |
| `openaiChatCompletions` | `executePairwiseTranslation` |
| `anthropicMessages` | As above, also provide `anthropicBeta: []` |
| `openaiResponses` | Pairwise translation, also provide `action: "generate"` |

Translation takes the original payload. Render input errors with `geminiGenerateContentInputError`.

Image targets

1. Run `parseGeminiGenerateContentImageRequest(payload)` and short-circuit on input errors.
2. `resolvePromptSegments` extracts text from each segment (expand `LazyText` from `fileStore`), trims it, drops empty segments and joins with `\n\n`. An empty result short-circuits with an input error using message `Image generation requires a non-empty text prompt.` and param `contents`.
3. For Generations, run `routeCanonicalImageViaOpenAIImagesGenerations(request, prompt, {modelVersion: model.id})` and invoke the target with `trip.target`.
4. For Edits, run `prepareOpenAIImagesEditsUploadFromInline(image, index, services)` in parallel. Once all finish, return the first input error by index, otherwise run `routeCanonicalImageViaOpenAIImagesEdits(request, prompt, files, {modelVersion})`.
5. Translate the response with `executeImageResponseTranslation`, setting `operation` to `generate` or `edit`. Expand scalar results with `openAIImagesResultToProtocolFrames`. Missing image data yields `emptyScalarImageError(head)` with 502 and `Image upstream response did not contain inline image data.`, preserving upstream headers.

Image targets depend only on whether the request asks for images. Steps 13 and 14 and affinity egress have no effect on them.

### 3.4 routeGeminiGenerateContentCountTokensTargetStage

`geminiGenerateContentCountTokensTargetPicker` tries `geminiGenerateContent` and `anthropicMessages`.

In `gateway:gemini-generate-content-count-tokens:route-target`, `self` forwards the request unchanged without processing hosted tool declarations or shim options. The Anthropic branch proceeds as follows.

1. Run `rewriteGeminiGenerateContentHostedToolsPayload(payload, model, targetApi, services)` and short-circuit on failure.
2. Call `routeGeminiGenerateContentViaAnthropicMessages` with the `TranslatedAssistantTurn` codec, `fallbackModel: model.id` and `fallbackMaxOutputTokens` when present. Omit `fileStore`. Short-circuit on input errors.
3. Remove `stream` from the translation and invoke the target with `anthropicBeta: []`.
4. Call `reshapeTranslatedCountTokens` with `targetApi: "anthropicMessages"`, `translateError: trip.error`, `fallbackErrorBody` set to `geminiRpcErrorPayload`, `invalidResponseError` set to `geminiRpcErrorPayload(502, message)` and `encodeCount(n) = {totalTokens: n}`.

With `fallbackErrorBody` available, non-JSON upstream errors already take Gemini form here.

## 4. Affinity

The carrier domain is `gemini-generate-content.part.thoughtSignature`.

### 4.1 unwrapGeminiGenerateContentAffinity(payload, codec)

For content with role `model`, decode each part's nonempty string `thoughtSignature` in order. Treat missing `contents` or `parts` as empty. If none are `owned`, return the original payload and `ACCEPT_ALL_AFFINITY_ANALYSIS`. Otherwise annotate shallow copies of owned parts (slot `thoughtSignature`).

Analysis requires no specific target. For each content item, project all its decoded blobs and use `incompatibleReasoningParts` to identify discarded thoughts. A thought is a part with `thought === true` and neither `functionCall` nor `functionResponse`. Compute `degrades` and `preferred` as in the [Anthropic route](gateway-data-plane-anthropic.md#41-unwrapanthropicmessagesaffinitypayload-codec).

### 4.2 projectGeminiGenerateContentAffinityIngress(payload, target)

Return the original payload if there are no annotations. Process only `model` content containing annotated parts.

1. Apply `projectOpaqueBlobForTarget` to annotated parts. Mark unannotated parts with a nonempty `thoughtSignature` as `preserve`.
2. Remove thoughts selected by `incompatibleReasoningParts`.
3. For annotated parts, `preserve` restores the original signature. `remove` strips `thoughtSignature` and drops the part if nothing substantive remains. In `lib/affinity.ts`, `hasPartContent` requires nonempty text or a key other than `text`, `thought` or `thoughtSignature`.
4. Remove the entire content item if parts is empty.

### 4.3 stampGeminiGenerateContentAffinityEgressStage

`gateway:gemini-generate-content:stamp-affinity-egress` uses services `GatewayServices`. The request needs `candidate`, `upstream`, `model` and `payload`. The response needs and provides `response`. Return failures and image target responses unchanged. Otherwise wrap the stream with `wrapGeminiGenerateContentAffinityEgress`.

Gemini carries signatures in part fields and has no separate signature event. Clients typically retain metadata from the beginning of a streamed element, so the signature belongs on its first part. The same element must never receive two successive signatures. Buffer one event until the next arrives to decide how to sign it.

#### Event loop

State consists of `pending` (the unsent event), `anchoredCandidates` (signed candidate indexes), `suppressedEvents` (events to withhold, tracked by object identity) and `terminated`.

| Input | Behavior |
|---|---|
| Regular event | Clone with `cloneGeminiGenerateContentEvent`. Use the clone as `next` to process and emit `pending`. The clone becomes the new `pending` |
| Error event | With no `next` and an unsuccessful end, process and emit `pending`, then emit the error unchanged. Continue reading without emitting |
| Stream error | Unless `terminated`, likewise emit `pending` first and then the error unchanged. Stop |
| Normal EOF | If the external signal has aborted, discard `pending` and stop. Otherwise process and emit it with no `next` and a successful end |

Withhold events that belong to `suppressedEvents` after processing.

`cloneGeminiGenerateContentEvent` moves `candidates` to the end. Each candidate's `index` defaults to 0 and must be a nonnegative safe integer when present (label `Gemini candidate index`). Shallow-copy content, the parts array and each part.

#### Elements

- `hasPartContent(part)` (`stages/stamp-affinity-egress.ts`) requires a nonempty string `text` or a key other than `text`, `thought` or `thoughtSignature`.
- `sameLogicalElement(a, b)` requires both parts to have `text` if either has `text`, with equal results for `thought === true`. Otherwise, if either has `functionCall`, both must have it with IDs present and equal. All other cases return false.
- `logicalElementGroups(parts)` groups part indexes in order. A part without content joins the current group only if signed and never affects comparisons. Start a new group when a part with content belongs to a different element from the preceding part with content in the current group.
- `firstElementIndexes` returns the first group containing a part with content, or an empty group if none. `firstContentIndexOfLastElement` returns the index of the first part with content in the last such group. `firstContentPart` returns the first part with content.

#### wrapGeminiGenerateContentEventAffinity(current, next, …, successfulTerminalBoundary)

For each candidate in `current` with `parts` (`hasContentParts`), let `nextCandidate` be the first candidate in `next` with the same index and `parts`. Proceed in order.

1. **Normalize** (`normalizeElementSignatures`) independently for current and nextCandidate. For groups with multiple signatures, keep only the last on the first part with content, or on the last part if none has content. An empty group is a programming error and throws `Error("Gemini generateContent signature group has no target Part")`. Delete parts that become empty.
2. **Move forward** (`relocateSignatureOnlyForward`). If nextCandidate exists and current has neither `finishReason` nor any part with content, take the signature of the first signed part in current and place it on the first part with content in the first element of nextCandidate. Keep any signature already there. Strip and remove all signed parts in current. If its parts become empty, mark the candidate for removal and transfer metadata forward.
3. **Move backward** (`relocateSignatureOnlyBackward`). If nextCandidate exists, current lacks `finishReason` and nextCandidate has no part with content, move the first signature from nextCandidate to the first part with content in the last element of current, overwriting any existing value. If nextCandidate runs out of parts, mark it for removal, transfer metadata to current and delete its `finishReason`.
4. **Handle continuation** (`relocateContinuationSignature`). If the first part with content in nextCandidate is signed and belongs to the last element of current, move its signature to the first part with content in that element in current, overwriting any existing value.
5. Determine whether the first element has ended (see below).
6. Apply `wrap` individually to all remaining signatures in current.
7. Stop if the index already belongs to `anchoredCandidates`. Otherwise use the following rules.

| Condition in priority order | Action |
|---|---|
| The first element is signed, or a signature exists without any elements | Mark as anchored |
| The first element exists and has ended | Set `wrap(undefined)` on its first part with content and mark as anchored |
| `finishReason` is present | Append a part containing only `wrap(undefined)` to parts and mark as anchored |
| Other | Wait for the next event |

**The first element has ended** if any of the following holds.

- Another part with content follows the element in current.
- current has `finishReason`.
- `next` exists but nextCandidate does not.
- nextCandidate has no part with content and step 3 did not mark it for removal.
- The first part with content in nextCandidate belongs to a different element.
- `next` is absent and `successfulTerminalBoundary` is true.

Thus EOF does not add a signature to `pending` emitted before a stream error or error event.

After processing all candidates, remove marked candidates from current and next. If this empties a previously nonempty `candidates` array in just one event, proceed as follows.

- If current becomes empty, use `mergeEventMetadata` to merge both sets of metadata into next, clear metadata from current and suppress current.
- If next becomes empty, merge into current, clear next and suppress next.

#### metadata

- `mergeEventMetadata(earlier, later, target)` first gathers keys outside `GEMINI_GENERATE_CONTENT_RESULT_KEYS` (later overrides earlier), then takes `later[key] ?? earlier[key]` in set order. Delete all keys except `candidates` from target and write known keys followed by extra keys. This puts `candidates` first.
- `clearEventMetadata(event)` removes all keys except `candidates`.
- `mergeCandidateExtras(earlier, later, target)` merges keys outside `GEMINI_GENERATE_CONTENT_CANDIDATE_KEYS` with later taking precedence. Merge `logprobsResult` using `mergeGeminiGenerateContentLogprobsResult`. Other known keys do not merge. For example, `groundingMetadata` and `avgLogprobs` disappear with the removed candidate.
- `transferCandidateMetadata(current, next)` writes the merge above into current. Any `role` and `finishReason` in next override current.
- `transferCandidateMetadataForward(current, next)` writes the merge into next, using the value from current if next lacks `role`.

`removeRelocatedSignatureParts(candidate, parts, removed?)` removes parts in the specified set with neither content nor signature. If parts becomes empty and `removed` was supplied, mark the candidate.

## 5. Request shaping

`shapeGeminiGenerateContentRequestStage` (`gateway:gemini-generate-content:shape-request`) needs `candidate`, `model` and `payload` and provides `payload`.

1. `normalizeGeminiGenerateContentEmptyToolsToolChoice` checks `emptyToolsToolChoiceNone` and whether `tools` is an empty array. If both hold, set `toolConfig.functionCallingConfig` to `{mode: "NONE"}`, preserving other `toolConfig` fields.
2. `applyGeminiGenerateContentRoleCompatibility`.
3. If `candidate.rules` exists, run `applyRulesToGeminiGenerateContent`.

**applyGeminiGenerateContentRoleCompatibility(payload, options)** returns the original payload unless `instructionRole` is `user`. Otherwise apply these rules.

- Change content roles `system` and `developer` to `user`, preserving other fields.
- Prepend nonempty `systemInstruction` as `{...systemInstruction, role: "user"}`. Nonempty (`hasNonEmptyGeminiSystemInstruction`) requires at least one qualifying part. With `text`, the text must be nonempty or another key must exist. Without `text`, at least one key must exist.
- If this inserts content or the original first item was not `user` (a missing role counts as `user`, absent content does not), set `systemInstruction` to `{parts: [{text: ""}]}`.
- Return the original payload if nothing changed. Missing `contents` throws a native `TypeError`.

## 6. Responses

### 6.1 suppressGeminiGenerateContentThoughtsStage

The `gateway:gemini-generate-content:suppress-thoughts` request needs `model` and `payload`. The response needs and provides `response`. Wrap the stream only for translated chat targets when `includeThoughts` is not true. Otherwise return it unchanged. This removes the empty thought parts that translation generates to carry signatures for hidden reasoning.

`suppressThoughtPartsStream` emits error events unchanged. In ordinary events, remove parts with `thought === true` from candidates with `parts`. Remove candidates with empty parts and no `finishReason`. Leave candidates without `parts` unchanged. `hasEventPayload` emits the result only for nonempty `candidates` or the presence of `usageMetadata`, `modelVersion`, `responseId`, `promptFeedback` or `modelStatus`. Drop events with only other fields.

### 6.2 collectGeminiGenerateContentStreamStage

`createCollectStreamStage("geminiGenerateContent")`. `createGeminiGenerateContentCollector` calls `dump?.frame` for each event and stops accumulating after the first error event.

- On error, call `dump?.failed(Error("<status>: <message>"))` and return `protocolError(googleRpcHttpStatusCode(error.code), errorEvent, upstreamHeaders)`.
- Otherwise return `coalesceClosingSignedTextParts(accumulator.result())`. An empty stream produces the accumulator's empty result without error. The target checks completeness.
- Stream errors yield 502 and `internalGeminiRpcErrorPayload(502, …)`.

`coalesceClosingSignedTextParts(result)` merges trailing signed text into the preceding text so `parts[0].text` contains the full answer. Scan left to right. If the previous accumulated part satisfies `isUnsignedPlainTextPart` and the current part satisfies `isClosingSignedPlainTextPart`, merge them into `{text: concatenatedText, thought: false (if present on the preceding part), thoughtSignature}`. Return the original object if unchanged.

- `isUnsignedPlainTextPart` requires a string `text` and allows only `text` and an optional false `thought`.
- `isClosingSignedPlainTextPart` requires a nonempty string `text` and a string `thoughtSignature` and allows only `text`, `thoughtSignature` and an optional false `thought`.

### 6.3 encodeGeminiGenerateContentResponseStage

`gateway:gemini-generate-content:encode-protocol-response` uses `createEncodeInboundProtocolResponseStage` with `renderError` set to `renderGeminiGenerateContentError`.

- `KEEP_ALIVE_FRAME` is `sseRawFrame("\n\n")`. Gemini has no keepalive event. Some official SDKs reject SSE comments but skip empty blocks.
- `onEvent` calls `dump?.frame` and additionally `dump?.failed("Upstream SSE reported an error")` for error events. Encode with `geminiGenerateContentProtocolFrameToSSEFrame`, which writes error events as JSON without the `data:` prefix.
- There is no `onEof`.
- `onError` (`encodeGeminiSseFailure`) uses `internalGeminiRpcErrorPayload(500, …)`, records the frame and encodes it with the same function.
- `panicLogMessage` is `Mid-stream panic while encoding Gemini GenerateContent SSE response`.

### 6.4 Usage

`sumGeminiGenerateContentUsage(left, right)` sums hosted tool rounds. If either side is null or undefined, return the other reference unchanged (undefined if both absent). Otherwise use left key order followed by keys unique to right.

| Key | Rule |
|---|---|
| `MODALITY_DETAIL_KEYS` includes `promptTokensDetails`, `cacheTokensDetails`, `candidatesTokensDetails` and `toolUsePromptTokensDetails` | Use `sumModalityTokenCounts`. Treat non-arrays as absent and omit the key if both are absent |
| Either side is a finite number | Add the values, treating a missing or nonnumeric counterpart as 0 |
| Other | Take right unless undefined, otherwise left |

`sumModalityTokenCounts` merges matching `modality` values in first occurrence order. Ignore nonfinite or nonnumeric `tokenCount` values. If none are numeric, keep only `modality` for that entry. Copy entries lacking `modality` individually to the end.

`billableUsageFromGeminiGenerateContentUsage(usage)` returns null if neither `promptTokenCount` nor `candidatesTokenCount` is a finite number. Otherwise apply these rules.

- `input` and `cacheRead` come from `splitInclusiveInputTokens(prompt + toolUsePrompt, cachedContentTokenCount, undefined)`. Throw if cache exceeds input.
- `outputImage` sums positive counts in `candidatesTokensDetails` for modality `IMAGE` (case-insensitive) via `sumImageModalityTokens`, capped at candidates. Include the key only for positive totals. Null details throw `TypeError` with `details is not iterable`.
- `output` equals candidates minus `outputImage` plus `thoughtsTokenCount`.
- `cacheWrite` and `cacheWrite1h` are 0. The tier is `billableServiceTier(serviceTier)`.

`geminiGenerateContentUsageOptions.createStreamAccumulator` converts non-error events with defined `usageMetadata` using `billableUsageFromGeminiGenerateContentEvent` and retains the last non-null result. `finish` follows the other chat protocols. Emit one usage entry if a result exists. Otherwise emit `requestOnlyUsageEntry` on normal completion and nothing on abnormal completion.

`createGeminiGenerateContentStreamCompletenessTracker` considers the stream complete after seeing `isGeminiGenerateContentTerminalEvent` or when `createGeminiGenerateContentCandidateCompletion()` reports that all candidates have finished.

## 7. Errors

`lib/errors.ts`

| Function | Result |
|---|---|
| `geminiGenerateContentGatewayError(status, message, extension?)` | `protocolError(googleRpcHttpStatusCode(status), geminiRpcErrorPayload(…))` |
| `geminiGenerateContentInputError({message, param?, code?})` | 400. Include any available `param` and `code` in the extension. Omit the extension if neither exists |
| `geminiGenerateContentMissingModelError(id)` | 404, `Model <id> is not available on any configured upstream.` |
| `geminiGenerateContentUnsupportedModelError(endpoint)(id)` | 400, `Model <id> does not support the Gemini generateContent endpoint.`. For `countTokens` use `Model <id> does not support countTokens.` |
| `geminiGenerateContentRoutingUnavailableError(message)` | 400 |

`renderGeminiGenerateContentError(error)`

| `kind` | Result |
|---|---|
| `transport` | Throw `error.error` |
| `aborted` | 499 without headers or body |
| `raw` with JSON body | Unchanged head and body |
| `protocol` | Upstream status with `error.error` as body |
| Other `raw` | Status `googleRpcHttpStatusCode(upstreamStatus)`. Body `geminiRpcErrorPayload` with the trimmed text as message, defaulting to `Upstream Gemini generateContent request failed.` if empty |

The last two rows remove `content-type` and retain all other headers. `renderGeminiGenerateContentHttpErrorBody` implements their shared behavior.

`operationErrorToGeminiGenerateContentErrorEvent(error)` returns the body from that shared logic. For `raw` JSON, the JSON text becomes the message here.

## 8. Vectors

Located in `internal/gateway/dataplane/chat/geminigeneratecontent/testdata/vectors/`.

| File | Coverage |
|---|---|
| `parse-http`, `errors`, `shape`, `usage`, `affinity` | Functions in 2.1, section 7, sections 3 and 5, 6.4, and 4.1 and 4.2 respectively |
| `hosted-tools`, `stage-hosted-tools-{config,loop,history}`, `scenario-hosted-tools` | See [hosted tools](gateway-data-plane-gemini-hosted-tools.md) |
| `stage-stamp-affinity-egress` | 4.3. `random <n>` denotes random event sequences |
| `stage-suppress-thoughts`, `stage-collect-stream`, `stage-filter-candidates`, `stage-shape-request` | Corresponding stages |
| `scenario-targets`, `scenario-upstream-errors`, `scenario-stream-errors`, `scenario-cancellation`, `scenario-early-stream`, `scenario-candidates`, `scenario-affinity` | Same topics as the [Anthropic route](gateway-data-plane-anthropic.md#9-vectors) |
| `scenario-images`, `scenario-count-tokens`, `scenario-specifics` | Image targets, counting, URL and protocol-specific behavior |
