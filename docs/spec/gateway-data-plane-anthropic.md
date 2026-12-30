# gateway/data-plane: Anthropic Messages route

Covers `gateway/data-plane/src/pipelines/chat/anthropic-messages`, including `POST /v1/messages` and `/v1/messages/count_tokens`. See [gateway-data-plane-chat-scenarios.md](gateway-data-plane-chat-scenarios.md) for Go packages, assembly, and vector formats.

Dependencies

- [gateway-data-plane-common.md](gateway-data-plane-common.md) supplies all `create*Stage` factories, error and HTTP helpers, metering, affinity, `chatTargetPicker`, `executePairwiseTranslation`, `reshapeTranslatedCountTokens`, and base64url JSON.
- [libs-protocols-anthropic-messages.md](libs-protocols-anthropic-messages.md) supplies the event accumulator, usage snapshot, SSE encoding, `generateAnthropicId`, and `parseAnthropicBetaHeader`.
- `libs/translate` supplies `routeAnthropicMessagesVia{OpenAIResponses,OpenAIChatCompletions,GeminiGenerateContent}`.
- [gateway-web-search.md](gateway-web-search.md) supplies `LocalWebSearchService`.
- `libs/json` supplies `isJsonObject`, `readSafeJsonInteger`, `requireNonNegativeSafeJsonInteger`, `isTextValue`, `isTextValueNonEmpty`, and `parseJSONWithRawNumbers`.
- [upstreams-core-shared.md](upstreams-core-shared.md) supplies `UpstreamOptionValues` and `modelSupportsTextOutput`.

Preserve JavaScript object key order, `String.prototype.trim` semantics, UTF-16 lengths, `Map` insertion order, and native `TypeError` messages.

## 1. Pipeline

### 1.1 anthropicMessagesRoute

`gateway:anthropic-messages` uses spaces `gatewaySpace` and `protocolOpSpaces.anthropicMessages` and sets `renderHostError` to `renderAnthropicMessagesHostError`.

| Order | Stage | Notes |
|---|---|---|
| 1 | `parseAnthropicMessagesHttpStage` | Section 2 |
| 2 | `encodeHttpStage` | Shared |
| 3 | `encodeAnthropicMessagesResponseStage` | 7.2 |
| 4 | `createInboundEarlyStreamStage` | `toErrorEvent` is `operationErrorToAnthropicMessagesErrorEvent` |
| 5 | `collectAnthropicMessagesStreamStage` | 7.1 |
| 6 | `createStampResponseIdStage` | Generate the ID with `generateAnthropicId("msg")`. Change only the `message_start` event's `message.id` without changing its key position. Return other events by reference |
| 7 | `createSerializeStreamItemsStage("anthropicMessages")` | Shared |
| 8 | `createResolveCandidatesStage` | `kind: "generation"`. `supports` requires both `modelSupportsTextOutput(model)` and `anthropicMessagesGenerateTargetPicker.canServe(model.endpoints)` |
| 9 | `createUnwrapAffinityStage` | `unwrapAnthropicMessagesAffinity` with codec `affinityCodecFor(auth)` |
| 10 | `applyTranslationDumpStage` | Shared |
| 11 | `runFailoverStage` | Each subsequent stage runs once per attempt |
| 12 | `createProjectAffinityIngressStage` | `projectAnthropicMessagesAffinityIngress` |
| 13 | `stampAnthropicMessagesAffinityEgressStage` | 4.3 |
| 14 | `answerClaudeCodeProbeStage` | 5.4 |
| 15 | `shimAnthropicMessagesWebSearchStage` | Section 6 |
| 16 | `stripAnthropicMessagesBillingAttributionStage` | 5.1 |
| 17 | `routeAnthropicMessagesTargetStage` | 3.1 |

Steps 8 and 9 use the following errors in order — `anthropicMessagesMissingModelError`, `anthropicMessagesUnsupportedModelError("/messages")`, and `anthropicMessagesRoutingUnavailableError`.

The order has these effects.

- Response processing restores web search, stamps affinity, then serializes events and replaces IDs. The inserted `redacted_thinking` prefix therefore precedes every content block.
- Probe responses pass through affinity egress, so clients receive the prefix block. The probe runs above metering and records neither usage nor performance.
- Web search and billing run before translation for all four targets. Cache TTL and request shaping run inside the target only for native Anthropic upstreams.
- Failover commits to a candidate when the response head arrives. Midstream errors cannot trigger a switch.

### 1.2 anthropicMessagesTarget

`gateway:anthropic-messages:target` uses request `CHAT_ANTHROPIC_TARGET_REQUEST` and response `GATEWAY_CORE_RESPONSE`. Other chat routes also translate to this target.

1. `createRecordMeteringStage("anthropicMessages")` uses `operation: "chat"`, sets `isFirstOutputToken` to `isAnthropicMessagesFirstOutputToken` and `isInBandError` to `isAnthropicMessagesErrorEvent`, and uses `anthropicMessagesUsageOptions` for usage.
2. `overrideAnthropicMessagesCacheTtlStage`
3. `shapeAnthropicMessagesRequestStage`
4. `createEnforceStreamCompletenessStage` sets `missingTerminalMessage` to `ANTHROPIC_MESSAGES_MISSING_TERMINAL_MESSAGE` and uses tracker `createAnthropicMessagesStreamCompletenessTracker`.
5. `createDispatchUpstreamStage` returns 400 `invalid_request_error` for unsupported operations with the message `Upstream kind '<kind>' does not support operation 'anthropicMessages'.`

