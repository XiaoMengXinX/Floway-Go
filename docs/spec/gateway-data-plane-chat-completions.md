# gateway/data-plane: OpenAI Chat Completions route

Covers `gateway/data-plane/src/pipelines/chat/openai-chat-completions` for `POST /v1/chat/completions`. See [gateway-data-plane-chat-scenarios.md](gateway-data-plane-chat-scenarios.md) for Go packages, assembly, and vector formats.

Dependencies

- [gateway-data-plane-common.md](gateway-data-plane-common.md) supplies `create*Stage` factories, OpenAI error functions, metering, affinity, `executePairwiseTranslation`, `restoreLoweredStream`, and `foldsExclusiveCacheTokens`.
- [libs-protocols-openai-chat-completions.md](libs-protocols-openai-chat-completions.md) supplies the event accumulator, error event detection, terminal finish reason, and SSE encoding.
- `libs/translate` supplies `routeOpenAIChatCompletionsVia{AnthropicMessages,OpenAIResponses,GeminiGenerateContent}` and the [lowering](libs-translate-lowering.md) function `lowerOpenAIChatCompletionsCustomTools`.
- `libs/json` supplies `isJsonObject`, `readFiniteJsonNumber`, `requireFiniteJsonNumber`, `requireNonNegativeSafeJsonInteger`, `isTextValue`, `isTextValueNonEmpty`, `concatTextValues`, `unspillLazyFields`, and `encodeHex`.
- `libs/protocols/common` supplies `openaiErrorBody`, `splitInclusiveInputTokens`, and frame constructors.
- `libs/pricing` supplies `billableServiceTier`.

Preserve JavaScript object key order, inherited property lookup on ordinary objects, and native `TypeError` messages.

## 1. Pipeline

### 1.1 openaiChatCompletionsRoute

`gateway:openai-chat-completions` sets `renderHostError` to `renderOpenAIHostError`. The spaces are `gatewaySpace`, `protocolOpSpaces.openaiChatCompletions`, and `openaiStreamUsageSpace`. The last declares the protocol-private request key `includeUsage: boolean`.

| Order | Stage | Notes |
|---|---|---|
| 1 | `parseOpenAIChatCompletionsHttpStage` | Section 2 |
| 2 | `encodeHttpStage` | Shared |
| 3 | `encodeOpenAIChatCompletionsResponseStage` | 6.2 |
| 4 | `createInboundEarlyStreamStage` | `toErrorEvent` is `operationErrorToOpenAIErrorEvent` |
| 5 | `collectOpenAIChatCompletionsStreamStage` | 6.1 |
| 6 | `createStampResponseIdStage` | The ID is `chatcmpl-` followed by 16 random bytes in hex. Replace each event's top-level `id`, returning error events by reference |
| 7 | `createResolveCandidatesStage` | `kind: "generation"`. `supports` requires both `modelSupportsTextOutput(model)` and `openaiChatCompletionsTargetPicker.canServe(model.endpoints)` |
| 8 | `createUnwrapAffinityStage` | `unwrapOpenAIChatCompletionsAffinity` |
| 9 | `applyTranslationDumpStage` | Shared |
| 10 | `runFailoverStage` | Subsequent stages run once per attempt |
| 11 | `createProjectAffinityIngressStage` | `projectOpenAIChatCompletionsAffinityIngress` |
| 12 | `stampOpenAIChatCompletionsAffinityEgressStage` | 4.3 |
| 13 | `routeOpenAIChatCompletionsTargetStage` | Section 3 |

Steps 7 and 8 use `openaiChatCompletionsMissingModelError`, `openaiChatCompletionsUnsupportedModelError`, and `openaiChatCompletionsRoutingUnavailableError`.

### 1.2 openaiChatCompletionsTarget

`gateway:openai-chat-completions:target` uses request `CHAT_TARGET_REQUEST` and response `GATEWAY_CORE_RESPONSE`. Other chat routes also translate to this target.

