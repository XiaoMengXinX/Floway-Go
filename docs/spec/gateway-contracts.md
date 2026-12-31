# gateway/contracts

Contracts shared by the gateway, dashboard, and storage cover client settings, user preferences, aliases, metrics, dump schemas, public paths, and related types. See `gateway-contracts-dump.md` for dump schemas and types and `zod-behavior.md` for Zod behavior.

`defaultOffloadLargeRequestFields(runtimeKind)` returns true exactly for `cloudflare`. A null [site setting](gateway-control-plane-settings.md) selects this default.

Dependencies

- `libs/json/shared` supplies `isJsonObject` (a non-null object other than an array or LazyText).
- `libs/pricing` supplies `BILLING_METRICS`, `addDecimalStrings`, `decimalStringToNumber`, `parseDecimalString`, `parseNonNegativeDecimalString`, and types.
- `upstreams/core/shared` supplies `QUOTA_DISPLAYS`, `UPSTREAM_KIND_PATTERN`, and model types.

Platform behavior includes `Intl.Collator`, `Intl.DateTimeFormat`, `Date.parse`, `toISOString`, RegExp without flags, `JSON.stringify` key order, and UTF-16 comparison. The baseline environment uses ICU 79.1, CLDR 49, Unicode 18, and tzdata 2026e.

## Single sign-on

`SINGLE_SIGN_ON_PROVIDER_NAME_MAX_LENGTH` is 64 Unicode code points. `SINGLE_SIGN_ON_SESSION_MAX_HOURS` is 8760.

- `parseSignInUrl` trims JS whitespace and parses a WHATWG URL without a base. Return `{url, error}` with null in the unused slot. Parse failure gives `invalid`. Accept HTTPS or HTTP with canonical hostname `localhost`, `127.0.0.1` or `[::1]` at any port. Otherwise return `https-required`.
- `normalizePublicOrigin` trims and drops exactly one trailing slash. `parsePublicOrigin` normalizes, applies the same URL checks and returns `{origin, error}` with the same null convention. Require the normalized text to equal the serialized origin exactly or return `origin-only`. Even case changes and explicit default ports can fail.
- `hasOpenIdScope` matches the case-sensitive token `openid` among whitespace-separated tokens.

## Passkeys

`PASSKEY_NAME_MAX_LENGTH` is 64 Unicode code points. `PASSKEY_DEVICE_TYPES` lists `singleDevice` and `multiDevice`.

`describePasskeyOrigin(publicOrigin)` returns `{ready:false, reason:"missing"}` for null or a failed `parsePublicOrigin`. For a valid origin, use the lowercase hostname without its port. A bracketed address or four decimal IPv4 octets give `{ready:false, reason:"ip-address"}`. Otherwise return `{ready:true, origin, rpId}` with the full parsed origin and hostname as RP ID. This permits `localhost`.

## Vector format

Vectors live in `internal/gateway/contracts/testdata/vectors/`. `constants.json` lists exported constants by `name`. `error.name` is the class name.

- For `createMetricsBucket`, `args` is `[options, hour]`. The result comes from calling the returned function with `hour`. On failure, `stage` is `create` or `map` to distinguish construction from invocation.
- `apiKeyNameCollator` records the collator's comparison of two strings before the subsequent code unit comparison.
- For `currentHour`, `now` supplies the injected current time.

## aliases.ts

### Types

| Type | Fields |
|---|---|
| `AliasSelection` | `first-available` (declaration order) or `random` (uniform shuffle of the entire target list) |
| `GenerationAliasRules` (`AliasRules`) | Optional `reasoning {effort?, budget_tokens?, adaptive?, summary?}`, `verbosity`, and `serviceTier`. String values form an open set and pass through unchanged |
| `AliasTarget` | `target_model_id`, `rules` |
| `AnnouncedMetadata` | Optional `limits` and `generation`, each replacing its computed value in full |
| `ModelAlias` | `id`, `name`, `kind`, `selection`, `display_name: string \| null`, `visible_in_models_list`, `targets`, `announced_metadata: … \| null`, `sort_order`, `created_at`, `updated_at` |
| `AliasRuleBadge` | `field`, `label`, `value` |

`id` is the server-issued routing identifier. `name` is the client-facing model id and may contain `/`.

### Functions

`ALIAS_RULE_BADGE_FIELDS` follows the order `reasoning.effort`, `reasoning.budget_tokens`, `reasoning.adaptive`, `reasoning.summary`, `verbosity`, `serviceTier`.