`anthropicMessagesCountTokensTarget` (`gateway:anthropic-messages-count-tokens:target`) includes steps 1, 2, 3, and 5 with op `anthropicMessagesCountTokens`. Metering specifies only `operation: "chat"`, so it writes no usage and records neutral performance or an error. The unsupported-operation message is `Upstream kind '<kind>' does not support operation 'anthropicMessagesCountTokens'.`

### 1.3 anthropicMessagesCountTokensRoute

`gateway:anthropic-messages-count-tokens` runs in the following order.

1. `parseAnthropicMessagesCountTokensHttpStage`
2. `encodeHttpStage`
3. `encodeAnthropicMessagesCountTokensResponseStage` uses `createEncodeProtocolResponseStage` with name `gateway:anthropic-messages-count-tokens:encode-protocol-response` and `wrapNonJson` set to `wrapNonJsonAnthropicMessagesError`
4. `createResolveCandidatesStage` uses picker `anthropicMessagesCountTokensTargetPicker` and endpoint text `/messages/count_tokens`. Other settings match 1.1
5. `createUnwrapAffinityStage`, `applyTranslationDumpStage`, `runFailoverStage`, and `createProjectAffinityIngressStage` use the functions in 1.1
6. `prepareAnthropicMessagesCountTokensWebSearchStage`
7. `stripAnthropicMessagesBillingAttributionStage`
8. `routeAnthropicMessagesCountTokensTargetStage` targets `self` and `geminiGenerateContent`

Only the `anthropicMessages` and `geminiGenerateContent` endpoints are supported. The native upstream receives `stream` unchanged. It does not affect the response format.

`prepareAnthropicMessagesCountTokensWebSearchStage` (`gateway:anthropic-messages-count-tokens:prepare-web-search`) selects the target with the picker and checks `shouldRunWebSearchShim`. If false, it calls `next` directly. Otherwise it applies the rewrite in 6.2, short-circuits with `buildWebSearchInvalidRequestError` on invalid input, and replaces the payload on success. It never reads search configuration, so counting works even without an available backend.

## 2. Request parsing

### 2.1 parseAnthropicMessagesHttpBody(rawBody, headers)

Checks run in order. All errors have `status` 400.

| Condition | Error body |
|---|---|
| `rawBody.kind` is not `json` | `anthropicMessagesErrorBody("invalid_request_error", "Request body must be valid JSON.")` |
| Not a JSON object | Same as above with `Request body must be a JSON object.` |
| Own property `anthropic_beta` or `betas` (internal function `bodyBetaRejection`, first key takes precedence, any value) | `{error: {message, type: "invalid_request_error", param}}` with message `<param> in the Anthropic Messages request body is not supported; send Anthropic beta flags with the anthropic-beta HTTP header.` and no top-level `type` or `request_id` |
| `model` is not a nonempty string | `anthropicMessagesErrorBody(…, "Request body must include a model string.")` |

Successful result

| Field | Value |
|---|---|
| `modelId` | Original `model` without trimming |
| `stream` | `body.stream === true` |
| `payload` | Shallow copy excluding `model`, preserving key order without validating other fields |
| `anthropicBeta` | Join all `anthropic-beta` header values with `,` and pass them to `parseAnthropicBetaHeader`. Pass null if absent |
| `headers` | Headers after removing all `anthropic-beta` entries |

### 2.2 stages/parse-http.ts and count-tokens/stages/parse-http.ts

| Stage | name |
|---|---|
| `parseAnthropicMessagesHttpStage` | `gateway:anthropic-messages:parse-http` |
| `parseAnthropicMessagesCountTokensHttpStage` | `gateway:anthropic-messages-count-tokens:parse-http` |

Both stages need `inbound.http.url`, `.method`, `.headers`, and `.body`, consume url, method, and body, and provide `inbound.http.headers`, `modelId`, `payload`, and `anthropicBeta`. The first also provides `stream`.

On failure, call `dump?.error("gateway")` and use `jsonErrorHttpResponse(status, body)` to short-circuit `inbound.http.response`. A `payload` missing `messages` passes this stage. Affinity unwrapping throws `TypeError` with the message `Cannot read properties of undefined (reading 'entries')`, which the host renders as 500.

## 3. Target selection

`anthropicMessagesGenerateTargetPicker` tries `anthropicMessages`, `openaiResponses`, `openaiChatCompletions`, and `geminiGenerateContent` in order. `anthropicMessagesCountTokensTargetPicker` tries `anthropicMessages` followed by `geminiGenerateContent`.

### 3.1 routeAnthropicMessagesTargetStage

`gateway:anthropic-messages:route-target` is a branch that needs `model` and `payload` and can short-circuit `response`.

| Target | Behavior |
|---|---|
| `self` | Original request |
| `openaiResponses` | `executePairwiseTranslation` and additionally provide `action: "generate"` |
| `openaiChatCompletions`, `geminiGenerateContent` | `executePairwiseTranslation` |

Translation takes `{...payload, stream: true}` and renders input errors with `anthropicMessagesInputError`. The translated branch gets its response needs and provides from `translatedResponseEdge`.

### 3.2 routeAnthropicMessagesCountTokensTargetStage

`gateway:anthropic-messages-count-tokens:route-target` forwards `self` unchanged. The Gemini branch works as follows.

1. Call `routeAnthropicMessagesViaGeminiGenerateContent({...payload, stream: true}, {sidecarCodec, fallbackModel: model.id})` with codec domain `TranslatedAssistantTurn`. Omit `fileStore` and `fallbackMaxOutputTokens` here.
2. Short-circuit input errors with `anthropicMessagesInputError(trip)`.
3. Call the target and reshape with `reshapeTranslatedCountTokens` using `targetApi: "geminiGenerateContent"`, `translateError: trip.error`, `invalidResponseError` set to `anthropicMessagesErrorBody("api_error", message)`, and `encodeCount(n) = {input_tokens: n}`. Omit `fallbackErrorBody`.
4. Return all target response keys, overriding `response` and `upstreamTranslation` with the reshaped values.