1. `shimOpenAIChatCompletionsCustomToolStage` (5.4)
2. `createRecordMeteringStage("openaiChatCompletions")` uses `operation: "chat"`, sets `isFirstOutputToken` to `isOpenAIChatCompletionsFirstOutputToken` and `isInBandError` to `isOpenAIChatCompletionsErrorEvent`, and uses `openaiChatCompletionsUsageOptions` for usage
3. `shapeOpenAIChatCompletionsRequestStage` (5.1)
4. `normalizeOpenAIChatCompletionsStreamStage` (5.5)
5. `createDispatchUpstreamStage` uses `openaiUnsupportedUpstreamError("openaiChatCompletions")` for unsupported operations

There is no separate completeness stage. The checks for `[DONE]` and completion of all choices run in `decodeOpenAIChatCompletionsStream`. A stream with all choices finished counts as complete even without `[DONE]`.

Normalization runs below metering, so billing, translation, and clients see the same normalized usage. Custom tool restoration runs above metering.

## 2. parseOpenAIChatCompletionsHttpStage

`gateway:openai-chat-completions:parse-http` uses services `GatewayServices`. It needs and consumes `inbound.http.url`, `.method`, and `.body`, provides `stream`, `includeUsage`, `modelId`, and `payload`, and can short-circuit `inbound.http.response`. Inbound headers remain unchanged.

Checks run in order. All errors call `dump?.error("gateway")` and use `badRequestResponse` to return 400 `openaiErrorBody(message, "invalid_request_error", extra)`.

| Condition | message | extra |
|---|---|---|
| Body kind differs from `json` | `OpenAI Chat Completions request body must be valid JSON.` | None |
| Not an object | `OpenAI Chat Completions request body must be an object.` | None |
| `prompt_cache_options` is null | `Invalid 'prompt_cache_options': expected an object when present.` | `{param: "prompt_cache_options", code: null}` |
| `user` is null | `Invalid 'user': expected a string when present.` | `{param: "user", code: null}` |
| `model` is not a nonempty string | `OpenAI Chat Completions request body must include a model string.` | None |

On success, `payload` is a shallow copy excluding `model` with key order preserved. Set `stream = payload.stream === true` and `includeUsage = payload.stream_options?.include_usage === true`. Other fields are unchecked. Missing `messages` causes affinity unwrapping to throw `TypeError` with message `Cannot read properties of undefined (reading 'entries')`.

## 3. routeOpenAIChatCompletionsTargetStage

`openaiChatCompletionsTargetPicker` tries `openaiChatCompletions`, `anthropicMessages`, `openaiResponses`, and `geminiGenerateContent` in order.

`gateway:openai-chat-completions:route-target` is a branch that needs `model` and `payload` and can short-circuit `response`.

| Target | Behavior |
|---|---|
| `self` | Original request |
| `anthropicMessages` | `executePairwiseTranslation` and additionally provide `anthropicBeta: []` |
| `openaiResponses` | Same translation function, additionally provide `action: "generate"` |
| `geminiGenerateContent` | Same translation function |

Translation takes `{...payload, stream: true}` and renders input errors with `openaiChatCompletionsInputError`. The client's `anthropic-beta` header remains in `inbound.http.headers`. Empty `anthropicBeta` causes `attachAnthropicBetaHeaderStage` to remove it.

## 4. Affinity

### 4.1 unwrapOpenAIChatCompletionsAffinity(payload, codec)

Decode each assistant message in sequence.

| Field | domain | Condition |
|---|---|---|
| `reasoning_opaque` | `openai-chat-completions.reasoning_opaque` | String, including the empty string |
| `reasoning_details[i].data` | `openai-chat-completions.reasoning_details.reasoning.encrypted.data` | `isEncryptedReasoningDetail` requires an object with `type` equal to `reasoning.encrypted` and string `data` |

If nothing is `owned`, return the original payload and `ACCEPT_ALL_AFFINITY_ANALYSIS`. Otherwise, for messages containing owned content, annotate the message itself for owned `reasoning_opaque` (slot `reasoning_opaque`) and a shallow copy of each owned detail (slot `data`). Preserve other message references.

Analysis requires no target. For each message, use `projectOptionalAffinityBlob` to project all its blobs, including foreign ones.

