# upstreams/kimi-code

The Kimi Code subscription coding service covers `upstreams/kimi-code/{shared,runtime,control-plane}`. Authentication uses a static API key without login or token refresh. The upstream supplies the model catalog and does not support manual models. Inference requests run without retries.

Outbound requests omit User-Agent and all client headers.

`src/index.ts` only re-exports symbols.

Dependencies

- `upstreams/core/runtime`: stage, `protocolError`, `operationOk` (`upstreams-core-stages.md`), `fetchUpstreamModels`, `UpstreamModelsUnavailableError`, `recordUpstreamMetrics`, `runScheduledUsageRefresh`, `createUpstreamRuntimeRepo` (`upstreams-core-services.md`).
- `upstreams/core/shared`: `resolveEffectiveOptions`, `createSnapshotConfigReader`, `joinBaseAndPath`, `quotaPercentDisplay`, `resolveUpstreamMetricDisplaySeries`, `upstreamMetricAxisPriority`.
- `upstreams/core/control-plane`: `defineUpstreamControlPlaneRegistration`, `recordOnlyBody`, `resolveControlPlaneFetcher`, `upstreamErrorMessage`, `cloneValue`, `hasSecret`.
- `libs`: `FAST_SERVICE_TIER`, `isFastServiceTier`, `isOpenAIChatCompletionsErrorEvent`, `modelPricing`, `tokenPricingEntry`, `transformStream`, `secret`, `compose`, `defineStep`.
- `gateway`: `getRepo`, `getRuntimeLocation`, `userFromContext`, `zValidator`.

JavaScript behavior includes `Number(string)` conversion, `Date.parse`, double multiplication, the RegExp `i` flag and `\s`, the `trim` whitespace set, native `JSON.parse` error text and object spread key order (see the opening of `upstreams-ollama.md`).

Vectors are in `internal/upstreams/kimi-code/testdata/vectors/`. See `upstreams-ollama.md` section 1 for the format. In `validation-<function>.json` the `args` field is `[value, path, allowEmpty?]`. All pipelines in `scenario-arm-probes.json` use `openaiChatCompletions`.

## 1. shared/validation.ts and runtime/validation.ts

Both files share identical `object`, `string` and `number`. Only shared contains `timestamp`. Errors are `TypeError`. Success returns the original value.

| Function | Condition | Message |
|---|---|---|
| `object(value, path)` | Non-null, non-array object | `{path} must be an object` |
| `string(value, path, allowEmpty = false)` | String, nonempty when `allowEmpty` is false, without trimming | `{path} must be a nonempty string` or `{path} must be a string` when empty allowed |
| `number(value, path)` | Finite number | `{path} must be a finite number` |
| `timestamp(value, path)` | Apply `string` then require finite `Date.parse` | `{path} must be an ISO timestamp` |

`timestamp` accepts any text parseable by `Date.parse`, including non-ISO formats.

## 2. shared/usage.ts

`readKimiCodeUsage(value)` parses the `/usages` response and returns `KimiCodeAccountUsage`. `windows` is an array of `{id, usedRatio, resetsAt}` and `monthlyCodeUsedRatio` is a number or null. A ratio of 1 indicates full usage and values may exceed 1.

1. Require an object at path `Kimi Code usages` and object `value.usages` at path `Kimi Code usages.usages`.
2. Read in `WINDOW_FIELDS` order, skipping missing or null fields.

| ID | Field | `KIMI_CODE_WINDOW_SECONDS` |
|---|---|---|
| `five_hour` | `limit_5h` | 18000 |
| `weekly` | `limit_7d` | 604800 |
| `monthly` | `limit_month_total` | null |

   For each entry validate `used_ratio` (`ratio`) before `reset_time` (`timestamp`).
3. With a monthly window read `limit_month_code` field `used_ratio` as `monthlyCodeUsedRatio`. Otherwise ignore the field even if invalid.

Entry paths start with `Kimi Code usages.{field}` followed by `.used_ratio` or `.reset_time`. Ignore other top-level fields such as `usage` and `limits`. All windows may be absent.

