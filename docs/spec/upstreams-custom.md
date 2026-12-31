# upstreams/custom

A configurable third-party upstream uses one base URL and a static key and supports all 16 operations. This specification covers `upstreams/custom/{shared,runtime,control-plane}`.

Dependencies

- `upstreams/core/shared`: `endpointsField`, `modelsField`, `validateUpstreamPath`, `joinBaseAndPath`, `createSnapshotConfigReader`, `resolveEffectiveOptions`, `publicModelId`, `kindForEndpoints`, `hasImageEndpoint`, `hasTextGenerationEndpoint`, `IMAGE_ENDPOINT_KEYS`, `reconcileGenerationForEndpoints`, `validateOutputModalitiesForEndpoints`, `generationField`, `opaqueBlobCompatibilityScopeField`, `requireRerankTarget`, `requireDecisionTarget`.
- `upstreams/core/runtime`: `fetchUpstreamModels`, stages and sessions (`upstreams-core-stages.md`, `upstreams-core-responses-session.md`).
- `upstreams/core/control-plane`: `modelEndpointsSchema`, `upstreamModelSchema`, `cloneValue`, `hasSecret`, `isRecord`, `statelessUpstream`.
- `libs/pricing`: `BILLING_METRICS`, `parseNonNegativeDecimalString`, `canonicalizePricingSelector`, `validateModelPricing`.
- `libs/protocols`, `libs/translate`: `toCompactPayloadShape`, `buildOpenAIResponsesWebSocketBody`, `serializeOpenAIImagesEditsRequest`, `serializeModelFieldOpenAIAudioTranscriptionRequest`, `serializeRerankRequest`, `serializeDecisionRequest`, `DEFAULT_RERANK_PATHS`, `DEFAULT_DECISION_PATHS`.

JavaScript behavior includes the `trim` whitespace set, `toLowerCase`, WHATWG URL parsing, Fetch `Headers` value normalization and merging, `encodeURIComponent`, `JSON.stringify`, `Date.parse` (see `gateway-web-search.md` section 17) and own-property order.

## 1. Vectors

Vectors are in `internal/upstreams/custom/testdata/vectors/`.

- For entries with `requests` (`fetchCustomModels`, `customFetchModels`, `customUpstreamRegistration.getModels`), answer exchanges in argument order. Each is `{status = 200, headers, body}` or `{error: message}` (fetcher fails with `Error`). Apply `JSON.stringify` to object bodies first. `requests` records outgoing `{url, method, headers, body?}` in order with header rows as supplied to the fetcher.
- In addition to `name` and `message` errors may include `httpResponse`, `displayResponse` and `cause`. See `upstreams-core-scenarios.md` for notation.
- The first argument of `applyCustomProtocolHeaders` lists only `apiKey`.
- `stagePorts.json` contains stage port declarations in the format of `upstreams-core-stages.md`.
- `customConfigSchema` and `customManualModelsSchema` are Zod results in the same format as `upstreams-core-control-plane.md`.
- `scenario-pipelines.json`, `scenario-anthropic.json` and `scenario-responses.json` follow `upstreams-core-scenarios.md` with `pipeline` naming the operation. Fix the random multipart boundary to `00112233445566778899aabbccddeeff`.

## 2. shared

`src/index.ts` only re-exports symbols.

### defaults.ts

See the same-named vector for the full value of `CUSTOM_DEFAULT_OPTIONS`.

### retention.ts

`CUSTOM_OPENAI_RESPONSES_RETENTION_MAX_SECONDS` is 315360000 (ten 365-day years).

### ingress-header-rules.ts

`customIngressHeaderNameIssue(value)` trims and lowercases, then returns the first matching result in order.

