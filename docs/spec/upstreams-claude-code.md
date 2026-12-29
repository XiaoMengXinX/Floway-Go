# upstreams/claude-code configuration, models, and quotas

This upstream accesses `https://api.anthropic.com` with a Claude subscription account and provides only the `anthropicMessages` operation. The specification is organized as follows:

| File | Contents |
|---|---|
| This document | Vector formats, constants, logs, shared, config, models, pricing, usage probe, scheduled tasks, registration |
| [upstreams-claude-code-auth.md](upstreams-claude-code-auth.md) | OAuth, setup tokens, account identity, import, access tokens |
| [upstreams-claude-code-pipelines.md](upstreams-claude-code-pipelines.md) | Pipeline stages, stream decoding |
| [upstreams-claude-code-control-plane.md](upstreams-claude-code-control-plane.md) | Management API |

Dependencies:

- `upstreams/core/shared`: `resolveEffectiveOptions`, `quotaPercentDisplay`, `resolveUpstreamMetricDisplaySeries`, `upstreamMetricAxisPriority`.
- `upstreams/core/runtime`: `UpstreamModelsUnavailableError`, `recordUpstreamMetrics`, `runScheduledUsageRefresh`, `UpstreamRuntimeRepo`.
- `libs/pricing`: `modelPricing`, `tokenPricingEntry`, `tokenBasePricing`, `multiplyDecimalStrings`, `decimalStringToNumber`.

JavaScript behavior used here includes `Number(string)`, `Date.parse` (section 17 of `gateway-web-search.md`), `toISOString`, `toLowerCase`, `String(value)`, `JSON.parse` error text, own-property order, `Headers` merging and sorting, and UTF-16 slicing.

Each `src/index.ts` only re-exports symbols.

## 1. Client identity

The OAuth client ID is `9d1c250a-e61b-44d9-88ed-5944d1962f5e`. For OAuth and usage requests, `user-agent` is `axios/1.13.6`. These values come from `identity.go`. See “Upstream client identity” in `docs/architecture.md` for the rules.

## 2. Vectors

Located in `internal/upstreams/claude-code/testdata/vectors/` alongside shared and control plane vectors. Time is fixed at `1800000000000` (`2027-01-15T08:00:00.000Z`).

In addition to `args`, items involving I/O may include:

| Field | Meaning |
|---|---|
| `exchanges` | Mock responses served in order as `{status = 200, headers, body}` or `{error: message}` (fetcher fails with `Error`). Apply `JSON.stringify` to object bodies first |
| `requests` | Outgoing requests `{url, method, headers, body?}` |
| `log` | Repository calls and logs in order |

Elements of `log` are `["getById", id]`, `["saveState", id, new state]` (third element `"unchanged"` when the mutator returns the original reference), `["metric", upstreamId, name, labels, value, timestamp]`, and `["log", level, text]`.

The stored record ID is `up_c`. `args[0].state` is its initial state, with null indicating a missing record. In `stateAtGet`, `{n: state}` means storage has changed to that state before the nth `getById` returns. An exchange's `stateDuring` means storage changes to that state after the request is sent and before the response arrives.

- `constants.json` lists constants by `name`.
- `stagePorts.json` contains stage port declarations in the format described in `upstreams-core-stages.md`.
- In `resolveUpstreamMetricDisplays.json`, `displayOf30` is `toDisplayValue(30)`.
- The second argument of `replaceSoleAccount.json` contains fields to merge into the account.
- In `acquireClaudeCodeAccessTokenLease.json`, `args[0].calls` lists concurrent calls with options `detach` (supplies detach), `force`, and `abort`. After all calls start, abort calls marked `abort` with reason `Error("client gone")` before the upstream starts responding. `result` lists each call's outcome. `requestCount` and `saveCount` count token requests and writes respectively. Ignore log ordering across calls.
- For `controlPlaneRoutes.json` see `upstreams-claude-code-control-plane.md`.
- For the format of `scenario-anthropicMessages.json`, see `upstreams-core-scenarios.md`. `pipeline` names the operation. HTTP exchanges also support `stateDuring` as above, replacing the upstream's state. Scenarios may also include `logs`, the `[level, …arguments]` written to the console throughout the scenario.

