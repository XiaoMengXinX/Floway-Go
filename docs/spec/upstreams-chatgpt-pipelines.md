# upstreams/chatgpt: pipeline

Covers `pipelines/`, `ids.ts`, `responses-lite.ts`, and `responses-output.ts`. See section 1 of `upstreams-chatgpt.md` for client identity.

Dependencies:

- All stages from `upstreams-core-stages.md` and `upstreams-core-responses-session.md`.
- `libs/protocols`: `toCompactPayloadShape`, `buildOpenAIResponsesWebSocketBody`, `serializeOpenAIImagesEditsJsonPayload`, `writeValueToHashStream`.
- `libs/json`: `isLazyText`, `containsLazyText`, `unspillLazyText`, `unspillAllLazyText`, `isTextValueNonEmpty`, `parseJSONWithRawNumbers`, `requireNonNegativeSafeJsonInteger`.
- `libs/http`: `isFailoverTransportError`.

JavaScript behavior used here includes UUID v4, v5, and v7, `JSON.stringify`, `Number.parseInt`, and UTF-16 slicing.

## 1. Composition

`chatgptAccountSpace` declares `chatgpt.account` (`{identity, account}`) and `chatgpt.planType` (string, empty if unknown). `chatgptResponsesContextSpace` declares `chatgpt.responsesContext` (`{identity, clientMetadata, turnMetadata: {body, header}, responsesLite}`).

| op | stage |
|---|---|
| `openaiResponses` | load-account, derive-context, shape-payload, responses-lite, authenticate, capture-quota, session branch |
| `alphaSearch` | filter (`x-codex-turn-metadata`), load-account, build, authenticate, capture-quota, decode, `readHttpResponseStage`, `sendHttpStage` |
| `openaiImagesGenerations`, `openaiImagesEdits` | filter (`x-codex-image-turn-id`, `originator`), load-account, build, authenticate, check-image-plan, capture-quota, decode, `readHttpResponseStage`, `sendHttpStage` |

See `stagePorts.json` for each stage's port declarations. The two allowlists are `CHATGPT_ALPHA_SEARCH_ALLOWED_INBOUND_HEADERS` and `CHATGPT_IMAGES_ALLOWED_INBOUND_HEADERS`. The pipeline name is `chatgpt:{slug}` and the filter and build stage names are `chatgpt:{slug}:filter-inbound-headers` and `chatgpt:{slug}:build-http-request` respectively.

The session branch is named `chatgpt:openai-responses:manage-session` and additionally requires `chatgpt.responsesContext`. Retention is always 0 and WebSocket is always enabled. The scope key is `JSON.stringify([chatgptAccountId, responsesLite])`, with the account ID read from config by `chatgptAccountId(upstream)`. The two edges are:

| Edge | Stage |
|---|---|
| `http` | restore-responses-output, build, `createDecodeOpenAIResponsesStage()`, `readHttpResponseStage`, ensure-sse-content-type, `sendHttpStage` |
| `ws` | restore-responses-output, `chatgpt:openai-responses:send-ws` |

Restore runs below session, so session computes the prefix from the restored output. Both edges share the declarations `CHATGPT_RESPONSES_TRANSPORT_SPACES`, `CHATGPT_RESPONSES_TRANSPORT_REQUEST`, and `CHATGPT_RESPONSES_WS_REQUEST`.

## 2. load-account

`chatgptLoadAccountStage`, named `chatgpt:load-account`, needs `upstream`, provides `chatgpt.account`, and can short-circuit.

1. If the signal has already aborted, return `aborted` without reading storage.
2. `readChatGPTActiveAccount(repo, upstream)` reads storage once per request. A missing record throws `Error` with message `ChatGPT upstream {id} disappeared mid-request`. A missing matching account throws `ChatGPT upstream {id} state has no credential for account {accountId}`.
3. If the state differs from `active`, return 503 with `ChatGPT upstream is {state}`.
4. A non-null `unusableAccessOnlyReason(account)` yields 503. Check only access-only credentials. For an unusable token, use `ChatGPT access token has expired and cannot be refreshed; re-import the credential` if expired and `ChatGPT access-only credential has no usable access token; re-import the credential` otherwise.