- `ratio(value, path)`: for strings nonempty after trimming apply `Number(value)` first. Thus `"0x10"` becomes 16 and `"1_0"` becomes NaN, producing `must be a finite number`. Whitespace-only strings bypass conversion and produce the same error. Negative numbers produce `RangeError`: `{path} must be nonnegative`. Accept `-0`.
- `optionalEntry(value, path)` returns null for undefined or null, otherwise `object`.

## 3. shared/upstream-metrics.ts

`kimiCodeMetrics(data)` processes each entry of `readKimiCodeUsage(data).windows` and emits `quota.used_percent` with labels `{window: id}` and the double result of `usedRatio * 100` as value. For example 0.07 gives `7.000000000000001`.

`resolveUpstreamMetricDisplay(identity, options)` returns null unless name equals `quota.used_percent` and `window` is one of three known IDs. Otherwise use `quotaPercentDisplay(options, "used", …)` with `name` set to window, `axisPriority` to `subscriptionQuota`, `windowSeconds` from the table above, `emptyValue` to null and `form` to `area`. `labelKey` comes from `WINDOW_DISPLAYS` with prefix `monitoring.upstreams.series.`.

| Window | `quotaDisplay` is `used` | Otherwise |
|---|---|---|
| `five_hour`, `weekly` | `usage` | `remaining` |
| `monthly` | `monthlyUsage` | `monthlyRemaining` |

`resolveUpstreamMetricDisplays(samples, options)` uses it to call core's `resolveUpstreamMetricDisplaySeries`.

## 4. shared/state.ts

`KimiCodeUpstreamState` is `{usageProbe, accountProbe}`, each field null or `{attemptedAt, observation, error}`. `observation` is null or `{fetchedAt, data}`. Usage data holds the original `/usages` response and account data holds `KimiCodeAccount`. Times use Unix milliseconds. `attemptedAt` updates even on failure.

`readKimiCodeAccount(value)` parses the `/me` response at path `Kimi Code /me.{wire field}` in table order.

| Field | Wire field | Type | Missing or null |
|---|---|---|---|
| `userId` | `user_id` | Nonempty string | Error |
| `globalId` | `global_id` | string | null |
| `nickname` | `nickname` | string | Empty string |
| `status` | `status` | string | Empty string |
| `region` | `region` | string | Empty string |
| `userLevel` | `user_level` | number | 0 |
| `userLevelName` | `user_level_name` | string | Empty string |
| `domain` | `domain` | number | 0 |
| `domainName` | `domain_name` | string | Empty string |
| `goodsVersion` | `goods_version` | number | null |
| `username`, `email`, `bio`, `avatar` | Same name | string | null |
| `phone` | `phone` | See below | null |
| `createdTime` | `created_time` | string | null |
| `lastLoginTime` | `last_login_time` | string | null |

The value itself has path `Kimi Code /me`. Optional fields allow empty strings and reject invalid types. `optionalString` and `optionalNumber` map undefined and null to null and validate other values.

`readPhone(value)` returns null for undefined or null. Otherwise require an object at `Kimi Code account.phone`. `country_code` and `number` are optional strings defaulting to empty strings. Return null if both are empty, otherwise `{countryCode, number}`.

`readKimiCodeUpstreamState(value)` returns state with both fields null for null input and rejects undefined. Otherwise require an object (`Kimi Code state`). Extra keys throw `TypeError`: `Kimi Code state has unexpected key {key}`. Read both fields in order with `readProbe`.

`readProbe(value, readData)` proceeds in order.

1. Return null for null. Otherwise require an object at `Kimi Code probe`, so missing fields fail.
2. `observation` must be null or an object (`Kimi Code observation`).
3. `error` must be a string or null: `Kimi Code probe.error must be a string or null`.
4. `attemptedAt` must be a number (`Kimi Code probe.attemptedAt`).
5. For non-null observation require numeric `fetchedAt` (`Kimi Code observation.fetchedAt`), then run `readData(data)`.

Ignore and drop unknown keys. Usage `readData` validates with `readKimiCodeUsage` and returns original data.

`readPersistedAccount(value)` reads camelCase at path `Kimi Code account.{field}`. Require nonempty string `userId`. Required strings `nickname`, `status`, `region`, `userLevelName` and `domainName` may be empty. Require numbers `userLevel` and `domain`. Optional `globalId`, `goodsVersion`, `username`, `email`, `bio`, `avatar`, `createdTime` and `lastLoginTime` default to null. Read `phone` through `readPersistedPhone`. Null returns null. Otherwise require an object with required strings `countryCode` and `number`, which may be empty. Missing fields fail. Follow the table's read order.

