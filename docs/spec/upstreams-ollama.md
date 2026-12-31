# upstreams/ollama

Connect to any Ollama-compatible service, including hosted ollama.com and self-hosted daemons. This specification covers `upstreams/ollama/{shared,runtime,control-plane}`.

Authentication uses a single optional static API key without login or token refresh. This module never retries failed requests.

`src/index.ts` only re-exports symbols.

Dependencies

- `upstreams/core/runtime`: stages and spaces (`upstreams-core-stages.md`), `fetchUpstreamModels`, `recordUpstreamMetrics`, `runScheduledUsageRefresh` and `createUpstreamRuntimeRepo` (`upstreams-core-services.md`).
- `upstreams/core/shared`: `modelsField`, `publicModelId`, `kindForEndpoints`, `resolveEffectiveOptions`, `createSnapshotConfigReader`, `joinBaseAndPath`, `requireDecisionTarget`, `quotaPercentDisplay`, `resolveUpstreamMetricDisplaySeries`, `upstreamMetricAxisPriority`.
- `upstreams/core/control-plane`: `defineUpstreamControlPlaneRegistration`, `recordOnlyBody`, `resolveControlPlaneFetcher`, `upstreamErrorMessage`, `upstreamModelSchema`, `cloneValue`, `hasSecret`.
- `libs`: `tokenBasePricing`, `toCompactPayloadShape`, `serializeModelFieldOpenAIAudioTranscriptionRequest`, `DEFAULT_DECISION_PATHS`, `serializeDecisionRequest`, `secret`, `compose`, `defineStep`.
- `gateway`: `getRepo`, `getRuntimeLocation`, `userFromContext`, `zValidator`.

JavaScript behavior includes WHATWG `URL` parsing, `Date.parse`, own-property enumeration order, UTF-16 slicing, the `trim` whitespace set, native `JSON.parse` error text and object spread key order.

Three vendors share the same object spread rules for request bodies. In `{...a, k: v}`, if a already has k, replace its value in place. Otherwise append k at the end.

## 1. Vectors

Shared, runtime and control plane vectors share the directory `internal/upstreams/ollama/testdata/vectors/`. `vertex` and `kimi-code` also use the formats in this section.

| File | Format |
|---|---|
| `scenario-<op>.json`, `scenario-arm-probes.json` | [upstreams-core-scenarios.md](upstreams-core-scenarios.md) with `pipeline` naming the operation |
| `calls-<function>.json` | Section 1.1 |
| `route-usage.json` | Section 1.2 |
| `stagePorts.json` | Stage ports as described in `upstreams-core-stages.md` |
| `constants.json` | Constants listed by `name`. Registration entries list `kind`, `catalogMode`, pipeline names and presence of each optional member. Control plane registration entries list member names |
| `<schema>.json` | See `zod-behavior.md` for the result format |
| Other `<function>.json` | Format of [README](README.md) |

Three additional conventions apply.

- Scenarios and call steps may include `logs` for warnings emitted by the default log sink or console. Each entry is an argument list. Pipeline logs use `[message, {stage, …fields}]`.
- Match scenario exchanges carrying `url` by URL. Match remaining exchanges to remaining requests in order. The `http.request` index always identifies the exchange's list position. Detached probes run concurrently with each other and with response stream reads. Compare probe `http.request`, `repo.*` and `logs` by contents only, ignoring relative order among them and with `item`. When several probes write state, compare only the state of the last `repo.saveState` and the write count.
- Treat the in-process cache as empty at the start of every scenario in every file. Each vector scenario uses a distinct upstream ID, so tests need no actual cache clearing.

### 1.1 Call scenarios

A scenario describes a sequence of function calls involving the repo and fetcher.

| Field | Meaning |
|---|---|
| `upstreams` | Initial records mapping IDs to `UpstreamRecord` plus `version`, empty by default |
| `saveStateError` | When present every `saveState` fails with `Error(that text)` |
| `metricError` | When present every metric write fails with `Error(that text)` but still appears in the trace |
| `steps` | Calls executed in order |
| `finalStates` | State of each record after all steps |

Steps

| Field | Meaning |
|---|---|
| `call`, `input` | Function name and named arguments |
| `nowMs` | Wall clock at step start, default `1800000000000` |
| `parallel` | Number of concurrent calls with identical input, with results in `expect.results` |
| `abort: "start"` | Caller signal already aborted before invocation with reason `Error("client gone")` |
| `exchanges` | Match by `url` and consume same-URL entries in list order. Exhaust the list exactly |
| `expect` | `result` or `error`, `requests`, `trace`, `logs?` |

Each exchange is `{url, response: {status, headers, body}}` or `{url, error}` with body and error semantics from core scenarios. Two more fields take effect before replying. `advanceMs` advances the clock and `reconfigure` replaces specified records to simulate config changes during a request.

