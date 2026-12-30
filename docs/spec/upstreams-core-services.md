# upstreams/core: Registry, OAuth and helpers

Parts of `upstreams/core/runtime/src/` outside the pipeline and HTTP. Vectors live in `internal/upstreams/core/testdata/vectors/`. See `upstreams-core-scenarios.md` for markers and error notation.

`src/index.ts` only re-exports symbols. For symbols from `upstreams/core/shared` see `upstreams-core-shared.md`. Go packages export directly.

Dependencies: `libs/http` (`HTTP_TRANSPORT_FAILURE`, `Fetcher`), `libs/pipeline` (`setHeader`), `libs/json` (base64 functions, `readSafeJsonInteger`), `upstreams/core/shared` (`createLayeredUpstreamRegistry`, `normalizeUpstreamMetricIdentity`).

## Attempt retention

The optional `attemptRetention` service exposes `arm()`, `disarm()` and a live `foregroundAborted` flag from the client signal. `createAttemptRetentionController` creates an independent signal. A scope already aborted at creation supplies its reason immediately. Client cancellation alone only changes the flag.

When the scope aborts, propagate its reason unless the attempt is armed and the client has disconnected. In that case mark the attempt retained permanently, notify `onRetained` synchronously once and start the drain timer. The gateway supplies 600000 ms by default. On expiry abort with `Error("Client disconnect drain timeout")`, then pass that same error to `onTimeout`.

Disarming ends the send interval. If the client has disconnected, abort immediately with the client reason. Explicit abort and disarm after disconnect clear the timer. Disposal stops listening and clears the timer while preserving the signal's current state. Repeated disposal, arming after abort and both transitions after disposal have no effect.

## 1. registry.ts

`UpstreamRegistration` describes an upstream kind:

| Field | Meaning |
|---|---|
| `kind` | upstream kind |
| `defaultOptions` | Option defaults |
| `optionDefaultsForRecord?(record)` | Defaults computed from config |
| `catalogMode` | `remote`, `hybrid`, `local-manual` |
| `requiresNetworkForModels?(record)` | Override the decision based on `catalogMode` |
| `sameRemoteConnection?(previous, next)` | Whether two records refer to the same remote |
| `pipelines` | Partial mapping from op to pipeline. Missing means unsupported |
| `getModels(record, {fetcher, repo, manualModels?})` | Model list |
| `projectManualModels?(record, manualModels)` | Project manual models offline |
| `runScheduledTask?(record, {fetcher, repo})` | Scheduled tasks |

`upstreamRegistry` is a process singleton created by `createLayeredUpstreamRegistry({entryLabel: "Upstream", registryLabel: "upstreamRegistry"})`, alongside `register` (`registerBuiltin`) and `getVersion`, `replaceAllForTesting` (`replaceAllBuiltinsForTesting`). The destructured constant `{ registry, registerBuiltin, getVersion, replaceAllBuiltinsForTesting, }` in this file is that handle.

`upstreamRequiresNetworkForModels(record)`: `get(kind)` (throws if unregistered). Return the result of `requiresNetworkForModels` if present, otherwise `catalogMode !== "local-manual"`.

## 2. repo.ts, metrics/record.ts, scheduled.ts

`UpstreamStateRepo`:

- `getById(id)` returns a record including `version` or null.
- `saveState(id, mutate)`: Read state and version, invoke `mutate(state, version)` and write via CAS. On contention invoke again with the latest state, so the mutator must be pure. Skip writes when it returns the original state.

`createUpstreamRuntimeRepo(source)` returns `{upstreams: source.upstreams, recordUpstreamMetric}`. If value is nonfinite or timestamp is not a nonnegative safe integer, `recordUpstreamMetric(upstreamId, name, labels, value, timestamp)` fails with `TypeError`: `Invalid upstream metric observation`. Otherwise invoke `source.upstreamMetrics.record({upstreamId, name, labels, value, timestamp})` and propagate storage errors unchanged without retries.

`recordUpstreamMetrics(repo, upstreamId, metrics, timestamp)` applies `normalizeUpstreamMetricIdentity(name, labels)` to each entry before writing. Initiate all writes in order before awaiting them. An empty list completes immediately. Invalid identity fails the entire operation without undoing writes already initiated. Return the first write failure if any.

