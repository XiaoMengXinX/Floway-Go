# upstreams/chatgpt configuration, models, and quotas

This upstream accesses `https://chatgpt.com/backend-api` with a ChatGPT subscription account and provides four operations: `openaiResponses`, `alphaSearch`, `openaiImagesGenerations`, and `openaiImagesEdits`. The specification is organized as follows:

| File | Contents |
|---|---|
| This document | Vector formats, shared, config, models, pricing, quotas, scheduled tasks, registration |
| `upstreams-chatgpt-auth.md` | JWT, OAuth, import, access tokens |
| `upstreams-chatgpt-pipelines.md` | Stages, request construction, Responses Lite, WebSocket |
| `upstreams-chatgpt-control-plane.md` | Management API |

Dependencies:

- `upstreams/core/shared`: `createSnapshotConfigReader`, `resolveEffectiveOptions`, `quotaPercentDisplay`, `resolveUpstreamMetricDisplaySeries`, `upstreamMetricAxisPriority`.
- `upstreams/core/runtime`: `UpstreamModelsUnavailableError`, `recordUpstreamMetrics`, `runScheduledUsageRefresh`.
- `libs/pricing`: `modelPricing`, `tokenPricingEntry`.

JavaScript behavior used here includes `Number(string)`, `Date.parse` (section 17 of `gateway-web-search.md`), `toISOString`, `trim`, `JSON.parse`, and own-property order.

## 1. Client identity

Client identity constants and header construction come from `identity.go`. See “Upstream client identity” in `docs/architecture.md` for the rules.

| Constant | Value |
|---|---|
| `CHATGPT_CLIENT_ID` | `app_EMoamEEZ73f0CkXaXp7hrann` |
| `CHATGPT_OAUTH_USER_AGENT` | `codex-cli/0.91.0` |
| `CHATGPT_CLI_VERSION` | `0.177.3` |
| `CHATGPT_ORIGINATOR` | `codex_cli_rs` |
| `CHATGPT_USER_AGENT` | `codex_cli_rs/0.177.3 (Mac OS 26.5.0; arm64) iTerm.app/3.6.10` |

The authorize URL ends in `originator=codex_cli_rs`. OAuth token request headers are `content-type`, `user-agent: codex-cli/0.91.0`, and `accept` in order. The model list URL includes `client_version=0.177.3`, with headers described in section 8. Reset-credit and usage requests include `user-agent: {CHATGPT_USER_AGENT}`. See sections 7 and 8 of `upstreams-chatgpt-pipelines.md` for Responses, WebSocket, alphaSearch, and image request headers. Image operations forward the client-supplied `originator` unchanged, using `codex_cli_rs` if missing or empty. Vectors use these actual upstream values.

## 2. Vectors

Located in `internal/upstreams/chatgpt/testdata/vectors/`. Time is fixed at `1800000000000` (`2027-01-15T08:00:00.000Z`) and `crypto.randomUUID()` is fixed at `11111111-2222-4333-8444-555555555555`.

In addition to `args`, items involving I/O may include:

| Field | Meaning |
|---|---|
| `exchanges` | Mock responses served in order, using the syntax in section 1 of `upstreams-custom.md` |
| `requests` | Outgoing requests `{url, method, headers, body?}` |
| `log` | Repository calls and logs in order |

`args[0].state` is the stored upstream state (ID fixed at `up_c`). Null indicates a missing record. In `stateAtGet`, `{n: state}` means storage has changed to that state before the nth `getById` returns. `repo.saveFails` indicates a failed write. `deletedAfterRotation` means the record was deleted after the refresh token write.

Elements of `log` are `["getById", id]`, `["saveState", id, new state]` (third element `"unchanged"` when the mutator returns the original reference), `["metric", upstreamId, name, labels, value, timestamp]`, and `["log", level, …console arguments]`.