`requests` entries are `{url, method, headers, body?}`. Compare concurrent requests within a step as sets. Traces use core scenario `repo.*` events. `http.request` and `http.cancelBody` take the URL as argument. `fetcher` indicates fetcher acquisition. `AggregateError` also has an array `errors`.

### 1.2 Route scenarios

One `POST /api/upstreams/{kind}/usage`.

| Field | Meaning |
|---|---|
| `body` | Raw request body. `contentType: null` omits content type, which otherwise defaults to `application/json` |
| `accessError` | Return value of `fullUpstreamActionError`, default null |
| `upstreams`, `exchanges`, `nowMs`, `finalStates` | As in section 1.1 |
| `expect` | `status`, `contentType`, `body` (text compared byte for byte), `requests`, `trace` |

`RUNTIME_LOCATION` is `hkg` and the proxy table is empty.

## 2. shared/account-usage.ts

`OllamaUsageData` is `{usage, balance}`, containing the respective response bodies from `/api/usage` and `/api/balance` persisted unchanged.

`readOllamaAccountUsage(value)` validates and returns `OllamaAccountUsage`.

| Field | Contents |
|---|---|
| `included` | `{kind: "credits", balanceUsd, allowanceUsd, from, until}` or `{kind: "legacy", session, weekly}` with windows `{remainingPercent, resetsAt}` |
| `purchasedBalanceUsd` | Number, possibly negative |
| `activity` | `{range, scope, from, until, usageUsd}` where `usageUsd` may be null |

Read in table order and throw on the first error. Paths start with `Ollama `.

| Order | Path | Validation |
|---|---|---|
| 1 | `account usage`, `balance`, `balance.included` | object |
| 2 | `balance.included` | See below |
| 3a | `balance.included.period` | object |
| 3a | `balance.included.balance_usd`, `.allowance_usd` | number |
| 3a | `balance.included.period.from`, `.until` | timestamp |
| 3b | `balance.included.session` then `.weekly` | window |
| 4 | `balance.purchased`, `usage`, `usage.totals` | object |
| 5 | `usage.totals.request_count` | Number, then require a nonnegative safe integer or throw `RangeError`: `Ollama usage.totals.request_count must be a nonnegative integer` |
| 6 | `balance.purchased.balance_usd` | number |
| 7 | `usage.range`, `usage.scope` | string |
| 8 | `usage.from`, `usage.until` | timestamp |
| 9 | `usage.totals.usage_usd` | Missing gives null. Any supplied value including null must pass number validation |

Step 2 inspects own keys of `included`. Presence of `balance_usd` indicates credits (3a). Presence of `session` or `weekly` indicates legacy (3b). Both or neither throw `TypeError`: `Ollama balance.included must describe either credits or legacy limits`. A key with undefined value counts as present. Ignore plan name and unknown keys.

| Function | Condition | Error (`TypeError` unless specified) |
|---|---|---|
| `object(value, path)` | Non-null, non-array object | `{path} must be an object` |
| `number(value, path)` | Finite number | `{path} must be a finite number` |
| `string(value, path)` | Nonempty string without trimming | `{path} must be a nonempty string` |
| `timestamp(value, path)` | Apply `string` then require finite `Date.parse`. Return original text | `{path} must be a timestamp` |
| `window(value, path)` | Object with numeric `remaining_percent` in the inclusive range 0–100 and timestamp `resets_at` | Out of range: `RangeError`: `{path}.remaining_percent must be between 0 and 100` |

`Date.parse` accepts formats beyond ISO, including `Oct 4 2026` and `1`. See vectors.

## 3. shared/upstream-metrics.ts

`ollamaMetrics(body)` calls `readOllamaAccountUsage` first, then emits in order.

| Condition | Name | Labels | Value |
|---|---|---|---|
| credits | `balance.usd` | `{source: "included"}` | `balanceUsd` |
| credits | `allowance.usd` | `{source: "included"}` | `allowanceUsd` |
| legacy | `quota.remaining_percent` | `{window: "session"}` then `{window: "weekly"}` | `remainingPercent` |
| Always | `balance.usd` | `{source: "purchased"}` | `purchasedBalanceUsd` |
| Non-null `usageUsd` | `activity.cost_usd` | `{range}` | `usageUsd` |

For `resolveUpstreamMetricDisplay(identity, options)` the table omits the key prefix `monitoring.upstreams.series.`.

| Identity | `name` | `labelKey` | Priority | Other |
|---|---|---|---|---|
| `quota.remaining_percent` with `window` equal to `session` | `session` | used: `sessionUsage`, otherwise `sessionRemaining` | `subscriptionQuota` | `windowSeconds: null` |
| As above with other string `window` | Original window | used: `usage`, otherwise `remaining` | `subscriptionQuota` | `windowSeconds: 604800` |
| `activity.cost_usd` with string `range` | `cost_{range}` | `24h`: `past24HoursCost`, `7d`: `past7DaysCost`, otherwise `past30DaysCost` | `activityCost` | `form: area` |
| `balance.usd` with `source` equal to `included` | `included` | `includedBalance` | `includedBalance` | `form: line` |
| `balance.usd` with `source` equal to `purchased` | `purchased` | `purchasedBalance` | `purchasedBalance` | `form: line`, `emptyValue: 0` |
| `allowance.usd` with `source` equal to `included` | `included_allowance` | `includedAllowance` | `entitlement` | `form: line` |
| Otherwise | Return null | | | |

