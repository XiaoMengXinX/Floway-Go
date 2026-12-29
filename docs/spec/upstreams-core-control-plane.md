# upstreams/core/control-plane

Registry, Zod schemas and helpers shared by upstream management APIs. Vectors live in `internal/upstreams/core/controlplane/testdata/vectors/`.

Dependencies:

- `upstreams/core/shared`: `createLayeredUpstreamRegistry`, `parseOptionOverridesWire`, `normalizeDisabledPublicModelIds`, `kindForEndpoints`, `validateOutputModalitiesForEndpoints`, `MODEL_KINDS`, `MODEL_PREFIX_MAX_LENGTH`, `MODEL_PREFIX_REGEX`, `UPSTREAM_HUE_DEGREES` (360).
- `libs/pricing`: `parseNonNegativeDecimalString`. `libs/protocols`: `RERANK_PROTOCOLS`, `DECISION_PROTOCOLS`.
- `gateway/dial`: `createDetachedFetcher`, `createPerRequestFetcher`. `gateway/repo`: `getRepo`.

Vector notes:

- `resolveControlPlaneFetcher.json`: The first argument is the function input and the second contains mock `upstreams` and `proxies` tables. `resolvedCalls` lists calls made before returning the fetcher. `calls` also includes calls triggered by a subsequent `GET https://api.example.test/v1/models` request. `fetch` denotes platform fetch and `dial` denotes a socket dial to `(host, port)`, which always fails. `result` gives the request outcome, `response` or `failed`. `error` records failure during fetcher resolution.
- Other files follow the README format.

For Zod issue structure, messages, ordering and `errorMessage` formatting, see `zod-behavior.md`. Schema vectors return `{success: true, data}` or `{success: false, issues, errorMessage}`.

`src/index.ts` only re-exports symbols.

## 1. helpers.ts

| Function | Behavior |
|---|---|
| `isRecord(value)` | A non-null, non-array object |
| `hasSecret(value)` | A nonempty string |
| `cloneValue(value)` | Structured clone. Deep copies, preserves undefined properties and fails on functions |
| `statelessUpstream(upstream)` | Returns null if `state` is strictly null. Otherwise throws `Error` with `Upstream {id} ({kind}) must not carry runtime state`, including for undefined |
| `upstreamErrorMessage(error)` | Uses `message` (possibly empty) for an Error, otherwise `String(error)` |

`resolveControlPlaneFetcher({override?, upstreamId?, runtimeLocation})` chooses in order:

1. If `override` is present (including an empty list), use `createDetachedFetcher(override, runtimeLocation)`. For this unsaved policy, invalid proxy references raise errors and dialing leaves the saved upstream's proxy backoff unchanged.
2. If `upstreamId` is present, read the upstream and obtain its fetcher via `createPerRequestFetcher(runtimeLocation, [upstream])`. Dialing reads and writes that upstream's proxy backoff. A missing record supplies an empty list, causing `Error` with `unknown upstream id requested from per-request fetcher: {id}`.
3. If neither is present, use `createDetachedFetcher([], runtimeLocation)`.

## 2. registration.ts

### Types

| Type | Fields |
|---|---|
| `SaveRefreshContext` | `runtimeLocation: string \| null`, `scheduler` |
| `UpstreamChange` | `previous` (null on creation), `next`, `manualModels?`, `refreshContext` |
| `UpstreamControlPlaneRouteDeps` | `fullUpstreamActionError(user, upstreamId)` returns `{status: 403 \| 404, error}` or null. `saveUpstream(change)` returns the saved record |
| `SerializedUpstreamRecordBase` | `id`, `name`, `enabled`, `usage_refresh_interval_minutes`, `sort_order`, `created_at`, `updated_at`, `option_overrides`, `option_defaults` (nullable), `disabled_public_model_ids`, `proxy_fallback_list`, `model_prefix` (nullable), `hue` |
| `BlueprintUpstreamRecordBase` | As above, omitting `hue` and requiring `option_defaults` |
| `ModelsCacheStatus` | `fetchedAt: number \| null`, `lastError: {message, at} \| null`, `modelCount: number \| null` (null when no usable cache exists) |
| `DashboardUpstreamRecordBase` | `SerializedUpstreamRecordBase` plus `modelsCache`, `pluginUnavailable?` |
| `ListedUpstreamModel` | `UpstreamModelConfig` plus required `upstreamModelId`, `publicModelId`, `endpoints` |