`chatgptSynthetic503(message)` evaluates to `protocolError(503, {error: {type: "chatgpt_upstream_unavailable", message}})`.

## 3. authenticate-request

`chatgptAuthenticateRequestStage`, named `chatgpt:authenticate-request`, needs `upstream` and `chatgpt.account`, optionally `outbound.http.headers`, consumes `chatgpt.account`, provides `outbound.http.headers` and `chatgpt.planType`, and can short-circuit.

Token requests use `http.fetcher(upstream)` directly, bypassing capture and producing no `dialStartedAt`. Register the refresh flight through `scope.detach` so concurrent requests can share it.

```
abort? ► aborted
Acquire lease (initialAccount = account already read, skip another storage read)
  └─ failure ► classify error
First call
  ├─ status other than 401 ► return
  ├─ access-only ► write session_terminated (ignore failure), return original 401
  ├─ code is token_invalidated ► cancel, write session_terminated, 503
  ├─ token freshly minted on this attempt ► return original 401
  └─ cancel, abort? ► aborted
       invalidateAndCheckSibling
         ├─ another request obtained a usable new token ► use it
         └─ otherwise force refresh (failure ► classify error)
       Second call
         ├─ 401 and token_invalidated ► cancel, write session_terminated, 503
         └─ otherwise (including 401) ► return
```

Check for abort after each step of obtaining the retry token. Reuse the same request fields on retry, replacing only the auth header.

For headers, call `setHeader("authorization", Secret)` and, if `chatgptAccountId` is non-null, `setHeader("chatgpt-account-id", id)`. These share the list populated by build. For responses, downstream build appends headers, placing auth first. For other operations, auth comes last.

Error classification (`classifyAuthError`), in order:

| Condition | Result |
|---|---|
| Signal already aborted | `aborted` with this error as the fallback reason |
| `OAuthTokenRateLimitError` | `rawError({status, headers}, body)` |
| `ChatGPTOAuthSessionTerminatedError` | Write `refresh_failed`, then return 503 with `ChatGPT refresh failed: {upstreamMessage}` |
| `ChatGPTAccessOnlyCredentialError` | 503 with the original message |
| `isFailoverTransportError` (including refresh timeout) | `transport(error)` |
| Other | Rethrow |

Use `onMissing: "throw"` for terminal writes. The 503 for `token_invalidated` carries `ChatGPT session terminated: {message}`.

`chatgpt.planType` uses the token entry's plan observation, then the configured plan, then an empty string. On retry, use the new entry's observation if present, otherwise keep the previous one. If the forced refresh entry lacks a plan, `mergeRetryPlan(entry, fallback)` adds the known nonempty plan and its timestamp so they persist with the token.

`parseChatGPTUpstreamError(error)` returns `{code, message}`:

| error | Result |
|---|---|
| `protocol` or `raw` with a json body | `extractChatGPTErrorFromJson` |
| `raw`, none | `null`, empty |
| `raw`, text or bytes (`utf8Decoder`, nonfatal UTF-8) | Null code, first 256 code units as message |
| `transport` | Null code, error message |
| `aborted` | `null`, empty |

`extractChatGPTErrorFromJson(value)` uses `error` as the code if it is a string. For an object, read its string fields `code` and `message`. If `error` is missing and `type` is `error`, use top-level `code` and `message`. For the message, try the nested message, top-level string `detail`, code, then the first 256 code units of `JSON.stringify(value)`.

## 4. capture-quota and check-image-plan

`chatgptCaptureQuotaStage` (`chatgpt:capture-quota`) parses successful responses and `protocol` or `raw` responses with status 429 using `parseChatGPTQuotaHeaders(head.headers, {now, isRateLimited})`. If a reading exists, run `putChatGPTQuota` in the background with the metric limit explicitly set to `codex`; the actual active-limit snapshot is unchanged. Return the original response. Parsing runs synchronously on the request path, so a reset time outside the Date range fails the entire request with `RangeError`.