The internal `aliasRuleParts(rules)` generates one entry in this order for every defined field, with keys in the order `field`, `label`, `value`.

| field | label |
|---|---|
| `reasoning.effort` | `${v} effort` |
| `reasoning.budget_tokens` | `${v}tok budget` |
| `reasoning.adaptive` | true gives `adaptive` and false gives `non-adaptive` |
| `reasoning.summary` | `summary: ${v}` |
| `verbosity` | `${v} verbosity` |
| `serviceTier` | `${v} tier` |

- `formatAliasRuleBadges(rules)` returns the array above.
- `formatAliasRulesInline(rules)` joins labels with `, ` and returns an empty string for no rules.
- `composeAliasDisplayName(targetModelId, rules)` returns the id when there are no rules and `id (inline)` otherwise.

## api-key.ts

`KEY_SOURCES` lists `generate` and `custom`. `CUSTOM_API_KEY_MAX_LENGTH` is 4096. `NamedApiKey` is `{id, name}`.

| Symbol | Behavior |
|---|---|
| `apiKeyNameCollator` (internal) | Collator with locale `en` and `numeric: true`, using defaults otherwise |
| `compareStringsCodeUnit(a, b)` (internal) | Compare UTF-16 code units and return -1, 0, or 1 |
| `compareApiKeyNames(a, b)` | Use the collator first and compare code units on a zero result |
| `compareApiKeysByName(a, b)` | Compare name first, then id by code unit |
| `sortApiKeysByName(keys)` | Return a new, stably sorted array, leaving the input unchanged |
| `sortApiKeyIdsByName(ids, nameById)` | Sort by mapped name, using id as the name when unmapped. Preserve duplicates |

The collator uses tertiary strength and considers punctuation.

- Letters take precedence over accents, then case. Lowercase sorts before uppercase, so `apple` precedes `Apple` and both precede `banana`.
- Compare consecutive decimal digits numerically regardless of leading zeros or writing system. `key-1` and `key-01` compare equal, as do `2` and `２`. Code units then break ties. Very long numbers also use numeric comparison. Decimal points receive no special treatment, so `1.5` precedes `1.10`. `²` is not a decimal digit.
- Whitespace and punctuation precede symbols, then digits, then letters. A space, `_`, `-`, `.`, and `/` sort in that order.
- Canonically equivalent text compares equal, including the two forms of `é`.
- Ignorable characters such as NUL, U+200D, and U+FEFF do not affect comparison.
- A lone surrogate sorts after Han characters and before U+FFFF.

## client-settings.ts

### Constants

| Symbol | Value |
|---|---|
| `CLIENT_SETTINGS_OVERRIDE_SCOPES` | `global`, `user`, `key` |
| `STREAMING_HTTP_PROTOCOLS` | `openaiResponses`, `openaiChatCompletions`, `anthropicMessages`, `geminiGenerateContent`, `openaiCompletions`, `openaiAudioSpeech`, `openaiAudioTranscriptions` |
| `STREAM_ITEM_SERIALIZATION_VALUES` | `auto`, `always` |
| `ANTHROPIC_MESSAGES_CACHE_TTL_VALUES` | `off`, `5m`, `1h` |
| `OPENAI_RESPONSES_RETENTION_STEP_SECONDS` | 86400 |
| `OPENAI_RESPONSES_RETENTION_MIN_SECONDS` | 86400 |
| `OPENAI_RESPONSES_RETENTION_MAX_SECONDS` | 315360000 |
| `DEFAULT_CODEX_AUTO_APPROVAL_PATTERN` | `codex-auto-review` |
| `STREAMING_HTTP_PROTOCOL_SET` (internal) | Set of the protocols above |
| `KNOWN_CLIENT_SETTINGS_KEYS` (internal) | Set of the override keys below |

### `ClientSettingsOverrides`

All fields are optional. Omission means inheritance. The internal `DEFAULT_CLIENT_SETTINGS` supplies the base defaults.

| Field | Type | Default |
|---|---|---|
| `randomizeUpstreams` | boolean | false |
| `openaiResponsesRetentionSeconds` | number | 0 |
| `earlyStreamResponse` | `{mode:'all', value: boolean}` or `{mode:'per-protocol', protocols: partial mapping from protocols to boolean}` | false |
| `streamItemSerialization` | `auto`, `always` | `auto` |
| `openaiResponsesPingKeepAlive` | boolean | false |
| `anthropicMessagesCacheTtl` | `off`, `5m`, `1h` | `off` |
| `anthropicMessagesSafeguardsModels` | Array of regular expression strings | `[]` |
| `openaiChatCompletionsReasoningTextField` | `reasoning_text`, `reasoning_content`, `reasoning` | `reasoning_text` |
| `openaiChatCompletionsRoundTripSidecar` | `reasoning_details`, `reasoning_opaque`, `thinking_blocks`, `off` | `reasoning_details` |
| `openaiChatCompletionsNormalizeSameProtocolReasoning` | boolean | false |
| `codexAutoApprovalModels` | Array of regular expression strings | `[]` |

