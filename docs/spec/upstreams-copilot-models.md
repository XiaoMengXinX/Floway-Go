# upstreams/copilot: model catalog and variants

See [upstreams-copilot-auth.md](upstreams-copilot-auth.md) for the overview and vector conventions.

Dependencies include `upstreams/core` (`fetchUpstreamModels`, `resolveEffectiveOptions`), `upstreams/core/shared` (`kindForEndpoints`, `hasImageEndpoint`, `hasTextGenerationEndpoint`), `libs/pricing` (`modelPricing`, `tokenBasePricing`, `tokenPricingEntry`) and `libs/json` (`encodeJsonBody`).

JavaScript behavior includes RegExp (lookbehind and flagless `$` matching only the end of text), `localeCompare`, Map insertion order, object key order, object spread and `JSON.stringify`.

## 1. Background

Copilot encodes request options as raw model ID suffixes and rejects or ignores the request fields themselves. Expose one public ID per family and select a raw ID from request fields before sending.

`CopilotRawModel` is an entry in `/models`.

| Field | Type (all optional except `id`) |
|---|---|
| `id`, `name`, `version`, `display_name`, `owned_by` | string |
| `created` | number |
| `supported_endpoints` | string[] |
| `capabilities.type` | `chat`, `embeddings`, `decisions` and others |
| `capabilities.limits` | `max_context_window_tokens`, `max_prompt_tokens`, `max_output_tokens` |
| `capabilities.supports` | `vision`, `reasoning_effort: string[]`, `min_thinking_budget`, `max_thinking_budget`, `adaptive_thinking` |

Merging and storage retain unknown fields. `CopilotModelsResponse` is `{object: string, data: CopilotRawModel[]}`.

## 2. model-name.ts

Process only IDs starting with `claude-`. Return others unchanged.

| Function | Behavior |
|---|---|
| `stripClaudeDateSuffix(id)` | Strip trailing `-` followed by eight digits (`CLAUDE_DATE_SUFFIX`, `/-\d{8}$/`) |
| `copilotRawModelId(id)` | Use `/(?<=-)(\d+)-(\d+)(?=-\|$)/g` to rewrite `-4-7` as `-4.7` from left to right without overlap |
| `copilotPublicModelId(id)` | Apply `copilotRawModelId`, strip the date suffix, then use `/(\d)\.(\d)/g` to replace dots with hyphens |

For example, `claude-haiku-4-5-20251001` has public ID `claude-haiku-4-5`, `claude-opus-4.7.1` becomes `claude-opus-4-7.1` and `claude-20251001` becomes `claude`.

## 3. model-variants.ts

| Suffix (`VARIANT_SUFFIXES`, in check order) | Meaning |
|---|---|
| `1m-internal`, `1m` | Long context |
| `xhigh`, `high` | reasoning effort |
| `fast` | Acceleration via Claude Fast Mode or GPT priority processing |

- `catalogIdsOf(models)`: set of all raw IDs after stripping date suffixes.
- `isBaseId(id, catalogIds)`: in the set or matches `CANONICAL_BASE_ID`: `/^claude-[a-z0-9-]+-\d+(?:\.\d+)?$/`.
- `splitVariantSuffix(id, catalogIds)`: try suffixes in order. If the ID ends in `-{suffix}` and the remainder satisfies `isBaseId`, return `{base, suffix}`. Otherwise return undefined. Strip only one layer.
- `familyPublicId(rawId, catalogIds)`: strip the date suffix, split the variant suffix, then apply `copilotPublicModelId`.

Thus `grok-code-fast` stands alone without `grok-code`, while `claude-opus-4.7-1m-internal` belongs even without `claude-opus-4.7` to the family `claude-opus-4-7`.

`copilotVariantIndex(rawModels)` returns the following fields.

| Field | Contents |
|---|---|
| `families` | Public ID to raw model arrays in first appearance order, preserving input order within groups |
| `publicIdOf(rawId)` | `familyPublicId` |
| `suffixOf(rawId)` | Suffix split off after date removal, otherwise undefined |

## 4. merge-variants.ts

`mergeCopilotVariants(index)` applies `mergeVariantGroup` to each family in family order.