`detachChatGPTQuotaPersistence(detach, upstreamId, accountId, snapshot, message)` writes in the background and calls `log.warn(message, {upstreamId, accountId, error: text})` on failure without affecting the request. This stage uses message `ChatGPT quota snapshot persistence failed`.

`chatgptCheckImagePlanStage` (`chatgpt:check-image-plan`) consumes `chatgpt.planType` and short-circuits to `chatgptPlanSupportsImages` if `protocolError(403, {error: {type: "image_tools_unavailable", message: "ChatGPT Free accounts do not provide Codex image tools."}})` is false. It runs below authenticate, so it also checks plans obtained on retry.

## 5. Responses context

`chatgptOpenAIResponsesDeriveContextStage` (`chatgpt:derive-openai-responses-context`) consumes `inbound.http.headers`. No inbound headers pass downstream after this point. It runs before default instructions are added and leaves LazyText blobs unread.

1. `responsesLite = chatgptModelUsesResponsesLite(model)`.
2. Set `clientMetadata` to a copy of `payload.client_metadata` (empty for a non-object, `clientChatGPTClientMetadata`) with `CHATGPT_RESPONSES_LITE_CLIENT_METADATA_KEY` removed.
3. `callerTurnMetadata(headers, clientMetadata)` reads `client_metadata["x-codex-turn-metadata"]` first. If it is not a JSON object, try the header of the same name. Return null if both are invalid. `parseClientTurnMetadataJson` parses with `parseJSONWithRawNumbers` and returns null on failure.
4. Compute identity and turn metadata.

Both `trimHeader(headers, name)` and `stringField(record, key)` return a trimmed nonempty string or null.

### identity (buildChatGPTRequestIdentity)

Use the first non-null source for each field. M denotes client metadata, T turn metadata, and H a header:

| Field | Source |
|---|---|
| `sessionId` | M `session_id`, T `session_id`, H `session-id`, H `session_id`, `deriveSessionIdFromInput`, new UUID v7 |
| `threadId` | M `thread_id`, T `thread_id`, H `thread-id`, `sessionId` |
| `clientRequestId` | H `x-client-request-id`, `threadId` |
| `installationId` | M `x-codex-installation-id`, T `installation_id`, device identity |
| `windowId` | M `x-codex-window-id`, T `window_id`, H `x-codex-window-id`, `{threadId}:0` |
| `turnId` | M `turn_id`, T `turn_id`, new UUID v7 |

See “Upstream client identity” in `docs/architecture.md` for device identity rules.

`deriveSessionIdFromInput(prefixHasher, input, instructions)` gives stateless clients replaying the same conversation a stable session ID for prompt cache hits:

1. `seedUpToFirstUserMessage(input)` takes items through the first item with `type` equal to `message` and `role` equal to `user`, inclusive (`isUserMessageItem`). Return null if none matches.
2. If the hasher is missing, throw `Error` with message `Deriving a ChatGPT session id requires the caller-scoped responses session hasher`.
3. `contentSessionId(hasher, [instructions, seed])`, using null for missing, nontext, or empty instructions.

`contentSessionId(hasher, value)` creates a hash stream, writes `SESSION_ID_HASH_DOMAIN` (UTF-8 bytes of `floway:chatgpt-session-id:v1\n` via `textEncoder`), then calls `writeValueToHashStream(value)`. Compute UUID v5 from the text of `finalize()` under namespace `SESSION_ID_NAMESPACE` (`3f6d8a52-91b4-4c0e-8d2a-7e5b0c1f9a64`), then change the version to 4, leaving all other bits intact. `uuidV7()` is a standard UUID v7.

### turn metadata (buildChatGPTTurnMetadata, buildChatGPTTurnMetadataJson)