- `stagePorts.json` contains stage port declarations in the format described in `upstreams-core-stages.md`.
- In `scenario-images-search.json` and `buildChatGPTRequestIdentity.json`, gateway-generated UUIDs v7 appear as `<uuidv7:N>`. Equal numbers within a scenario or line represent the same value.
- `buildChatGPTRequestIdentity.json` covers the six identity fields `installationId`, `sessionId`, `threadId`, `clientRequestId`, `turnId`, and `windowId`. An argument containing `hasher: false` indicates the absence of a caller-scoped responses session hasher.
- `contentSessionId.json`, `buildChatGPTClientMetadata.json`, `buildChatGPTTurnMetadataJson.json`, and `callerTurnMetadata.json` contain vectors for their respective functions.
- `constants.json` lists constants by `name`.
- In `resolveUpstreamMetricDisplays.json`, `displayOf30` is `toDisplayValue(30)`.
- `createChatGPTResponsesOutputRestorer.json` takes an event sequence. Each result is `"same"` (original object returned), a new event, or `$error`.
- For `controlPlaneRoutes.json` see `upstreams-chatgpt-control-plane.md`.
- Scenario files are `scenario-responses.json`, `scenario-auth.json`, `scenario-websocket.json`, and `scenario-images-search.json`. See `upstreams-core-scenarios.md` for the format. Scenarios may also include `logs`, the `[level, …arguments]` written to the console throughout the scenario.

## 3. shared/auth/guards.ts

Throw `TypeError`, where W is the caller-supplied location label.

| Function | Behavior |
|---|---|
| `isObject(value)` | Non-null, non-array object |
| `requireObject(value, W)` | Non-object: `W must be a JSON object` |
| `assertAllowedObjectKeys(value, W, allowed)` | Non-object: `W must be a plain object`. First disallowed key: `W has unexpected key '{key}'`. Return the original object |
| `requireString(value, W)` | Nonstring or empty: `W must be a non-empty string`. Whitespace is valid |
| `assertStringOrNull(value, W)` | Null or nonempty string, otherwise `W must be a non-empty string or null`. Undefined is invalid |
| `optionalString(value, W)` | Undefined, null, and empty strings become null. Nonstring: `W must be a string when present` |
| `isUnsafeObjectKey(key)` | `__proto__`, `constructor`, `prototype` |

## 4. shared/state.ts

Persist in the upstream's `state` as `{accounts: [ChatGPTAccountCredential]}` with exactly one account.

| Field in `ChatGPTAccountCredential` | Type | Description |
|---|---|---|
| `chatgptAccountId` | Nonempty string or null | Join key for config |
| `refresh_token` | Nonempty string or null | Null indicates an access-only credential |
| `state` | `active`, `session_terminated`, `refresh_failed` | |
| `state_message?` | string | |
| `state_updated_at` | Nonempty string | ISO 8601 |
| `openaiDeviceId` | Nonempty string | Required UUID generated at import |
| `accessToken` | Entry or null | |
| `quotaSnapshot` | `{active limit: {fetchedAt, data}}` or null | |

`ChatGPTAccessTokenEntry` contains `token`, `expiresAt` (Unix milliseconds, null if unknown), `refreshedAt`, `planType?`, and `planObservedAt?` (last observed plan and observation time).

`assertChatGPTUpstreamState(value)` throws `TypeError`. The root is `ChatGPTUpstreamState` and the account path is `ChatGPTUpstreamState.accounts[0]`. At each level, check for a plain object, reject unknown keys, then validate fields in the following order:

| Level | Checks and messages |
|---|---|
| Root | `accounts` must be an array: `.accounts must be an array`. Length must be 1: `.accounts must hold exactly one account (got {n})` |
| Account | Validate `chatgptAccountId` and `refresh_token` with `assertStringOrNull`. Check `.state must be one of 'active' \| 'session_terminated' \| 'refresh_failed', got {String(state)}`, `.state_message must be a string when present`, `.state_updated_at must be a non-empty ISO string`, and `.openaiDeviceId must be a non-empty string`. Skip `accessToken` and `quotaSnapshot` if undefined or null |
| `accessToken` | `.token must be a non-empty string`, `.expiresAt must be a finite number or null`, `.refreshedAt must be a non-empty string`, `.planType must be a non-empty string when present`, `.planObservedAt must be a non-empty string when present`. Presence of `planObservedAt` without `planType` yields `.planObservedAt requires planType` |
| `quotaSnapshot` | `must be a plain object`. Empty key or `isUnsafeObjectKey` yields `{path} has invalid active limit key '{key}'` |
| Each bucket (append `.{key}` to path) | `.fetchedAt must be a finite number`, `.data must be a plain object`. Leave the contents of `data` unchecked |