The two quota rows use `quotaPercentDisplay(options, "remaining", …)` with `form` set to `area` and `emptyValue` to null. For other rows `unit` is `usd`, `windowSeconds` is null, `emptyValue` defaults to null unless specified and `toDisplayValue` is the identity function. “used” means `options.quotaDisplay === "used"`.

`resolveUpstreamMetricDisplays(samples, options)` passes the preceding function to core's `resolveUpstreamMetricDisplaySeries`.

## 4. runtime/config.ts

`OllamaUpstreamConfig`:

| Field | Meaning |
|---|---|
| `baseUrl` | string |
| `apiKey?` | Required for ollama.com and usually absent for self-hosted daemons |
| `cloudUsage` | Operator declaration of Ollama Cloud account status and usage collection, independent of baseUrl |

All errors are `Error`. The table omits prefix `Malformed ollama upstream config: `.

`parseOllamaUpstreamConfig(config)` proceeds in order.

| Step | Function | Rule | Error |
|---|---|---|---|
| 1 | `isRecord` | Config must be an object | `config must be an object` |
| 2 | `apiKeyField` | Treat undefined, null and blank strings as absent. Otherwise return the trimmed value | Non-string: `apiKey must be a string` |
| 3 | `baseUrlField` | Apply `nonEmptyStringField(value, "baseUrl")` then trim. Require parsing by `URL` and protocol `http:` or `https:`. Return original trimmed text without normalization | `baseUrl must be a non-empty string`, `baseUrl must be an http(s) URL` |
| 4 | `cloudUsageField` | Undefined and null give false | Non-boolean: `cloudUsage must be a boolean` |

Return `{baseUrl, apiKey?, cloudUsage}` and drop unknown keys. `nonEmptyStringField` requires a string nonempty after trimming and returns the original value.

| Symbol | Behavior |
|---|---|
| `assertOllamaUpstreamRecord(record)` | Kind mismatch throws `Error`: `Expected ollama upstream record, got {kind}`. Otherwise return a shallow copy with parsed config |
| `parseOllamaConfigFromSnapshot` | `createSnapshotConfigReader("ollama", parseOllamaUpstreamConfig)` cached by snapshot identity. Kind mismatch gives `TypeError` with the same text |
| `validateOllamaManualModels(value)` | Treat undefined and null as `[]`. Apply `modelsField(…, "ollama")`. If any declared or endpoint-inferred kind is `rerank` report `rerank models require a custom upstream`. Any entry with `decisionTarget` produces `decision target is not configurable on this upstream`. Check all models for rerank first |

## 5. runtime/state.ts

`OllamaUpstreamState` persists in upstream state.

| Field | Contents |
|---|---|
| `usageProbe` | null or `{attemptedAt, observation, error}`. `attemptedAt` updates even on failure for debounce. `observation` retains the last successful `{fetchedAt, data: OllamaUsageData}` across failures. `error` holds the latest failure text and resets to null on success |
| `account` | null or `{fetchedAt, plan, name, email}` with the last three values nullable |

All times use Unix milliseconds.

`assertOllamaUpstreamState(value)` validates according to the table and returns undefined. Reject unlisted object keys. At each level check keys before values. Errors are `TypeError`.

| Function | Rule | Message |
|---|---|---|
| `assertClosedObject(value, where, allowed)` | Non-null, non-array object with all keys in allowed | `{where} must be a plain object`, `{where} has unexpected key '{key}'` (first) |
| `assertUnixMs(value, where)` | Finite number | `{where} must be a finite number` |
| `assertOptionalString(value, where)` | null, undefined or string | `{where} must be a string` |
| `assertOllamaUsageProbeEntry` | `attemptedAt`. Validate `observation` when nonempty. `error` is an optional string | |
| `assertOllamaUsageObservation` | `fetchedAt`, then `readOllamaAccountUsage(data)` with errors propagated unchanged | |
| `assertOllamaAccountEntry` | `fetchedAt`. `plan`, `name` and `email` are optional strings | |

Allowed keys

| Constant | Keys | where |
|---|---|---|
| `ALLOWED_STATE_KEYS_MAP` | `usageProbe`, `account` | `OllamaUpstreamState` |
| `ALLOWED_PROBE_KEYS_MAP` | `attemptedAt`, `observation`, `error` | `OllamaUpstreamState.usageProbe` |
| `ALLOWED_OBSERVATION_KEYS_MAP` | `fetchedAt`, `data` | `OllamaUpstreamState.usageProbe.observation` |
| `ALLOWED_ACCOUNT_KEYS_MAP` | `fetchedAt`, `plan`, `name`, `email` | `OllamaUpstreamState.account` |