1. `pickBase`: select the entry whose ID equals the public ID, otherwise the shortest ID by code unit count, breaking ties by input order. Claude raw IDs contain dots and usually differ from public IDs, so the shortest ID usually wins.
2. `displayName` = the base's `display_name`, then `name`, then the public ID, falling through on null or undefined.
3. Spread the base, then write `id`, `name`, `version`, `display_name` and `capabilities`. Set `id` and `version` to the public ID and `name` and `display_name` to `displayName`.
4. `capabilities.limits`: retain other base limits. Remove the three `max_*` fields, then write the maximum numeric value across variants (`maxOf`) for each, omitting fields without numbers.
5. `capabilities.supports`: retain other base fields. Set `reasoning_effort` to the union across variants (`unionStrings`) in first appearance order, omitting it if absent everywhere.

`limits` and `supports` always exist and may be empty objects.

## 5. model-selection.ts

`ModelSelectionHints` is `{context1m?, reasoningEffort?, fast?}`. `CONTEXT_1M_BETA` is `context-1m-2025-08-07`.

`resolveCopilotRawModel(models, modelId, hints)`:

1. Build the index. `normalizedLookupId(modelId)` is `copilotRawModelId(stripClaudeDateSuffix(modelId))`.
2. `exact` is the first exact ID match. If `exact` has a variant suffix, return directly regardless of hints.
3. Look up `families.get(publicIdOf(normalized))`. If absent return `exact` (possibly undefined).
4. `chooseVariant(candidates, exact, hints, index)`.

For `chooseVariant` let F(x) mean `firstPreferred(x)` and take the first available result in each row.

| Condition | Result |
|---|---|
| No `context1m`, no effort and no available fast variant | `base`, F(candidates) |
| `context1m` | F(pool supporting 1M and effort), F(pool supporting 1M), F(pool), `base`, F(candidates) |
| Otherwise | F(pool supporting effort and 1M), F(pool supporting effort), F(pool), `base`, F(candidates) |

- Pool: when `fast` is true and candidates include the `fast` suffix, use those `fast` variants. Otherwise use all candidates. With no `fast` variants treat `fast` as unspecified.
- An empty effort string counts as missing.
- `supportsReasoningEffort`: true without effort, otherwise the model's `reasoning_effort` must include it.
- `supportsOneMillionContext`: check the ID against `/-1m(?:-|$)/`. Otherwise for numeric `max_context_window_tokens` use `>= 1000000`. Otherwise use the sum of prompt and output, defaulting missing values to 0.
- `byModelPreference`: sort first by ascending segment count after splitting the ID on `-`, then by `localeCompare`. For IDs containing only lowercase letters, digits, `-` and `.`, `localeCompare` agrees with byte order. Other characters use ICU default collation.

With effort, prefer a 1M variant even if the request omits 1M.

`copilotModelSupportsFastVariant(rawModels)` builds an index from the supplied list and tests for a model with suffix `fast`.

## 6. known-models.ts

Keep models absent from the current `/models` if seen within 24 hours (`KNOWN_MODEL_TTL_MS`, 86400000).

| Function | Behavior |
|---|---|
| `emptyKnownModels()` | `{fetchedAt: 0, models: {}}` |
| `projectKnownModels(known, now)` | Return snapshots of `now - lastSeenAt < TTL` in key order |
| `mergeKnownModels(prev, response, now)` | Copy prev.models, write each `{snapshot, lastSeenAt: now}` (retain existing positions, last duplicate ID wins), delete entries matching `now - lastSeenAt >= TTL` and set `fetchedAt` to now |

Keys are raw IDs in JavaScript order, with integer-like IDs first.

## 7. fetch-models.ts

`fetchCopilotModels(auth, fetcher, repo)` calls `fetchUpstreamModels`.

- Request (`copilotFetchModels`): first `acquireCopilotToken(auth, fetcher, repo)` without signal or detach, then `GET {baseUrl}/models` with headers `buildCopilotModelAccessHeaders`. A 401 leaves the token unchanged.
- Convert `CopilotTokenFetchError` into a regular HTTP response so error reports include exchange status, headers and body. Reconstruct the body via `bufferedBodyToResponseBody` with null for none, compact JSON for json and unchanged text or bytes. For json without `content-type` add `application/json`. For text without `content-type` Fetch automatically adds `text/plain;charset=UTF-8`.
- Other errors become `UpstreamModelsUnavailableError(null, cause)`.
- Validation (`isCopilotModelsResponse`): `object` must be a string, `data` an array and each entry's `id` a string.