`runScheduledUsageRefresh(record, {fetcher, repo}, lastObservedAt, refresh)`: Return immediately if disabled, `usageRefreshIntervalMinutes` is zero, or `lastObservedAt` is non-null and `now - lastObservedAt < minutes * 60000`. Otherwise `await fetcher(record)` then `refresh(fetcher, repo)`.

The third argument of `runScheduledUsageRefresh.json` injects current time. The result is the call sequence.

## 3. models-fetch.ts

`fetchUpstreamModels(doFetch, parse)`:

| Case | Result |
|---|---|
| `doFetch` fails | `UpstreamModelsUnavailableError(null, cause)` |
| Status outside 200–299 | `UpstreamModelsUnavailableError({status, headers, body: text})` |
| Body is not JSON | `UpstreamModelsUnavailableError(null, SyntaxError)` using ordinary `JSON.parse`. Empty body gives `Unexpected end of JSON input` |
| `parse` returns null | `UpstreamModelsUnavailableError(null, Error("Invalid /models response shape"))` |
| Otherwise | Result of `parse` |

Propagate failures reading non-2xx bodies and errors thrown by `parse` without wrapping.

`UpstreamModelsUnavailableError(httpResponse, cause?, displayResponse?)`: Message is `Upstream model listing failed`. `httpResponse` retains original contents. If omitted, `displayResponse` is generated by `httpResponse`: `{status, headers: merged list sorted by name, body: displayFailureBody(body)}`. When `httpResponse` is null the result is null. No failover flag.

`displayFailureBody(body)`: For parseable JSON use `JSON.stringify` with two-space indentation, reformatting numbers as doubles. Otherwise use original text. Truncate results exceeding `MAX_FAILURE_BODY_LENGTH` (12288) code units and append `…`.

Arguments to `fetchUpstreamModels.json` describe a mock response. String bodies automatically add `content-type: text/plain;charset=UTF-8` to the response.

## 4. opaque-trailer.ts

Append private data to upstream opaque values (e.g. encrypted reasoning) and support restoring them.

`decodeOpaqueValue(value)` returns `{bytes, origin}`: Nonempty canonical base64 yields `base64`, otherwise canonical base64url yields `base64url`, otherwise `raw` with each UTF-16 code unit written as two big-endian bytes (`rawStringToBytes`). Empty string yields `raw`. Testing base64 first classifies values valid in both alphabets as `base64`.

`encodeOpaqueValue(bytes, origin)` reverses the operation. For odd lengths `raw` throws `TypeError` with `Raw opaque value has an odd byte length`. `rawStringFromBytes` preserves BOM and lone surrogates. Process large inputs in chunks with memory proportional to text length.

Frame format: `original bytes ‖ trailer ‖ trailer length (2 bytes, big-endian)`.

| Function | Behavior |
|---|---|
| `appendOpaqueTrailer(original?, trailer)` | Trailer longer than `MAX_OPAQUE_TRAILER_BYTES` (65535) throws `RangeError` with `Opaque trailer exceeds the 2-byte length marker`. Emit base64url when `origin` is `base64url`, otherwise base64 (including absent original) |
| `splitOpaqueTrailer(value, minimumTrailerBytes = 1)` | Try base64 then base64url. Return null on decode failure, total length below `2 + minimum` or length field below minimum or above available length. Otherwise return `{original, trailer}` excluding origin |
| `concatBytes(...parts)` | Concatenate in order into a new array |
| `uint16be(n)` | Two bytes, retaining low 16 bits above 65535 |

`LENGTH_MARKER_BYTES` is 2.

## 5. oauth.ts

### Error

| Class | Contents |
|---|---|
| `OAuthRefreshTimeoutError(timeoutMs)` | Message `OAuth token refresh timed out after {timeoutMs}ms`, failover flag set, retains `timeoutMs` |
| `OAuthTokenRateLimitError({message, status?, body?, retryAfter?, headers?})` | `status` defaults to 429, `body` to `{kind: "none"}` and `retryAfter` to null. Copy headers. For nonempty `retryAfter`, `setHeader("retry-after", …)`. Retain empty string in the field but omit the header. No failover flag |

`isOAuthTokenRateLimitError(error)` checks by type.

### createOAuthFlightRegistry({timeoutMs?})

Coalesce concurrent refreshes by key. Default timeout is `DEFAULT_OAUTH_REFRESH_TIMEOUT_MS` (15000). Returns `{runSingleFlight, inFlightSize}`. `defaultOAuthFlightRegistry` is the process-wide default instance.