Field paths use `{where}.{field}`. `usageProbe` precedes `account`.

- `emptyOllamaUpstreamState()` returns a new object with both fields null.
- `readOllamaUpstreamState(raw)` maps null and undefined to empty state. Otherwise validate and reconstruct, filling missing optional fields with null. `observation` retains its original reference.

## 6. runtime/fetch.ts

`ollamaFetchInternal(config, path, init, fetcher)` handles HTTP for catalog and probes. Inference requests bypass it.

1. Construct headers with Web `Headers` so names go out lowercase and sorted.
2. When `apiKey` exists set `authorization: Bearer {apiKey}`, overriding supplied values.
3. For truthy `init.body` set `content-type: application/json`, overriding supplied values.
4. Request `joinBaseAndPath(baseUrl, path)`.

| Function | Path |
|---|---|
| `ollamaFetchTags` | `/api/tags` |
| `ollamaFetchShow` | `/api/show` |
| `ollamaFetchUsage` | `/api/usage` |
| `ollamaFetchBalance` | `/api/balance` |
| `ollamaFetchMe` | `/api/me` |

Omit signal and User-Agent.

## 7. runtime/fetch-models.ts

`fetchOllamaCatalog(config, fetcher)` returns `{data: OllamaRawModel[]}`.

1. Run `GET /api/tags` through `fetchUpstreamModels(…, parseTagsResponse)`. Failure gives `UpstreamModelsUnavailableError` with shape defined by core.
2. Call `fetchShowForTag` concurrently for each tag and wait for all to settle. Drop tags that fail or return null without affecting others. Preserve tag order.

`OllamaRawModel` contains `id` (tag name and request model ID), `modifiedAt?` (seconds), `capabilities` (set of strings) and `contextLength?`.

| Function | Behavior |
|---|---|
| `parseTagsResponse(value)` | Return null for non-objects or non-array `models`. Apply `parseTagEntry` per entry and skip nulls |
| `parseTagEntry(value)` | Return null for non-objects or unless `name` is a nonempty string. If `modified_at` is a nonempty string parseable by `Date.parse` set `modifiedAt` to milliseconds divided by 1000 and rounded down |
| `fetchShowForTag(config, fetcher, tag)` | `POST /api/show` with body `{"name":"{name}"}`. On non-2xx run `discardResponseBody` then return null. Invalid JSON also returns null. Otherwise `parseShowResponse` |
| `parseShowResponse(id, modifiedAt, value)` | Return null for non-objects. For array `capabilities` collect distinct nonempty strings, otherwise use an empty set. For object `model_info` read context length |
| `findArchSuffixedNumber(modelInfo, suffix)` | Iterate in own-property order, skipping keys starting with `general.`. Return the first entry whose key ends in the suffix (`.context_length`) and whose value is a positive finite number. Continue past invalid values and return undefined on no match |
| `discardResponseBody(response)` | Cancel the unread body and ignore failures |
| `isRecord`, `optionalNumberField`, `optionalStringField` | Object, finite number or undefined, nonempty string or undefined, respectively |

Prefixes in `model_info` vary by architecture, for example `gptoss.` and `kimi-k2.`, so match only the suffix.

## 8. runtime/models.ts and generation-from-raw.ts

`getOllamaModels(record, {fetcher, manualModels = []})` validates the record, fetches the catalog, drops automatic entries whose IDs appear in `manualModels[].upstreamModelId` and returns manual models before automatic models. Catalog failure fails the entire operation. Keep duplicate public IDs across the two groups.

`finalizeOllamaModels(catalog, options)` generates automatic entries.

| Field | Value |
|---|---|
| `id`, `upstreamModelId`, `upstreamData` | raw id |
| `owned_by` | `ollama` |
| `limits` | With `contextLength` use `{max_context_window_tokens}`, otherwise `{}` |
| `endpoints` | See below |
| `kind` | `kindForEndpoints(endpoints)` |
| `options` | `OLLAMA_DEFAULT_OPTIONS` overlaid with `record.optionOverrides` |
| `opaqueBlobCompatibilityScope` | `{bindToUpstream: true}` |
| `decisionTarget` | Decision only: `{protocol: "typesafe-systemone"}` |
| `created` | `modifiedAt` when present |
| `pricing` | `pricingForOllamaModelId(id)` when non-null |
| `generation` | Only for generation when `generationFromOllamaRaw` produces a result |

Select endpoints by capability using the first match.

| Capability | Constant | Endpoints |
|---|---|---|
| `embedding` | `EMBEDDING_ENDPOINTS` | `openaiEmbeddings` |
| `decision` | `DECISION_ENDPOINTS` | `decision` |
| Otherwise | `GENERATION_ENDPOINTS` | `openaiCompletions`, `openaiChatCompletions`, `openaiResponses`, `anthropicMessages` |