## 5. runtime/config.ts and fetch.ts

`KimiCodeUpstreamConfig` is `{region: "china" | "overseas", apiKey}`.

| Symbol | Behavior |
|---|---|
| `parseKimiCodeUpstreamConfig(value)` | `TypeError` in order: `Malformed kimi-code upstream config must be an object`, `Malformed kimi-code upstream config: region must be china or overseas`, `Malformed kimi-code upstream config: apiKey must be a nonempty string`. Leave apiKey untrimmed and drop unknown keys |
| `assertKimiCodeUpstreamRecord(record)` | Kind mismatch throws `TypeError`: `Expected kimi-code upstream record, got {kind}`. Return a shallow copy with parsed config |
| `parseKimiCodeConfigFromSnapshot` | `createSnapshotConfigReader("kimi-code", parseKimiCodeUpstreamConfig)` |
| `kimiCodeStateSurvivesConfigChange(previous, next)` | Parse previous and return true for equal apiKey values regardless of region |
| `BASE_URLS` | `china`: `https://api.kimi.com/coding/v1`, `overseas`: `https://api.kimi.ai/coding/v1` |
| `kimiCodeUrl(config, path)` | `joinBaseAndPath(BASE_URLS[region], path)` |
| `kimiCodeFetch(config, path, init, fetcher)` | Construct headers with Web `Headers` for lowercase sorted names. Set `authorization: Bearer {apiKey}` and for truthy bodies set `content-type: application/json`. Used for catalog and probes only, excluding inference |
| `readKimiCodeJson(response, path)` | Non-2xx throws `Error`: `Kimi Code {path} returned {status}: {full body}` without trimming or truncation. Otherwise run `JSON.parse` and propagate `SyntaxError` unchanged |

## 6. runtime/public-model-id.ts

`OPAQUE_CODING_ID` is `/^kimi-for-coding(?:-|$)/`. These IDs identify channels, so derive public model IDs from display names.

`parseKimiCodeModelName(displayName)` trims and matches `/^(k\d+(?:\.\d+)?)(?:\s+(preview|code|pro))?(?:\s+(highspeed)(?:\s+.*)?)?$/i`, returning null on mismatch. Lowercase `version` and `family` and omit the family key if missing. Return null for family `preview` with highspeed. `.` excludes newlines while `\s` can match them.

`publicKimiCodeModelId(upstreamModelId, displayName)`:

- IDs outside `OPAQUE_CODING_ID`: use `kimi-` plus the ID with one trailing `-highspeed` removed, ignoring the display name.
- Matching IDs: derive `kimi-{version}` from the display name and append `-{family}` if family exists. Return null for unparseable display names.

`kimiCodeModelLabel(displayName)` generates display names.

1. Trim, remove leading `/^kimi(?:\s+|$)/i`, remove `/(?:^|[\s(-]+)highspeed\b[\s\S]*$/i` and trim again.
2. Empty throws `TypeError`: `Kimi Code model display name must contain a model name`.
3. For a match on `/^(k\d+(?:\.\d+)?)(?:[\s-]+(preview|code|pro))?$/i` use `Kimi {capitalized version}`, appending a space and capitalized family if present.
4. Otherwise prepend `Kimi ` to the original name, capitalizing k when leading `k` precedes a digit.

The `i` flag lacks `u`, so U+017F (long s) and U+212A (Kelvin sign) do not match ASCII `s` and `k`. Go `regexp` with `(?i)` matches them, requiring explicit ASCII classes. `\s` also requires the JavaScript whitespace set. `\b` behaves identically in both.

## 7. runtime/models.ts

`getKimiCodeModels(record, {fetcher})` validates the record, overlays `KIMI_CODE_DEFAULT_OPTIONS` with `record.optionOverrides` for options and calls `fetchKimiCodeModels(config, fetcher, options)`.

`fetchKimiCodeModels` uses `fetchUpstreamModels` to request `GET /models` with only authorization. Wrap any error from `projectCatalog(value, options)` as `UpstreamModelsUnavailableError(null, cause)`, so one malformed row fails the entire catalog.