`toOwnedBytes` only converts byte views, unnecessary in Go.

## 8. generation-from-raw.ts

`generationFromCopilotRaw(raw)`:

1. `COPILOT_AUDIO_INPUT_MODELS` is `{"gpt-6.3-astra"}` and `hasAudio` indicates ID membership. Return undefined for non-audio models without `supports`.
2. Start input with `text`. For `vision === true` add `image` and for `hasAudio` add `audio`. Write `modalities: {input, output: ["text"]}` when there is more than one entry.
3. `reasoning.effort`: if removing `none` leaves a nonempty list, use `{supported, default}` with default `medium` if included, otherwise the first entry.
4. `reasoning.budget_tokens`: write when either `min_thinking_budget` or `max_thinking_budget` is defined, mapping to `min` and `max` respectively.
5. `adaptive_thinking === true`: `reasoning.adaptive: true`.
6. For nonempty reasoning, if the effort list contains `none` or either `budget_tokens` or `adaptive` exists, apply `can_disable: true`. With only `none` there is no reasoning.
7. Return undefined for an empty result.

## 9. defaults.ts

`COPILOT_DEFAULT_OPTIONS` matches `AZURE_DEFAULT_OPTIONS` (`upstreams-azure.md` section 3) except for two options.

| Option | Value |
|---|---|
| `openaiChatCompletionsCustomTools` | `shim` |
| `openaiResponsesStore` | `force-false` |

`defaultOptionsForCopilotModel(model)` examines only `model.id`. Without prefix `claude-` return `{}`. When `supportsInlineSystem(id)` is true return `{inlineSystem: "rewrite-disallowed"}`, otherwise `{inlineSystem: "rewrite-all"}`.

`supportsInlineSystem(id)` requires a match for `/^claude-[a-z]+-(\d+)(?:[.-](\d+))?$/` and version 4.8 or later. Missing minor defaults to 0. `claude-opus-5-20250101` reads the date as minor and still returns true. IDs with variant suffixes or digits in the family fail to match and return false.

## 10. models.ts

### Endpoint mapping

`copilotPathToModelEndpoint(path)` uses exact matches.

| path | endpoint |
|---|---|
| `/chat/completions`, `/v1/chat/completions` | `openaiChatCompletions` |
| `/responses`, `/v1/responses` | `openaiResponses` |
| `/v1/messages`, `/messages` | `anthropicMessages` |
| `/embeddings`, `/v1/embeddings` | `openaiEmbeddings` |
| `/images/generations`, `/v1/images/generations` | `openaiImagesGenerations` |
| `/images/edits`, `/v1/images/edits` | `openaiImagesEdits` |
| `/systemone`, `/v1/systemone`, `/decisions`, `/v1/decisions` | `decision` |

`rawModelSupportsEndpoint(model, endpoint)` returns true if `supported_endpoints` maps to the endpoint. Otherwise apply these rules.

| Endpoint | Additional rule |
|---|---|
| `anthropicMessages` | ID starts with `claude-` |
| `openaiChatCompletions` | Missing `supported_endpoints` field and type `chat` |
| `openaiEmbeddings` | Missing `supported_endpoints` field and type `embeddings` |
| `decision` | Type `decisions` |

An empty array counts as present.

`copilotModelEndpoints(variants)` selects one family based on support by any variant. Check `openaiResponses`, `anthropicMessages`, `openaiChatCompletions` and `openaiEmbeddings` in order, then images (both image endpoints may coexist), then `decision`. Default to `{}`.

`copilotDecisionTarget(variants)` collects paths declared by all variants and deduplicates by `COPILOT_DECISION_PATH_PROTOCOL` (both spellings of `systemone` become `typesafe-systemone` and both spellings of `decisions` become `openai-decisions`). For exactly one distinct result return `{protocol}`, otherwise throw `Error`.

- `Copilot decision model advertises no decision path in supported_endpoints {JSON}`
- `Copilot decision model advertises multiple decision dialects ({joined with ", "}) in supported_endpoints {JSON}`

This error fails the entire model list.

### Projection