`/api/show` omits transcription capabilities, so transcription models require manual configuration.

`generationFromOllamaRaw(raw)`: with `vision` set `modalities` to `{input: ["text","image"], output: ["text"]}`. With `thinking` set `reasoning` to `{effort: {supported: ["low","medium","high"], default: "medium"}}`. Return undefined in the absence of both.

`projectOllamaManualModels(record, manualModels)` validates the record before projecting each entry.

| Field | Value |
|---|---|
| `id` | `publicModelId(model)` |
| `upstreamModelId`, `upstreamData` | `model.upstreamModelId` |
| `limits` | Copy, defaulting to `{}` |
| `endpoints`, `kind` | Configured value and endpoint-inferred kind respectively, ignoring declared kind |
| `options` | Defaults overlaid with record options then model options |
| `opaqueBlobCompatibilityScope` | Configured value, default `{bindToUpstream: true}` |
| `decisionTarget` | Always `{protocol: "typesafe-systemone"}` for decision |
| `display_name` | Include when present, even an empty string |
| `pricing` | Configured value, otherwise `pricingForOllamaModelId(upstreamModelId)`. Omit if both absent |
| `generation` | Only when configured for generation |

Leave `owned_by` and `created` unset.

## 9. runtime/pricing.ts

`pricingForOllamaModelId(modelId)` looks up the full case-sensitive ID including any tag suffix and returns null on a miss. `PRICING_BY_MODEL` spreads `STANDARD_PRICING` then `NOTIONAL_PRICING`. All IDs in each row share one `tokenBasePricing(rates)` result. See `pricingForOllamaModelId.json` for all keys and converted results.

Prices are USD per million tokens with columns `input_tokens`, `input_cache_read_tokens` and `output_tokens`. Blanks indicate absent values.

`STANDARD_PRICING` (prices published by Ollama)

| id | input | cache read | output |
|---|---|---|---|
| `deepseek-v4.1-flash`, `deepseek-v4.1-flash:cloud` | 0.30 | 0.006 | 1.20 |
| `clef`, `clef:cloud`, `clef:27b`, `clef:27b-cloud` | 0.24 | | |
| `kimi-k3.1-pro`, `kimi-k3.1-pro:cloud` | 2.00 | 0.20 | 10.00 |
| `mimo-v2.6-flash`, `mimo-v2.6-flash:cloud` | 0.14 | 0.0028 | 0.28 |
| `mimo-v2.6-pro`, `mimo-v2.6-pro:cloud` | 0.435 | 0.0036 | 0.87 |
| `minimax-m3.1-flash`, `minimax-m3.1-flash:cloud` | 0.15 | 0.015 | 0.60 |
| `muse-spark-open`, `muse-spark-open:cloud` | 1.25 | 0.15 | 4.25 |
| `deepseek-v4-pro`, `deepseek-v4-pro:0813`, `deepseek-v4-pro:cloud`, `deepseek-v4-pro:0813-cloud` | 1.32 | 0.044 | 3.96 |
| `gemma4`, `gemma4:31b`, `gemma4:cloud`, `gemma4:31b-cloud` | 0.14 | 0.05 | 0.40 |
| `glm-5.2`, `glm-5.2:cloud` | 1.40 | 0.26 | 4.40 |
| `glm-5.3`, `glm-5.3:cloud` | 1.40 | 0.26 | 4.40 |
| `glm-5.3-flash`, `glm-5.3-flash:cloud` | 0.15 | 0.03 | 0.50 |
| `gpt-oss:120b`, `gpt-oss:120b-cloud` | 0.15 | 0.014 | 0.60 |
| `gpt-oss:20b`, `gpt-oss:20b-cloud` | 0.07 | 0.035 | 0.30 |
| `kimi-k3`, `kimi-k3:cloud` | 3.00 | 0.30 | 15.00 |
| `kimi-k2.7-code`, `kimi-k2.7-code:cloud` | 0.95 | 0.19 | 4.00 |
| `kimi-k2.6`, `kimi-k2.6:cloud` | 0.95 | 0.16 | 4.00 |
| `minimax-m3`, `minimax-m3:cloud` | 0.60 | 0.12 | 2.40 |
| `minimax-m2.7`, `minimax-m2.7:cloud` | 0.30 | 0.06 | 1.20 |
| `mistral-large-4`, `mistral-large-4:cloud` | 0.70 | 0.07 | 2.10 |
| `mistral-large-3`, `mistral-large-3:675b`, `mistral-large-3:675b-cloud` | 0.50 | | 1.50 |
| `nemotron-3-nano:30b`, `nemotron-3-nano:30b-cloud` | 0.06 | | 0.24 |
| `nemotron-3-super`, `nemotron-3-super:cloud` | 0.015 | 0.015 | 0.60 |
| `nemotron-3-ultra`, `nemotron-3-ultra:cloud` | 0.10 | 0.10 | 3.00 |