### projectCatalog

First parse each row. Errors are `TypeError`.

| Order | Check | Path or message |
|---|---|---|
| 1 | Object body with array `data` | `Kimi Code models`, `Kimi Code models.data must be an array` |
| 2 | Object row | `Kimi Code model` |
| 3 | Nonempty strings `id` and `display_name` | `Kimi Code model.id`, `Kimi Code model.display_name` |
| 4 | `publicKimiCodeModelId` is null | Warn and skip the row with arguments `Skipping Kimi Code model with an unrecognized display name:`, ID and display name |
| 5 | Public ID ends in `-256k` (`isContextCappedVariant`) | Skip row |
| 6 | Reasoning as below | |
| 7 | Numeric `created` if present and numeric `context_length` | `Kimi Code model.created`, `Kimi Code model.context_length` |

Skipped rows bypass subsequent field checks.

Process reasoning only when `supports_reasoning === true` and `think_efforts` is defined.

1. Require object `think_efforts` at `Kimi Code think_efforts must be an object`.
2. Unless `support` is true, omit reasoning.
3. Require array `valid_efforts` at `Kimi Code valid_efforts must be an array` with nonempty string entries at `Kimi Code effort`.
4. Require nonempty string `default_effort` at `Kimi Code default_effort` and membership in the list: `Kimi Code default_effort must belong to valid_efforts`.
5. `supported` holds the list excluding `none`, retaining order and duplicates. Omit reasoning if empty.
6. Set `default` to `default_effort`. When it equals `none` use the first entry of `supported`.
7. When `supports_thinking_type` differs from `only` or the list contains `none`, add `can_disable: true`.

Each row produces these fields.

| Field | Value |
|---|---|
| `id`, `upstreamModelId` | Public ID and upstream ID |
| `display_name` | Upstream display name, replaced in the last step |
| `created` | Include if present |
| `owned_by` | `kimi` |
| `limits` | `{max_context_window_tokens: context_length}` |
| `kind`, `endpoints` | `generation`, `openaiChatCompletions`, `openaiResponses`, `anthropicMessages` |
| `upstreamData` | IDs ending in `-highspeed` use `{fastModelId: id}`, otherwise `{standardModelId: id}` |
| `generation` | `modalities`: for `supports_image_in === true` set input to `["text","image"]`, otherwise `["text"]`. Set output to `["text"]` and include reasoning |
| `options` | Supplied value |
| `opaqueBlobCompatibilityScope` | `{bindToUpstream: true}` |

Second, merge fast rows. Find the last standard row with the same public ID. If `parseKimiCodeModelName` finds matching versions and families, associate the fast row with the standard row’s wire ID. The last match for a wire ID wins. Every standard row sharing that wire ID uses that match, even when their public IDs differ. The merged row follows these rules.

- Use standard row values for other fields.
- Set `max_context_window_tokens` to the smaller value.
- Intersect both modality lists in standard row order.
- Set `upstreamData` to `{standardModelId, fastModelId}`.

Remove merged fast IDs and preserve the remaining order. Keep unmerged fast rows separately for fast-only use.

Third, check for duplicate public IDs and throw `Kimi Code catalog contains conflicting model families: {id}` on duplicates. An empty list throws `Kimi Code catalog contains no publishable models`.

Fourth, replace `display_name` with `kimiCodeModelLabel(display_name)` and add `pricing` when pricing exists.

## 8. runtime/pricing.ts

`pricingForKimiCodePublicModelId(modelId)` looks up the public ID in `KIMI_CODE_MODEL_PRICING` and returns null on a miss. Public IDs start with `kimi-`, preventing matches with JavaScript object prototype names.

`fastPricing(rates, fastRates)` returns three entries, base, `{serviceTier: "priority"}` and `{serviceTier: "fast"}`. The latter two share prices.

Prices are USD per million tokens. Columns in order are `input_tokens`, `input_cache_read_tokens`, `input_cache_write_tokens`, `input_cache_write_1h_tokens` and `output_tokens`.