Normalized overrides follow the table order. In the resolved settings, `anthropicMessagesSafeguardsModels` follows the three Chat Completions fields.

### Helpers

- `isStreamItemSerialization(value)` and `isAnthropicMessagesCacheTtl(value)` (internal) check whether value is a string in the corresponding list.
- `isOpenAIResponsesRetentionSeconds(value)` requires a safe integer that is zero or a multiple of 86400 within the minimum and maximum bounds. `-0` returns true.
- `isValidCodexAutoApprovalPattern(pattern)` requires nonempty text after trimming and successful RegExp compilation of both `pattern` and `^(?:pattern)$`. Compiling the standalone pattern first rejects text such as `a)|(?:b` that becomes valid only when wrapped. The syntax is JavaScript RegExp without flags.
- `matchCodexAutoApprovalModel(slugs, patterns)` processes patterns in order, using `^(?:pattern)$` to find the first matching element of slugs. Return `{patternIndex, slug}` or null if none matches. Each pattern compiles only when reached, so invalid patterns after a match produce no error. Reaching an invalid pattern throws `SyntaxError` with the wrapped pattern in the message. Matching is case-sensitive and `.` excludes line breaks.
- `selectCodexAutoApprovalModel(slugs, patterns)` returns the preceding result's slug or null.

### Normalization and parsing

`normalizeProtocolOverridableOverride(protocols, override)` (internal) returns undefined for undefined, rebuilds `all` as `{mode, value}`, and for `per-protocol` retains defined entries in `protocols` order, returning undefined if none remain.

`normalizeClientSettingsOverrides(overrides)` returns a new object without undefined fields, normalizes `earlyStreamResponse` as above, and copies `anthropicMessagesSafeguardsModels` and `codexAutoApprovalModels` into a fresh array. Empty arrays survive. Values undergo no validation.

`parseClientSettingsOverrides(value)` throws `TypeError` and checks in the following order.

1. A value other than a JSON object produces `clientSettings must be an object`.
2. The first unknown key in key order produces `clientSettings has unknown field '${key}'`.
3. Check fields as follows, treating undefined as omitted and null as invalid.

| Order | Field | Message |
|---|---|---|
| 1 | `randomizeUpstreams` | `clientSettings.randomizeUpstreams must be a boolean` |
| 2 | `openaiResponsesRetentionSeconds` | `clientSettings.openaiResponsesRetentionSeconds must be 0 or a whole-day integer from 86400 to 315360000` |
| 3 | `earlyStreamResponse` | See below |
| 4 | `streamItemSerialization` | `clientSettings.streamItemSerialization must be one of auto, always` |
| 5 | `openaiResponsesPingKeepAlive` | `clientSettings.openaiResponsesPingKeepAlive must be a boolean` |
| 6 | `anthropicMessagesCacheTtl` | `clientSettings.anthropicMessagesCacheTtl must be one of off, 5m, 1h` |
| 7 | `anthropicMessagesSafeguardsModels` | Same array and pattern checks as `codexAutoApprovalModels` with the safeguards field path |
| 8 | `openaiChatCompletionsReasoningTextField` | `clientSettings.openaiChatCompletionsReasoningTextField must be one of reasoning_text, reasoning_content, reasoning` |
| 9 | `openaiChatCompletionsRoundTripSidecar` | `clientSettings.openaiChatCompletionsRoundTripSidecar must be one of reasoning_details, reasoning_opaque, thinking_blocks, off` |
| 10 | `openaiChatCompletionsNormalizeSameProtocolReasoning` | `clientSettings.openaiChatCompletionsNormalizeSameProtocolReasoning must be a boolean` |
| 11 | `codexAutoApprovalModels` | Non-array input produces `clientSettings.codexAutoApprovalModels must be an array`. Invalid elements produce `clientSettings.codexAutoApprovalModels[${i}] must be a non-empty regular expression` |

The internal `parseEarlyStreamResponseOverride(value)` uses E for the prefix `clientSettings.earlyStreamResponse`.