- `degrades` is true if an incompatible projection exists and the message contains reasoning, or any projection has both `remove` and `degrades`.
- A message contains reasoning if any field in `REASONING_FIELDS` has nonempty text or another non-null value other than an empty array.
- `preferred` is true when all projections have `preferred` set to true.

`REASONING_FIELDS` includes `reasoning_text`, `reasoning_content`, `reasoning`, `reasoning_details`, `reasoning_items`, and `thinking_blocks`.

### 4.2 projectOpenAIChatCompletionsAffinityIngress(payload, target)

If there are no annotations (`hasAssistantAffinityAnnotation`), return the original payload. For each annotated assistant message, use `projectOpaqueBlobForTarget` to project annotated fields.

- If any projection is incompatible, strip annotations and remove `reasoning_opaque` and all `REASONING_FIELDS`. Keep the rest of the message.
- If all are compatible, restore the original `reasoning_opaque` for `preserve` or delete it for `remove`. For details, `preserve` restores `data` and `remove` deletes the entry. Keep unannotated entries. Remove `reasoning_details` if the result is empty.

Preserve unannotated foreign values unchanged when all projections are compatible. A recorded detail that is no longer encrypted is a programming error and throws `Error("Recorded encrypted reasoning detail is missing at index <i>")`.

### 4.3 stampOpenAIChatCompletionsAffinityEgressStage

`gateway:openai-chat-completions:stamp-affinity-egress` uses services `GatewayServices`. The request needs `candidate`, `upstream`, and `model`. The response needs and provides `response`. Return failures unchanged. When `openaiChatCompletionsRoundTripSidecar` is `off`, pass the original stream through unchanged, including provider-supplied opaque, encrypted and redacted reasoning. Otherwise wrap successes with `wrapOpenAIChatCompletionsAffinityEgress`.

Each choice gets exactly one `reasoning_opaque` before finishing. Use the last upstream value or an empty carrier if none arrived.

State includes an insertion-ordered map from choice index to `{opaque?, finished}`, the last ordinary event, and a flag indicating whether an error event occurred.

For each ordinary event, follow these steps.

1. For each choice, `index` must be a nonnegative safe integer with label `Chat Completions choice index`. Initialize new state if absent or already `finished`.
2. Extract `reasoning_opaque` from the delta. Store strings as the latest value and remove the field from the visible delta regardless of type. Missing `delta` throws `TypeError` with message `Cannot destructure property 'reasoning_opaque' of 'sourceDelta' as it is undefined.`
3. If the delta has its own `reasoning_details` property, wrap encrypted array entries individually with `wrapReasoningDetails`. Leave non-arrays unchanged.
4. Content is visible if at least one key remains in the delta or in extra choice fields (excluding `index`, `delta`, and `finish_reason`). Add visible choices as `{index, …extraFields, delta, finish_reason: null}`.
5. If `isOpenAIChatCompletionsTerminalFinishReason(finish_reason)` is true, add the choice to the finish list. Replace nonterminal finish reasons with null.

Then emit events in order.

| Event | Condition | choices | Extra top-level fields |
|---|---|---|---|
| Visible content | A visible choice exists, original `choices` is empty, or the event contains fields outside `REQUIRED_CHUNK_KEYS` (`hasOptionalChunkFields`) | Visible choices | Keep |
| Carrier | Any choice finishes | `{index, delta: {reasoning_opaque}, finish_reason: null}` | Omit |
| Finish | Same as above | `{index, delta: {}, finish_reason}` | Omit |

`eventWithChoices` rebuilds events in the order `id`, `object`, `created`, `model`, `choices`, followed by extra fields. `REQUIRED_CHUNK_KEYS` contains exactly those five keys.

Additional behavior

- Emit error events unchanged and keep reading, but stop adding missing carriers.
- At normal EOF without an abort or error event, emit a single carrier event for all unfinished choices using the last ordinary event as a template. Skip this if there was no ordinary event.
- Emit stream errors unchanged and end.

Wrap multiple choices within one event concurrently, preserving output order.

## 5. Stages inside the target

### 5.1 shapeOpenAIChatCompletionsRequestStage