`UpstreamControlPlaneRegistration`:

| Field | Meaning |
|---|---|
| `kind`, `runtime` | Kind and corresponding `UpstreamRegistration` |
| `createBodyFields` | Schema for kind-specific creation fields |
| `normalizeConfig(record)` | Validate and normalize config |
| `normalizeImportConfig?(record)` | Used on import |
| `mergeConfigPatch?(existing, patch)` | Merge updates, e.g. retain omitted secrets |
| `validateCreateState?(raw)`, `normalizeImportState?(raw)` | State on creation and import |
| `stateSurvivesConfigChange?(previousConfig, nextConfig)` | Whether to retain state after config changes |
| `validateManualModels?(raw)` | Manual models |
| `serializeRedacted(base, record, manualModels)`, `serializeFull(…)` | Responses excluding and including secrets, respectively |
| `serializeBlueprint(base)` | Initial values for unsaved records |
| `projectResponse?(record, {includeQuota})` | Additional response fields, asynchronous |
| `createRoutes?(deps)` | Kind-specific routes mounted under `/{kind}` |

Other exported types serve only type inference and have no runtime behavior.

### defineUpstreamControlPlaneRegistration()(registration)

Returns the same object unchanged.

### createUpstreamControlPlaneRegistry(registrations)

Creates the registry via `createLayeredUpstreamRegistry` with labels `Upstream control-plane registration` and `UpstreamControlPlaneRegistry` and registers all builtins in order. Returns all registry methods plus `subscribe`. Builtin registration closes on return. Repeated instances of the same object are ignored. Different objects sharing a kind throw `Error` with `Upstream control-plane registration "{kind}" is already registered in UpstreamControlPlaneRegistry`.

### validateCreateUpstreamBody(registry, rawBody)

Returns `{ok: true, data}` or `{ok: false, error}` without throwing validation errors:

1. Non-object (null, array or primitive): `Request body must be a JSON object`.
2. `kind` is not a string or is unregistered: `kind must be one of: {kinds joined by ", "}`, including current plugin kinds.
3. Builds an object schema in order from the `kind` literal, `upstreamBaseFields` and the kind's `createBodyFields`. On failure returns only the first issue's message without its path.
4. On success data contains only declared fields in schema order. Unknown fields are discarded.

Each call looks up the registration, so plugin overlays take effect immediately. Fields in `createBodyFields` override identically named base fields.

First argument of `validateCreateUpstreamBody.json`: For `builtin`, `copilot` and `custom` are registered with `config` set to `{mode: literal}` and respective values `builtin`, `c`. For `overlay`, the plugin uses `mode: "plugin"` to override `copilot` and adds `acme-ai`.

## 3. schemas.ts

Convention: `?` means exact optional. A missing key is valid. A present key with value undefined is validated against the field schema. Objects discard unknown keys by default. Strict objects report `Unrecognized key`. Field order determines issue and output order.

### Base schemas

| Schema | Contents |
|---|---|
| `optionOverridesSchema` | Any value. Undefined reports `Invalid input`. Then applies `parseOptionOverridesWire` and uses any thrown message as a custom issue |
| `disabledPublicModelIdsSchema` | String array processed by `normalizeDisabledPublicModelIds` (trim, remove empty entries and deduplicate) |
| `modelEndpointsSchema` | 11 optional object-valued keys producing `{}`: `openaiCompletions`, `openaiChatCompletions`, `openaiResponses`, `anthropicMessages`, `geminiGenerateContent`, `openaiEmbeddings`, `openaiImagesGenerations`, `openaiImagesEdits`, `openaiAudioTranscriptions`, `rerank`, `decision`. May be empty |
| `limitsSchema` | `max_context_window_tokens?`, `max_prompt_tokens?`, `max_output_tokens?`, all finite numbers of either sign, including fractional values |
| `proxyFallbackListSchema` | `[{id: nonempty string, colos?: nonempty array of nonempty strings}]`. Proxy existence is unchecked here |
| `modelPrefixSchema` | Null or `{prefix, addressable, listed}`. `prefix` has maximum length `MODEL_PREFIX_MAX_LENGTH` and must match `MODEL_PREFIX_REGEX` with format message `must end with / and use letters, digits, dot, dash, underscore, or slash`. `addressable` requires at least one entry and `listed` may be empty. Elements are `unprefixed` or `prefixed` (`addressableFormSchema`), without deduplication |
| `upstreamHueSchema` | Integer from 0 through 359 |