1. A non-object produces `E must be an object`.
2. If `mode` matches neither option, report `E.mode must be 'all' or 'per-protocol'`.
3. For `all`, keys other than `mode` and `value` produce `E has unknown field '${key}'`. A non-boolean value produces `E.value must be a boolean`.
4. For `per-protocol`, keys other than `mode` and `protocols` produce the same unknown-field error. A non-object protocols value produces `E.protocols must be an object`. In key order, unknown protocols produce `E.protocols has unknown protocol '${p}'` and non-boolean values (including undefined) produce `E.protocols.${p} must be a boolean`. Normalize after validation, omitting empty maps.

Storage representation

- `serializeClientSettingsOverrides(overrides)` returns null if normalization leaves no keys and compact JSON otherwise.
- `parseStoredClientSettingsOverrides(raw, context)` throws `${context}: clientSettings is not valid JSON` for JSON syntax errors and `${context}: ${original message}` for content errors. Both are `TypeError` instances with the original exception as cause.

### `resolveClientSettings({global?, user?, key?})`

Apply layers in order `global`, `user`, `key`. Each pattern array replaces the previous layer’s array, including when empty. Each scalar resolves to `{value, source}`. The source is the last layer supplying a value or `default` if none does (internal `resolveScalarOverridable`).

`earlyStreamResponse` uses the internal `resolveProtocolOverridable`.

1. Start with a uniform default result `{mode:'all', value, source, byProtocol}`, with `{value, source}` for each protocol.
2. An `all` layer replaces the entire result with its uniform settings, overriding all prior per-protocol settings.
3. A `per-protocol` layer produces `{mode:'per-protocol', source, byProtocol}` without `value`. Specified protocols take this layer's value and source. Others retain their previous results. Even an empty map changes mode and source.

`byProtocol` always contains all seven protocols in constant order.

## data-plane-routes.ts

`PUBLIC_DATA_PLANE_ROUTES` has values of the form `{method, paths}`. Paths use Hono syntax. `:name{.+}` matches one or more characters and can span `/`.

| id | method | paths |
|---|---|---|
| `alphaSearch` | POST | `/alpha/search`, `/v1/alpha/search` |
| `openaiChatCompletions` | POST | `/v1/chat/completions`, `/chat/completions` |
| `openaiResponses` | POST | `/v1/responses`, `/responses` |
| `openaiResponsesCompact` | POST | `/v1/responses/compact`, `/responses/compact` |
| `openaiResponsesInputTokens` | POST | `/v1/responses/input_tokens`, `/responses/input_tokens` |
| `anthropicMessages` | POST | `/v1/messages`, `/messages` |
| `anthropicMessagesCountTokens` | POST | `/v1/messages/count_tokens`, `/messages/count_tokens` |
| `openaiResponsesWebSocket` | GET | `/v1/responses`, `/responses` |
| `geminiGenerateContentAction` | POST | `/v1/models/:modelAction{.+}`, `/v1beta/models/:modelAction{.+}` |
| `codexAlphaSearch` | POST | `/azure-api.codex/alpha/search` |
| `codexOpenAIResponses` | POST | `/azure-api.codex/responses` |
| `codexOpenAIResponsesCompact` | POST | `/azure-api.codex/responses/compact` |
| `codexOpenAIResponsesWebSocket` | GET | `/azure-api.codex/responses` |
| `codexOpenAIImagesGenerations` | POST | `/azure-api.codex/images/generations` |
| `codexOpenAIImagesEdits` | POST | `/azure-api.codex/images/edits` |
| `codexModels` | GET | `/azure-api.codex/models` |
| `models` | GET | `/v1/models`, `/models`, `/v1beta/models` |
| `geminiModel` | GET | `/v1beta/models/:modelId{.+}`, `/v1/models/:modelId{.+}` |
| `openaiEmbeddings` | POST | `/v1/embeddings`, `/embeddings` |
| `openaiCompletions` | POST | `/v1/completions`, `/completions` |
| `openaiImagesGenerations` | POST | `/v1/images/generations`, `/images/generations` |
| `openaiImagesEdits` | POST | `/v1/images/edits`, `/images/edits` |
| `openaiAudioSpeech` | POST | `/v1/audio/speech`, `/audio/speech` |
| `openaiAudioTranscriptions` | POST | `/v1/audio/transcriptions` |
| `cohereV1Rerank` | POST | `/v1/rerank` |
| `cohereV2Rerank` | POST | `/v2/rerank` |
| `jinaV1Rerank` | POST | `/jina/v1/rerank` |
| `voyageV1Rerank` | POST | `/voyage/v1/rerank` |
| `typesafeSystemOne` | POST | `/v1/systemone` |
| `openAiDecisions` | POST | `/v1/decisions` |
| `geminiDecisions` | POST | `/v1beta/decisions` |