Non-JSON error bodies thus remain `raw` for the encoding stage to wrap. `trip.error` rewrites JSON error bodies.

## 4. Affinity

Carrier domains are `anthropic-messages.thinking.signature` and `anthropic-messages.redacted_thinking.data`.

### 4.1 unwrapAnthropicMessagesAffinity(payload, codec)

Decode carriers in array content of assistant messages sequentially, in message and block order.

| Block | Field | Condition |
|---|---|---|
| `thinking` | `signature` | Nonempty string |
| `redacted_thinking` | `data` | Always. The codec throws for non-strings |

If no result is `owned`, return the original payload and `ACCEPT_ALL_AFFINITY_ANALYSIS`. Otherwise apply the following rules.

- Payload — Attach `withOpaqueBlobAffinity` to a shallow copy of each owned block with slot name `signature` or `data`. Preserve references to other blocks and messages.
- Analysis — No target is required. For each candidate, use `projectOptionalAffinityBlob` per message to project all decoded blobs, including foreign ones. Then use `incompatibleReasoningParts` to identify `thinking` blocks to discard.
  - `degrades` is true if any message loses thinking or any projection has both `remove` and `degrades`.
  - `preferred` is true if every projection has `preferred` set to true.

Non-array content during scoring is a programming error and throws `Error("Anthropic Messages affinity expected content blocks")`.

### 4.2 projectAnthropicMessagesAffinityIngress(payload, target)

Return the original payload if no block has annotations. Process only assistant messages containing annotated blocks.

1. Project annotated blocks with `projectOpaqueBlobForTarget`. For a nonempty string `signature` on an unannotated `thinking` block, record `preserve`. Ignore unannotated `redacted_thinking` blocks.
2. Use `incompatibleReasoningParts` to select `thinking` blocks for removal. If any projection in the message is incompatible, remove all thinking blocks with incompatible or missing projections.
3. Strip annotations from the remaining blocks.

| Annotated block | `preserve` | `remove` |
|---|---|---|
| `redacted_thinking` | Write back `data` | Remove block |
| `thinking` | Write back `signature` | Remove only the `signature` field |

4. Drop the entire message if no content remains. Keep adjacent messages separate.

### 4.3 stampAnthropicMessagesAffinityEgressStage

`gateway:anthropic-messages:stamp-affinity-egress` uses services `GatewayServices`. The request needs `candidate`, `upstream`, and `model`. The response needs and provides `response`. Return failed responses unchanged. On success, wrap the stream with `wrapAnthropicMessagesAffinityEgress` using affinity `affinityIdentity(upstream, model, candidate.rules)`.

Each successful assistant turn must carry at least one carrier so the next turn can route back to the same upstream.

State comprises `openBlocks` (an insertion-ordered map from index to `{type, initialSignature, signatureEvent}`), flags tracking whether a block has appeared and whether the prefix has been emitted, and `indexOffset` (0 or 1).

**Prefix** — Emit `content_block_start` (`redacted_thinking` with `data = wrap(undefined, …, redacted domain)`) and `content_block_stop` at index 0 at most once per stream.

| Event | Behavior |
|---|---|
| `content_block_start` | Register the block. `initialSignature` is the `thinking` block's string `signature`, including an empty string. If the first block lacks `initialSignature` and is not `redacted_thinking`, emit the prefix first and set `indexOffset = 1`. Wrap `redacted_thinking` block `data` before emission. For other blocks change only `index` |
| `signature_delta` for an open `thinking` | Store as the latest `signatureEvent` without emitting |
| `signature_delta` otherwise | Emit immediately with the signature wrapped |
| `content_block_stop` | Emit the block's signature event if present, unregister it, then emit the stop |
| Other `content_block_delta` | Emit with adjusted `index` |
| `message_delta` with `stop_reason` neither null nor undefined | Emit signature events for all open blocks in registration order and clear the registry. Emit the prefix if no block has appeared, then emit the original event |
| `message_stop` | Same as above |
| Other events (including `error`, `ping`, and null `stop_reason` on `message_delta`) | Emit unchanged |

**Signature events** — The internal function `wrappedSignatureEvent` preserves extra event and delta fields from `signatureEvent`, replacing `index` and `signature`. If that event is absent but `initialSignature` exists, synthesize a `signature_delta`. Emit nothing if both are absent. Keep only the last signature for each block.

Details

- `content_block_start` and events carrying signatures are always new objects. When `indexOffset` is 0, emit the original stop and delta items.
- `index` must be a nonnegative safe integer. Otherwise the stream terminates with `RangeError`. The respective labels are `Anthropic content_block_start index`, `Anthropic signature_delta index`, `Anthropic content_block_stop index`, and `Anthropic content_block_delta index`. Raw number `1.0` is valid and serializes as `1`.
- Forward stops and deltas for unregistered indexes as usual.
- On a stream error, discard pending signatures, emit the error unchanged, and end.
- `isSignatureDeltaEvent(event)` matches `content_block_delta` with delta type `signature_delta`.

## 5. Request rewriting

### 5.1 stripBillingAttributionFromPayload(payload, anthropicBeta, options)

The `anthropicMessagesStripBillingAttribution` option controls this behavior. When disabled, return both original references. Claude Code adds a billing attribution line to the system prompt that varies per request and invalidates prompt caches on other upstreams.