`\|` in messages is a Markdown escape. The corresponding allowed keys are `STATE_ALLOWED_KEYS`, `CREDENTIAL_ALLOWED_KEYS`, `ACCESS_TOKEN_ALLOWED_KEYS`, and `QUOTA_SNAPSHOT_ALLOWED_KEYS`, derived from `ALLOWED_STATE_KEYS_MAP`, `ALLOWED_CREDENTIAL_KEYS_MAP`, `ALLOWED_ACCESS_TOKEN_KEYS_MAP`, and `ALLOWED_QUOTA_SNAPSHOT_KEYS_MAP`. The internal validators at each level are `assertChatGPTAccountCredential`, `assertChatGPTAccessTokenEntry`, `assertChatGPTQuotaSnapshotEntryMap`, and `assertChatGPTQuotaSnapshotEntry`.

| Function | Behavior |
|---|---|
| `readChatGPTUpstreamState(raw)` | After validation, return a new state and new account objects, filling missing `accessToken` and `quotaSnapshot` with null. Reuse nested object references and leave raw unchanged |
| `findChatGPTAccountIndex(state, accountId)` | Strict equality, returning -1 for no match. Null differs from the string `"null"` |
| `replaceChatGPTAccount(state, index, patch)` | Return a new state. Leave accounts unchanged for an out-of-range index |

Write functions return the original state reference when no write is needed, allowing the repository to skip the write.

## 5. shared/upstream-metrics.ts

`chatgptMetrics(snapshot, metricLimit?)` processes primary then secondary. If both used percent and window minutes exist and the latter is positive, emit `quota.window.used_percent` with label `{limit: metricLimit ?? active_limit ?? "codex", window_seconds: minutes * 60}`. If `credits_balance` exists, also emit an unlabeled `credits.balance`.

`resolveUpstreamMetricDisplay({name, labels}, options)`:

| Condition | Display |
|---|---|
| `credits.balance` without labels | Name `credits_balance`, labelKey `monitoring.upstreams.series.credits`, unit `credits`, `purchasedBalance`, window null, emptyValue 0, form `line`, value unchanged |
| `quota.window.used_percent` with string `limit` and positive number `window_seconds` (other labels allowed) | `quotaPercentDisplay(options, "used", …)`, `subscriptionQuota`, window `window_seconds`, emptyValue null, form `area` |
| Other | null |

For the second case, when limit is `codex`, name is empty and labelKey is `monitoring.upstreams.series.usage` or `….remaining`. Otherwise name is limit, labelKey is `….namedUsage` or `….namedRemaining`, and `labelValues: {name: limit}` is present. Choose the first alternative when `quotaDisplay` is `used`.

`resolveUpstreamMetricDisplays(samples, options)` combines core's `resolveUpstreamMetricDisplaySeries` with the functions above.

## 6. runtime/config.ts

Config is `{accounts: [ChatGPTAccountIdentity]}` with exactly one entry. All four identity keys (`IDENTITY_KEYS`), namely `email`, `chatgptAccountId`, `chatgptUserId`, and `planType`, must be present with nonempty string or null values. `CONFIG_KEYS_SET` and `IDENTITY_KEYS_SET` are the allowed key sets.

| Function | Behavior (throws `TypeError`) |
|---|---|
| `assertChatGPTUpstreamConfig(value)` | Root `ChatGPTUpstreamConfig`. Follow the state rules for unknown keys, `.accounts must be an array`, and `.accounts must hold exactly one account (got {n})`, then validate fields in key order |
| `readChatGPTUpstreamSnapshotConfig(snapshot)` | Call `createSnapshotConfigReader("chatgpt", …)` and return the original config object |
| `assertChatGPTUpstreamRecord(record)` | Kind mismatch: `Expected upstream kind 'chatgpt', got '{kind}'`. Then validate config |

`patchChatGPTIdentityMetadata(current, patch)` corrects display metadata using location label `ChatGPT config metadata patch`:

1. Only the `accounts` key is allowed in the patch. If undefined, return current itself.
2. Anything other than an array of length 1 yields `ChatGPT config metadata patch accounts must hold exactly one account`.
3. The account patch (`… patch account`) allows only identity keys.
4. If defined, `chatgptAccountId` must be a nonempty string or null and equal the current value, otherwise `ChatGPT account ID can only be changed by re-importing credentials`.
5. Validate and replace `email`, `chatgptUserId`, and `planType` when defined. Return a new config.

## 7. constants.ts and defaults.ts