| ID | Tier | input | cache read | cache write | cache write 1h | output |
|---|---|---|---|---|---|---|
| `kimi-k3.1-pro` | base | 2 | 0.2 | 2 | 4 | 10 |
| | fast | 4 | 0.2 | 4 | 8 | 20 |
| `kimi-k3` | base | 3 | 0.3 | 3 | 6 | 15 |
| | fast | 6 | 0.6 | 6 | 12 | 30 |
| `kimi-k2.7-code` | base | 0.95 | 0.19 | | | 4 |
| | fast | 1.9 | 0.38 | | | 8 |
| `kimi-k2.8-preview` | base | 0.95 | 0.25 | | | 4 |
| | fast | 1.9 | 0.5 | | | 8 |

## 9. runtime/model-selection.ts

`KimiCodeUpstreamData` is `{standardModelId?, fastModelId?}` stored in `model.upstreamData`.

`selectKimiCodeModel(model, fast)` returns `{modelId, lane}` or undefined. For fast with `fastModelId` return `{fastModelId, "fast"}`. Otherwise with `standardModelId` return `{standardModelId, "standard"}`. Otherwise return undefined.

| Function | Fast condition | Behavior |
|---|---|---|
| `selectKimiCodeOpenAIModel(model, serviceTier)` | `isFastServiceTier(serviceTier)` | Return err without a selection. Fall back to standard if fast is requested but unavailable |
| `selectKimiCodeMessagesModel(model, speed)` | `speed === "fast"` | Return err if fast is requested and the lane differs from fast, or if there is no selection |

In err text `{id}` represents the public ID.

- `fastModeRequiredMessage(model, field)`: `'{id}' is only available with fast mode selected; set` followed by backtick-quoted `service_tier: "priority"` or `speed: "fast"` and a period.
- Messages without fast support: `'{id}' does not support fast mode; omit` followed by backtick-quoted `speed`, then `or set`, backtick-quoted `speed: "standard"` and a period.

See `selectKimiCodeOpenAIModel.json` and `selectKimiCodeMessagesModel.json` for complete text.

## 10. runtime/pipelines

`kimiCodePipelines` registers four operations with pipeline name `kimi-code:{slug}` and build stage name `kimi-code:{slug}:build-http-request` (created by `buildKimiCodeHttpRequest`).

Stage order from outermost inward

| op | stage |
|---|---|
| `openaiChatCompletions` | select-openai-model, chat map-stream, build, decode, arm-probes, read, send |
| `openaiResponses` | reject-compact, select-openai-model, responses map-stream, build, decode, arm-probes, read, send |
| `anthropicMessages` | select-anthropic-model, messages map-stream, build, `attachAnthropicBetaHeaderStage`, decode, arm-probes, read, send |
| `anthropicMessagesCountTokens` | select-anthropic-model, build, `attachAnthropicBetaHeaderStage`, decode, read, send |

Decode uses `createDecodeProtocolResponseStage(op)` and `openaiResponses` is `createDecodeOpenAIResponsesStage()`. Read and send use core's `readHttpResponseStage` and `sendHttpStage`.

All use `POST`. `kimiCodeJsonHeaders(config)` supplies all headers, `authorization` (Secret, `Bearer {apiKey}`) and `content-type: application/json`.

| op | path | JSON body |
|---|---|---|
| `openaiChatCompletions` | `/chat/completions` | `{...payload, service_tier?, model, stream: true}` |
| `openaiResponses` | `/responses` | As above |
| `anthropicMessages` | `/messages` | `{...kimiCodeMessagesWireBody(payload), model, stream: true}` |
| `anthropicMessagesCountTokens` | `/messages/count_tokens` | `{...kimiCodeMessagesWireBody(payload), model}` |

- `model` is the selected `upstreamModelId`. Forward thinking and effort fields unchanged.
- `kimiCodeOpenAIWireServiceTier(model, serviceTier)` returns undefined outside the fast tier, leaving the payload unchanged. Otherwise use `priority` for a fast selection or `default` for standard fallback, replacing `service_tier` in the payload.
- `kimiCodeMessagesWireBody(body)` removes `speed` for `fast` or `standard` and preserves other values including null.

### Stage