## gateway-paths.ts

| Symbol | Value |
|---|---|
| `GATEWAY_PATH_PREFIXES` | `/api/`, `/auth/`, `/v1/`, `/v2/`, `/v1beta/`, `/jina/`, `/voyage/`, `/azure-api.codex/` |
| `GATEWAY_EXACT_PATHS` | `/api`, `/auth`, `/favicon.ico`, `/v1`, `/v2`, `/v1beta`, `/jina`, `/voyage`, `/azure-api.codex`, `/alpha/search`, `/completions`, `/chat/completions`, `/responses`, `/responses/compact`, `/messages`, `/messages/count_tokens`, `/embeddings`, `/models`, `/images/generations`, `/images/edits` |
| `GATEWAY_EXACT_PATH_SET` (internal) | Set of the preceding list |
| `VITE_PROXIED_GATEWAY_PATHS` | `GATEWAY_EXACT_PATHS` excluding `/responses/compact` and `/messages/count_tokens`, used only by the frontend development server |

`isGatewayPath(pathname)` checks for an exact list entry or any matching prefix. Matching is case-sensitive without decoding or trailing slash normalization.

## histogram-percentile.ts

`HistogramBucket` is `{lower, upper: number | null, count}`, where null means no upper bound.

`percentileFromBuckets(buckets, percentile)` follows these steps.

1. `total` is the sum of counts. Return null if it is zero or negative.
2. `rank = max(1, min(total, ceil(total × percentile − 1e-9)))`.
3. Sort stably by ascending `upper` with null last. Equal `upper` values retain input order.
4. Accumulate counts to find the first bucket satisfying `seen + count >= rank`. If `upper` is null, return `lower`. Otherwise return `lower + (upper − lower) × (rank − seen) / (count + 1)` using float64 operations in the stated order.
5. If no bucket qualifies, throw `Performance percentile rank exceeds the histogram count`. This can happen with fractional counts that put rank above the total or a NaN percentile.

## metrics-time.ts

| Symbol | Behavior |
|---|---|
| `METRICS_HOUR_MS` | 3600000 |
| `METRICS_DAY_MS` (internal) | 86400000 |
| `metricsHourBucketSizes` | `hour` 1, `2h` 2, `4h` 4, `6h` 6, `8h` 8, `12h` 12 |
| `metricsBucketGranularities` | The six keys above followed by `day`, `week`, `month`, `year`, `all` |
| `isMetricsHourlyBucket(bucket)` | Checks for one of the six hourly granularities |
| `isMetricsBucketGranularity(value)` | Checks for a named granularity or a match for `/^[1-9]\d*d$/` with a safe integer day count |
| `metricsBucketHours(bucket)` | Hourly granularities use the table values. `day` gives 24, `week` gives 168, and `Nd` gives N×24. Callers exclude `month`, `year`, `all` |
| `metricsBucketStart(hourMs, originMs, widthHours)` | `originMs + floor((hourMs − originMs) / width) × width`, rounding down before the origin |
| `metricsDayOrdinal(date)` | `Date.parse("${date}T00:00:00Z")` divided by milliseconds per day. Invalid dates yield NaN. Days beyond month end up to 31 roll over, so `2026-02-30` equals March 2 |
| `parseMetricsHour(hour)` | Require a match for `/^\d{4}-\d{2}-\d{2}T\d{2}$/` or throw `RangeError` with `Metrics timestamps must be UTC hours`. Parsing and reformatting must reproduce the input or throw `RangeError` with `Invalid metrics UTC hour`. Return milliseconds |
| `metricsHourKey(ms)` | Nonfinite values or misalignment with a whole hour throw `RangeError` with `Metrics timestamps must align to UTC hours`. Otherwise return the first 13 ISO characters. Outside years 0 through 9999, ISO uses a signed six-digit year, so the truncated string loses the hour format. Values outside the Date range throw `RangeError` with `Invalid time value` |
| `part(parts, type)` (internal) | Extract a formatter part, throwing `Timezone formatter omitted ${type}` if missing |

### `createMetricsBucket({bucket, timeZone?, timezoneOffsetMinutes, start?})`

At construction time, perform these checks.