## 3. constants.ts

| Constant | Value |
|---|---|
| `CLAUDE_CODE_AUTHORIZE_URL` | `https://claude.ai/oauth/authorize` |
| `CLAUDE_CODE_OAUTH_TOKEN_URL` | `https://platform.claude.com/v1/oauth/token` |
| `CLAUDE_CODE_REDIRECT_URI` | `https://platform.claude.com/oauth/code/callback` |
| `CLAUDE_CODE_OAUTH_SCOPE` | `org:create_api_key user:profile user:inference` |
| `CLAUDE_CODE_OAUTH_SETUP_TOKEN_SCOPE` | `user:inference` |
| `CLAUDE_CODE_SETUP_TOKEN_EXPIRES_IN_SECONDS` | 31536000 (365 days) |
| `CLAUDE_CODE_PROFILE_URL` | `https://api.anthropic.com/api/oauth/profile` |
| `CLAUDE_CODE_USAGE_PROBE_URL` | `https://api.anthropic.com/api/oauth/usage` |

## 4. log.ts

`logInfo(event, fields = {})` and `logWarn(event, fields = {})` call `console.info` (stdout) and `console.warn` (stderr) respectively with a single string argument.

`formatLogLine(event, fields)` produces `{event} {k}={v} {k}={v}…`, joined with single spaces in key order. With no fields, emit only the event. Rules for `formatValue(value)`:

| Value | Text |
|---|---|
| null, undefined | `null` |
| number, boolean | `String(value)` |
| Empty string or match for `NEEDS_QUOTING` (`/[\s"=]/`) | `JSON.stringify(value)` |
| Other string | Original text |

`\s` is the JavaScript whitespace set, including U+00A0 and U+FEFF. Strings containing only backslashes remain unquoted.

## 5. shared/state.ts

Persist in the upstream's `state`. `ClaudeCodeUpstreamState` is `{accounts: [ClaudeCodeAccountCredential]}` with exactly one account.

| Field | Type | Description |
|---|---|---|
| `accountUuid` | Nonempty string | Matches the account in config |
| `tokenKind` | `oauth`, `setup-token` | |
| `refreshToken` | Nonempty string for `oauth`, null for `setup-token` | Rotates on every refresh |
| `state` | `active`, `session_terminated`, `refresh_failed` | |
| `stateMessage` | string | Must be absent for `active` and a nonempty string for all other states |
| `stateUpdatedAt` | Nonempty string | ISO 8601. Update only on state changes, excluding token rotations |
| `accessToken` | `{token: nonempty string, expiresAt: finite number (Unix milliseconds), refreshedAt: nonempty string}` or null | |
| `quotaSnapshot` | `{fetchedAt: finite number, modelId?: nonempty string, data: ClaudeCodeQuotaSnapshot}` or null | From response headers |
| `usageProbeSnapshot` | `{fetchedAt: finite number, data: object}` or null | Usage probe body stored unchanged |

`setup-token` is valid for about a year and has no refresh token. The access token itself is the credential. Once it expires, reimport is required.

All three nullable fields must be present. Missing fields fail validation as undefined.

`assertClaudeCodeUpstreamState(value)` throws `TypeError` on the first error. R denotes `ClaudeCodeUpstreamState`. Non-objects include null and arrays:

| Order | Condition | Message |
|---|---|---|
| 1 | Non-object | `R must be a plain object` |
| 2 | Unknown key (`STATE_KEYS`) | `R has unexpected key '{key}'` |
| 3 | `accounts` is not an array | `R.accounts must be an array` |
| 4 | Length differs from 1 | `R.accounts must hold exactly one account (got {n})` |

Then apply `assertClaudeCodeAccountCredential` to the sole account with W denoting `R.accounts[0]`:

| Order | Check | Message |
|---|---|---|
| 1 | Object | `W must be a plain object` |
| 2 | No unknown keys (`CREDENTIAL_KEYS`) | `W has unexpected key '{key}'` |
| 3 | `accountUuid` | `W.accountUuid must be a non-empty string` |
| 4 | `tokenKind` | `W.tokenKind must be one of 'oauth' \| 'setup-token', got {String(value)}` |
| 5 | `refreshToken`, setup-token | `W.refreshToken must be null for setup-token` |
| 5 | `refreshToken`, oauth | `W.refreshToken must be a non-empty string for oauth` |
| 6 | `state` | `W.state must be one of 'active' \| 'session_terminated' \| 'refresh_failed', got {String(value)}` |
| 7 | `stateMessage`, active | `W.stateMessage must be absent on active state`. Undefined counts as absent, null as present |
| 7 | `stateMessage`, other | `W.stateMessage must be a non-empty string on terminal state` |
| 8 | `stateUpdatedAt` | `W.stateUpdatedAt must be a non-empty ISO string`. Skip date format validation |
| 9 | Non-null `accessToken` | `assertClaudeCodeAccessTokenEntry` |
| 10 | Non-null `quotaSnapshot` | `assertClaudeCodeQuotaSnapshotEntry` |
| 11 | Non-null `usageProbeSnapshot` | `assertClaudeCodeUsageProbeSnapshotEntry` |

`\|` is a Markdown escape for the actual text `|`.

All three entry validators first check for an object and unknown keys (same text as above with W replaced by `W.{field}`), then proceed in order:

| Entry | Key constant | Checks and messages |
|---|---|---|
| access token | `ACCESS_TOKEN_KEYS` | `.token must be a non-empty string`, `.expiresAt must be a finite number`, `.refreshedAt must be a non-empty string` |
| quota | `QUOTA_SNAPSHOT_KEYS` | `.fetchedAt must be a finite number`. If `modelId` is present, `.modelId must be a non-empty string`. Then `assertClaudeCodeQuotaSnapshot(data, "….data")` |
| usage probe | `USAGE_PROBE_SNAPSHOT_KEYS` | `.fetchedAt must be a finite number`, `.data must be a plain object` |

`assertOnlyKeys(obj, allowed, where)` checks unknown keys and reports the first in JavaScript key order.

| Function | Behavior |
|---|---|
| `readClaudeCodeUpstreamState(raw)` | Validate and return the same reference without normalization |
| `replaceSoleAccount(state, patch)` | Return a new state preserving other fields and setting `accounts` to `[patch(state.accounts[0])]`. Leave the original object unchanged |

When updating an account, keep existing keys in place and append new keys (such as `stateMessage`) at the end.

## 6. shared/quota.ts

### parseClaudeCodeQuotaHeaders(headers)

Read headers prefixed with `HEADER_PREFIX` (`anthropic-ratelimit-`). The table omits `anthropic-ratelimit-unified-`:

| Field in output order | Header | Conversion |
|---|---|---|
| `status` | `status` | string |
| `reset` | `reset` | Time |
| `fallbackAvailable` | `fallback` | Null if missing, true for exactly `available`, otherwise false. Case-sensitive |
| `fallbackPercentage` | `fallback-percentage` | number |
| `representativeClaim` | `representative-claim` | string |
| `overage` | `overage-status`, `overage-reset`, `overage-utilization`, `overage-disabled-reason` | `buildOverage`: `{status, reset, utilization, disabledReason}` |
| `fiveHour` | `5h-status`, `5h-reset`, `5h-utilization` | `buildFiveHourWindow`: `{status, reset, utilization}` |
| `sevenDay` | `7d-status`, `7d-reset`, `7d-utilization`, `7d-surpassed-threshold` | `buildSevenDayWindow`: `{status, reset, utilization, surpassedThreshold}` |
| `raw` | All prefixed headers, including those without `unified` | `collectRaw` maps lowercase names to values, sorted by name |

A window is null if all its headers are absent. If any header is present, return an object with null for missing fields.

| Conversion | Behavior (null if missing) |
|---|---|
| `parseUnixSecondsToIso` | `Number(raw)`. Return null for nonfinite values, otherwise `new Date(n * 1000).toISOString()`. Empty values yield `1970-01-01T00:00:00.000Z`. Values outside the Date range throw `RangeError` with message `Invalid time value` |
| `parseNumber` | `Number(raw)`. Return null for nonfinite values. Empty values yield 0 |
| `parseBoolean` | Case-insensitive `true` or `false`, otherwise null |

Merge duplicate headers first according to `Headers` rules using `, `.