| Stage | Name | Behavior |
|---|---|---|
| `kimiCodeRejectOpenAIResponsesCompactStage` | `kimi-code:openai-responses:reject-compact` | When `action` is `compact` short-circuit with 400 and text `Upstream kind 'kimi-code' does not support native OpenAI Responses compaction.`, otherwise `next` |
| `kimiCodeSelectOpenAIModelStage` | `kimi-code:select-openai-model` | `selectKimiCodeOpenAIModel(model, payload.service_tier)`. On err short-circuit with 400. On success replace `upstreamModelId` in a shallow model copy and call `next` |
| `kimiCodeSelectAnthropicModelStage` | `kimi-code:select-anthropic-model` | As above using `selectKimiCodeMessagesModel(model, payload.speed)` |

The short-circuit result is `protocolError(400, body)` with empty headers and no `outbound.dialStartedAt`. It precedes upstream config parsing and sends no request. OpenAI uses body `{error: {type: "invalid_request_error", message}}` and Anthropic uses `{type: "error", error: {type: "invalid_request_error", message}}`.

Three map-stream stages conditionally rewrite successful response streams and pass failures through unchanged.

| Stage | Name | Condition | Rewrite |
|---|---|---|---|
| `kimiCodeMapOpenAIChatCompletionsStreamStage` | `kimi-code:openai-chat-completions:map-stream` | `isFastServiceTier(payload.service_tier)` | Except for error events (`isOpenAIChatCompletionsErrorEvent`), set `service_tier` on each chunk |
| `kimiCodeMapOpenAIResponsesStreamStage` | `kimi-code:openai-responses:map-stream` | As above | For events with key `response` set `response.service_tier` |
| `kimiCodeMapAnthropicMessagesStreamStage` | `kimi-code:anthropic-messages:map-stream` | `payload.speed` is `fast` or `standard` | On `message_start` set `message.usage.speed` to the requested value |

`service_tier` is `priority` for a selected fast model and `default` otherwise. The upstream omits these markers. Clients and billing use them.

`mapStreamResponse(result, scope, mapEvent)` returns failures unchanged. On success map entries with `transformStream` and construct `operationOk` using the original head. Forward err entries unchanged. Preserve original events and existing key positions.

### arm-probes.ts

`kimiCodeArmProbesStage` is a step named `kimi-code:arm-probes` reading request `upstream` and response `outbound.http.framed`. Parse config before calling `next`. Apply `armKimiCodeProbesForFramedResponse` as follows.

| `framed` | Result |
|---|---|
| err | Skip scheduling |
| `ok` (2xx) | Schedule with `forceUsage` false |
| `error-body` with status 403 or 429 | Schedule with `forceUsage` true |
| Other `error-body`, `body-error` | Skip scheduling |

`detachKimiCodeProbes(upstream, config, scope, forceUsage)` returns for empty IDs. Otherwise detach a worker.

1. Read the upstream record. Stop if missing, if versions differ or if `apiKey` or `region` differs from config.
2. Read state. Failure becomes a `detached-worker` background error.
3. Refresh usage for `forceUsage` or `isKimiCodeUsageProbeDue` and account for `isKimiCodeAccountProbeDue`. Run concurrently using `services.http.fetcher(upstream)` with `expectedVersion` set to the snapshot version, bypassing capture.
4. Only log failures as warnings with fields `{error}`: `Failed to refresh Kimi Code usage for {id}`, `Failed to refresh Kimi Code account for {id}`.

Every 403 or 429 triggers a usage request without debounce.

## 11. runtime/probe.ts

| Symbol | Value or behavior |
|---|---|
| `USAGE_INTERVAL_MS`, `ACCOUNT_INTERVAL_MS` | 60000, 86400000 |
| `isKimiCodeUsageProbeDue(state, now)` | No probe or `now - attemptedAt >= 60000` |
| `isKimiCodeAccountProbeDue(state, now)` | As above with `accountProbe` and 86400000. Failures count, suppressing automatic reads for one day after failure |
| `refreshKimiCodeUsageProbe(upstreamId, config, fetcher, repo, expectedVersion?)` | `refreshProbe`, field `usageProbe`, path `/usages`. Validate with `readKimiCodeUsage` and retain the raw response as data |
| `refreshKimiCodeAccountProbe(…)` | `refreshProbe`, field `accountProbe`, path `/me`, data from `readKimiCodeAccount` |

`refreshProbe` returns an observation.