| Constant | Value |
|---|---|
| `CHATGPT_CLIENT_ID` | `app_EMoamEEZ73f0CkXaXp7hrann` |
| `CHATGPT_AUTHORIZE_URL` | `https://auth.openai.com/oauth/authorize` |
| `CHATGPT_OAUTH_TOKEN_URL` | `https://auth.openai.com/oauth/token` |
| `CHATGPT_REDIRECT_URI` | `http://localhost:1455/auth/callback` |
| `CHATGPT_OAUTH_SCOPE` | `openid profile email offline_access` |
| `CHATGPT_OAUTH_USER_AGENT` | `codex-cli/0.91.0` |
| `CHATGPT_BACKEND_BASE` | `https://chatgpt.com/backend-api` |
| `CHATGPT_OPENAI_RESPONSES_PATH` | `/codex/responses` |
| `CHATGPT_OPENAI_RESPONSES_COMPACT_PATH` | `/codex/responses/compact` |
| `CHATGPT_ALPHA_SEARCH_PATH` | `/codex/alpha/search` |
| `CHATGPT_MODELS_PATH` | `/codex/models` |
| `CHATGPT_RATE_LIMIT_RESET_CREDITS_PATH` | `/wham/rate-limit-reset-credits` |
| `CHATGPT_RATE_LIMIT_RESET_CREDITS_CONSUME_PATH` | `/wham/rate-limit-reset-credits/consume` |
| `CHATGPT_USAGE_PATH` (usage-probe.ts) | `/wham/usage` |
| `CHATGPT_IMAGE_MODEL_ID` | `gpt-image-2` |
| `CHATGPT_OPENAI_IMAGES_GENERATIONS_PATH` | `/codex/images/generations` |
| `CHATGPT_OPENAI_IMAGES_EDITS_PATH` | `/codex/images/edits` |
| `CHATGPT_CLI_VERSION` | `0.177.3` |
| `CHATGPT_ORIGINATOR` | `codex_cli_rs` |
| `CHATGPT_USER_AGENT` | `codex_cli_rs/0.177.3 (Mac OS 26.5.0; arm64) iTerm.app/3.6.10` |
| `CHATGPT_RESPONSES_LITE_HEADER` | `x-openai-internal-codex-responses-lite` |
| `CHATGPT_RESPONSES_LITE_CLIENT_METADATA_KEY` | `ws_request_header_x_openai_internal_codex_responses_lite` |
| `CHATGPT_OPENAI_RESPONSES_WEBSOCKET_BETA` | `responses_websockets=2026-02-06` |
| `CHATGPT_WEBSOCKET_MAX_MESSAGE_BYTES_HEADER` | `x-codex-websocket-max-message-bytes` |

For `CHATGPT_DEFAULT_OPTIONS` see the vector of the same name. `openaiResponsesStore` is `force-false` because the backend rejects requests without `store: false`.

## 8. models.ts

`fetchChatGPTCatalog({accessToken, accountId, signal?, fetcher})` uses `GET {base}/codex/models?client_version=0.177.3` with headers in order: `authorization: Bearer {token}`, `chatgpt-account-id` (omit when accountId is null), `originator: codex_cli_rs`, `user-agent: {CHATGPT_USER_AGENT}`, `version: 0.177.3`, `accept: application/json`.

| Response | Result |
|---|---|
| Non-2xx | `UpstreamModelsUnavailableError({status, headers, body})` |
| Invalid JSON | Propagate `SyntaxError` unchanged |
| `models` is not an array | `Error`: `ChatGPT /models response missing models array`. For a body of `null`, the error is `TypeError`: `Cannot read properties of null (reading 'models')` |
| Otherwise | Apply `assertRawModel` to each item |

`assertRawModel(value)` fails the entire list on any invalid item by throwing `TypeError`. The prefix is `ChatGPT model entry` and `S` denotes the slug:

| Order | Field → Output | Rules and messages |
|---|---|---|
| 1 | Item itself | `isPlainRecord`: `… is not an object` |
| 2 | `slug` → `id` | String: `… missing slug`. Empty allowed |
| 3 | `display_name` | string: `… S missing display_name` |
| 4 | `context_window` | `assertContextWindow`: `… S context_window must be a positive safe integer` |
| 5 | `max_context_window` | Omit undefined and null, otherwise as above |
| 6 | `input_modalities` | Omit undefined. `… S input_modalities not an array`. Elements: `… S input_modalities entry must be a non-empty string`. Deduplicate |
| 7 | `supported_reasoning_levels` → `reasoning_efforts` | `… S supported_reasoning_levels not an array`. Elements must be objects containing a nonempty string `effort`: `… S reasoning level entry malformed`. Deduplicate |
| 8 | `supports_image_detail_original` → `image_detail_original` | `… S supports_image_detail_original not a boolean` |
| 9 | `default_reasoning_level` → `default_reasoning_effort` | Nonempty string: `… S default_reasoning_level malformed` |
| 10 | `use_responses_lite` | `… S use_responses_lite not a boolean` |

Null is invalid except in row 5. Ignore other fields (including `visibility`) and list hidden models too.

`chatgptRawToUpstreamModel(raw, options)`:

- Recheck both context windows. If `context_window` exceeds `max_context_window`, throw `RangeError` with message `ChatGPT model {id} context_window exceeds max_context_window`.
- `limits.max_context_window_tokens` is `max_context_window ?? context_window`.
- Fixed values are `owned_by: "openai"`, `kind: "generation"`, `endpoints: {openaiResponses: {}}`, and scope `{bindToUpstream: true, key: "openai"}`.
- For `generation.modalities`, if `input_modalities` exists, use `{input: filtered to text, image, audio, output: ["text"]}`. Input may be empty. Always include `image_detail_original`, defaulting to false.
- For reasoning, if efforts is nonempty and excludes `default_reasoning_effort`, throw `Error` with message `ChatGPT model {id}: default_reasoning_level not in supported_reasoning_levels`. Remove `ultra`, `persistent`, and `none`. Include `reasoning.effort` only if entries remain. Default to the declared value if still listed, otherwise `medium`, then the first entry. If the original list includes `none`, set `can_disable: true`.
- Set `upstreamData.useResponsesLite` to `use_responses_lite ?? false`. If the original list contains `ultra` or `persistent`, or contains `none` and filters down to an empty list, also include `supportsDisabledReasoning`, whose value indicates whether the original list contains `persistent`.
- `pricing` comes from `pricingForChatGPTPublicModelId(id)`.

| Function | Behavior |
|---|---|
| `chatgptModelUsesResponsesLite(model)` | Return false if `upstreamData` or its `useResponsesLite` is undefined. Type errors throw `TypeError` with messages `ChatGPT model {id} upstreamData is not an object` or `ChatGPT model {id} upstreamData.useResponsesLite is not a boolean` |
| `chatgptPlanSupportsImages(planType)` | Trim and lowercase, then test for inequality with `free`. Unknown plans yield true |
| `chatgptImageUpstreamModel(options)` | `gpt-image-2`, display name `GPT-Image-2`, both image endpoints, text and image input, image output, `limits: {}`, omit `upstreamData` |

`getChatGPTModels(record, {fetcher, repo})`:

1. Validate the record and state.
2. Obtain a token through `ensureChatGPTAccessToken` and write back any refreshed refresh token (`onMissing: "throw"`). On `ChatGPTOAuthSessionTerminatedError`, write `refresh_failed` before rethrowing the original error.
3. Read and convert the catalog. A catalog 401 leaves account state unchanged and triggers no retry.
4. Registration and both Responses variants default to `openaiResponsesImageGeneration: "shim"` and `openaiResponsesStore: "force-false"`. Route hosted `image_generation` through the image pipeline, which uses the standalone Codex image endpoints for `gpt-image-2`. Web search defaults to `native` on standard models and `shim` on Lite models. Explicit `native` or `shim` overrides for web search and image generation apply independently to both variants.
5. If `access.planType ?? identity.planType` supports images, append the image model with non-Lite options.

## 9. pricing.ts

`pricingForChatGPTPublicModelId(modelId)` looks up entries by strict equality in the internal table `CHATGPT_MODEL_PRICING` and returns null for no match. See `pricingForChatGPTPublicModelId.json` for all entries and values. `GPT_5_4_PRICING` applies to both `gpt-5.4` and `codex-auto-review`. `GPT_IMAGE_2_PRICING` applies only to the image model and is absent from the table.

## 10. quota.ts