### claudeCodeRateLimitedUntil(snapshot, now, modelId?)

Return the end time of the cached rejection. Null means the request may proceed.

1. Return null if the snapshot is null or undefined or `data.status` differs from `rejected`.
2. Collect candidate resets from windows in `fiveHour` and `sevenDay` with status `rejected` using their `reset`. If `representativeClaim` is `five_hour` or `seven_day`, or if `modelId` is supplied and equals `snapshot.modelId`, also include top-level `reset`.
3. Return the original text of the latest candidate strictly after now, breaking ties in favor of the earlier entry. Ignore null and unparseable times.

`five_hour` and `seven_day` are account-wide quotas. Other claims (such as `seven_day_overage_included`) restrict only the model for which they were observed. Exclude `overage` from the decision because extra usage and subscription quotas are independent.

### assertClaudeCodeQuotaSnapshot(value, W)

Throw `TypeError`, checking in order. Missing fields fail because they differ from null. Ignore unknown keys.

| Field | Message |
|---|---|
| Value itself | `W must be a plain object` |
| `status`, `reset` | `W.{field} must be a string or null` |
| `fallbackAvailable` | `W.fallbackAvailable must be boolean or null` |
| `fallbackPercentage` | `W.fallbackPercentage must be number or null`. Must be finite |
| `representativeClaim` | `W.representativeClaim must be a string or null` |
| Non-null `overage` | `assertWindow`, then check `W.overage.disabledReason must be a string or null` |
| Non-null `fiveHour` | `assertWindow` |
| Non-null `sevenDay` | `assertWindow`, then check `W.sevenDay.surpassedThreshold must be boolean or null` |
| `raw` | `W.raw must be a plain object`. Skip value checks |

`assertWindow(value, W)` checks `W must be a plain object`, `W.status must be a string or null`, `W.reset must be a string or null`, and `W.utilization must be a number or null`. The corresponding predicates are `isStringOrNull`, `isNumberOrNull` (requires finite numbers), and `isBooleanOrNull`.

## 7. shared/upstream-metrics.ts

All metrics use name `quota.utilization`, label `{quota: name}`, and percentage units.

| Function | Behavior |
|---|---|
| `claudeCodeQuotaMetrics(snapshot)` | In order, `fiveHour` → `five_hour`, `sevenDay` → `seven_day`, `overage` → `extra_usage`. Skip if the window or `utilization` is null. The value is `fractionToPercent(utilization)` |
| `claudeCodeProbeMetrics(body)` | In key order, emit one item per top-level key whose value is an object with numeric `utilization`. Use the key as the label and keep the value unchanged |

Headers provide fractions and the usage body provides percentages. `fractionToPercent(fraction)` multiplies by 100 using decimal arithmetic, specifically `decimalStringToNumber(multiplyDecimalStrings(String(fraction), "100"))`, so 0.07 yields 7, matching the usage body. Binary multiplication would yield `7.000000000000001`.

`resolveUpstreamMetricDisplays(samples, options)` calls `resolveUpstreamMetricDisplaySeries`, with `resolveUpstreamMetricDisplay` producing individual displays. Return null if the name differs from `quota.utilization`, `quota` is not a string, or more than one label is present.

| Field | `extra_usage` | Other |
|---|---|---|
| Construction | Direct | `quotaPercentDisplay(options, "used", …)` |
| `name` | Quota name | Quota name |
| `labelKey` | `monitoring.upstreams.series.extraUsage` | See below |
| `unit` | `percent` | `percent` |
| `axisPriority` | `extraUsage` | `subscriptionQuota` |
| `windowSeconds` | null | 18000 for `five_hour`, otherwise 604800 |
| `emptyValue` | 0 | null |
| `form` | `area` | `area` |
| `toDisplayValue` | Identity | Convert according to `quotaDisplay` |

For `seven_day_sonnet` and `seven_day_opus`, set `labelKey` to `monitoring.upstreams.series.namedUsage` or `…namedRemaining` and include `labelValues: {name: "Sonnet"}` and `{name: "Opus"}` respectively. For other quotas, use `…usage` or `…remaining` without `labelValues`. Choose the first alternative when `quotaDisplay` is `used`.