- `anthropicBeta` always returns a new array excluding `CLAUDE_CODE_BETA` (`claude-code-20250219`).
- The internal text helper `stripBillingText` removes matches of `BILLING_HEADER_LINE_RE` (`/x-anthropic-billing-header[^\n]*/g`), then `CCH_HASH_RE` (`/cch=[0-9a-f]{5,};?/gi`), then calls `trim()`. It preserves line breaks and matches anywhere in the text.

| `system` | Result |
|---|---|
| string | Write back nonempty processed text, otherwise remove the key |
| array | Process string `text` values, leaving other blocks unchanged. Filter out empty text blocks and remove the key if the array becomes empty |
| Other (missing, null, `LazyText`) | Preserve the payload reference |

Writing back moves `system` to the last key position. An array block missing `text` throws `TypeError` with message `Cannot read properties of undefined (reading 'chunks')`.

`stripAnthropicMessagesBillingAttributionStage` (`gateway:anthropic-messages:strip-billing-attribution`) needs and provides `payload` and `anthropicBeta` and also needs `model`. Call `next(req)` directly when both references are unchanged.

### 5.2 overrideAnthropicMessagesCacheTtl(payload, anthropicBeta, ttl)

`ttl` comes from the client setting `anthropicMessagesCacheTtl`. Return unchanged for `off`.

`rewriteEphemeralCacheControl` handles only objects whose `type` is `ephemeral` and records that it saw a breakpoint.

- `1h` sets `ttl` to `"1h"` unless already `"1h"`.
- `5m` removes the object's own `ttl` key even if null.

Apply to the top-level payload `cache_control`, each tool, each block of array-valued `system` and message content, and each item in a `tool_result` block's array-valued `content` (`rewriteMessageBlockCacheControl`). `rewriteBlockCacheControl` processes only objects with their own `cache_control` key and goes no deeper. `mapIfChanged` returns the original array when no element changes, preserving unchanged subtree references and returning the original payload if nothing changes. A null `tools` throws `TypeError` with message `Cannot read properties of null (reading 'map')`.

For `1h`, if a breakpoint was seen and `EXTENDED_CACHE_TTL_BETA` (`extended-cache-ttl-2025-04-11`) is absent, append it to `anthropicBeta`. Breakpoints already set to `1h` count too.

`overrideAnthropicMessagesCacheTtlStage` (`gateway:anthropic-messages:override-cache-ttl`) uses services `GatewayServices` and needs and provides `payload` and `anthropicBeta`.

### 5.3 shapeAnthropicMessagesRequestStage

`gateway:anthropic-messages:shape-request` needs `candidate`, `model`, and `payload` and provides `payload`. Steps run in order so alias rules apply last.

1. `normalizeEmptyToolsToolChoice(payload, options)` sets the following choice when `emptyToolsToolChoiceNone` is enabled and `tools` is an empty array — `tool_choice: {type: "none"}`.
2. `applyAnthropicRoleCompatibility(payload, options)`.
3. If `candidate.rules` exists, run `applyRulesToAnthropicMessages`.

**applyAnthropicRoleCompatibility**

| `instructionRole` | `inlineSystem` | Conversion to `user` for `system` messages |
|---|---|---|
| `user` | Any | All, also process top-level `system` |
| Other | `keep` | None, return the original payload |
| Other | `rewrite-all` | All |
| Other | `rewrite-disallowed` | Indexes returned by `disallowedContentSystemMessageIndexes` |

Rewritten messages contain only `{role: "user", content}`. When `instructionRole` differs from `user`, return a new payload only if something changed.

When `instructionRole` is `user`, these additional rules apply.

- If top-level `system` is nonempty (`hasNonEmptyAnthropicSystem` accepts a nonempty array or nonempty text), prepend `{role: "user", content: system}`.
- If that message was inserted or the original `messages[0]` role differs from `user`, set `system` to `""`.
- Return the original payload if nothing was rewritten or inserted and `system` either need not be cleared or already equals `""`.
- A null `system` throws `TypeError` with message `Cannot read properties of null (reading 'chunks')`.

**disallowedContentSystemMessageIndexes(messages)** groups consecutive `system` messages. Skip groups containing only instruction messages with an empty `content` array and nonempty `output_config` (`isDirectiveOnlySystemMessage`). Other groups must meet both conditions.

- The preceding message is `user` or an assistant message ending with a block in `SERVER_TOOL_RESULT_TYPES` (`assistantEndsWithServerToolResult`).
- The next message is absent or `assistant`.

If either condition fails, all content-bearing members of the group are disallowed. Instruction messages are unaffected.

`SERVER_TOOL_RESULT_TYPES` includes `advisor_tool_result`, `bash_code_execution_tool_result`, `code_execution_tool_result`, `text_editor_code_execution_tool_result`, `tool_search_tool_result`, `web_fetch_tool_result`, and `web_search_tool_result`.

### 5.4 answerClaudeCodeProbeStage

`gateway:anthropic-messages:answer-claude-code-probe` needs `inbound.http.headers`, `model`, and `payload`. Claude Code checks the model and credentials with a one-token request. The gateway answers locally without contacting the upstream.

`isClaudeCodeProbe(payload, headers)` requires all of the following.

- `readSafeJsonInteger(max_tokens)` equals 1.
- `tools` is undefined. An empty array does not qualify.
- The first `user-agent` matches `CLAUDE_CODE_USER_AGENT` (`/^claude-cli\/\d+\.\d+\.\d+/i`).
- `soleUserPromptOf(payload)` belongs to `PROBE_PROMPTS` (`Hi` or `test`). It requires exactly one `user` message with string content or a single `text` block. Matching is case-sensitive without trimming.

On a match, short-circuit with head `{status: 200, headers: []}` and three events.