1. Invalid granularity throws `RangeError` with `Invalid metrics bucket granularity`.
2. Resolve `timeZone` if supplied. Failure throws `RangeError` with `Invalid time zone specified: ${timeZone}`.
3. `Nd` requires `start`. Its absence throws `RangeError` with `Multi-day metrics buckets require the query start`. `start` is a UTC hour whose local date anchors the buckets. Invalid formatting propagates the `parseMetricsHour` error during construction. Other granularities ignore `start`.

The returned function maps a UTC hour key to a bucket key. `all` returns `all` without checking input. Other granularities first convert input to local `YYYY-MM-DDTHH` using zone rules when `timeZone` is present. Otherwise compute `utc − timezoneOffsetMinutes × 60000` and take the hour, rounding fractional-hour offsets down to the resulting whole hour. `timezoneOffsetMinutes` follows the JavaScript `getTimezoneOffset` sign convention, so UTC+8 uses -480.

| Granularity | Result |
|---|---|
| `hour` | Local hour. Repeated hours during daylight saving transitions share a key |
| `2h` through `12h` | Local date plus the two-digit hour rounded down to the interval, restarting at midnight each day |
| `day` | `YYYY-MM-DD` |
| `week` | Date of Monday in the containing week |
| `month`, `year` | `YYYY-MM`, `YYYY` |
| `Nd` | Start date obtained by rounding the local date down in N-day intervals relative to the origin. Dates before the origin use negative bucket indices |

Zone names are case-insensitive. Accepted inputs include IANA names and aliases such as `US/Pacific`, `EST`, and `Etc/GMT+5`, plus offsets like `+05:30` and `-0800`. `Local`, `UTC+1`, `+5`, `+24:00`, and the empty string are invalid. With a specified zone and a local year below 1000, the year lacks zero padding, shifting the extracted substrings. Actual data falls outside this range.

## metrics.ts

`PERFORMANCE_OPERATIONS` (internal) lists `chat`, `text_completion`, `embeddings`, `image_generation`, `image_edit`, `rerank`, `audio_transcription`, `decision`.

- `parsePerformanceOperation(value)` throws `TypeError` with `Invalid performance operation: ${JSON.stringify(value)}` for values outside the list.
- `currentHour()` returns the current UTC time as `YYYY-MM-DDTHH`.

`MeteredModelIdentity` is `{model, upstream, pricing: ModelPricing | null}`. `PerformanceMetricsContext` is `{keyId, model, upstream, operation, runtimeLocation}`.

## preferences.ts

| Field | Type | Default |
|---|---|---|
| `quotaDisplay` | `remaining`, `used` | `remaining` |
| `language` | `en`, `zh-Hans`, null (follow browser) | null |
| `uiTextEditor`, `mergeModelVariants`, `foldSmallSeries` | boolean | false |

`SUPPORTED_LANGUAGES` lists `en` and `zh-Hans`. `defaultUserPreferences` contains the defaults above. Internal helpers `isQuotaDisplay` and `isSupportedLanguage` check list membership.

`parseUserPreferences(value)` returns a copy of the defaults for null or undefined. Non-objects throw `preferences must be an object`. Omitted fields take defaults. Validation follows table order and all errors have type `TypeError`.

- `preferences.quotaDisplay is not one of remaining, used`
- `preferences.language is not one of en, zh-Hans, null`
- `preferences.${key} must be a boolean` (internal `parseBooleanPreference`)

Return an object with exactly five fields, ignoring unknown keys. Only `language` accepts null.

`serializeUserPreferences(preferences)` produces compact JSON. `parseStoredUserPreferences(raw, context)` reports `${context}: preferences is not valid JSON` for syntax errors and `${context}: ${original message}` for content errors, both as `TypeError` with cause. The text `null` yields defaults.

## Other small modules

| Symbol | Value or behavior |
|---|---|
| `SECONDS_PER_DAY`, `MILLISECONDS_PER_DAY`, `RETENTION_MAX_SECONDS` | 86400, 86400000, 315360000 |
| `SENSITIVE_HEADERS` | `api-key`, `authorization`, `cookie`, `proxy-authorization`, `set-cookie`, `x-api-key`, `x-goog-api-key` |
| `REDACTED_HEADER_VALUE` | `[redacted]` |
| `isSensitiveHeader(name)` | Check set membership after lowercasing without trimming |
| `WEB_SEARCH_BACKEND_NAMES` | `tavily`, `microsoft-web-iq`, `jina` |
| `WEB_SEARCH_BACKEND_NAME_SET` (internal) | Set of the preceding list |
| `isWebSearchBackendName(value)` | Check that value is a string in the set, excluding `disabled` |
| `assertWebSearchBackendName(value)` | Invalid values throw `TypeError` with `Invalid web search backend: ${String(value)}` |