## 8. runtime/config.ts

`ClaudeCodeUpstreamConfig` is `{accounts: [ClaudeCodeAccountIdentity]}`:

| Field | Type | Description |
|---|---|---|
| `email` | Nonempty string or null | Null if the token lacks the `user:profile` scope |
| `accountUuid` | Nonempty string | |
| `organizationUuid` | Nonempty string or null | |
| `subscriptionType` | `pro`, `max`, `team`, `enterprise`, or null | |
| `rateLimitTier` | Nonempty string or null | Original upstream text |

`assertClaudeCodeUpstreamRecord(record)` throws `TypeError`, using `Expected upstream kind 'claude-code', got '{kind}'` for a kind mismatch. Then run `assertClaudeCodeUpstreamConfig(config)` with C denoting `ClaudeCodeUpstreamConfig`, checking in order: `C must be a plain object`, `C has unexpected key '{key}'`, `C.accounts must be an array`, `C.accounts must hold exactly one account (got {n})`. Finally run `assertClaudeCodeAccountIdentity` with W denoting `C.accounts[0]`:

1. `W must be a plain object`, `W has unexpected key '{key}'`.
2. `W.email must be null or a non-empty string`.
3. `W.accountUuid must be a non-empty string`.
4. `W.organizationUuid must be null or a non-empty string`.
5. `W.subscriptionType must be null or one of 'pro' | 'max' | 'team' | 'enterprise', got {String(value)}`.
6. `W.rateLimitTier must be null or a non-empty string`.

Missing fields are undefined and fail because they differ from null. Skip checking whether `accountUuid` matches between config and state.

## 9. defaults.ts

See the vector of the same name for the full value of `CLAUDE_CODE_DEFAULT_OPTIONS`. In particular:

- Hosted tools such as web search and image generation use option `native` and forward requests unchanged.
- `openaiResponsesCompaction` is `shim` because Anthropic Messages has no compact endpoint.
- `anthropicMessagesStripBillingAttribution` is false because Anthropic uses the client's billing block to attribute requests to the subscription. Removing it affects billing attribution.

## 10. models.ts

### fetchClaudeCodeModelsList(accessToken, fetcher)

`GET ANTHROPIC_MODELS_ENDPOINT` (`https://api.anthropic.com/v1/models?limit=100`) with headers in order:

| Header | Value |
|---|---|
| `anthropic-version` | `2023-06-01` |
| `Accept` | `application/json` |
| `Content-Type` | `application/json`, also sent on GET requests |
| `anthropic-beta` | `oauth-2025-04-20` |
| `authorization` | `Bearer {accessToken}` |

Request only one page.

| Response | Result |
|---|---|
| Non-2xx | `UpstreamModelsUnavailableError({status, headers, body: text})` |
| Invalid JSON | Propagate `JSON.parse`'s `SyntaxError` directly |
| `null` | `TypeError`: `Cannot read properties of null (reading 'data')` |
| `data` is not an array | `Error`: `Claude Code /v1/models response missing data array` |
| Otherwise | Apply `assertApiModel` to each item |

`assertApiModel(value)` throws `TypeError`, checking in order. Arrays count as objects. Empty strings and 0 are valid. Error text includes only the validated ID from the upstream content:

| Condition | Message |
|---|---|
| Non-object | `Claude Code /v1/models entry is not an object` |
| `id` is not a string | `Claude Code /v1/models entry missing id` |
| `display_name` is not a string | `Claude Code /v1/models entry {id} missing display_name` |
| `max_input_tokens` is not a number | `Claude Code /v1/models entry {id} missing max_input_tokens` |

Return `{id, display_name, max_input_tokens, capabilities?}` and discard other fields.

`parseCapabilities(raw)` silently retains only correctly shaped parts and returns undefined if nothing remains:

| Output | Condition |
|---|---|
| `image_input: {supported}` | `supported` is boolean |
| `thinking: {types: {enabled?, adaptive?, disabled?}}` | Each entry is `{supported: boolean}`. Omit `thinking` if all three are absent |
| `effort: {supported, [level]: {supported}}` | `effort.supported` is boolean. Keep only levels whose values are objects with boolean `supported` |