`ChatGPTQuotaSnapshot` requires `observed_at`. Optional fields are `active_limit`, `plan_type`, `primary_used_percent`, `primary_window_minutes`, `primary_reset_after_at`, the three corresponding fields prefixed with `secondary_`, `credits_has_credits`, `credits_balance`, and `ratelimited_until`.

`parseChatGPTQuotaHeaders(headers, {now, isRateLimited})` reads headers prefixed with `x-codex-`, omitting fields with missing, blank, or invalid values:

| Header | Field | Parsing |
|---|---|---|
| `active-limit`, `plan-type` | `active_limit`, `plan_type` | Nonempty after trimming |
| `{primary\|secondary}-used-percent`, `-window-minutes`, `credits-balance` | Corresponding fields | Nonempty after trimming with a finite `Number` |
| `credits-has-credits` | `credits_has_credits` | Case-insensitive `true` or `false` without trimming |
| `{primary\|secondary}-reset-at` | `{…}_reset_after_at` | Preferred. Interpret a finite `Number` as Unix seconds, otherwise use `Date.parse`. Convert positive results to ISO |
| `{primary\|secondary}-reset-after-seconds` | As above | Use if the preceding value is invalid. For positive values, add that many seconds to `now` |

Times outside the Date range throw `RangeError` with message `Invalid time value`. When `isRateLimited` holds, if `chatgptQuotaRestrictionUntil` yields a value, write `ratelimited_until`.

`chatgptQuotaRestrictionUntil(snapshot)` returns the latest reset among windows with used percent at least 100 and a parseable reset, or undefined if none qualify.

`parseChatGPTQuotaEvent(event, now)` parses WebSocket `codex.rate_limits` frames and returns null for a mismatched `type` or no readings:

- For `active_limit`, use `metered_limit_name`, defaulting to `limit_name` if blank. Trim, lowercase, and replace `-` with `_`.
- `plan_type` must be nonempty after trimming.
- For `rate_limits.primary` and `.secondary`, skip the entire window unless `used_percent` is a finite number. `window_minutes` must be a finite number. Process `reset_at` with `resetAtFromUnixSeconds`, converting positive seconds to ISO.
- `credits.has_credits` must be boolean. `credits.balance` must be a finite number or a convertible nonblank string.

| Function | Behavior |
|---|---|
| `hasChatGPTQuotaReading(snapshot)` | Contains a key other than `observed_at` |
| `chatgptQuotaActiveLimitKey(snapshot)` | Trim `active_limit`. If empty or `isUnsafeObjectKey`, use `CHATGPT_QUOTA_UNKNOWN_ACTIVE_LIMIT` (`unknown`) |
| `getChatGPTQuota(repo, upstreamId, accountId)` | Null if the upstream, account, or readings are missing. Otherwise each bucket is `projectChatGPTQuota(data)`. Readings never expire |
| `projectChatGPTQuota(snapshot)` | Return unchanged if `ratelimited_until` is absent. Otherwise remove it and recompute from the windows |
| `putChatGPTQuota(repo, upstreamId, accountId, snapshot, metricLimit?)` | Replace the corresponding bucket with `{fetchedAt: Date.parse(observed_at), data}`, preserving other buckets, then write metrics using the optional series-label override. A missing account throws `Error` with message `putChatGPTQuota: ChatGPT account {id} not found in upstream {upstreamId}` |
| `clearChatGPTQuota(…)` | Set `quotaSnapshot` to null, skipping the write if already null. For a missing account the message starts with `clearChatGPTQuota:` |

Quota readings serve only for display. The data plane never rejects requests based on quota. HTTP `x-codex-*` readings always record window metrics under `codex` even when the active-limit snapshot names a different bucket. Named WebSocket and scheduled usage snapshots retain their own labels; an unnamed WebSocket snapshot defaults to `codex` for metrics while retaining the `unknown` storage key.

## 11. rate-limit-resets.ts

`fetchChatGPTRateLimitResetCredits({accessToken, accountId, fetcher, signal?})` uses `GET …/wham/rate-limit-reset-credits`. `consumeChatGPTRateLimitResetCredit({…, creditId, idempotencyKey})` uses `POST …/consume` with body `{"redeem_request_id": idempotencyKey, "credit_id": creditId}`. `headersFor` generates headers `authorization`, `chatgpt-account-id` (when non-null), `user-agent: {CHATGPT_USER_AGENT}`, and `accept: application/json`, adding `content-type: application/json` for POST.