`gateway:openai-chat-completions:shape-request` needs `candidate`, `model`, and `payload` and provides `payload`. Execution order follows.

1. `shapeOpenAIChatCompletionsRequestPayload`
2. `applyOpenAIChatRoleCompatibility`
3. Unless `openaiChatCompletionsToolResultMedia` is `inline`, move attachments as described below. Then apply consecutive-message merging.
4. If `candidate.rules` exists, run `applyRulesToOpenAIChatCompletions`
5. If `vendorDialect` is `deepseek`, `qwen`, or `mistral`, run the corresponding normalizer

For each contiguous run of `tool` and `function` messages, append one user message if any tool results contain attachments. Only rewrite `tool` messages whose content is an array of objects with at least one non-text part and a string for every text part’s `text`. Concatenate text in order. For each rewritten result, append a text label `<noun> from tool call <tool_call_id>:` followed by its non-text parts to the user message. If the concatenated text is empty, set the tool content to `<noun> is attached in the following user message.` Use `Image output`, `File output` or `Audio output` for uniform `image_url`, `file` or `input_audio` parts respectively, and `Attachments` otherwise.

**shapeOpenAIChatCompletionsRequestPayload(payload, options)** always returns a new object.

- When `stream_options` is truthy, set `include_usage: true` on it. Otherwise use `{include_usage: true}`. The encoding stage removes the usage chunk if the client did not request usage.
- If `emptyToolsToolChoiceNone` is enabled and `tools` is an empty array, set `tool_choice: "none"`.
- If `stripPromptCacheKey` is enabled and `prompt_cache_key` is defined, remove that key.

**applyOpenAIChatRoleCompatibility(payload, options)** returns the original payload if unchanged and preserves other message fields when rewriting roles.

- With `instructionRole: "user"`, convert both `system` and `developer` to `user`. If the original first message was not `user` (including no messages), prepend `{role: "system", content: ""}`. Ignore `inlineSystem`.
- For `system` or `developer`, convert the other role to the selected one.
- With `inlineSystem: "rewrite-all"`, after the first non-`system` message, convert subsequent `system` roles to `user`. Use roles from the preceding rewrite. `rewrite-disallowed` has no effect here.

### 5.2 DeepSeek and Qwen

`normalizeVendorDeepSeekOutbound(payload)` always returns a new object.

- If `reasoning_effort` is `"none"`, delete it and append `thinking: {type: "disabled"}`.
- If `response_format.type` is `json_schema`, replace the response format with `{type: "json_object"}`.
- For each assistant message, `rewriteDeepSeekOutboundMessage` removes `reasoning_text`, `reasoning_opaque`, and `reasoning_items`. Write a textual `reasoning_text` to `reasoning_content` even if empty. Otherwise use `synthesizeReasoningFromItems` to derive it from `reasoning_items` by taking each item's `summary[].text` in order and concatenating directly with `concatTextValues`. Write nothing if there are no summary entries. Overwrite existing `reasoning_content` only when a source exists.

`rewriteDeepSeekInboundDeltas(chunk)` removes string `reasoning_content` from the delta. Only if `reasoning_text` is undefined, write the removed value to `reasoning_text`. Return the original chunk if unchanged.

`normalizeVendorQwenOutbound(payload)` removes `reasoning_effort` when it equals `"none"` and appends `enable_thinking: false`. Otherwise return the original payload.

### 5.3 Mistral

`normalizeVendorMistralOutbound(payload)` rebuilds the request from allowlists. `pickAllowed` preserves the original key order.