Levels follow JavaScript key order. Exclude the level named `__proto__` from the result.

### Catalog

`aliasFromApiId(apiId)` removes one trailing match of `/-\d{8}$/`, for example `claude-sonnet-4-5-20250929` → `claude-sonnet-4-5`. Return unchanged if there is no match.

`generationFromCapabilities(capabilities)`:

| Output | Condition |
|---|---|
| `modalities: {input: ["text", "image"], output: ["text"]}` | `image_input.supported` is true |
| `reasoning.effort: {supported, default}` | `effort.supported` is true and at least one level has `supported` set to true. `supported` lists those levels in key order. `default` is `medium` if present, otherwise the first level |
| `reasoning.budget_tokens: {min: 1024}` | `thinking.types.enabled` is supported. 1024 is `ANTHROPIC_THINKING_BUDGET_MIN` |
| `reasoning.adaptive: true` | `thinking.types.adaptive` is supported |
| `reasoning.can_disable: true` | `thinking.types.disabled` is supported and at least one of the preceding three entries is present |

Return undefined if nothing remains.

`buildClaudeCodeCatalog(apiModels, options)` maps each item in order, preserving duplicates:

| Field in output order | Value |
|---|---|
| `id` | alias |
| `upstreamModelId` | API ID |
| `display_name` | API's `display_name` |
| `owned_by` | `anthropic` |
| `kind` | `generation` |
| `endpoints` | `{anthropicMessages: {}}` |
| `options` | Same reference as supplied |
| `opaqueBlobCompatibilityScope` | `{bindToUpstream: true}` |
| `limits` | `{max_context_window_tokens: max_input_tokens}` |
| `upstreamData` | `{upstreamModelId}` |
| `pricing?` | `pricingForClaudeCodePublicModelId(alias)`, omitted if absent |
| `generation?` | Result of the preceding function, omitted if undefined |

`getClaudeCodeModels(record, {fetcher, repo})` validates the record and `record.state` in order, then calls `resolveEffectiveOptions(CLAUDE_CODE_DEFAULT_OPTIONS, [record.optionOverrides])` and `ensureClaudeCodeAccessToken` (read stored state, ignore the token in `record.state`, omit detach), requests the model list, and builds the catalog. Propagate all errors directly. For an invalid refresh token the account has already been marked `refresh_failed`.

## 11. pricing.ts

`pricingForClaudeCodePublicModelId(modelId)` looks up `CLAUDE_CODE_MODEL_PRICING`, returning null for a missing entry. Prices are in USD per million tokens, converted through `tokenPricingEntry`.

The columns in order are `input_tokens`, `input_cache_read_tokens`, `input_cache_write_tokens`, `input_cache_write_1h_tokens`, and `output_tokens`:

| Price | Applicable models | input | cache read | write 5m | write 1h | output |
|---|---|---|---|---|---|---|
| `OPUS_5_6_PRICING` | `claude-opus-5-6` | 4 | 0.2 | 5 | 8 | 20 |
| `OPUS_5_5_PRICING` | `claude-opus-5-5` | 4 | 0.2 | 5 | 8 | 20 |
| Same, fast | | 8 | 0.4 | 10 | 16 | 40 |
| `OPUS_FAST2X_PRICING` | `claude-opus-5`, `claude-opus-4-8` | 5 | 0.5 | 6.25 | 10 | 25 |
| Same, fast | | 10 | 1 | 12.5 | 20 | 50 |
| `OPUS_FAST6X_PRICING` | `claude-opus-4-7`, `claude-opus-4-6` | 5 | 0.5 | 6.25 | 10 | 25 |
| Same, fast | | 30 | 3 | 37.5 | 60 | 150 |
| `OPUS_PRICING` | `claude-opus-4-5` | 5 | 0.5 | 6.25 | 10 | 25 |
| Inline | `claude-opus-4-1` | 15 | 1.5 | 18.75 | 30 | 75 |
| `SONNET_5_6_PRICING` | `claude-sonnet-5-6` | 2 | 0.1 | 2.5 | 4 | 10 |
| `SONNET_5_5_PRICING` | `claude-sonnet-5-5` | 2 | 0.1 | 2.5 | 4 | 10 |
| `SONNET_5_PRICING` | `claude-sonnet-5` | 2 | 0.2 | 2.5 | 4 | 10 |
| `SONNET_PRICING` | `claude-sonnet-4-6`, `claude-sonnet-4-5` | 3 | 0.3 | 3.75 | 6 | 15 |
| `HAIKU_5_5_PRICING` | `claude-haiku-5-5` | 0.1 | 0.01 | 0.125 | 0.2 | 0.5 |
| Same, long context | | 0.5 | 0.05 | 0.625 | 1 | 2.5 |
| Inline | `claude-haiku-4-5` | 1 | 0.1 | 1.25 | 2 | 5 |
| `FABLE_5_2_PRICING` | `claude-fable-5-2`, `claude-mythos-5-2` | 8 | 0.2 | 10 | 16 | 40 |
| Same, fast | | 16 | 0.4 | 20 | 32 | 80 |
| `FABLE_5_1_PRICING` | `claude-fable-5-1`, `claude-mythos-5-1` | 10 | 0.25 | 12.5 | 20 | 50 |
| Inline | `claude-fable-5`, `claude-mythos-5` | 10 | 1 | 12.5 | 20 | 50 |