1. `message_start` has message keys in this order — `id` (`generateAnthropicId("msg")`), `type`, `role`, `model` (`model.id`), `content: []`, `stop_reason: null`, `stop_details: null`, `container: null`, `diagnostics: null`, `stop_sequence: null`, `usage` (`createAnthropicMessagesUsage(0, 0)`).
2. `message_delta` has delta `{container: null, stop_reason: "max_tokens", stop_details: null, stop_sequence: null}` and usage derived by applying `toAnthropicMessagesUsageDelta` to the usage above.
3. `message_stop`.

## 6. Web search

`lib/web-search-shim.ts` and `stages/shim-web-search.ts` implement this behavior. When the upstream cannot run Anthropic's `web_search` server tool, the gateway rewrites it as a regular client tool, performs the search, and restores the native response shape.

As in native behavior, the model receives no search results in the same request. The turn ends with `pause_turn`. The client sends it back as history, and the next request restores the tool result.

### 6.1 stage

`shimAnthropicMessagesWebSearchStage` (`gateway:anthropic-messages:shim-web-search`) uses services `GatewayServices`, needs `model` and `payload`, and provides `payload`. The response needs and provides `response` and can short-circuit `response`.

1. `shouldRunWebSearchShim(targetApi, options)` is true if the target differs from `anthropicMessages` or `anthropicMessagesWebSearch` is `shim`. Otherwise call `next` directly.
2. Run `prepareAnthropicMessagesWebSearchShimRequest(payload)`. On invalid input, short-circuit with `buildWebSearchInvalidRequestError(message)`, returning 400 with body `{type: "error", error: {type: "invalid_request_error", message}}` and no `request_id`.
3. In `inactive` mode, pass the original request to `next` and leave the stream unchanged.
4. In `active` mode, call `localWebSearch.resolveBackend()`. Propagate exceptions. If unavailable, short-circuit with 500 `internalAnthropicMessagesErrorPayload` and the corresponding message below.
   - `disabled` — `Native Anthropic Messages web search requires an enabled search backend.`
   - `missing-credential` — `Native Anthropic Messages web search is missing the configured <backend> credential.`
5. Call `next` with the rewritten payload. Return failures unchanged and rewrite successful streams.

The short circuits in steps 2 and 4 produce response errors, so failover tries subsequent candidates.

### 6.2 Request rewriting

`validateNativeWebSearchToolDefinitions` checks these conditions in order.

| Condition | message |
|---|---|
| More than one native tool | `Only one native web search tool definition is supported per request.` |
| Native tool has an explicit `name` other than `web_search` | `tools.<index>.<type>.name: Input should be 'web_search'` |
| A native tool exists and another tool is named `web_search` | `Native web search tool name collides with another client tool: web_search.` |
| Both `allowed_domains` and `blocked_domains` are non-nullish, including empty arrays | `tools.<index>.<type>: Specify only one of allowed_domains and blocked_domains.` |
| Invalid `allowed_domains`, then invalid `blocked_domains` | `tools.<index>.<type>.<field>: Expected a list of domains with optional paths.` |
| Native `max_uses` is non-nullish and fails `readSafeJsonInteger` or is negative | `tools.<index>.<type>.max_uses: Expected a non-negative safe integer.` |