| Condition | Result |
|---|---|
| Does not match `HTTP_FIELD_NAME_PATTERN`: ``/^[!#$%&'*+\-.^_`\|~0-9A-Za-z]+$/`` (`\|` is a Markdown escape) | `invalid` |
| In `ANTHROPIC_MESSAGES_OWNED_HEADER_NAMES`: `anthropic-beta` | `anthropic-messages-owned` |
| In `TRANSPORT_OWNED_HEADER_NAMES` or starts with any of `TRANSPORT_OWNED_HEADER_PREFIXES` | `transport-owned` |
| Otherwise | null |

`TRANSPORT_OWNED_HEADER_NAMES`: `accept-encoding`, `authorization`, `cdn-loop`, `connection`, `content-encoding`, `content-length`, `content-type`, `cookie`, `expect`, `forwarded`, `host`, `keep-alive`, `proxy-authorization`, `proxy-authenticate`, `proxy-authentication-info`, `proxy-connection`, `te`, `trailer`, `transfer-encoding`, `true-client-ip`, `upgrade`, `x-api-key`, `x-client-ip`, `x-floway-admin-key`, `x-floway-session`, `x-forwarded-for`, `x-forwarded-host`, `x-forwarded-proto`, `x-goog-api-key`, `x-openai-actor-authorization`, `x-real-ip`.

`TRANSPORT_OWNED_HEADER_PREFIXES`: `cf-`, `sec-websocket-`, `x-forwarded-`.

Lowercasing precedes pattern matching, so U+212A (Kelvin sign) counts as `k`.

`isCustomIngressHeaderValue(value)` returns true if every character is HTAB, 0x20–0x7E or 0x80–0xFF. Empty strings pass.

## 3. runtime/config.ts

### Types

`CustomUpstreamConfig`:

| Field | Type | Notes |
|---|---|---|
| `apiKey` | string | Trimmed. Empty means anonymous access |
| `baseUrl` | string | Trimmed with original spelling preserved |
| `endpoints` | ModelEndpoints | May be empty |
| `pathOverrides?` | Key to path | |
| `ingressHeadersRules` | `{key, value: string \| null}[]` | null passes through the client value |
| `modelsFetch` | `{enabled, authStyle, endpoint?}` | `authStyle` is `bearer`, `x-api-key` or `x-goog-api-key` |
| `openaiResponsesRetentionSeconds` | number | L2 resumption retention in seconds |
| `openaiResponsesWebSocket` | boolean | |

`CUSTOM_PATH_OVERRIDE_KEYS` (with Set `PATH_OVERRIDE_KEYS`) contains `/completions`, `/chat/completions`, `/responses`, `/messages`, `/v1beta/models`, `/embeddings`, `/alpha/search`, `/images/generations`, `/images/edits`, `/audio/transcriptions` and `/audio/speech`.

`CUSTOM_AUTH_STYLES` is the Set of three auth styles.

### parseCustomUpstreamConfig(config)

Throw `Error` with the prefix `Malformed custom upstream config: ` omitted from the table below. Non-object config produces `config must be an object`. Validate and emit fields in table order, dropping unknown keys.

| Field | Function | Rules and messages |
|---|---|---|
| `apiKey` | `apiKeyField` | Non-string: `apiKey must be a string`. Trim |
| `baseUrl` | `baseUrlField` | Apply `nonEmptyStringField(value, field)`. Non-string or blank after trimming: `baseUrl must be a non-empty string`. Trimmed URL unparseable or outside HTTP(S): `baseUrl must be an http(s) URL` |
| `endpoints` | `endpointsField` | Label `custom upstream config: endpoints`, empty allowed |
| `pathOverrides` | `pathOverridesField` | Omit if undefined. See below |
| `clientProfile` | `clientProfileField` | Accept undefined and null and omit the key. Any other value: `clientProfile must be one of claude-code` |
| `ingressHeadersRules` | `ingressHeadersRulesField` | See below |
| `modelsFetch` | `modelsFetchField` | See below |
| `openaiResponsesRetentionSeconds` | `openaiResponsesRetentionSecondsField` | Undefined defaults to 0. Require a safe integer in `[0, maximum]` or report `openaiResponsesRetentionSeconds must be an integer between 0 and 315360000`. Reject null and preserve `-0` |
| `openaiResponsesWebSocket` | `openaiResponsesWebSocketField` | Undefined defaults to false. Non-boolean: `openaiResponsesWebSocket must be a boolean` |

**pathOverrides**: non-objects produce `pathOverrides must be an object`. Process in key order. Unknown keys produce `unsupported pathOverrides key {key}`. Validate values with `validateUpstreamPath(path, "pathOverrides.{key}")` and propagate its error text. Store trimmed values and retain empty objects.

**ingressHeadersRules**: non-arrays produce `ingressHeadersRules must be an array`. For each entry use `P = ingressHeadersRules[{i}]`.

1. Non-object or keys other than `key` and `value`: `P must contain only key and value`.
2. Non-string `key` or `customIngressHeaderNameIssue` equal to `invalid`: `P.key must be a valid HTTP header name`. Trim and lowercase the key first. Subsequent messages use this normalized key.
3. `anthropic-messages-owned`: `P.key {key} is owned by the Anthropic Messages protocol`. `transport-owned`: `P.key {key} is owned by the HTTP transport`.
4. If `value` is neither string nor null (including missing), report `P.value must be a string or null`.
5. Null: a second null for the same key produces `ingressHeadersRules passes {key} through more than once`.
6. String: if `isCustomIngressHeaderValue` is false report `P.value is not a valid HTTP header value`. Store after stripping surrounding spaces and HTABs.

A key may have several fixed values alongside one passthrough rule.

**modelsFetch**: undefined defaults to `{enabled: true, authStyle: "bearer"}`. Non-objects produce `modelsFetch must be an object`. Non-boolean `enabled` produces `modelsFetch.enabled must be a boolean`. Validate `authStyle` with `customAuthStyleField` and report `modelsFetch.authStyle must be "bearer", "x-api-key", or "x-goog-api-key"` if invalid. Omit `endpoint` for undefined, null or an empty string, otherwise apply `validateUpstreamPath(endpoint, "modelsFetch.endpoint")`.

### Other symbols

| Symbol | Behavior |
|---|---|
| `isRecord` | Non-null, non-array object |
| `validateCustomManualModels(value)` | `modelsField(value ?? [], "custom")` |
| `assertCustomUpstreamRecord(record)` | If kind differs from `custom` throw `Error`: `Expected custom upstream record, got {kind}`. Otherwise return a new record with parsed config and all other fields unchanged |
| `parseCustomConfigFromSnapshot(snapshot)` | `createSnapshotConfigReader("custom", parseCustomUpstreamConfig)` |

## 4. runtime/fetch.ts

`ANTHROPIC_VERSION` is `2023-06-01`. In `DEFAULT_CUSTOM_PATHS` the default path for `/v1beta/models` is itself. Other paths use `/v1` plus the key.

| Function | Behavior |
|---|---|
| `pathOverrideFor(config, key)` | Use the override when present (even an empty string), otherwise the default |
| `trimTrailingSlashes(path)` | Strip all trailing `/` |
| `derivedPathFor(config, key, suffix)` | Strip trailing `/` from the parent path and append the suffix. If the path includes a query, append after the query |
| `geminiModelIdOf(id)` | Remove one leading `models/` (case-sensitive). If blank after trimming throw `Error`: `Invalid Gemini upstream model id: {JSON.stringify(id)}`. Return the untrimmed result |
| `geminiGenerateContentPath(config, modelId, action)` | `{path for /v1beta/models without trailing /}/{encodeURIComponent(modelId)}:{action}`, for action `streamGenerateContent` append `?alt=sse`. A lone surrogate throws `URIError`: `URI malformed` |
| `hasHeaderLine(lines, name)` | Compare in lowercase. `name` must be lowercase |
| `replaceHeaderLine(lines, name, value)` | Delete all same-name rows and append the new row |

### customFetchModels(config, init, fetcher, cursor?)

The runtime and editor use the same `modelsFetch.authStyle` choices and default endpoint. An explicit `modelsFetch.endpoint` takes precedence. Inference path overrides and ingress header rules apply only to inference.

| Auth style | Default endpoint and editor placeholder | Headers for a nonempty API key |
|---|---|---|
| `bearer` | `/v1/models` | `Authorization: Bearer {key}` |
| `x-api-key` | `/v1/models` | `x-api-key: {key}` and `anthropic-version: 2023-06-01` if the version is absent |
| `x-goog-api-key` | `/v1beta/models` | `x-goog-api-key: {key}` |

Normalize caller headers through `Headers` (lowercase names, sort and merge). Replace the selected credential case-insensitively and preserve other headers. An empty key adds no headers.

Send GET to `joinBaseAndPath(baseUrl, path)` on every page. Start with the selected endpoint verbatim. Rebuild each continuation from that same endpoint. With no query, append `?{name}={encodeURIComponent(value)}`. With an existing query, use `URLSearchParams.set(name, value)`, replacing the first matching pair in place, dropping later matches and retaining the order of other pairs. This serializes spaces as `+` and slashes as `%2F`.

## 5. runtime/fetch-models.ts

`fetchCustomModels(config, fetcher)` uses `fetchUpstreamModels` for each page. A request failure or invalid envelope fails the entire listing. On success return `{data: CustomRawModel[]}` in encounter order, retaining the first occurrence of each exact ID and its metadata across all pages.

Track every continuation by parameter name and value. A repeated pair fails before it is followed again. Allow up to 100 requests including the first. Page 100 may terminate successfully. If it requires another page, fail before request 101. Both failures raise `UpstreamModelsUnavailableError` with a null HTTP response and a cause identifying the repeated pair or the 100-page limit.

`CustomRawModel` requires `id` and optionally accepts `created`, `created_at`, `display_name`, `name`, `owned_by`, `limits`, `pricing`, `kind`, `generation` and `opaqueBlobCompatibilityScope`.

Parse each page independently. Require an object with an array in `models` or `data`. Skip rejected entries and use nonempty strings without trimming.

1. When `models` is an array, use `parseGeminiModel` even if `data` is also an array. A nonempty `nextPageToken` supplies `pageToken` even on an empty or fully filtered page. Ignore `has_more`.
2. Otherwise parse `data` with `parseRawModel`. Continue only for boolean `has_more: true` and a nonempty raw array. Use a nonempty `last_id`, falling back to the last successfully parsed ID on this page before deduplication. Finish if neither exists.
3. For data pages, `object: "list"` always selects `after`. Otherwise `x-api-key` auth or the presence of `first_id` or `last_id` (including null) selects `after_id`. All other pages use `after`. The value of `first_id` never supplies the cursor.

`parseRawModel(value)` returns null for non-objects or when `id` is not a nonempty string. Omit other invalid fields individually while keeping the row.

| Field | Rule |
|---|---|
| `created` | `optionalNumberField`: finite number |
| `created_at`, `display_name`, `name`, `owned_by` | `optionalStringField`: nonempty string |
| `limits` | `parseLimits` |
| `pricing` | `parsePricing` |
| `kind` | `parseKind`: one of five model kinds |
| `generation`, `opaqueBlobCompatibilityScope` | Use core validators and omit on exception |

`parseLimits(model)` takes the first finite number per field and returns undefined if all are missing.

| Output | Preferred | Alternative |
|---|---|---|
| `max_output_tokens` | `limits.max_output_tokens` | `limit.output` |
| `max_context_window_tokens` | `limits.max_context_window_tokens` | `limit.context` |
| `max_prompt_tokens` | `limits.max_prompt_tokens` | `limit.input` |

Use `limit` only for an object with finite numeric `limit.context`. Allow either sign and fractional values.

`parsePricing(value)` returns undefined for the entire pricing value on any error. Require an object with array `entries` and only top-level key `entries`. Each entry must be an object containing only `selector` and `rates`. Require object `rates` with keys in `BILLING_METRICS` and at least one rate. Validate values with `parseNonNegativeDecimalString` (numbers invalid). `selector` must be absent or a normalizable object. Require nonempty `entries` and successful `validateModelPricing`. Output normalized rates and omit empty selectors.

`parseGeminiModel(value)` returns null for non-string `name`. Strip one leading `models/` from `name` to obtain the ID and return null if empty. Nonempty `displayName` supplies `display_name`. Write finite numeric `inputTokenLimit` to both `max_prompt_tokens` and `max_context_window_tokens`, and `outputTokenLimit` to `max_output_tokens`. Omit `limits` if both are absent. If `supportedGenerationMethods` is an array lacking `generateContent` return null. Non-arrays bypass filtering.

## 6. runtime/infer-endpoints.ts

`inferEndpointsFromModelId(id)` lowercases and checks in order.

1. Split on `/[/_\-.]+/`. If any token belongs to `EMBEDDING_TOKENS` return `{openaiEmbeddings: {}}`. The set contains `embed`, `embedding`, `embeddings`, `bge`, `e5`, `gte`, `uae`, `nomic` and `voyage`.
2. Match for `/^gpt-image(-|$)/`: `{openaiImagesGenerations: {}, openaiImagesEdits: {}}`.
3. Any token in `AUDIO_TRANSCRIPTION_TOKENS` (`whisper`, `transcribe`): `{openaiAudioTranscriptions: {}}`.
4. Any `tts` token: `{openaiAudioSpeech: {}}`.
5. Otherwise null.

Neither `:` nor space is a separator.

## 7. runtime/models.ts

`projectCustomModels(record, manualModels, response?)` outputs all manual models before automatic models. With `modelsFetch.enabled` false or `response` absent, output only manual models. Drop automatic entries whose `id` equals any manual model's `upstreamModelId`.

Layer options in order from `CUSTOM_DEFAULT_OPTIONS` to `record.optionOverrides`. Manual models also apply their own `optionOverrides`.

### projectCustomManualModels(record, manualModels)

| Field | Value |
|---|---|
| `id` | `publicModelId(model)` |
| `upstreamModelId`, `upstreamData` | `model.upstreamModelId` |
| `limits` | Copy, defaulting to `{}` |
| `kind` | `kindForEndpoints(endpoints)`, ignoring declared kind |
| `endpoints`, `options` | |
| `opaqueBlobCompatibilityScope` | Defaults to `{bindToUpstream: true}` |
| `rerankTarget`, `decisionTarget`, `pricing` | Include when present |
| `display_name` | Include when defined, even an empty string |
| `generation` | Only when inferred kind is `generation` and a value exists |

### Automatic models

Process automatic models in response order. Skip empty IDs, IDs already supplied manually, `rerank` and `decision` rows, and rows with no inferred endpoints. A configured metadata provider still receives an empty batch if the filter removes every candidate.

The first metadata provider receives each automatic model in `kind`, `endpoints`, `upstreamModelId`, `display_name`, `limits`, `pricing`, `generation`, `opaqueBlobCompatibilityScope` order. Omit absent optional fields. Validate each returned batch with `modelsField` before passing it to the next provider.

Without a metadata provider, emit `id`, `upstreamModelId`, `limits`, `kind`, `endpoints`, `upstreamData`, `options` and `opaqueBlobCompatibilityScope` in that order. Both IDs and `upstreamData` use the original ID. Infer `kind` from the endpoints. The default limits are `{}` and the default scope is `{bindToUpstream: true}`.

Append optional fields in order: `display_name` (from `display_name ?? name`), `owned_by`, `created`, `pricing` and `generation`. For `created` prefer a numeric value, otherwise use `floor(Date.parse(created_at) / 1000)` and omit it if unparseable.

`autoModelEndpoints(model, configured)`:

| `kind` | Condition in order | Endpoints |
|---|---|---|
| `embedding` | | `openaiEmbeddings` |
| `transcription` | | `openaiAudioTranscriptions` |
| `speech` | | `openaiAudioSpeech` |
| `generation` | Declared output includes image but excludes text, and configured has an image endpoint or `geminiGenerateContent` | configured |
| | Same output, configured has neither | Both image endpoints |
| | Declared output excludes image, configured has both image and text endpoints | `withoutImageEndpoints(configured)`: copy without either image key |
| | Otherwise | configured |
| Missing | | `inferEndpointsFromModelId(id) ?? configured` |

`autoModelGeneration(kind, rawModel, endpoints)` returns undefined for kinds other than `generation`. With declared generation use `reconcileGenerationForEndpoints` if output conflicts with endpoints, otherwise retain the declaration. Without a declaration use `{modalities: {input: ["text", "image"], output: ["image"]}}` for image-only endpoints without text, otherwise undefined.

## 8. runtime/registration.ts

`customUpstreamRegistration` uses kind `custom`, `catalogMode` set to `hybrid`, `defaultOptions` to `CUSTOM_DEFAULT_OPTIONS`, `pipelines` to `customPipelines` and `projectManualModels` to `projectCustomManualModels`. There are no scheduled tasks.

| Method | Behavior |
|---|---|
| `optionDefaultsForRecord(record)` | Always `CUSTOM_DEFAULT_OPTIONS` without reading config |
| `requiresNetworkForModels(record)` | `config?.modelsFetch?.enabled !== false`. Skip config validation |
| `sameRemoteConnection(previous, next)` | Parse both configs (throw if invalid). Compare `baseUrl`, `apiKey`, endpoint key sets (`sameEndpoints`, ignoring order) and all three `modelsFetch` fields. Ignore other fields |
| `getModels(record, {fetcher, manualModels = []})` | Skip requests when `enabled` is false |

## 9. pipelines

### applyCustomProtocolHeaders(config, authStyle, baseHeaders, {bodyKind?})

1. Delete `authorization`, `x-api-key` and `x-goog-api-key`.
2. For a nonempty key set credentials as Secret values using `x-api-key: {key}` (if `anthropic-version` is missing also set it to `2023-06-01`), `authorization: Bearer {key}` or `x-goog-api-key: {key}`.
3. If `bodyKind` (default `json`) equals `json` set `content-type: application/json`. Otherwise remove `content-type` for body serialization to supply.

Credentials and `content-type` therefore take priority over operator rules, while `anthropic-version` rules take priority over defaults.

### stage

**filterInboundHeadersStage**: named `custom:filter-inbound-headers`, needs `upstream` and `inbound.http.headers`, consumes the latter and provides `outbound.http.headers`. All operations behave identically, corresponding to `customFilterInboundHeadersStage` and `customAnthropicMessagesFilterInboundHeadersStage`.

Emit in rule order. Fixed values use `[key, value]`. Passthrough emits each matching client value under the rule's key.

Only headers with matching rules go upstream.

**customNormalizeGeminiModelStage**: named `custom:normalize-gemini-model`, needs and provides `model`. Replace `upstreamModelId` with the result of `geminiModelIdOf` for all downstream stages. Retain the original object when unchanged.

`buildCustomHttpRequest(op, build)` uses `createBuildHttpRequestStage` named `custom:{slug}:build-http-request` and passes `parseCustomConfigFromSnapshot(upstream)` to build.

### customPipelines

Each pipeline is named `custom:{slug}`. Requests combine shared operation keys with `inbound.http.headers`. Stages run in order from filter through any extra stages in the table, build, `createDecodeProtocolResponseStage(op)`, `readHttpResponseStage` and `sendHttpStage`. All methods are POST. Set `{m}` to `upstreamModelId` at the end of the body, preserving the original position of an existing key.

| op | path | auth | body |
|---|---|---|---|
| `alphaSearch` | `/alpha/search` | bearer | `{...payload, model}` |
| `openaiCompletions` | `/completions` | bearer | `{...payload, model}` |
| `openaiChatCompletions` | `/chat/completions` | bearer | `{...payload, stream: true, model}` |
| `openaiResponses` | See below | bearer | See below |
| `openaiResponsesInputTokens` | `/responses` with derived suffix `/input_tokens` | bearer | `{...payload, model}` |
| `anthropicMessages` | `/messages` | x-api-key | `{...payload, stream: true, model}` |
| `anthropicMessagesCountTokens` | `/messages` with derived suffix `/count_tokens` | x-api-key | `{...payload, model}` |
| `geminiGenerateContent` | `geminiGenerateContentPath(…, "streamGenerateContent")` | x-goog-api-key | Payload unchanged |
| `geminiGenerateContentCountTokens` | As above, `countTokens` | x-goog-api-key | `{generateContentRequest: {...payload, model: "models/{m}"}}` |
| `openaiEmbeddings` | `/embeddings` | bearer | `{...payload, model}` |
| `openaiImagesGenerations` | `/images/generations` | bearer | `{...payload, model}` |
| `openaiImagesEdits` | `/images/edits` | bearer | `serializeOpenAIImagesEditsRequest`, multipart or JSON, with `bodyKind` taking its kind |
| `openaiAudioTranscriptions` | `/audio/transcriptions` | bearer | `serializeModelFieldOpenAIAudioTranscriptionRequest`, multipart |
| `openaiAudioSpeech` | `/audio/speech` | bearer | JSON with the upstream model ID |
| `rerank` | `rerankTarget.path`, default `DEFAULT_RERANK_PATHS[protocol]` | bearer | `serializeRerankRequest(protocol, m, payload)` |
| `decision` | `decisionTarget.path`, default `DEFAULT_DECISION_PATHS[protocol]` | x-goog-api-key for `gemini-decisions`, otherwise bearer | `serializeDecisionRequest(protocol, m, payload)` |

Extra stages after filter are `attachAnthropicBetaHeaderStage` for both Anthropic operations and `customNormalizeGeminiModelStage` for both Gemini operations.

For rerank and decision without a target, `build` throws before sending a request. `pathOverrides` leaves both operations unaffected. Custom has no retries or dedicated rate limit handling. Return 429 as an ordinary error.

### openaiResponses

Filter leads to the session branch named `custom:openai-responses:manage-session`.

| Resolver | Value |
|---|---|
| retention | When `model.options.openaiResponsesStore` is `force-false` use 0, otherwise the configured value |
| scope key | `JSON.stringify([joinBaseAndPath(baseUrl, path for /responses), apiKey])` |
| WebSocket | `openaiResponsesWebSocket` |

On edge `http` (`custom:openai-responses:http`), when `action` is `compact` derive the path from `/responses` with suffix `/compact` and use body `{...toCompactPayloadShape(payload), model}`. Otherwise use path `/responses` and body `{...payload, stream: true, model}`. Continue with `createDecodeOpenAIResponsesStage()`, `readHttpResponseStage` and `sendHttpStage`.

On edge `ws` (`custom:openai-responses:ws`), stage `custom:openai-responses:send-ws` supports graceful interrupt with no size limit or control handler. Use URL `toWebSocketUrl(joinBaseAndPath(baseUrl, path for /responses))`, headers `applyCustomProtocolHeaders(config, "bearer", headers, {bodyKind: "none"})` and message `buildOpenAIResponsesWebSocketBody(payload, m)`.

## 10. control-plane

`customConfigSchema` fields in order

| Field | Schema |
|---|---|
| `baseUrl` | Nonempty string |
| `endpoints` | `modelEndpointsSchema` |
| `apiKey` | string |
| `pathOverrides?` | String-to-string record or null |
| `clientProfile?` | Enum of `['claude-code']` or null. Non-null values (including a present key with undefined value) produce issue `invalid_value`, `values: ["claude-code"]` with message `Invalid input: expected "claude-code"` |
| `ingressHeadersRules` | Array of strict `{key: string, value: string \| null}` |
| `modelsFetch?` | `{enabled: boolean, authStyle: enum, endpoint?: string}` |
| `openaiResponsesRetentionSeconds?` | Integer from 0 through 315360000 |
| `openaiResponsesWebSocket?` | boolean |

`customManualModelsSchema` is an array of `upstreamModelSchema`.

`customControlPlaneRegistration` uses kind `custom`. `createBodyFields` contains `config` and optional `manual_models`. There are no dedicated routes or state methods.

| Method | Behavior |
|---|---|
| `normalizeConfig(record)` | `assertCustomUpstreamRecord(record).config` |
| `mergeConfigPatch(existing, patch)` | Deep-copy existing config (empty for non-objects) and patch before shallow merging. Delete `patch.pathOverrides` and `patch.clientProfile` for null values. Keep other nulls for subsequent validation to reject. Skip validation here |
| `validateManualModels(raw)` | `validateCustomManualModels` |
| `serializeRedacted(base, upstream, manualModels)` | Parsed config contains `baseUrl`, `endpoints`, `pathOverrides?`, `ingressHeadersRules`, `modelsFetch`, `openaiResponsesRetentionSeconds`, `openaiResponsesWebSocket` and `apiKeySet`. Omit `apiKey` |
| `serializeFull(…)` | Full parsed config |
| `serializeBlueprint(base)` | config: `baseUrl: ""`, `apiKey: ""`, `endpoints: {openaiChatCompletions: {}}`, `ingressHeadersRules: []`, `modelsFetch: {enabled: true, authStyle: "bearer"}`, `openaiResponsesRetentionSeconds: 0`, `openaiResponsesWebSocket: false`, `manual_models: []`, `state: null` |

Both serializers append `kind`, `config`, `manual_models` (deep copy) and `state` (`statelessUpstream`, throws for non-null) after the base. Fixed header values count as public and appear in redacted results.