- `OPUS_RATES` is the shared 5/0.5/6.25/10/25 rate for the three Opus prices.
- Fast entries use selector `{serviceTier: "fast"}`. `fastPricing(rates, fastRates)` consists of the Base and fast entries.
- Long-context entries use selector `{inputTokens: {operator: "gt", value: 100000}}`. Once the threshold is exceeded, the rate applies to the entire request.
- Lookup uses an ordinary JavaScript object, so names such as `constructor` and `toString` belonging to `Object.prototype` return non-null values that are not prices. `pricingForClaudeCodePublicModelId.json` records them as `{typeof}`. These values lack `entries`.

## 12. usage-probe.ts

`fetchClaudeCodeUsageProbe(accessToken, fetcher)` uses `GET CLAUDE_CODE_USAGE_PROBE_URL` with headers in order: `authorization: Bearer {accessToken}`, `accept: application/json`, `anthropic-beta: oauth-2025-04-20`, `anthropic-version: 2023-06-01`. Insert the client identity header `user-agent` after `accept`. Send no signal. This request consumes no model quota.

After reading the body text, check in order:

| Condition | `Error` message |
|---|---|
| Non-2xx | `Claude Code /api/oauth/usage returned {status}: {first 256 code units}` |
| Invalid JSON | `Claude Code /api/oauth/usage returned non-JSON body ({status})` with cause `SyntaxError` |
| Empty body or non-object (including arrays) | `Claude Code /api/oauth/usage returned a non-object body ({status})` |

Return `{fetched_at: current time in ISO format, body}`, preserving the body and treating numbers as doubles.

`mergeClaudeCodeUsageProbe(state, probe)` returns the original state reference if the existing snapshot's `fetchedAt` is later than the probe time. Otherwise return a new state with `usageProbeSnapshot` set to `{fetchedAt: Date.parse(probe.fetched_at), data: probe.body}`. Equal timestamps allow replacement.

`persistClaudeCodeUsageProbe(upstreamId, probe, repo)` first merges via `saveState`, then calls `recordUpstreamMetrics(claudeCodeProbeMetrics(body))` with the probe time. Older probes still record metrics without overwriting state. Propagate errors directly.

## 13. registration.ts

`claudeCodeUpstreamRegistration` has kind `claude-code`, with `catalogMode` set to `remote` and `defaultOptions`, `pipelines`, `getModels`, and `runScheduledTask` as described above. There are no other optional fields.

`runClaudeCodeScheduledTask(record, {fetcher, repo})`:

1. Validate `record.state` and throw on failure even if the upstream is disabled.
2. Return unless the account is `active` and `tokenKind` is `oauth`. Setup tokens lack the `user:profile` scope and cannot read usage.
3. Call `runScheduledUsageRefresh` with the last observation time taken from `usageProbeSnapshot`'s `fetchedAt` or null. When due, call `ensureClaudeCodeAccessToken`, `fetchClaudeCodeUsageProbe`, and `persistClaudeCodeUsageProbe` in order. Propagate errors directly.