`NOTIONAL_PRICING` (reference prices from equivalent APIs for models without published Ollama prices)

| id | input | cache read | output |
|---|---|---|---|
| `qwen3-coder:480b` | 0.3 | | 1.0 |
| `qwen3-coder-next` | 0.3 | | 1.5 |
| `qwen3.5:397b` | 0.6 | | 3.6 |
| `deepseek-v3.1:671b` | 0.56 | 0.07 | 1.68 |
| `deepseek-v3.2` | 0.28 | 0.028 | 0.42 |
| `deepseek-v4-flash`, `deepseek-v4-flash:0731` | 0.14 | 0.0028 | 0.28 |
| `glm-4.7` | 0.6 | 0.11 | 2.2 |
| `glm-5` | 1.0 | 0.2 | 3.2 |
| `glm-5.1` | 1.4 | 0.26 | 4.4 |
| `kimi-k2.5` | 0.55 | 0.1 | 2.9 |
| `minimax-m2`, `minimax-m2.1`, `minimax-m2.5` | 0.3 | 0.03 | 1.2 |
| `devstral-2:123b` | 0.4 | 0.04 | 2.0 |
| `ministral-3:3b` | 0.1 | 0.01 | 0.1 |
| `ministral-3:8b` | 0.15 | 0.015 | 0.15 |
| `ministral-3:14b` | 0.2 | 0.02 | 0.2 |
| `rnj-1:8b` | 0.15 | | 0.15 |
| `gemini-3-flash-preview` | 0.5 | 0.05 | 3.0 |

## 10. runtime/defaults.ts and registration.ts

`OLLAMA_DEFAULT_OPTIONS`:

| Option | Value |
|---|---|
| `vendorDialect` | `standard` |
| `usageCachedTokensAccounting` | `auto` |
| `onClientDisconnect` | `cancel` |
| `stripPromptCacheKey`, `emptyToolsToolChoiceNone` | false |
| `instructionRole` | `preserve` |
| `inlineSystem` | `keep` |
| `openaiChatCompletionsCustomTools`, `openaiResponsesCompaction`, `openaiResponsesWebSearch`, `openaiResponsesImageGeneration`, `openaiResponsesCollaboration`, `openaiResponsesCustomTools`, `anthropicMessagesWebSearch`, `geminiGenerateContentWebSearch`, `geminiGenerateContentUrlContext` | `shim` |
| `openaiResponsesAgentMessages`, `openaiResponsesStandaloneToolOutput` | `native` |
| `openaiResponsesNullUnresolvedFunctionCallNamespace`, `anthropicMessagesStripBillingAttribution` | true |
| `openaiResponsesStore` | `force-false`. Ollama ignores `previous_response_id`, so stateful resumption would lose history |
| `openaiResponsesPersistentEffort` | `{preset: "off"}` |

`ollamaUpstreamRegistration` sets `kind` to `ollama` and `catalogMode` to `hybrid` and includes `defaultOptions`, `pipelines` (`ollamaPipelines`), `getModels` (`getOllamaModels`), `projectManualModels` (`projectOllamaManualModels`) and `runScheduledTask` (`runOllamaScheduledTask`). `sameRemoteConnection(previous, next)` parses both configs and returns true if both `baseUrl` and `apiKey` match. Ignore `cloudUsage` and treat a trailing `/` as significant.

## 11. runtime/pipelines/index.ts

`ollamaPipelines` registers eight operations. Each pipeline is named `ollama:{slug}` with build stage `ollama:{slug}:build-http-request` (created by `buildOllamaHttpRequest`, reading config from the snapshot first). Request and response keys follow shared core specifications.

Stages from outermost inward are build, `attachAnthropicBetaHeaderStage` (both Anthropic operations only), decode, `ollamaArmProbesStage`, `readHttpResponseStage` and `sendHttpStage`. `anthropicMessagesCountTokens` omits `ollamaArmProbesStage`. Decode uses `createDecodeProtocolResponseStage(op)` and `openaiResponses` is `createDecodeOpenAIResponsesStage()`.

All requests use `POST` with URL `joinBaseAndPath(baseUrl, path)`.

| op | path | JSON body |
|---|---|---|
| `openaiChatCompletions` | `/v1/chat/completions` | `{...renameOutputCap(payload), stream: true, model}` |
| `openaiResponses`, generate | `/v1/responses` | `{...payload, stream: true, model}` |
| `openaiResponses`, compact | `/v1/responses/compact` | `{...toCompactPayloadShape(payload), model}` |
| `anthropicMessages` | `/v1/messages` | `{...payload, stream: true, model}` |
| `anthropicMessagesCountTokens` | `/v1/messages/count_tokens` | `{...payload, model}` |
| `openaiCompletions` | `/v1/completions` | `{...payload, model}`, retaining the client value of `stream` |
| `openaiEmbeddings` | `/v1/embeddings` | `{...payload, model}` |
| `openaiAudioTranscriptions` | `/v1/audio/transcriptions` | multipart: `serializeModelFieldOpenAIAudioTranscriptionRequest(payload, model)` |
| `openaiAudioSpeech` | `/v1/audio/speech` | JSON with the upstream model ID |
| `decision` | `target.path`, default `DEFAULT_DECISION_PATHS[target.protocol]` (`/v1/systemone`) | `serializeDecisionRequest(target.protocol, model, payload)`. Throw without a target |