Internal schemas:

| Schema | Contents |
|---|---|
| `priceSchema` | String normalized by `parseNonNegativeDecimalString(value, "price")`. Any thrown message becomes a custom issue |
| `pricingMetricShape` | Optional `priceSchema`: `input_tokens`, `output_tokens`, `input_cache_read_tokens`, `input_cache_write_tokens`, `input_cache_write_1h_tokens`, `input_image_tokens`, `output_image_tokens`, `input_audio_tokens`, `input_audio_seconds`, `rerank_searches` |
| `modalityArraySchema` | Nonempty array of `text`, `image`, deduplicated in first-occurrence order |
| `inputModalityArraySchema` | As above, also allowing `audio` |
| `modalitiesSchema` | `input`, `output` are all required |
| `effortSchema` | `supported` is a deduplicated nonempty array of nonempty strings. `default` is a nonempty string. Two refinements follow. Any entry lowercasing to `none` reports `effort.supported must not include "none"; declare reasoning.can_disable`. A `default` absent from the list reports `effort.default must appear in effort.supported`. Both issues can coexist with each other and with length errors |
| `budgetTokensSchema` | `min?`, `max?` are nonnegative integers. If both exist and `max < min`, report `budget_tokens.max must be >= budget_tokens.min` |
| `reasoningSchema` | `effort?`, `budget_tokens?`, `adaptive?: true`, `can_disable?: true`. If the first three are all absent, report `reasoning must have at least one of effort, budget_tokens, adaptive` |
| `opaqueBlobCompatibilityScopeSchema` | Strict, `bindToUpstream: boolean`, `key?: nonempty string` |

`generationSchema`: `modalities?`, `image_detail_original?: boolean`, `reasoning?`. Preserve `image_detail_original: false` as distinct from omission.

### upstreamModelSchema

Field order: `upstreamModelId` (nonempty string), `publicModelId?`, `kind?` (`MODEL_KINDS`), `endpoints`, `rerankTarget?` (strict, `protocol`, `path?`), `decisionTarget?` (as above, `DECISION_PROTOCOLS`), `display_name?`, `pricing?` (strict, `entries` requires at least one entry, each entry strict, `selector?` is a string-keyed record and `rates` is a strict `pricingMetricShape`), `optionOverrides?`, `limits?`, `generation?`, `opaqueBlobCompatibilityScope?`.

If field validation produces no aborted issues, run these checks in order and accumulate results (see `zod-behavior.md` for abort rules. Type errors, unknown enum values and custom issues from `optionOverrides` abort validation. Length errors do not):

| Condition | Message | Path |
|---|---|---|
| `generation` present and `kind` present with a value other than `generation` | `generation metadata only allowed when kind === 'generation'` | `generation` |
| `validateOutputModalitiesForEndpoints` is `missing-image-output` | `OpenAI image endpoints require 'image' output modality` | `generation.modalities.output` |
| As above, `unexpected-text-output` | `OpenAI image-only endpoints cannot declare 'text' output modality` | Same as above |
| Endpoints imply rerank and `rerankTarget` is absent | `rerankTarget is required when endpoints select rerank` | `rerankTarget` |
| `rerankTarget` present and endpoints are not rerank | `rerankTarget is only allowed when endpoints select rerank` | `rerankTarget` |
| `decisionTarget` present and endpoints are not decision | `decisionTarget is only allowed when endpoints select decision` | `decisionTarget` |

Each upstream's runtime validates `path` format, empty endpoints and pricing selector semantics.

### Request schemas

| Schema | Contents |
|---|---|
| `upstreamBaseFields` | `name` (nonempty), `enabled?`, `usage_refresh_interval_minutes?` (nonnegative integer), `sort_order?` (presence reports `New upstreams always append after the current order.` even for undefined), `option_overrides?`, `disabled_public_model_ids?`, `proxy_fallback_list?`, `model_prefix?`, `hue` (required). This is a field set, not a complete schema |
| `upstreamRecordEnvelope` | `id` and `kind` are strings, `config` and `state` accept any value, `proxy_fallback_list?`. Output retains unknown fields after declared fields |
| `recordOnlyBody` | `{record: upstreamRecordEnvelope}` |
| `oauthAuthorizeUrlBody` | `{record, challenge, state}`, the last two being nonempty strings |

Both `config` and `state` must be present and may hold undefined. A missing key reports `Invalid input: expected nonoptional, received undefined` with that key as the path.