Object keys in order are `installation_id`, `session_id`, `thread_id`, `turn_id`, `window_id`, `request_kind`, `compaction?`, followed by other client turn metadata keys. The client cannot override the first five keys (`IDENTITY_MIRRORED_TURN_METADATA_KEYS`) but can override `request_kind` and `compaction`.

| Case | `request_kind` | `compaction` |
|---|---|---|
| `action` is `compact` | `compaction` | None |
| Input contains `compaction_trigger` | `compaction` | `{trigger: "manual", reason: "user_requested", implementation: "responses_compaction_v2", phase: "standalone_turn", strategy: "memento"}` |
| Otherwise | `turn` | None |

The second row corresponds to `CHATGPT_OPENAI_RESPONSES_COMPACTION_V2_TURN_METADATA`. The result is two JSON strings, `{body, header}`. Omit `tool_namespaces_info` from the header (`HEADER_OMITTED_TURN_METADATA_KEYS`) to limit header length.

`buildChatGPTClientMetadata(identity, turnMetadataJson)` emits `x-codex-installation-id`, `session_id`, `thread_id`, `x-codex-window-id`, `turn_id`, and `x-codex-turn-metadata` in order. `mergeChatGPTClientMetadata` appends other client keys. Identity takes precedence for these six keys (`IDENTITY_MIRRORED_CLIENT_METADATA_KEYS`).

## 6. Payload shaping

`chatgptOpenAIResponsesShapePayloadStage` (`chatgpt:shape-openai-responses-payload`):

1. `stripChatGPTUnsupportedFields` removes `max_output_tokens`, `temperature`, `top_p`, `frequency_penalty`, `presence_penalty`, `user`, `metadata`, `prompt_cache_retention`, `safety_identifier`, and `stream_options`. The backend rejects these fields with 400.
2. For non-Lite models, `injectChatGPTDefaultInstructions(payload, responsesLite)` sets `instructions` to `You're a helpful assistant.` if missing, null, or empty.

### Responses Lite

`chatgptOpenAIResponsesLiteMembraneStage` (`chatgpt:openai-responses:apply-responses-lite`) applies only to Lite models.

1. Recursively materialize top-level `instructions` and `tools` concurrently with separate caches. Reattach defined fields, preserving null. Leave input, including positional tools, unchanged.
2. `encodeChatGPTResponsesLiteRequest(payload, threadId)`.
3. If `action` is `generate`, the response succeeds, and fields were moved, apply `projectMovedChatGPTResponsesFields` to each event.

`encodeChatGPTResponsesLiteRequest(body, threadId)` returns `{body, movedFields}`:

- Only string instructions contribute a message or moved field. A direct call with lazy instructions skips both.
- `threadNamespace` is the UUID v5 of threadId in the OID namespace (`UUID_NAMESPACE_OID`, `6ba7b812-9dad-11d1-80b4-00c04fd430c8`).
- If `tools` is an array or input lacks a `additional_tools` item (`isAdditionalToolsItem` requires `role` equal to `developer`, an array `tools`, and a missing, null, or string `id`), prepend `{type: "additional_tools", role: "developer", tools, id: "at_{uuid}"}` (`makeAdditionalToolsItem`) to input. Its uuid is the UUID v5 of `JSON.stringify(tools)` under threadNamespace.
- Convert a nonempty string `instructions` to a message immediately after that item, or first if the item is absent: `{type: "message", role: "developer", content: [{type: "input_text", text}], id: "msg_{uuid}", internal_chat_message_metadata_passthrough: {content_item_kinds: ["model.base_instructions"]}}` (`makeBaseInstructionsMessage`). Its uuid is the UUID v5 of the instructions text.
- Always omit top-level `tools` and `instructions`.
- Apply `removeLiteImageDetail` to each item. In message content arrays and the output arrays of `function_call_output` and `custom_tool_call_output`, strip each `input_image` of its `detail` key (`removeInputImageDetails`, `removeInputImageDetail`). Leave other items unchanged.
- `parallel_tool_calls: false`. Set `reasoning` to the original object (empty for a non-object) plus `context: "all_turns"`.
- `movedFields` (`extractMovedFields`) contains the original `tools` if an array (including an empty array) and any nonempty string `instructions`.