In `WebSearchConfig`, `backend` accepts `disabled` or a listed name. `tavily`, `microsoftWebIq`, and `jina` each have shape `{apiKey}`. `passthroughOpenAiSearch` has shape `{enabled, upstreamId, model}`.

`RuntimeInfo` is `{kind: 'node' | 'cloudflare', runtimeLocation}`.

## usage-metrics.ts

### Upstream dimension

`usageUpstreamDimensionPrefix` is `upstream:`, `usageWithoutUpstreamDimensionValue` is `none`, and `tokenUsageUnattributedUserId` is 0.

- `usageUpstreamDimensionValue(upstream)` maps null to `none` and other values to `upstream:` followed by the id.
- `usageUpstreamFromDimensionValue(value)` maps `none` to null. A missing prefix throws `TypeError` with `Invalid Usage upstream dimension value: ${value}`. Otherwise return the suffix, which may be empty.

### Tokens and quantities

`TokenUsage` contains optional nonoverlapping counts plus optional `tier: string | null`. `UsageQuantities` partially maps billing metrics to decimal strings. The internal `TOKEN_METRIC_BY_USAGE_KEY` maps keys in this order.

| `TokenUsage` key | Metric |
|---|---|
| `input` | `input_tokens` |
| `input_cache_read` | `input_cache_read_tokens` |
| `input_cache_write` | `input_cache_write_tokens` |
| `input_cache_write_1h` | `input_cache_write_1h_tokens` |
| `input_image` | `input_image_tokens` |
| `output` | `output_tokens` |
| `output_image` | `output_image_tokens` |

The internal `INPUT_TOKEN_METRICS` contains `input_tokens`, `input_cache_read_tokens`, `input_cache_write_tokens`, `input_cache_write_1h_tokens`, `input_image_tokens`, and `input_audio_tokens`. It excludes `input_audio_seconds`.

| Function | Behavior |
|---|---|
| `tokenUsageQuantities(tokens)` | In table order, convert defined counts via JavaScript strings to canonical decimals with label `token usage ${key}`. Ignore tier. Accept negatives and fractions. NaN and Infinity throw decimal parsing errors |
| `usageMetrics(quantities, rates)` | In `BILLING_METRICS` order, generate `{metric, quantity, unitPrice}` for each metric with a quantity. Missing rates yield null unitPrice |
| `usageMetricRows(record)` | Validate each row as below and return the original array reference |
| `sumInputTokenQuantities(quantities)` | Convert `INPUT_TOKEN_METRICS` quantities to numbers and sum using float64. Return null if all are missing |
| `outputTokenQuantity(quantities)` | Numeric value of `output_tokens` or null if absent |
| `mergeUsageQuantities(entries)` | Use exact decimal addition per metric. Result keys follow first occurrence. Values appearing only once pass through unchanged without validation |

`usageMetricRows` checks each row. Duplicate metrics throw `Error` with `Duplicate usage metric: ${metric}`. The quantity must be a nonnegative decimal (label `usage metric ${metric} quantity`) in canonical form. Noncanonical values throw `TypeError` with `usage metric ${metric} quantity must be canonical: ${JSON.stringify(quantity)}`. Apply the same checks to non-null unitPrice with label `usage metric ${metric} unit price`.

## Response and record types