`jsonFrom(response, operation)` throws `ChatGPTRateLimitResetRequestError(operation, status, responseBody)` with message `ChatGPT reset-credit {list|consume} failed: {status} {first 200 code units of body}` on non-2xx responses. Invalid JSON throws `Error` with message `ChatGPT reset-credit {operation} returned malformed JSON` and the original error as cause.

`parseChatGPTRateLimitResetCredits(value)` throws `TypeError`, where W is `ChatGPT reset-credit response`:

- `W must be an object`, `W.available_count must be a non-negative integer`, `W.credits must be an array`, `W.credits[{i}] must be an object`.
- For each item in order, validate `id`, `reset_type`, and `status` with `requiredString` (nonempty after trimming, `….{key} must be a non-empty string`). `granted_at` must also be parseable (`must be a valid date-time string`). Validate `expires_at`, `title`, and `description` with `nullableString` (null if missing, `must be a string or null`). Non-null `expires_at` must be parseable (`must be a valid date-time string or null`). `instantString` checks timestamps.
- Preserve unknown `reset_type` and `status` values unchanged and discard unknown fields.

`parseChatGPTRateLimitResetOutcome(value)` returns `{code}`. Validation messages are `ChatGPT reset-credit consume response must be an object` and `ChatGPT reset-credit consume response.code must be a non-empty string`. The file-local `isRecord` matches `isObject`.

## 12. state.ts

`updateChatGPTAccountState(repo, upstreamId, accountId, stamp, patch, {onMissing}?)` modifies the account through `saveState` and writes `state_updated_at = stamp`. Skip the write by default if the account is missing. When `onMissing` is `throw`, throw `TypeError` with message `ChatGPT upstream {upstreamId} state has no credential for account {accountId}`. Read the time before calling `saveState` so replaying the mutator produces the same result.

| Function | Changes |
|---|---|
| `persistChatGPTRefreshTokenRotation(…, newRefreshToken, options?)` | `refresh_token` |
| `persistChatGPTTerminalState(…, state, message, options?)` | `state`, `state_message`, set `accessToken` to null |
| `persistChatGPTRefreshFailure(…, message)` | As above with state `refresh_failed`. Skip the write for a missing account |

## 13. usage-probe.ts

`runChatGPTScheduledTask(record, options)` returns immediately unless the account is `active`. `lastObservedAt` is the minimum `fetchedAt` across buckets or null if none exists. Run through `runScheduledUsageRefresh`:

1. Obtain an access token. Handle failures as in step 2 of `getChatGPTModels`, tolerating a missing account when writing back the refresh token.
2. `GET {base}/wham/usage` with headers in order: `authorization`, `chatgpt-account-id` (when non-null), `user-agent: {CHATGPT_USER_AGENT}`, `accept: application/json`.
3. For non-2xx, throw `Error` with message `ChatGPT usage returned {status}: {first 256 code units of body}` and leave account state unchanged.
4. After `parseChatGPTUsage`, apply `putChatGPTQuota` to each item.

`parseChatGPTUsage(value, now)` returns a snapshot list. The first item is `active_limit: "codex"` using `rate_limit` and `credits`. Each subsequent item comes from `additional_rate_limits` with `active_limit` set to `metered_feature` and no credits. `plan_type` writes each item.

| Input | Rule (`TypeError`) |
|---|---|
| Object location (`responseObject`) | `ChatGPT usage response must contain an object` |
| Number location (`finiteNumber`) | `ChatGPT usage response must contain a finite number` |
| `plan_type` | `ChatGPT usage plan_type must be a string`. Null is invalid |
| `{primary,secondary}_window` | Skip if missing or null. Require `used_percent`, `limit_window_seconds` (divide by 60), and `reset_at` (seconds, convert to ISO) |
| `credits.has_credits` | `ChatGPT usage has_credits must be a boolean` |
| `credits.balance` | Skip if missing or null. Pass nonblank strings through `Number`. Other values must be finite numbers |
| `additional_rate_limits` | `ChatGPT additional_rate_limits must be an array`, `ChatGPT metered_feature must be a non-empty string` |

## 14. registration.ts

`chatgptUpstreamRegistration` has kind `chatgpt` and `catalogMode` set to `remote`, with `defaultOptions`, `pipelines` (`chatgptPipelines`), `getModels`, and `runScheduledTask` as above. No manual models.