1. `attemptedAt` reads the current time.
2. Determine write version. Empty ID gives null. Use `expectedVersion` if provided without reading the record. Otherwise read the record and take its version if both `apiKey` and `region` match. Missing or mismatched records give null.
3. `GET {path}` with headers `accept: application/json` and authorization. Read and validate JSON. Capture `fetchedAt` after receiving response headers and before reading the body.
4. On failure with non-null version write `{attemptedAt, observation: previous observation, error: text}` using the Error message or otherwise `String(error)`. Rethrow the original error. If writing also fails throw `AggregateError([error, writeError])` with the original error text as message.
5. On success with non-null version write `{attemptedAt, observation, error: null}`. For an accepted usage write also run `recordUpstreamMetrics(repo, id, kimiCodeMetrics(data), fetchedAt)`. Propagate write and metric failures directly.

`persistProbe` writes via `saveState` and returns whether accepted. Reject version mismatches and existing `attemptedAt` later than this attempt. Overwrite ties and retain the other field. The last mutator execution determines the result.

`runKimiCodeScheduledTask(record, options)` validates config, reads state and calls `runScheduledUsageRefresh` with `lastObservedAt` set to `usageProbe.observation.fetchedAt` or null. The callback concurrently refreshes usage and any due account, waiting for all to settle. On failure throw `AggregateError` with message `Kimi Code scheduled probes failed` and `errors` listing failures in usage then account order.

## 12. runtime/defaults.ts and registration.ts

`KIMI_CODE_DEFAULT_OPTIONS` and `OLLAMA_DEFAULT_OPTIONS` (`upstreams-ollama.md` section 10) differ in only three fields. `openaiResponsesAgentMessages` and `openaiResponsesStandaloneToolOutput` are `shim` and `openaiResponsesStore` is `preserve`.

`kimiCodeUpstreamRegistration` sets `kind` to `kimi-code` and `catalogMode` to `remote` and includes `defaultOptions`, `pipelines` (`kimiCodePipelines`), `getModels` (`getKimiCodeModels`) and `runScheduledTask` (`runKimiCodeScheduledTask`). There are no other optional members.

## 13. control-plane/index.ts

`kimiCodeControlPlaneRegistration`:

| Member | Contents |
|---|---|
| `kind`, `runtime` | `kimi-code`, `kimiCodeUpstreamRegistration` |
| `createBodyFields` | `config: kimiCodeConfigSchema` requires `region` equal to `china` or `overseas` and `apiKey` as a nonempty string |
| `normalizeConfig(record)` | `assertKimiCodeUpstreamRecord(record).config` |
| `stateSurvivesConfigChange` | `kimiCodeStateSurvivesConfigChange` |
| `createRoutes` | `createKimiCodeControlPlaneRoutes` |

Serialization appends `kind`, `config` and `state` after the base in order, omitting `manual_models`.

| Function | `config` | `state` |
|---|---|---|
| `serializeRedacted` | `{region, apiKeySet}` | null or `readKimiCodeUpstreamState(state)` |
| `serializeFull` | Deep copy of parsed config | As above |
| `serializeBlueprint` | `{region: "china", apiKey: ""}` | null |

### POST /usage

Mounted under `/api/upstreams/kimi-code`. The request body `kimiCodeUsageBody` is `recordOnlyBody`. Use its config.

| Order | Condition | Response |
|---|---|---|
| 1 | Body fails schema validation | 400, `{error: first issue message}` |
| 2 | Non-null `fullUpstreamActionError(user, record.id)` | Its status and `{error}` |
| 3 | `record.kind` differs from `kimi-code` | 400, `Upstream is not a Kimi Code upstream` |
| 4 | Config parsing or `resolveControlPlaneFetcher` fails (same arguments as ollama) | 400, `upstreamErrorMessage(error)` |
| 5 | Usage read fails | 502, `upstreamErrorMessage(error)` |
| 6 | Otherwise | 200, `{observation, account, accountError}` |

Refresh usage and account concurrently and wait for both without passing `expectedVersion`. `account` is `{fetchedAt, data}` or null on failure. `accountError` holds failure text with every occurrence of apiKey replaced by `[redacted]`. On success `accountError` is null. Leave 502 text unchanged.