| Constant | Allowed keys |
|---|---|
| `MISTRAL_REQUEST_FIELDS` | `model`, `messages`, `temperature`, `top_p`, `max_tokens`, `stream`, `stop`, `random_seed`, `response_format`, `tools`, `tool_choice`, `presence_penalty`, `frequency_penalty`, `min_tokens`, `repetition_penalty`, `top_k`, `logprobs`, `top_logprobs`, `prompt_logprobs`, `top_prompt_logprobs`, `n`, `prediction`, `parallel_tool_calls`, `reasoning_effort`, `prompt_mode`, `guardrails`, `prompt_cache_key`, `service_tier`, `safe_prompt` |
| `MISTRAL_STREAM_OPTIONS_FIELDS` | `include_usage` |
| `MISTRAL_MESSAGE_FIELDS_BY_ROLE` | `system` and `user` allow `role` and `content`. `assistant` also allows `tool_calls` and `prefix`. `tool` also allows `tool_call_id` and `name` |
| `MISTRAL_TOOL_CALL_FIELDS` | `id`, `type`, `function`, `index` |
| `MISTRAL_FUNCTION_CALL_FIELDS` | `name`, `arguments` |
| `MISTRAL_TOOL_FIELDS` | `type`, `function` |
| `MISTRAL_FUNCTION_FIELDS` | `name`, `description`, `parameters`, `strict` |

- If `max_tokens` is undefined and `max_completion_tokens` exists, append the former with the latter's value. Skip this when `max_tokens` is null.
- `narrowMistralMessage` preserves messages with unlisted roles. A role naming an inherited property of an ordinary object (such as `constructor`) throws `TypeError` with message `allowed.has is not a function`.
- `narrowMistralToolCall` and `narrowMistralTool` preserve non-objects. Filter objects first, then use `narrowChild` to filter object-valued `function`.
- Append `stream_options` if it is an object and remains nonempty after filtering.

### 5.4 shimOpenAIChatCompletionsCustomToolStage

`gateway:openai-chat-completions:shim-custom-tool` uses services `GatewayServices`, needs `model` and `payload`, and provides `payload`. The response needs and provides `response` and can short-circuit `response`.

1. If `openaiChatCompletionsCustomTools` differs from `shim`, call `next` directly.
2. `unspillLazyFields` expands payload subtrees where `parent.type === "custom"` and the key is `custom`. Preserve other `LazyText` values.
3. For `lowerOpenAIChatCompletionsCustomTools`, an `unchanged` result passes the original request to `next`. An `error` result short-circuits with `openaiChatCompletionsInputError({message, param})`.
4. Call `next` with the rewritten payload. Return failures unchanged and restore successes with `restoreLoweredStream(scope, stream, createStreamRestorer())`.

### 5.5 normalizeOpenAIChatCompletionsStreamStage

For `gateway:openai-chat-completions:normalize-stream`, the request needs `upstream` and `model`. The response needs and provides `response`.

Process each event as follows.

1. Emit error events unchanged.
2. If `vendorDialect` is `deepseek`, run `rewriteDeepSeekInboundDeltas`.
3. Emit the event if `usage` is undefined, null, or a non-object.
4. If `isZeroTotalOpenAIChatUsage(usage)` holds (all three totals are numeric zeros), emit nonempty `choices` without `usage` and discard events with empty choices. Some upstreams send this placeholder before final totals.
5. Normalize usage. If `choices` is nonempty, split into two events. First emit the original event without `usage`, then the same top-level fields with `choices: []` and normalized usage. If `choices` is empty, emit one event.

Emit the original item if unchanged. A `RangeError` during normalization terminates the stream. Streaming requests receive an error event and non-streaming requests receive 500.

**normalizeOpenAIChatUsageObject(usage, {declaredExclusive, identity})** returns the original object if unchanged.

1. If any of `prompt_cache_hit_tokens`, `prompt_cache_miss_tokens`, or `cached_tokens` is defined, remove all three. Take the first finite number from the first and last fields. If available and `prompt_tokens_details.cached_tokens` is not finite, write it there and preserve other detail fields.
2. If `reasoning_tokens` is defined, remove it and apply the same rule to `completion_tokens_details.reasoning_tokens`.
3. If `prompt_tokens` and `completion_tokens` are finite and either cache reads or writes are nonzero, call `foldsExclusiveCacheTokens`. If true, add both counts to `prompt_tokens`. Use `cache_creation_input_tokens` for cache writes, falling back to `cache_write_tokens` if nonfinite.

`declaredExclusive` is `usageCachedTokensAccounting === "exclusive"` and `identity` is `<upstream.id>/<model.id>`.

### 5.6 Usage