`finalizeCopilotModels(rawModels, upstreamOverrides)` produces `UpstreamModel` for each merged model.

| Field | Value |
|---|---|
| `id`, `upstreamModelId` | public id |
| `limits` | Three merged `max_*` fields when present |
| `owned_by`, `created` | Include when present |
| `display_name` | `display_name`, falling back to `name` |
| `kind`, `endpoints` | Determined by variants |
| `upstreamData` | `{rawModels: all raw models in the family}` |
| `generation` | See below |
| `decisionTarget` | When endpoints include `decision` |
| `pricing` | `pricingForCopilotPublicModelId(id)`, omitted for null |
| `opaqueBlobCompatibilityScope` | `{bindToUpstream: true}`. If lowercased `owned_by` equals `openai` or the ID matches `/^(?:gpt-\|o[134](?:-\|$)\|codex-)/`, also include `key: "openai"` |
| `optionOverrides` | Result of `defaultOptionsForCopilotModel` when nonempty |
| `options` | `resolveEffectiveOptions(COPILOT_DEFAULT_OPTIONS, [upstreamOverrides, optionOverrides])` |

Per-model defaults apply after operator overrides, so operators cannot change `inlineSystem` for Claude models.

`generationForCopilotModel` is absent for kinds other than `generation`. For image-only endpoints take the result of `generationFromCopilotRaw` and set `modalities` to `{input: ["text", "image"], output: ["image"]}`. Otherwise use `generationFromCopilotRaw` directly.

`copilotRawToUpstreamModel` implements the first few rows. A merged result without a matching family in the index throws `Copilot model projection invariant violated: merged model '{id}' has no raw variant group (raw model ids: {joined with ", " or none if empty})`, indicating a programming error.

### getCopilotModels(record, {fetcher, repo})

1. `assertCopilotUpstreamRecord(record)`.
2. Run `getById`. Null throws `Error`: `Copilot upstream {id} disappeared mid-request`. Use that record's version and credentials from the supplied record.
3. Run `fetchCopilotModels`. Propagate failures without falling back to the stored list or writing storage.
4. Merge the response with `knownModels` from step 2 to determine the return value.
5. `saveState` merges the response again with the latest state at write time, replacing only `knownModels`. On failure log only warning `Failed to persist Copilot known-models for {id}:`.
6. Return `finalizeCopilotModels(projectKnownModels(merged, now), record.optionOverrides)`.

The write precedes projection, so the catalog is already saved if projection fails.

### Request-time selection

| Function | Behavior |
|---|---|
| `rawModelsForEndpoint(model, endpoint)` | Entries in `upstreamData.rawModels` supporting the endpoint, in order |
| `rawModelFor(model, endpoint, hints = {})` | If the preceding list is empty throw `Error`: `Copilot upstream exposed {endpoint} for {model.id}, but no raw variant supports that endpoint`. Otherwise run `resolveCopilotRawModel(…, model.upstreamModelId, hints)` on those entries and use the first entry if there is no result |

Suffix detection uses only the supplied subset. When the base lacks endpoint support, non-Claude variants therefore count as standalone models.

## 11. pricing.ts

`pricingForCopilotPublicModelId(id)` (internally `matchPricing`) returns the first match in table order using strict equality for strings and `test` for RegExp. Return null if none match.

`COPILOT_MODEL_PRICING` below uses USD per million tokens. Blanks indicate absent values. Multiple rows per match represent separate entries in order. Use `tokenBasePricing` for a single row without a selector and `modelPricing(tokenPricingEntry(rates, selector), …)` otherwise. In selectors `tier` means `serviceTier`, “input” means `inputTokens`, `>` means `gt` and `>=` means `gte`. The columns correspond to `input_tokens`, `input_cache_read_tokens`, `input_cache_write_tokens` and `output_tokens` in order. Other metrics appear in the selector column.