| Type | Fields |
|---|---|
| `UsageMetricRecord` | `metric`, `quantity`, `unitPrice: decimal \| null` |
| `UsageRecord` | `keyId`, `model`, `upstream: string \| null`, `hour`, `pricingSelector`, `requests`, `metrics` |
| `UsageOverviewRecord` | `group`, `requests`, `metrics [{metric, quantity}]`, `cost: decimal \| null` |
| `UsageOverviewFilters` | `keyIds`, `userIds`, `models`, `upstreams` |
| `UsageOverviewResult` | `firstHour`, `lastHour`, `axes` (keys `keyId`, `userId`, `model`, `upstream`, `none`), `dimensionValues {keyIds, userIds, models, upstreams}` |
| `WebSearchUsageRecord` | `backend`, `keyId`, `action: 'search' \| 'fetch_page'`, `hour`, `requests` |
| `DisplayUsageRecord`, `DisplayUsageByUserRecord` | `keyId` or `userId`, plus `model`, `hour`, `requests`, `metrics`, `cost` |
| `DisplayWebSearchUsageByKeyRecord`, `DisplayWebSearchUsageByUserRecord` | `backend`, `keyId` or `userId`, `hour`, `requests` |
| `TokenUsageByKeyResponse`, `SearchUsageByKeyResponse` | `view: 'self-by-key'`, `records` (also containing `keyName` and `keyCreatedAt`), `keys` |
| `TokenUsageByUserResponse`, `SearchUsageByUserResponse` | `view: 'all-by-user'`, `records`, `users` |
| `TokenUsageOverviewBucket` | `bucket`, `start`, `end`, `axes`, `dimensionValues` |
| `MonitoringOverviewScope` | `actorId`, `ownedKeyIds`, `visibility: 'owned-keys' \| 'all' \| {userIds, upstreamIds}` |
| `MonitoringOverviewSnapshot<B>` | `cursor`, `reset`, `start`, `end`, `buckets: B[]`, `scope`, `metadataVisibility {complete, userIds, upstreamIds}`, `users [{id, username}]`, `upstreams [{id, name, hue}]`, `keys [{id, name, createdAt}]` |
| `PerformanceDimensions` | `PerformanceMetricsContext` plus `hour` |
| `PerformanceSample` | dimensions plus `ttftMs`, optional `tpotUs`, `success` |
| `PerformanceBucketRow` | `metric: 'ttft_ms' \| 'tpot_us'`, `lower`, `upper: number \| null`, `count` |
| `PerformanceMetricsRecord` | dimensions plus `requests`, `ttftSamplesOk`, `errorsWithOutput`, `errorsNoOutput`, `neutral`, `tpotSamples`, `ttftMsSum`, `tpotUsSum`, `buckets`. The four counts from ttftSamplesOk through neutral are mutually exclusive and sum to requests. `tpotSamples` counts a subset of the first two combined |
| `PerformanceDisplayRecord` | `bucket`, `group`, `requests`, `errors`, `ttftSamples`, `tpotSamples`, `neutral`, plus `ttftMsP50`, `P95`, `P99` and `tpotUsP50`, `P95`, `P99` (number or null) |
| `PerformanceOverviewFilters` | `keyIds`, `userIds`, `models`, `upstreams`, `operations`, `runtimeLocations` |
| `PerformanceOverviewResult` | `series`, `axes` (keys `none`, `keyId`, `userId`, `model`, `upstream`, `operation`, `runtimeLocation`), `dimensionValues {models, upstreams, operations, runtimeLocations, userIds, keyIds}` |
| `PerformanceSliceRecord` | The display record's `group` and five counts, plus `buckets` |
| `PerformanceQuerySlice` | `firstHour`, `lastHour`, `rows`, optional `total`, `dimensionValues` |
| `PerformanceSliceRow` | `group` and five counts, plus `ttft` and `tpot` (each an array of `[edge index, count]`) |
| `PerformanceSlice` | `bucket`, `start`, `end`, `rows`, optional `total`, `dimensionValues` |
| `PerformanceSlicesResponse` | Snapshot of slices plus `edges` (mapping each metric to an array of `[lower, upper \| null]`), optional `globalSummary` |
| `UpstreamMetricRecord` | Metric identity plus `upstreamId`, `value`, `timestamp` |
| `SerializedProxyRecord` | `id`, `name`, `url`, `created_at`, `updated_at`, `dial_timeout_seconds: number \| null` |
| `SerializedBackoffRow` | `proxy_id`, `upstream_id`, `upstream {id, name, kind, hue}`, `fail_count`, `expires_at`, `last_error: string \| null`, `last_error_at: number \| null` |

### Public model responses

`PublicModel` satisfies both OpenAI and Anthropic list formats.

| Field | Description |
|---|---|
| `id`, `object: 'model'`, `type: 'model'`, `display_name` | Required |
| `owned_by`, `created`, `created_at` | Optional |
| `limits`, `kind`, `endpoints`, `opaqueBlobCompatibilityScope` | Required. `endpoints` is the union of native support across upstreams |
| `pricing`, `generation` | Optional |
| `aliasedFrom {selection, targets}` | Alias rows only. The control plane includes all targets and the data plane includes only those reachable by the caller |
| `unlisted: true` | Present only for addressable unlisted rows. Never emits false |

`PublicModelsResponse` is `{object: 'list', has_more: false, first_id: string | null, last_id: string | null, data}`.