`model` is `model.upstreamModelId`.

`ollamaHeaders(config, bodyKind = "json")` returns all outbound headers. Never forward client headers. With apiKey use `authorization` (Secret, `Bearer {apiKey}`). For bodyKind `json` also add `content-type: application/json`. Serialization supplies multipart content type. A later stage adds Anthropic `anthropic-beta`.

`renameOutputCap(payload)`: when `max_completion_tokens` exists (including null) and `max_tokens` is absent, delete the former and append `max_tokens` with the same value without mutating the original payload. If `max_tokens` exists (including null) return unchanged and send both fields when present. Ollama reads only `max_tokens`.

## 12. runtime/pipelines/stages/arm-probes.ts

`ollamaArmProbesStage` is a step named `ollama:arm-probes` reading only request `upstream` and response `outbound.http.framed` without modifying either. Parse config, call `next` and then use `shouldArmOllamaProbes(framed)` to decide whether to schedule a probe.

| `framed` | Result |
|---|---|
| err (connection failure, abort) | No |
| `ok` (2xx) | Yes, even if subsequent protocol decoding fails |
| `error-body` with status 429 | Yes |
| Other `error-body`, `body-error` | No |

`armOllamaProbes(upstream, config, scope)` returns if `isOllamaUsageEnabled(config)` is false or `upstream.id` is empty. Otherwise use `scope.detach` to start a worker without delaying the response.

1. Read the upstream record. Stop if missing or `version` differs from the snapshot.
2. Run `readOllamaUpstreamState(row.state)`. Failure becomes a `detached-worker` background error.
3. Use `services.http.fetcher(upstream)` as fetcher, bypassing capture and leaving `outbound.dialStartedAt` unaffected.
4. When `isOllamaUsageProbeDue` is true run `refreshOllamaUsageProbe`. When `isOllamaAccountProbeDue(state, now, upstream)` is true run `refreshOllamaAccount`. Run concurrently with `expectedVersion` set to the snapshot version.
5. Only warn on individual failures with fields `{error}`: `Failed to refresh Ollama usage for {id}`, `Failed to refresh Ollama account for {id}`.

## 13. runtime/usage-probe.ts

| Symbol | Behavior |
|---|---|
| `OLLAMA_USAGE_PROBE_MIN_INTERVAL_MS` | 60000 |
| `isOllamaUsageEnabled(config)` | `cloudUsage` with `apiKey` present |
| `isOllamaUsageProbeDue(state, now)` | Missing `usageProbe` or `now - attemptedAt >= 60000` |

`refreshOllamaUsageProbe(upstreamId, config, fetcher, repo, expectedVersion?)` returns an observation.

1. `attemptedAt` reads the current time.
2. `resolvePersistVersion` selects the write version as described below.
3. Run `GET /api/usage` and `GET /api/balance` concurrently with headers `accept: application/json` plus section 6 authentication. Apply `readOllamaObservation(response, path)` to each. Either failure immediately fails the operation without cancelling the other request.
4. Construct `{usage, balance}` and validate with `readOllamaAccountUsage`. Set `fetchedAt` to the time at this point.
5. On success with non-null version run `persistUsageReading(…, observation, null)` and propagate failures directly.
6. On failure with non-null version run `persistUsageReading(…, null, text)` with the Error message or otherwise `String(error)`. Rethrow the original error after a successful write. If writing also fails throw `AggregateError([error, writeError])` with message `Ollama usage refresh and outcome persistence failed`.

All `readOllamaObservation` errors are `Error`.

| Condition | Message |
|---|---|
| Non-2xx | `Ollama {path} returned {status}: {first 256 code units of trimmed body}`, possibly splitting a surrogate pair |
| Invalid JSON | `Ollama {path} returned a non-JSON body ({status})` with cause `SyntaxError` |
| Non-object | `Ollama {path} returned a non-object body ({status})` |

`resolvePersistVersion(upstreamId, config, repo, expectedVersion?)` appears in both usage and account files with identical behavior.

1. Return null for an empty ID.
2. If `expectedVersion` exists return it without reading the record.
3. Read the record and return null if missing.
4. Return the record version if `baseUrl`, `apiKey` and `cloudUsage` all match config, otherwise null. Unsaved keys therefore allow reads without writes.