`runSingleFlight({key, signal?, detach?, timeoutMs?, execute})`:

1. Existing shared flight for key: Await its result, ignoring caller's `execute`, `detach` and `timeoutMs`.
2. Signal already aborted: Fail with its reason without executing.
3. No `detach`: Execute directly without registration. Combine caller signal and timeout for flight signal.
4. With `detach`: Register flight then call `detach(worker)`. Worker awaits flight completion and ignores failure. If `detach` throws, unregister and propagate without running `execute`. Start `execute` and timer only on success. Only timeout controls the flight signal.
5. On flight completion unregister before notifying waiters. Share both success and failure.

| Event | Effect |
|---|---|
| One waiter aborts | Only that waiter fails with `signal.reason`. Without reason use `AbortError` with message `The operation was aborted.` |
| timeout | Abort flight signal with `OAuthRefreshTimeoutError`, fail all waiters with it and unregister. Subsequent calls execute anew. Ignore late results from `execute` |

`abortErrorForSignal`, `raceWithSignal`, `runWithTimeout` implement the three behaviors above.

Steps for `createOAuthFlightRegistry.json`: `call` (option `key` defaults to `k`, `aborted`, `detach: false` or `"throw"`, `throws`), `resolve`, `reject`, `abort`, `wait` milliseconds. Each step lists new events and the count of `inFlight`. Ignore event ordering across callers within a step.

### resolveOAuthAccessToken(options)

`OAuthAccountState` is `{account, active, refreshToken, accessToken, accessTokenUsable}` and token may be null. Returns `{entry, freshlyMinted}`.

Flight key is `JSON.stringify([options.key, force])`, so forced and ordinary refreshes run separately. Pass `signal`, `detach`, `timeoutMs`, `registry` to single flight.

```
load
 ├─ non-force, usable token present ► {token, false}
 ├─ no refresh token ► onUnrefreshable(state, force)
 └─ mint(refreshToken, state, signal)
      ├─ success ► persist ► {entry, true}
      └─ failure
           ├─ recoverable && isRefreshRaceError ► reload
           │     └─ non-null, active, refresh token non-null and changed
           │          ► onRefreshRaceRecovered
           │          ├─ usable token ► {token, false} (even with force)
           │          └─ otherwise restart once: nonrecoverable, non-force
           └─ onRefreshError ► throw original error
```

- Reload with `loadForRecovery`, propagating failures directly. When unavailable use `loadAccount` and treat failure as null.
- Call `isRefreshRaceError` only when recovery is possible.
- Propagate `persist` failure directly without calling `onRefreshError`.
- Recover at most once.

In `resolveOAuthAccessToken.json`, `states` supplies successive results for both load variants, with `"throw"` indicating failure. In `mints`, entries starting with `!` fail with the remaining text as message. Treat `race` as a race error. `calls` lists callbacks in order.

## 6. client-profiles/claude-code: Detection and entry point

Determine whether an inbound request comes from genuine Claude Code. If so, forward the payload and allowlisted headers unchanged.

`parseMetadataUserID(raw)` trims first and returns null for empty input:

- Starts with `{`: Parse as JSON, returning null on failure. Require a nonempty string `device_id`, `session_id` or return null. Treat non-string `account_uuid` as empty. Return `isNewFormat: true`.
- Otherwise match `LEGACY_USER_ID_PATTERN`: `/^user_([a-fA-F0-9]{64})_account_([a-fA-F0-9-]*)_session_([a-fA-F0-9-]{36})$/`, with three groups in order `deviceId`, `accountUuid`, `sessionId`, `isNewFormat: false`.

`isClaudeCodeShapedRequest({headers, body, upstreamModelId})` checks in order, returning false on any failure:

1. `user-agent` matches `UA_PATTERN`: `/^claude-cli\/\d+\.\d+\.\d+/i`.
2. `x-app`, `anthropic-beta`, `anthropic-version` are all nonempty.
3. `detectHaikuProbe`: Return true immediately if model ID contains `haiku` and `max_tokens` equals 1.
4. At least one system text segment (`extractSystemTexts`: the string itself or each block's nonempty string `text`, empty for other shapes, null in an array throws `TypeError` with `Cannot read properties of null (reading 'text')`) satisfies:
   - `looksLikeBillingBlock`: Starts with `x-anthropic-billing-header` and contains `cc_entrypoint=cli`, or
   - `matchesAnyIdentityTemplate`: Dice coefficient with any `IDENTITY_TEMPLATES` is at least `DICE_THRESHOLD` (0.5).
5. `metadata.user_id` is a nonempty string and `parseMetadataUserID` is non-null.

Similarity: `normalize` collapses whitespace runs to single spaces and trims both ends. Length below 2 never matches. `bigrams` counts adjacent code point bigrams in lowercase text. `diceFromBigrams` is `2 × Σ min(counts) / sum of counts on both sides`, zero for a zero total. `IDENTITY_TEMPLATE_BIGRAMS` holds precomputed template results.

`IDENTITY_TEMPLATES`:

1. `You are Claude Code, Anthropic's official CLI for Claude.`
2. `You are a Claude agent, built on Anthropic's Claude Agent SDK.`
3. `You are Claude Code, Anthropic's official CLI for Claude, running within the Claude Agent SDK.`
4. `You are a file search specialist for Claude Code, Anthropic's official CLI for Claude.`
5. `You are a helpful AI assistant tasked with summarizing conversations.`
6. `You are an interactive CLI tool that helps users`
7. `You are an interactive agent that helps users`

The genuine client header allowlist, `CLAUDE_CODE_INBOUND_HEADER_ALLOWLIST`, has two parts:

- `ALLOWED_PASSTHROUGH_HEADER_NAMES`: `accept`, `accept-encoding`, `accept-language`, `anthropic-dangerous-direct-browser-access`, `anthropic-version`, `content-type`, `sec-fetch-mode`, `user-agent`, `x-app`, `x-claude-code-session-id`, `x-client-request-id`.
- `ALLOWED_STAINLESS_HEADER_RE`: `/^x-stainless-(?:retry-count|timeout|lang|package-version|os|arch|runtime|runtime-version|helper-method)$/`.

`shapeClaudeCodeRequest(input)`: Use `headersToPlainEntries(input.headers)` to construct `headers`. Set `beta` to nonempty `input.anthropicBeta` joined by `,`, otherwise use `headers`'s `anthropic-beta`. When `beta` is non-null set `anthropic-beta`. `shaped = isClaudeCodeShapedRequest({headers, body: input.payload, upstreamModelId: input.model.upstreamModelId})`. If `shaped` is true return `{payload: input.payload, headers: input.headers, shaped: true}`. Otherwise set `payload` as follows. If `input.countTokens` is true keep `input.payload`, otherwise use `await applyClaudeCodeMimicry(input.payload, input.model, input.upstreamId, input.fileStore)`. For `sessionId`, when `payload.metadata.user_id` is a string use the `parseMetadataUserID` result's `sessionId`, omitting the additional header for null. `headers = buildClaudeCodeReshapedHeaders(input.model.upstreamModelId, {anthropicBeta: input.anthropicBeta, stripBillingAttribution: input.model.options.anthropicMessagesStripBillingAttribution, sessionId})`. Return `{payload, headers, shaped}`.


## 7. client-profiles/claude-code/headers.ts

`CLAUDE_CODE_BILLING_BETA` is `claude-code-20250219` and `CLAUDE_CLI_VERSION` is `2.1.333`. See section 6 for the allowlist.

`STAINLESS_PACKAGE_VERSION` is `0.128.0`. `STAINLESS_BASE` in order are `X-Stainless-Lang: js`, `X-Stainless-Package-Version: 0.128.0`, `X-Stainless-OS: Linux`, `X-Stainless-Arch: arm64`, `X-Stainless-Runtime: node`, `X-Stainless-Runtime-Version: v26.12.1`, `X-Stainless-Retry-Count: 0`, `X-Stainless-Timeout: 600`. `BASE_HEADERS` prepends `User-Agent: claude-cli/2.1.333 (external, cli)`, `x-app: cli`, `anthropic-dangerous-direct-browser-access: true`, `anthropic-version: 2023-06-01`, `Accept: application/json`, `Content-Type: application/json` in order. Name casing and order match transmission.

`ANTHROPIC_BETA_SONNET_OPUS` is `claude-code-20250219,interleaved-thinking-2025-05-14,prompt-caching-scope-2026-01-05,effort-2025-11-24,context-management-2025-06-27,extended-cache-ttl-2025-04-11,mid-conversation-system-2026-04-07` and `ANTHROPIC_BETA_HAIKU` is `claude-code-20250219,fine-grained-tool-streaming-2025-05-14`. `CLAUDE_CODE_HEADERS_SONNET_OPUS` and `CLAUDE_CODE_HEADERS_HAIKU` are ordered header lists formed by taking `BASE_HEADERS` and appending the respective `anthropic-beta`.

| Function | Behavior |
|---|---|
| `pickClaudeCodeHeaders(modelId)` | If `modelId` contains `haiku` return `CLAUDE_CODE_HEADERS_HAIKU`, otherwise `CLAUDE_CODE_HEADERS_SONNET_OPUS` |
| `buildClaudeCodeReshapedHeaders(modelId, {anthropicBeta = [], stripBillingAttribution = false, sessionId})` | Build headers in `pickClaudeCodeHeaders(modelId)` order. On `anthropic-beta` (case-insensitive name), split original value then `anthropicBeta` on `,` into tokens. Trim and discard empty tokens. If `stripBillingAttribution` is true drop `claude-code-20250219`. Deduplicate by first occurrence. For a nonempty merged result retain the original header name and send values joined by `,`. Otherwise omit that header. Preserve other headers unchanged. For nonempty `sessionId` append `x-claude-code-session-id: {sessionId}` |

## 8. client-profiles/claude-code/system-blocks.ts

| Constant | Value |
|---|---|
| `IDENTITY_BLOCK` | `{type: "text", text: "You are Claude Code, Anthropic's official CLI for Claude.", cache_control: {type: "ephemeral"}}` without `ttl` |
| `DEFAULT_TEMPLATE_BLOCK` | `{type: "text", text, cache_control: {type: "ephemeral"}}`, text starting with `You are an interactive agent that helps users with software engineering tasks. Use the instructions below and the tools available to you to assist the user.` including security testing instructions and the `# Tone and style` section. Full text in `claude_code_profile_data.go` under `claudeCodeDefaultTemplateBlock` |
| `LEAN_TEMPLATE_BLOCK` | `{type: "text", text, cache_control: {type: "ephemeral"}}`, text starting with `You are an agent working with the user toward their goals, using your own judgment along the way.` including security testing instructions and the `# Harness` section |
| `FINGERPRINT_SALT_ASCII` | `59cf53e54c78` used as ASCII bytes without hex decoding |
| `FINGERPRINT_INDICES` | `[4, 7, 20]` |
| `MAX_FINGERPRINT_INDEX` | `max(FINGERPRINT_INDICES)`, i.e. 20 |
| `ANTHROPIC_CACHE_BREAKPOINT_CAP` | 4 |

`LEAN_PROMPT_MODEL_RE` matches model names case-insensitively. After `.`, `/`, `:`, `@` or `-` (or at string start), match `claude-` followed by one of `opus-5`, `fable-5`, `mythos-5`, `haiku-5`, `sonnet-5-` (the last requires a digit from `1` through `9`), or `[a-z]+-` followed by `6` through `9` or multiple digits (10 or above). Require string end or `.`, `-`, `_`, `:`, `@`, `[`. Alternatively match `claude-[a-z0-9-]+-eap` with the same prefix and ending boundaries. Reference regex: `/(?:^|[./:@-])claude-(?:(?:opus|fable|mythos|haiku)-5|sonnet-5-[1-9](?=$|[.\-_:@[])|[a-z]+-(?:[6-9]|[1-9]\d))(?:$|[.\-_:@[])|(?:^|[./:@-])claude-[a-z0-9-]+-eap(?:$|[.\-_:@[])/i`. `isLeanPromptModel(modelId)` uses this regex. `pickDefaultTemplateBlock(modelId)` yields `LEAN_TEMPLATE_BLOCK` for lean and `DEFAULT_TEMPLATE_BLOCK` otherwise.

| Function | Behavior |
|---|---|
| `extractFirstUserText(body)` | Find the first message with `role` equal to `user`. Return `content` if textual. For an array find the first block with `type` equal to `text` and return its `text`. Otherwise return empty string, including when no user message exists |
| `inlineFingerprintBytes(text)` | Return UTF-8 bytes for ordinary strings. For LazyText return the first chunk's UTF-8 text bytes only if inline and byte length exceeds `MAX_FINGERPRINT_INDEX`, otherwise null. Non-text yields null |
| `leadingFingerprintBytes(body, firstUserTextOverride?)` | First obtain `inlineFingerprintBytes(extractFirstUserText(body))` and return it if non-null. Otherwise return UTF-8 bytes of a supplied override (distinct from undefined, including empty string). Otherwise throw `Error` with `Cannot compute Claude Code version fingerprint from spilled LazyText; pass a resolved prefix before calling` |
| `computeCcVersionFingerprint(version, body, firstUserTextOverride?)` | Obtain `leadingFingerprintBytes` and take bytes at indices `FINGERPRINT_INDICES`, using `0x30` (character `0`) out of bounds. Concatenate bytes of `FINGERPRINT_SALT_ASCII`, these three bytes and UTF-8 bytes of `version` in order, compute SHA-256 and return the first three lowercase hex characters |
| `hasCacheControl(item)` | `item` has a truthy `cache_control` key |
| `stripCacheControl(item)` | Return original object if `cache_control` key is absent, otherwise a shallow copy excluding it |
| `mapRight(items, fn)` | Call `fn(item, index)` on each entry backwards (index is original array index), retaining original result order. Go traverses backwards directly within `TrimCallerCacheBreakpoints` |
| `trimCallerCacheBreakpoints(payload, protectedSystemIndices)` | See below |
| `firstUserFingerprintNeedsPrefix(text)` | `text` is LazyText and `inlineFingerprintBytes(text)` is null |
| `buildBillingBlock(version, fingerprint)` | `{type: "text", text: "x-anthropic-billing-header: cc_version={version}.{fingerprint}; cc_entrypoint=cli; cch=00000;"}` without `cache_control` |

`trimCallerCacheBreakpoints(payload, protectedSystemIndices)` reserves slots then walks backwards:

1. `protectedCount` counts blocks when `payload.system` is an array whose indices belong to `protectedSystemIndices` and for which `Boolean(block.cache_control)` is true. `remaining = max(0, 4 - protectedCount)`.
2. `keepOrStrip(item)`: Return original item without a valid `cache_control`. If `remaining > 0`, decrement and return original item. Otherwise return `stripCacheControl(item)`.
3. Process `messages` backwards. Preserve messages with textual content. Otherwise shallow-copy and map content blocks backwards preserving order. For `tool_result` with array `content`, shallow-copy the block and process its `content` backwards applying `keepOrStrip` to each entry. Apply `keepOrStrip` to other blocks (including non-object entries). Go preserves content that is neither text nor array.
4. For array `system`, process backwards. Preserve protected indices, otherwise apply `keepOrStrip` to objects. Preserve non-arrays.
5. For truthy `tools` apply `keepOrStrip` to each object backwards. Preserve undefined or falsy values.
6. Retain truthy top-level `cache_control` when `remaining > 0` and decrement `remaining`, otherwise delete it. Return a shallow copy. First remove top-level `cache_control`, then write back in original key order `tools` (if defined), `system` (if defined), retained `cache_control` (if present) and lastly `messages`. Go preserves non-object entries.

## 9. client-profiles/claude-code/mimicry.ts

`SYNTHETIC_ACK` is `Understood. I will follow these instructions.`. Go uses UTF-8 bytes directly for `textEncoder`.

| Function | Behavior |
|---|---|
| `backfillRequiredFields(payload, model)` | Return a shallow copy. For null or undefined `max_tokens` use `model.limits.max_output_tokens`, falling back to `ANTHROPIC_MESSAGES_FALLBACK_MAX_TOKENS` if also null or undefined. For null or undefined `temperature` use 1. Preserve non-nullish values such as `0` |
| `deviceIdForUpstream(upstreamId)` | Compute SHA-256 of UTF-8 bytes of string `claude-code-device:{upstreamId}` and return 64 lowercase hex characters |
| `firstUserMessageTextParts(messages)` | Find first message with `role` equal to `user`. If `content` is textual return `[content]`. For an array take all blocks with `type` equal to `text` and nonempty text and return their `text` in order, skipping empty text. Otherwise return empty array, including when no user message exists |
| `firstUserMessageText(messages, override?)` | Return a supplied override directly (defined, including empty string). Otherwise traverse `firstUserMessageTextParts`. Any LazyText throws `Error` with `Cannot derive Claude Code session_id from spilled LazyText; unspill before calling`. Otherwise join with `\n` |
| `hasNonEmptySystemPrompt(system)` | Undefined `system` yields false. For text check nonemptiness. For arrays return true if any block has nonempty text `text`. Otherwise false |
| `sessionIdForPayload(upstreamId, payload, firstUserSessionText?)` | Obtain `firstUserMessageText(payload.messages, firstUserSessionText)`, compute SHA-256 of UTF-8 bytes of string `claude-code-session:{upstreamId}{firstUser}` and use the first 16 bytes as random UUID v4 bytes (set version and variant bits). Output lowercase UUID |
| `synthesizeMetadataUserId(payload, upstreamId, firstUserSessionText?)` | Return original payload reference for nonempty string `payload.metadata.user_id`. Otherwise generate compact JSON of `{device_id: deviceIdForUpstream(upstreamId), account_uuid: "", session_id: sessionIdForPayload(...)}` as `user_id` and return a shallow copy replacing metadata with a shallow copy (new object if absent) |
| `hoistUserSystemToMessages(payload)` | Capture `payload.system`: Keep text unchanged as captured. For arrays join nonempty text blocks' `text` with two newlines (preserve LazyText via `concatTextValues`). Otherwise use `""` (Go treats null and undefined as empty strings). Return a shallow copy removing `system`. For nonempty captured text prepend `{role: "user", content: [{type: "text", text: lazy}]}` (text is string `[System Instructions]` plus newline plus captured, preserving LazyText) and `{role: "assistant", content: [{type: "text", text: SYNTHETIC_ACK}]}` to messages |
| `injectBillingBlock(payload, firstUserFingerprintText?)` | Compute fingerprint using `CLAUDE_CLI_VERSION`, payload and override. Return a shallow copy setting `system` to `[buildBillingBlock(CLAUDE_CLI_VERSION, fingerprint)]` |
| `injectIdentityBlock(payload)` | Non-array `payload.system` throws `Error` with `inject-identity-block: expected system to be an array (inject-billing-block must run first)`. Otherwise return a shallow copy extending `system` with `IDENTITY_BLOCK` (same object) |
| `inspectCacheBreakpoints(payload)` | Count valid breakpoints and `has1hAfterSystem`, see below |
| `injectDefaultTemplate(payload, modelId = "")` | Non-array `payload.system` throws `Error` with `inject-default-template: expected system to be an array (inject-billing-block must run first)`. Otherwise call `inspectCacheBreakpoints` and select `pickDefaultTemplateBlock(modelId)`. If `has1hAfterSystem` is true use a shallow copy setting `cache_control` to `{type: "ephemeral", ttl: "1h"}`, otherwise use selected block itself. Append block to system. Protect the last index and index of the first `text === IDENTITY_BLOCK.text` block with truthy cache_control, then return `trimCallerCacheBreakpoints({...payload, system}, protectedIndices)` |
| `applyClaudeCodeMimicry(payload, model, upstreamId, fileStore?)` | See below |

`inspectCacheBreakpoints(payload)` counts only non-null object markers as breakpoints (independent of truthiness). Check in order: top-level `cache_control` (afterSystem true), each item in `tools` for `cache_control` (false), each block in array `system` for `cache_control` (false), then blocks of each message with array content. Count the value of any present `cache_control` key (true). When `type` is `tool_result` and `content` is an array count each inner item's `cache_control` (true). With afterSystem true and marker's `ttl === "1h"`, `has1hAfterSystem` is true. Return `{count, has1hAfterSystem}`.

`applyClaudeCodeMimicry` expands only LazyText needed for session ID and fingerprint derivation:

1. Synthesize a session ID when `payload.metadata.user_id` is not a nonempty string. In that case `sessionParts = firstUserMessageTextParts(payload.messages)`, otherwise empty. `hasLazySession` indicates LazyText in sessionParts.
2. Only request a prefix when the billing block is enabled, there is no nonempty system prompt and the first user text needs an external read.
3. When session derivation needs lazy parts, resolve them and any required first text in a shared batch. Join nonempty session parts with `\n` and keep the first text separate. Otherwise read only the required prefix with `readLazyTextPrefix` and `FINGERPRINT_PREFIX_CHARS` (21 UTF-16 units).
4. Return in order:
   - `step1 = backfillRequiredFields(payload, model)`
   - `step2 = synthesizeMetadataUserId(step1, upstreamId, firstUserSessionText)`
   - `step3 = hoistUserSystemToMessages(step2)`
   - `step4`: If `model.options.anthropicMessagesStripBillingAttribution` is true use `{...step3, system: []}`, otherwise `injectBillingBlock(step3, firstUserFingerprintText)`
   - `step5 = injectIdentityBlock(step4)`
   - `injectDefaultTemplate(step5, model.upstreamModelId)`