`openaiChatCompletionsUsageOptions.createStreamAccumulator` converts truthy `usage` on every non-error event using `billableUsageFromOpenAIChatCompletionsEvent` and `billableUsageFromOpenAIChatCompletionsUsage`, retaining the last result. `finish` returns one usage entry if a result exists. Otherwise return `requestOnlyUsageEntry` on normal completion and an empty collection on abnormal completion.

- `prompt_tokens` and `completion_tokens` must be finite numbers. Otherwise throw `RangeError` with the respective labels `OpenAI Chat Completions usage.prompt_tokens` and `OpenAI Chat Completions usage.completion_tokens`.
- Compute `cacheWrite` as above, defaulting to 0. `cacheWrite1h` is 0.
- `splitInclusiveInputTokens(prompt, cached, cacheWrite)` yields `input` and `cacheRead` and throws if cache exceeds input.
- The tier is `billableServiceTier(event.service_tier)`.

## 6. Responses

### 6.1 collectOpenAIChatCompletionsStreamStage

`createCollectStreamStage("openaiChatCompletions")` uses `createOpenAIChatCompletionsCollector`, which calls `dump?.frame` for each event. Record the first error when `openaiChatCompletionsErrorPayloadMessage(event)` is non-null and stop accumulating subsequent events.

If an error exists at completion, pass `Error("Upstream OpenAI Chat Completions SSE error: <message>")` to `dump?.failed` and return 502 `openaiInternalErrorPayload` without upstream headers or status inference from error type. Otherwise return `accumulator.result()`. Stream errors produce 502 `openaiInternalErrorPayload(cause)`.

### 6.2 encodeOpenAIChatCompletionsResponseStage

`gateway:openai-chat-completions:encode-protocol-response` uses `createEncodeInboundProtocolResponseStage`, needs and consumes `includeUsage`, and sets `wrapNonJson` to `wrapNonJsonApiError`. Use the default keepalive comment.

- `onEvent` calls `dump?.frame`. For error events also call `dump?.failed("Upstream SSE reported an error")` and record the error. Encode with `openaiChatCompletionsProtocolFrameToSSEFrame(frame, {includeUsageChunk: includeUsage})` and emit nothing for null. The dump thus always includes usage events.
- `onEof` emits nothing after an error event. Otherwise call `dump?.frame(doneFrame())` and emit `DONE_FRAME` (`data: [DONE]`).
- `onError` uses `encodeOpenAISseFailure` with no subsequent `[DONE]`.
- `panicLogMessage` is `Mid-stream panic while encoding OpenAI Chat Completions SSE response`.

## 7. Errors

All errors in `lib/errors.ts` use `localApiError`.

| Function | status | message | extra |
|---|---|---|---|
| `openaiChatCompletionsInputError({message, param?})` | 400 | Original message | `{param: param ?? "messages", code: null}` |
| `openaiChatCompletionsMissingModelError(id)` | 404 | `Model <id> is not available on any configured upstream.` | None |
| `openaiChatCompletionsUnsupportedModelError(id)` | 400 | `Model <id> does not support the /chat/completions endpoint.` | None |
| `openaiChatCompletionsRoutingUnavailableError(message)` | 400 | Original message | `{param: "input", code: "responses_item_routing_unavailable"}` |

## 8. Vectors

Located in `internal/gateway/dataplane/chat/openaichatcompletions/testdata/vectors/`.

| File | Coverage |
|---|---|
| `errors`, `shape`, `usage`, `affinity` | Functions in sections 7, 5, 5.5 and 5.6, and 4 respectively |
| `stage-stamp-affinity-egress`, `stage-normalize-stream`, `stage-shape-request`, `stage-shim-custom-tool`, `stage-collect-stream` | Corresponding stages |
| `scenario-targets`, `scenario-upstream-errors`, `scenario-stream-errors`, `scenario-cancellation`, `scenario-early-stream`, `scenario-candidates`, `scenario-affinity` | Same topics as the [Anthropic route](gateway-data-plane-anthropic.md#9-vectors) |
| `scenario-specifics` | Request validation, `stream_options`, multiple choices, cache usage, dialects, custom tools, `LazyText` |