`persistUsageReading(repo, upstreamId, version, attemptedAt, observation, error)` writes via `saveState`. Reject version mismatches and existing `usageProbe.attemptedAt` later than this attempt. Overwrite ties. Write `{attemptedAt, observation: current or previous observation, error}` and retain `account`. For an accepted write with a current observation record metrics via `recordUpstreamMetrics(repo, upstreamId, ollamaMetrics(data), fetchedAt)`. The last mutator execution determines acceptance.

`runOllamaScheduledTask(record, options)` validates config and returns if usage is disabled. Read state and call `runScheduledUsageRefresh` with `lastObservedAt` set to `usageProbe.observation.fetchedAt` or null and callback `refreshOllamaUsageProbe(record.id, config, fetcher, repo)`. Skip account refresh.

## 14. runtime/account-probe.ts

| Symbol | Value or behavior |
|---|---|
| `OLLAMA_ACCOUNT_PROBE_MIN_INTERVAL_MS` | 86400000 |
| `OLLAMA_ACCOUNT_FAILURE_COOLDOWN_MS` | 60000 |
| `accountFailureCooldowns` | In-process map from upstream ID to `{version, failedAt}` |
| `optionalString(value)` | Nonempty string or null |

`fetchOllamaAccount(config, fetcher)` sends `POST /api/me` with body `{}` and additional header `accept: application/json`. Return `{fetchedAt: now, plan, name, email}` from response fields `Plan`, `Name` and `Email` (initial capitals required, lowercase keys ignored) via `optionalString`. Errors follow `readOllamaObservation` with path `/api/me`.

`refreshOllamaAccount(upstreamId, config, fetcher, repo, expectedVersion?)` runs `resolvePersistVersion` then `fetchOllamaAccount`. For a non-null version, on failure store `{version, failedAt: now}` in cooldown without writing state. On success delete the cooldown then run `persistAccountEntry`. Propagate original and write errors directly.

`persistAccountEntry` rejects version mismatches or existing `account.fetchedAt` later than this attempt. Overwrite ties and retain `usageProbe`.

`isOllamaAccountProbeDue(state, now, upstream?)` returns false if an account exists and `now - fetchedAt < 86400000` holds. Also return false if an upstream is supplied and cooldown contains a failure for the same ID and version with `now - failedAt < 60000`. Otherwise return true.

## 15. control-plane/index.ts

`ollamaControlPlaneRegistration`:

| Member | Contents |
|---|---|
| `kind`, `runtime` | `ollama`, `ollamaUpstreamRegistration` |
| `createBodyFields` | `config: ollamaConfigSchema`, `manual_models?: ollamaManualModelsSchema` |
| `normalizeConfig(record)` | `assertOllamaUpstreamRecord(record).config` |
| `validateManualModels` | `validateOllamaManualModels` |
| `createRoutes` | `createOllamaControlPlaneRoutes` |

There are no other optional members such as `mergeConfigPatch` or `stateSurvivesConfigChange`.

- `ollamaConfigSchema`: `baseUrl` must be a nonempty string, `apiKey?` a string or null and `cloudUsage?` a boolean.
- `ollamaManualModelsSchema`: array of `upstreamModelSchema`. Any entry declaring `kind` as `rerank` produces `rerank models require a custom upstream` with an empty path. Endpoint-inferred rerank passes this check.
- `ollamaUsageBody` is `recordOnlyBody`.

Serialization appends these fields after the base in order.

| Function | `kind` | `config` | `manual_models` | `state` |
|---|---|---|---|---|
| `serializeRedacted` | `ollama` | `{baseUrl, cloudUsage, apiKeySet}` | Deep copy | null or `readOllamaUpstreamState(state)` |
| `serializeFull` | `ollama` | Deep copy of parsed config including apiKey | Deep copy | As above |
| `serializeBlueprint` | `ollama` | `{baseUrl: "", apiKey: "", cloudUsage: false}` | `[]` | null |

### POST /usage

Mounted under `/api/upstreams/ollama`, this route reads usage without debounce. It uses config from request body `{record}` in place of the stored record, allowing validation of unsaved keys.

| Order | Condition | Response |
|---|---|---|
| 1 | Body fails schema validation | 400, `{error: first issue message}` |
| 2 | Non-null `fullUpstreamActionError(user, record.id)` | Its status and `{error}` |
| 3 | `record.kind` differs from `ollama` | 400, `Upstream is not an Ollama upstream` |
| 4 | Config parsing or `resolveControlPlaneFetcher({override: record.proxy_fallback_list, upstreamId: id if nonempty, runtimeLocation})` fails | 400, `upstreamErrorMessage(error)` |
| 5 | Usage disabled | 400, `This upstream does not have Ollama Cloud usage enabled with an API key` |
| 6 | Usage read fails | 502, `upstreamErrorMessage(error)` |
| 7 | Success | 200, `{observation, account}` |

All error bodies use `{"error": …}`. Steps 6 and 7 read account and usage concurrently. For an empty ID use `fetchOllamaAccount`, otherwise `refreshOllamaAccount`. Any account failure yields null. Usage failure returns without waiting for account. Both omit `expectedVersion`.