| Match | selector | input | cache read | cache write | output |
|---|---|---|---|---|---|
| `claude-opus-4-5` |  | 5 | 0.5 | 6.25 | 25 |
| `/^claude-opus-4-[67]$/` |  | 5 | 0.5 | 6.25 | 25 |
|  | tier=fast | 30 | 3 | 37.5 | 150 |
| `claude-opus-4-8` |  | 5 | 0.5 | 6.25 | 25 |
|  | tier=fast | 10 | 1 | 12.5 | 50 |
| `claude-opus-5` |  | 5 | 0.5 | 6.25 | 25 |
|  | tier=fast | 10 | 1 | 12.5 | 50 |
| `claude-opus-5-5` |  | 4 | 0.2 | 5 | 20 |
| `claude-opus-5-6` |  | 4 | 0.2 | 5 | 20 |
| `claude-sonnet-5-6` |  | 2 | 0.1 | 2.5 | 10 |
| `claude-sonnet-5-5` |  | 2 | 0.1 | 2.5 | 10 |
| `claude-sonnet-5` |  | 2 | 0.2 | 2.5 | 10 |
| `/^claude-sonnet-4(-[56])?$/` |  | 3 | 0.3 | 3.75 | 15 |
| `claude-haiku-5-5` |  | 0.1 | 0.01 | 0.125 | 0.5 |
|  | input>100000 | 0.5 | 0.05 | 0.625 | 2.5 |
| `claude-haiku-4-5` |  | 1 | 0.1 | 1.25 | 5 |
| `claude-fable-5-2` |  | 8 | 0.2 | 10 | 40 |
| `claude-fable-5-1` |  | 10 | 0.25 | 12.5 | 50 |
| `gpt-6.3-astra` |  | 8 | 0.4 | 10 | 40 |
|  | input>272000 | 16 | 0.8 | 20 | 60 |
|  | tier=priority | 16 | 0.8 | 20 | 80 |
|  | tier=priority, input>272000 | 32 | 1.6 | 40 | 120 |
| `gpt-6.2-astra` |  | 8 | 0.4 | 10 | 40 |
|  | input>272000 | 16 | 0.8 | 20 | 60 |
|  | tier=priority | 16 | 0.8 | 20 | 80 |
|  | tier=priority, input>272000 | 32 | 1.6 | 40 | 120 |
| `gpt-6.2-sol` |  | 2 | 0.1 | 2.5 | 10 |
|  | input>272000 | 4 | 0.2 | 5 | 15 |
|  | tier=priority | 4 | 0.2 | 5 | 20 |
|  | tier=priority, input>272000 | 8 | 0.4 | 10 | 30 |
| `gpt-6.1-sol` |  | 2 | 0.1 | 2.5 | 10 |
|  | input>272000 | 4 | 0.2 | 5 | 15 |
|  | tier=priority | 4 | 0.2 | 5 | 20 |
|  | tier=priority, input>272000 | 8 | 0.4 | 10 | 30 |
| `gpt-6.1-terra` |  | 1 | 0.05 | 1.25 | 5 |
|  | input>272000 | 2 | 0.1 | 2.5 | 7.5 |
| `gpt-6-astra` |  | 10 | 1 | 12.5 | 50 |
|  | input>272000 | 20 | 2 | 25 | 75 |
| `gpt-6-sol` |  | 2 | 0.2 | 2.5 | 10 |
|  | input>272000 | 4 | 0.4 | 5 | 15 |
|  | tier=priority | 4 | 0.4 | 5 | 20 |
|  | tier=priority, input>272000 | 8 | 0.8 | 10 | 30 |
| `gpt-6-luna` |  | 0.1 | 0.01 | 0.125 | 0.5 |
|  | input>272000 | 0.2 | 0.02 | 0.25 | 0.75 |
|  | tier=priority | 0.2 | 0.02 | 0.25 | 1 |
|  | tier=priority, input>272000 | 0.4 | 0.04 | 0.5 | 1.5 |
| `gpt-6-luna-decisions` |  | 0.1 | 0.01 | 0.125 |  |
|  | input>272000 | 0.2 | 0.02 | 0.25 |  |
| `gpt-5.6-sol` |  | 4 | 0.4 | 5 | 20 |
|  | input>272000 | 8 | 0.8 | 10 | 30 |
|  | tier=priority | 8 | 0.8 | 10 | 40 |
|  | tier=priority, input>272000 | 16 | 1.6 | 20 | 60 |
| `gpt-5.6-terra` |  | 2 | 0.2 | 2.5 | 12 |
|  | input>272000 | 4 | 0.4 | 5 | 18 |
| `gpt-5.6-luna` |  | 0.2 | 0.02 | 0.25 | 1.2 |
|  | input>272000 | 0.4 | 0.04 | 0.5 | 1.8 |
| `gpt-5.5` |  | 5 | 0.5 |  | 30 |
|  | input>272000 | 10 | 1 |  | 45 |
| `gpt-5.4` |  | 2.5 | 0.25 |  | 15 |
|  | input>272000 | 5 | 0.5 |  | 22.5 |
| `gpt-5.4-mini` |  | 0.75 | 0.075 |  | 4.5 |
| `gpt-5.4-nano` |  | 0.2 | 0.02 |  | 1.25 |
| `/^gpt-5[.][23](-codex)?$/` |  | 1.75 | 0.175 |  | 14 |
| `gpt-5.1-codex-mini` |  | 0.25 | 0.025 |  | 2 |
| `/^gpt-5[.]1/` |  | 1.25 | 0.125 |  | 10 |
| `gpt-5-mini` |  | 0.25 | 0.025 |  | 2 |
| `/^gpt-4[.]1/` |  | 2 | 0.5 |  | 8 |
| `gpt-41-copilot` |  | 2 | 0.5 |  | 8 |
| `/^gpt-4o(-[0-9]{4}-[0-9]{2}-[0-9]{2})?$/` |  | 2.5 | 1.25 |  | 10 |
| `gpt-4-o-preview` |  | 2.5 | 1.25 |  | 10 |
| `/^gpt-4o-mini/` |  | 0.15 | 0.075 |  | 0.6 |
| `/^gpt-4(-0613)?$/` |  | 30 |  |  | 60 |
| `gpt-4-0125-preview` |  | 10 |  |  | 30 |
| `gpt-3.5-turbo` |  | 0.5 |  |  | 1.5 |
| `gpt-3.5-turbo-0613` |  | 1.5 |  |  | 2 |
| `gemini-2.5-pro` |  | 1.25 | 0.125 |  | 10 |
| `gemini-3-flash-preview` |  | 0.5 | 0.05 |  | 3 |
| `gemini-3.1-pro-preview` |  | 2 | 0.2 |  | 12 |
|  | input>200000 | 4 | 0.4 |  | 18 |
| `gemini-3.5-flash` |  | 1.5 | 0.15 |  | 9 |
| `/^gemini-3\.[678]-flash$/` |  | 0.75 | 0.075 |  | 3.75 |
| `gemini-4-argon` |  | 4 | 0.2 |  | 20 |
| `gemini-4-carbon` |  | 4 | 0.2 |  | 20 |
| `gemini-4-hydrogen` |  | 1.5 | 0.075 |  | 7.5 |
| `gemini-4-neon` |  | 3 | 0.15 |  | 15 |
| `gemini-helium` |  | 1.5 | 0.075 |  | 7.5 |
| `grok-4.5` |  | 2 | 0.3 |  | 6 |
|  | input>=200000 | 4 | 0.6 |  | 12 |
| `grok-4.6` |  | 2 | 0.5 |  | 6 |
|  | input>=200000 | 4 | 1 |  | 12 |
| `grok-4.7` |  | 2 | 0.5 |  | 6 |
|  | input>=200000 | 4 | 1 |  | 12 |
| `/^grok-code-fast/` |  | 0.2 |  |  | 1.5 |
| `goldeneye` |  | 1.25 | 0.125 |  | 10 |
| `raptor-mini` |  | 0.25 | 0.025 |  | 2 |
| `minimax-m2.5` |  | 0.3 |  |  | 1.2 |
| `mai-code-1.1-flash` |  | 0.2 | 0.02 | 0.25 | 1.2 |
| `/^mai-code-1-flash/` |  | 0.75 | 0.075 |  | 4.5 |
| `mai-code-2` |  | 0.5 | 0.025 |  | 2.5 |
| `mai-code-2-flash` |  | 0.05 | 0.005 |  | 0.25 |
| `microsoft-decision-1` |  | 0.042 |  |  |  |
| `microsoft-decision-1-1` |  | 0.042 |  |  |  |
| `gpt-image-2.5-flare` | input_image_tokens=8, output_image_tokens=30 | 5 | 1.25 |  |  |
| `/^text-embedding-3-small/` |  | 0.02 |  |  | 0 |
| `text-embedding-ada-002` |  | 0.1 |  |  | 0 |