Return the first failure as `{type: "invalid-request", message}` (HTTP 400). Missing or null domain lists count as empty. Each supplied list must be an array of strings. Trim each entry using JavaScript whitespace rules and reject any remaining whitespace, backslash, `?` or `#`. Validate the part before the first slash with [normalizeDomainEntry](gateway-web-search.md#domain-normalizets). Paths allow wildcards, repeated slashes and trailing slashes.

Validate before replay and choice exclusion. Use the original zero-based index and native type. Check the exact JSON number against 0 through 9007199254740991 inclusive. `1.0` qualifies, `1.0000000000000001` fails.

A native tool (`isNativeWebSearchToolDefinition`) has `type` equal to `web_search_20250305` or `web_search_20260209`. `WEB_SEARCH_TOOL_NAME` is `web_search`.

`buildAnthropicMessagesWebSearchShimState` selects the mode.

| Native tool | Owned markers in history | mode |
|---|---|---|
| No | No | `inactive`, return the original payload reference |
| No | Yes | `replay_only` |
| Yes | Either | `excluded` for `tool_choice.type` equal to `none` or `tool` forcing another name, otherwise `active` |

The `active` state includes `toolVersion` and sets `remainingUses` to `max_uses` minus `priorSearchUseCount`, even when negative. Missing or null limits allow unlimited uses. For `allowedDomains` and `blockedDomains`, `normalizeNonEmptyDomainList` deduplicates trimmed strings in first occurrence order, preserving case and paths, and returns undefined for an empty list. `userLocation` retains only non-null `city`, `region`, `country`, and `timezone` and is undefined for nullish `user_location`.

In every non-inactive mode, preserve `tool_choice` and replay ownership. Rebuild non-nullish `tools`, replacing the native tool in place even when excluded with `UPSTREAM_WEB_SEARCH_TOOL_DEFINITION`, and replace `messages` with the rewritten replay. Preserve the following definition text and key order.

```json
{"name":"web_search","description":"The web_search tool searches the internet and returns up-to-date information from web sources.","input_schema":{"type":"object","properties":{"query":{"type":"string","description":"Search query"}},"required":["query"]}}
```

### 6.3 Gateway-owned data

The gateway stores its data in native opaque fields using `encodeBase64UrlJson` without encryption or signatures.

| Field | Content | Functions |
|---|---|---|
| `web_search_result.encrypted_content` | `{content: [{type: "text", text}]}` | `encodeWebSearchResultPayload`, `decodeWebSearchResultPayload` |
| Citation `encrypted_index` | `{search_result_index, start_block_index, end_block_index}` | `encodeWebSearchCitationPayload`, `decodeWebSearchCitationPayload` |

Decoded data must have exactly these keys (`hasExactKeys`, any order). `isShimWebSearchResultPayload` requires each block's `type` to be `text` and `text` to be a string, allowing extra fields. `parseShimWebSearchCitationPayload` requires three nonnegative safe integers with end greater than or equal to start. Treat invalid data as foreign and preserve it unchanged.

For ID conversion, `toUpstreamToolUseId` replaces the prefix `srvtoolu_` with `toolu_`. `toNativeServerToolUseId` does the reverse. Leave IDs without the relevant prefix unchanged.

### 6.4 History replay

`prepareAnthropicMessagesWebSearchReplay(messages)` returns rewritten messages, `priorSearchUseCount`, and `requestSearchResultOwnership` (one entry per request `search_result` block in order, either `owned` or `foreign`, corresponding to the model citation's `search_result_index`).

`collectOwnedReplayResultsByServerToolUseId(content)` treats a result as owned when the same message contains a tool with `name` equal to `web_search` of type `server_tool_use` and the matching `web_search_tool_result` fully decodes with `decodeOwnedReplayToolResult`. Its `content` must be an array whose every item decodes. Empty arrays qualify. Errors and partially foreign results do not. Use the last result for each ID.

`messageHasOwnedReplayMarkers` matches assistant messages containing an owned result or a decodable `web_search_result_location` citation.

Process messages in order. Count each assistant `server_tool_use` named `web_search` with direct or nullish `caller.type`, regardless of ownership, duplicate IDs, results or success. Code execution callers contribute zero. Reset the count on each original user message except a nonempty array containing only `tool_result` blocks. Mixed text and results reset it. Synthetic flushes leave it unchanged. Preserve ownership across resets and record prepended owned results before foreign ones. `pending` holds tool results awaiting emission.

| Message | Processing |
|---|---|
| `user` with nonempty `pending` and a content array containing `tool_result` | Prepend `pending` to content and emit only `{role: "user", content}` |
| Other `user` | First emit `pending` as a user message, then emit the original message unchanged |
| Non-`user` | Emit `pending` first |
| Non-array content or role `system` | Emit unchanged |
| Assistant with array content | Emit only `{role: "assistant", content}`. Queue owned results in `pending` |

Assistant block rewrites

| Block | Result |
|---|---|
| `server_tool_use` with an owned result | `{type: "tool_use", id: toUpstreamToolUseId(id), name, input}` |
| Owned `web_search_tool_result` | Remove |
| Truthy `citations` on `text` | Emit only `{type: "text", text, citations}`, converting citations with `decodeOwnedReplayCitation` |
| Other | Unchanged |

Emit owned results as `{type: "tool_result", tool_use_id, content}`. For each search result, `buildUpstreamSearchResultBlock` builds `{type: "search_result", source: url, title, content, citations: {enabled: true}}`.

Convert owned citations to `{cited_text, type: "search_result_location", source: url, title, search_result_index, start_block_index, end_block_index}`, defaulting nullish `cited_text` to `""`.

When emitting `pending`, append `owned`. For each `user` message, inspect `tool_result` array content and append `search_result` ownership entries marked `foreign` after owned results in the same message.

### 6.5 Restoring the native stream

`rewriteAnthropicMessagesWebSearchStreamToNative(scope, source, state, backend?)` throws in `active` mode without a backend — `Error("Active messages web-search rewrite requires a search backend.")`.

State

| Name | Initial value | Meaning |
|---|---|---|
| `downstreamIndexOffset` | 0 | Add one per completed interception and subtract one per excluded start |
| Excluded calls and answer presence | 0 and false | Count suppressed calls and track surviving starts other than `thinking` and `redacted_thinking` |
| `executedSearchCount` | 0 | Actual backend calls |
| `interceptedSearches` | 0 | Intercepted calls, including those never executed |
| `hasRemainingClientToolUse` | false | Another `tool_use` has appeared |
| `activeBlocks` | Empty | Map from upstream index to block |
| `activeWebSearchIndex` | None | Search currently receiving input |
| `deferredEvents` | Empty | Events buffered during a search |

**Serialization** — While a search is active, defer every event except that block's deltas and stop, `error`, and `ping`. Replay in order after completion. If another search starts during replay, keep the remaining events buffered. Parallel searches thus run sequentially without interleaving output blocks.

| Event | Behavior |
|---|---|
| `content_block_start` | See the next table. An already open index throws `Error("upstream Anthropic Messages SSE opened content block <i> twice.")` |
| `content_block_delta` | An unopened index throws `Error("upstream Anthropic Messages SSE emitted content_block_delta for unopened block <i>.")`. Drop excluded deltas. Intercepted blocks accumulate `input_json_delta` and discard other deltas. Rewrite citations in text blocks. Otherwise adjust only the index |
| `content_block_stop` | An unopened index throws `Error("upstream Anthropic Messages SSE emitted content_block_stop for unopened block <i>.")`. Drop excluded stops. Run the search for intercepted blocks. Otherwise emit a stop containing only `type` and `index` |
| `message_delta` | See below |
| `error` | Clear the buffer, emit the event, then keep reading without emitting anything |
| Other | Unchanged |

Classify starts as follows. The downstream index equals the upstream index plus `downstreamIndexOffset`.

| Block | Behavior |
|---|---|
| `excluded` and `tool_use` named `web_search` | Track the open index, count the exclusion and decrement the offset once. Suppress the start, all its deltas and its stop |
| `active` and `tool_use` named `web_search` | Emit nothing. Record the ID and two downstream indexes (current and current plus one) |
| `text` | Rewrite `citations` before emission |
| Other | Emit with the adjusted index. `tool_use` sets `hasRemainingClientToolUse` to true |

In `replay_only` mode, a tool named `web_search` of type `tool_use` is a regular client tool.

**Search execution** (`runWebSearchStopHandler`)

1. Parse accumulated JSON with `parseJSONWithRawNumbers`. Treat empty strings, parse failures, and non-objects as missing input. For a string `query`, use `trim()`. Otherwise use null.
2. Increment `interceptedSearches` and immediately emit the `server_tool_use` start (`{caller: {type: "direct"}, type, id, name, input: {query: query ?? ""}}`) and stop.
3. Determine the result in order.

| Condition | Result |
|---|---|
| Finite `remainingUses` and `interceptedSearches > remainingUses` (every interception consumes allowance) | `max_uses_exceeded` |
| Null or empty query | `invalid_tool_input` |
| Query exceeds `MAX_QUERY_LENGTH` (1000 UTF-16 code units) | `query_too_long` |
| Otherwise | Increment `executedSearchCount` immediately before calling `localWebSearch.search`, including failures and empty results |
| Backend returns an error | Its `errorCode` |
| Backend throws | `unavailable`, including cancellation exceptions |

4. Emit the `web_search_tool_result` start (keys `type`, `tool_use_id`, `content`) and stop, then increment `downstreamIndexOffset`.

The search request is `{query, allowedDomains?, blockedDomains?, userLocation?}` without `signal`. Canceling the request does not interrupt a running search.

On success, `content` contains entries built by `buildNativeWebSearchResultBlock` in the form `{type: "web_search_result", url: source, title, encrypted_content, page_age: pageAge ?? null}`. On failure, use `{type: "web_search_tool_result_error", error_code}`.

**Citations** — `rewriteResponseCitationToNative` converts a `search_result_location` citation when all three indexes are safe integers and `requestSearchResultOwnership[search_result_index]` is `owned`. Use `{cited_text, type: "web_search_result_location", url: source, title, encrypted_index}`, defaulting nullish `cited_text` to `""`. Preserve other citations. This applies to text block starts and `citations_delta`.

**message_delta** emits only `{type, delta, usage}` and drops all other fields.

- With exclusions, zero interceptions and no answer, emit an `error` event with type `api_error` and message `Upstream model only invoked disallowed web_search tool calls and produced no answer.` Suppress all subsequent output.
- After any interception set `stop_reason` to `tool_use` if client tools remain, otherwise `pause_turn`. In `excluded` mode change `tool_use` to `end_turn` whenever no client tool remains, even with zero exclusions. Preserve other reasons.
- Replace missing or null `usage` with `EMPTY_MESSAGES_USAGE_DELTA`. Set `input_tokens`, both cache fields, `output_tokens_details`, and `server_tool_use` to null and `output_tokens` to 0.
- With zero executions preserve base usage. Otherwise, replace `server_tool_use` with `{web_search_requests: executedSearchCount, web_fetch_requests: originalValue ?? 0}`. `web_search_requests` overrides the upstream count and excludes searches in history.

**Termination**

- On stream error, clear the buffer. Suppress the error if an `error` event was already emitted. Otherwise emit it unchanged and end.
- At normal EOF with an unclosed search or pending events, throw `Error("intercepted web search ended before its content block closed.")`. If the external signal has aborted, end without throwing.
- Indexes must be nonnegative safe integers with the start, delta, and stop labels from 4.3.
- Executing a search in `replay_only` mode is a programming error and throws `Error("web-search shim entered intercept path without active state.")`.

### 6.6 Other internal functions

| Function | Behavior |
|---|---|
| `isAnthropicMessagesWebSearchErrorCode(value)` | Tests for a string in `anthropicMessagesWebSearchErrorCodeSet`, corresponding to `ANTHROPIC_MESSAGES_WEB_SEARCH_ERROR_CODES` |
| `isWebSearchToolResultError(value)` | Tests for an object whose `type` is `web_search_tool_result_error` and whose `error_code` is valid. `decodeOwnedReplayToolResult` always returns null for non-array content regardless of this test |
| `collectForeignSearchResultOwnership(content)` | Returns an empty collection for text content. Otherwise, for each `tool_result` array, each `search_result` contributes one `foreign` |
| `buildNativeWebSearchServerToolUseBlock(id, query)`, `buildNativeWebSearchErrorResultBlock(id, code)` | Build the two blocks in 6.5, converting IDs with `toNativeServerToolUseId` |
| `buildNativeWebSearchResultBlockFromBackendResult(result, id)` | Uses the preceding error builder on failure or a result array on success. Results include `caller`, but output takes only `tool_use_id` and `content` |
| `rewriteContentBlockStartCitations(event, state)` | For `text` with nonempty `citations`, rewrite each citation. Otherwise return the original event |
| `rewriteContentBlockDeltaCitations(event, state)` | For `citations_delta`, rebuild the delta as `{type, citation}`. Otherwise return the original event |

## 7. Responses

### 7.1 collectAnthropicMessagesStreamStage

`createCollectStreamStage("anthropicMessages")` uses a collector (`createAnthropicMessagesCollector`) that calls `dump?.frame` for every event. It stops accumulating after the first `message_stop` or `error`. It never passes `error` events to the accumulator.

| At completion | Result |
|---|---|
| Saw `error` | Call `dump?.failed(Error("<type>: <message>"))` and return `protocolError(anthropicMessagesErrorHttpStatus(event), event, upstreamHeaders)` with the event itself as the body |
| No terminal event | Call `dump?.failed` and return 502 `internalAnthropicMessagesErrorPayload` with message `ANTHROPIC_MESSAGES_MISSING_TERMINAL_MESSAGE` and no upstream headers |
| Saw `message_stop` | `accumulator.result()` |

Render stream errors as 502 `internalAnthropicMessagesErrorPayload(toInternalDebugError(cause))`.

### 7.2 encodeAnthropicMessagesResponseStage

`gateway:anthropic-messages:encode-protocol-response` uses `createEncodeInboundProtocolResponseStage`.

- `KEEP_ALIVE_FRAME` uses `event: ping` with data `{"type":"ping"}`.
- `onEvent` calls `dump?.frame` and, for `error` events, also calls `dump?.failed("Upstream SSE reported an error")`. Encode with `anthropicMessagesProtocolFrameToSSEFrame` and emit nothing for null.
- There is no `onEof`, so no done frame is sent.
- `onError` (`encodeAnthropicSseFailure`) starts from `internalAnthropicMessagesErrorPayload` and sets `error.type` to `api_error`. Record with `dump?.frame` and emit as `event: error`.
- `panicLogMessage` is `Mid-stream panic while encoding Anthropic Messages SSE response`.

### 7.3 Usage and completeness

`anthropicMessagesUsageOptions.createStreamAccumulator`

- On `message_start`, rebuild the snapshot from its usage. On `message_delta` with `usage` other than undefined, merge into the snapshot. Null usage throws a native `TypeError`.
- Convert after every update with `billableUsageFromAnthropicMessagesUsage`. If both `input_tokens` and `output_tokens` are missing, conversion returns null and the previous result stands.
- Map `input` from `input_tokens` (already excludes cache), `cacheRead` from `cache_read_input_tokens`, `cacheWrite` and `cacheWrite1h` from `splitAnthropicMessagesCacheCreationTokens`, and `output` from `output_tokens`. Missing values default to 0. The tier is `billableServiceTier(speed) ?? billableServiceTier(service_tier)`. Omit the key when null.
- `finish` returns one usage entry if conversion yielded a result. Otherwise return `requestOnlyUsageEntry` on normal completion and an empty collection on abnormal completion.

`createAnthropicMessagesStreamCompletenessTracker` considers the stream complete after `message_stop` or `error`.

## 8. Errors

`lib/errors.ts` defines `ERROR_HTTP_STATUS`.

| type | status | type | status |
|---|---|---|---|
| `invalid_request_error` | 400 | `request_too_large` | 413 |
| `authentication_error` | 401 | `rate_limit_error` | 429 |
| `billing_error` | 402 | `api_error` | 500 |
| `permission_error` | 403 | `timeout_error` | 504 |
| `not_found_error` | 404 | `overloaded_error` | 529 |
| `conflict_error` | 409 | Other | 502 |

| Function | Result |
|---|---|
| `anthropicMessagesErrorHttpStatus(event)` | See above |
| `anthropicMessagesErrorBody(type, message, extension?)` | `{type: "error", error: {type, message, provider_specific_fields?}, request_id}` with `request_id` generated by `generateAnthropicId("req")` |
| `anthropicMessagesGatewayError(status, type, message, extension?)` | `protocolError` with the body above |
| `anthropicMessagesInputError({message, param?, code?})` | 400 `invalid_request_error`. Include any available `param` and `code` in the extension. Omit the extension if neither exists |
| `anthropicMessagesMissingModelError(id)` | 404 `not_found_error`, `Model <id> is not available on any configured upstream.` |
| `anthropicMessagesUnsupportedModelError(path)(id)` | 400 `invalid_request_error`, `Model <id> does not support the <path> endpoint.` |
| `anthropicMessagesRoutingUnavailableError(message)` | 400 `invalid_request_error` |
| `internalAnthropicMessagesErrorPayload(error)` | `{type: "error", error: {type, message, provider_specific_fields: internalDebugErrorFields(error)}}` without `request_id` |
| `wrapNonJsonAnthropicMessagesError(text, status)` | `api_error` with trimmed text as the message, defaulting to `Upstream returned HTTP <status>.` if empty |
| `renderAnthropicMessagesHostError(error)` | For a panic, use `panicHttpStatus` and the internal payload. For `authorization_failed`, use the failure status and an `authentication_error` body |

`operationErrorToAnthropicMessagesErrorEvent(error)` converts HTTP errors into in-band events by first rendering with `renderOperationErrorResponse`.

1. Use a JSON body directly if it has `type: "error"` and an object-valued `error`.
2. Otherwise use the string `error.message` or, if unavailable, the full body text as the message. Wrap with `wrapNonJsonAnthropicMessagesError(message, status)`.

Before early stream commitment, return upstream JSON error bodies unchanged regardless of whether they match the Anthropic shape.

## 9. Vectors

Located in `internal/gateway/dataplane/chat/anthropicmessages/testdata/vectors/`.

| File | Coverage |
|---|---|
| `parse-http`, `errors`, `shape`, `cache-ttl`, `web-search`, `usage` | Functions in sections 2, 8, 5, 5.2, 6.2, and 7.3 |
| `affinity` | 4.1 and 4.2 |
| `stage-stamp-affinity-egress`, `stage-shim-web-search`, `stage-collect-stream` | 4.3, section 6, and 7.1 |
| `stage-answer-claude-code-probe`, `stage-request` | 5.4. `stage-request` covers cache TTL, shaping, and billing stages |
| `scenario-targets` | Streaming and non-streaming for all four targets |
| `scenario-upstream-errors`, `scenario-stream-errors` | HTTP errors, dial failures, in-band errors, truncation |
| `scenario-cancellation`, `scenario-early-stream` | Cancellation, early commitment, keepalive |
| `scenario-candidates`, `scenario-affinity` | Candidates, failover, aliases, signature round trips |
| `scenario-web-search`, `scenario-specifics`, `scenario-count-tokens` | Protocol-specific behavior |