`toolsForLite(tools)` merges `function` and `custom` tools (`isCallableTool` requires a string `name`) and the child tools of namespaces named `functions` (`DEFAULT_FUNCTION_NAMESPACE`) meeting the namespace criteria (`isNamespaceTool` requires strings `name` and `description` and array `tools`). Preserve encounter order in a single `{type: "namespace", name: "functions", description, tools}` at the first matching tool's position. For `description` use the last value that is nonempty after trimming, defaulting to empty. Omit the namespace if there are no child tools. Preserve other tools and nonqualifying values unchanged. `BASE_INSTRUCTIONS_CONTENT_KIND` is the `model.base_instructions` above.

`projectMovedChatGPTResponsesFields(event, movedFields)` handles `response.queued`, `.created`, `.in_progress`, `.completed`, `.incomplete`, and `.failed` by overlaying movedFields on `response` and returning a new event. Return other events unchanged.

## 7. Responses requests

HTTP (build consumes `chatgpt.responsesContext`) uses `POST {base}{path}`. If `action` is `compact`, use the compact path. Existing auth headers precede `buildCodexWireHeaders`. `buildCodexTransportWireHeaders` writes `originator: codex_cli_rs`, `user-agent: {CHATGPT_USER_AGENT}`, and `version: 0.177.3` first, then transport headers, then `session-id`, `thread-id`, `x-client-request-id`, and `x-codex-window-id` in order. If `turnMetadata.header` is non-null, write `x-codex-turn-metadata`. For Lite, append `x-openai-internal-codex-responses-lite: true` last.

| Function | Transport headers |
|---|---|
| `buildCodexWireHeaders` | `accept` (`text/event-stream` for generate and `application/json` for compact), `content-type: application/json` |
| `buildCodexWebSocketWireHeaders` | `openai-beta: responses_websockets=2026-02-06` |

Both write `model.id` for model instead of `upstreamModelId`.

| Function | Body |
|---|---|
| `buildChatGPTOpenAIResponsesBody` | Payload plus `model`, `store: false`, `stream: true`, and `client_metadata` (the result of `mergeChatGPTClientMetadata` in section 5). If `prompt_cache_key` is missing, set it to `threadId`. Preserve null `prompt_cache_key` |
| `buildChatGPTOpenAIResponsesWebSocketBody` | `buildOpenAIResponsesWebSocketBody(payload, model)` plus `store: false` and `client_metadata` (merged as in section 5, appending `CHATGPT_RESPONSES_LITE_CLIENT_METADATA_KEY: "true"` for Lite), with `prompt_cache_key` as above |
| `buildChatGPTOpenAIResponsesCompactBody` | `{...toCompactPayloadShape(payload), model}` plus any of `tools`, `parallel_tool_calls`, `reasoning`, `text` from the payload that are not undefined (`CHATGPT_COMPACT_EXTENSION_FIELDS`). Omit `client_metadata` |

Keep existing keys in place and append new keys.

### ensure-sse-content-type

`chatgptOpenAIResponsesEnsureSseContentTypeStage` (`chatgpt:openai-responses:ensure-sse-content-type`) handles backend SSE responses that may lack `content-type`. For `generate` with a 2xx status and a missing or blank header, set it to `text/event-stream` without changing the body. Leave other cases unchanged, so `text/html` remains a contract error.

### restore-responses-output

`chatgptOpenAIResponsesRestoreResponsesOutputStage` (`chatgpt:openai-responses:restore-responses-output`) handles only successful `generate`, using one `createChatGPTResponsesOutputRestorer()` per stream. It restores completed items that the backend may omit from terminal events.

`response.output_item.added` and `.done`:

- `output_index` must be a nonnegative safe integer, otherwise throw `RangeError` with message `ChatGPT output_index must be a non-negative safe integer: {value}`.
- For an item with a non-null ID, register the ID and index. Conflicts throw `TypeError` with messages `ChatGPT output item {id} has conflicting output_index values {a} and {b}` or `ChatGPT output_index {i} has conflicting item IDs {a} and {b}`.
- Mark items from `.done` as completed.

For `response.completed`, `.incomplete`, and `.failed`, check for missing completed items. For items with IDs, look for the same ID in the snapshot. For items without IDs, check whether the item at the same position also lacks an ID and has the same `type`. Return unchanged if nothing is missing. Otherwise:

1. Look up each snapshot item's registered index by ID. Throw `ChatGPT terminal output item {id ?? type} has no observed output_index; cannot restore omitted output` if lookup fails (including missing IDs) and `ChatGPT terminal output repeats output_index {i}` for duplicate indices.
2. Start with completed items, overwrite matching indices with snapshot items, and sort by index.
3. Indices must be contiguous starting at 0, otherwise throw `ChatGPT terminal output is missing output_index {i}`.

A thrown error fails the stream with that error.

### WebSocket

The URL is `wss://chatgpt.com/backend-api/codex/responses`. Graceful interrupt is supported.

- `parseChatGPTWebSocketMaxMessageBytes(handshake headers)` uses the first qualifying `x-codex-websocket-max-message-bytes` with a positive safe integer `Number.parseInt(trimmed, 10)`, or null if none qualifies.
- `createChatGPTWebSocketControlEventHandler(upstreamId, accountId)` parses `codex.rate_limits` as quota and saves any reading in the background, retaining any named limit for metrics (defaulting unnamed readings to `codex`) (failure message `ChatGPT WebSocket quota snapshot persistence failed`), consuming the frame. Consume `codex.response.metadata` and `responsesapi.websocket_timing` as well. Leave other frames unhandled.

Return the handshake response's `x-codex-*` header with the first turn's head for capture-quota to process. If the upgrade is rejected with 401, authenticate refreshes and retries. If the size limit is exceeded, use HTTP for this turn and retain the connection.

## 8. alphaSearch and image

`alphaSearch` uses `POST {base}/codex/alpha/search`. Use trimmed `payload.id` as the request ID, generating a new UUID v7 if missing or empty. Also use it for `session-id`, `thread-id`, and `x-client-request-id`. In identity, set `installationId` to the account's `openaiDeviceId`, `turnId` to a new UUID v7, and `windowId` to `{request id}:0`. `buildCodexWireHeaders("application/json", identity, clientTurnMetadata, false)` generates headers in order: `originator: codex_cli_rs`, `user-agent: {CHATGPT_USER_AGENT}`, `version: 0.177.3`, `accept: application/json`, `content-type: application/json`, `session-id`, `thread-id`, `x-client-request-id`, `x-codex-window-id`, and the client's `x-codex-turn-metadata` if nonempty after trimming. The body is `{...payload, id, model: model.id}`.

Image (`buildChatGPTImageHttpRequest`, `buildImageWireHeaders`) uses `POST {base}/codex/images/generations` or `/edits`. Keep only these headers in order: `originator` (trim the client value, defaulting to `codex_cli_rs` if empty or missing), `user-agent: {CHATGPT_USER_AGENT}`, `version: 0.177.3`, `accept: application/json`, `content-type: application/json`, `x-codex-image-turn-id` (trim the client value, defaulting to a new UUID v7 if empty or missing). The body is `{...payload, model: model.id}` for generations and `serializeOpenAIImagesEditsJsonPayload(payload, model.id)` for edits. Always use JSON and convert uploaded files to data URLs.

## 9. Concurrency

- Single flight coalesces refreshes for the same account, keeping forced and ordinary refreshes separate. Aborting a waiter leaves the shared flight unaffected.
- The refresh token rotates after each use. Persist the new value before the next refresh.
- Quota writes run in the background and take effect in the CAS order of `saveState`.
