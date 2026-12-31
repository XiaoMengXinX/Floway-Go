# upstreams/core/shared

Types, validators, option catalog, registry and metric display logic shared by upstreams, gateway and dashboard. All functions except `createLayeredUpstreamRegistry` and `createSnapshotConfigReader` are pure.

Dependencies:

- `libs/pricing`: `BILLING_METRICS`, `canonicalizePricingSelector`, `parseNonNegativeDecimalString`, `validateModelPricing`, types `ModelPricing`, `PriceVector`, `PricingSelector`, `BillingMetric`.
- `libs/protocols`: `DECISION_PROTOCOLS`, `RERANK_PROTOCOLS` and corresponding types.

JavaScript semantics used: own-property enumeration order, UTF-16 length and code unit ordering, `trim` whitespace set, `toUpperCase`, `JSON.stringify`, Number to string conversion and RegExp without flags.

## Conventions

- “Object” means a non-null, non-array object (`isRecord`).
- “Omitted” means absent key or undefined value. Validate null as an ordinary value unless specified otherwise.
- Throw `Error` unless specified. X in `Malformed X: Y` is the caller-supplied label.
- `JSON(v)` in messages means `JSON.stringify(v)`. Undefined v yields text `undefined`.
- Returned objects contain only listed keys. Handling of unknown input keys is specified individually.

## Vector format

Located in `internal/upstreams/core/shared/testdata/vectors/`. `constants.json` lists exported constants by `name`, representing regexes as `{"$regexp": [source, flags]}`. Function values appear as `{"$fn": [[input, output], ...]}`.

- `validateOptionOverridesRecord`: Tests supply the second argument. The three messages are `NOT-OBJECT`, `INVALID<id|reason>`, `UNKNOWN<id1|id2>` respectively.
- `resolveUpstreamMetricDisplaySeries`: The third argument names the resolve callback. `null` always returns null. `name-a-only` when `identity.name` is `a` returns `quotaPercentDisplay(options, 'used', base)`, otherwise null. `base` matches the display argument in `quotaPercentDisplay.json`.
- `createSnapshotConfigReader`: `upstreams` supplies two snapshots with equal contents and distinct identities. `parseResults` lists successive parse callback results (`$throw` indicates a throw). `steps` records each read result and cumulative `parseCalls`.
- `createLayeredUpstreamRegistry`: Represent registrations by `kind#label`, with identical strings denoting the same object. Each step records `op`, `args`, `result` or `error`, listeners in notification order (`notified`), then resulting `version` and `list`. The second argument of `subscribe` identifies whom the listener unsubscribes during its callback.
- `UpstreamGoneError` records properties after construction.

## client-profiles.ts

| Symbol | Behavior |
|---|---|
| `CLIENT_PROFILES` | `['claude-code']` |
| `isClientProfile(value)` | Value is a string exactly matching one entry |

## disabled-public-models.ts

- `normalizeDisabledPublicModelIds(ids)`: Process each item. Non-strings throw `disabledPublicModelIds entries must be strings, got ${typeof}`, with `typeof` equal to `object` for null and arrays. Trim strings, skip empty values and keep first occurrences. Return a new array.
- `parseDisabledPublicModelIdsWire(value)`: Undefined returns `[]`. Non-array throws `disabled_public_model_ids must be an array of strings`. Any non-string element throws `disabled_public_model_ids entries must be strings`. Then normalize as above. Explicit null raises an error.

## endpoints.ts

`ModelEndpoints` maps endpoint keys to empty objects. Key presence indicates support.

| Constant | Value (in order) |
|---|---|
| `MODEL_KINDS` | `generation`, `embedding`, `rerank`, `transcription`, `decision` |
| `GENERATION_ENDPOINT_KEYS` | `openaiCompletions`, `openaiChatCompletions`, `openaiResponses`, `anthropicMessages`, `geminiGenerateContent`, `openaiImagesGenerations`, `openaiImagesEdits` |
| `CHAT_ENDPOINT_KEYS` (internal) | `openaiChatCompletions`, `openaiResponses`, `anthropicMessages`, `geminiGenerateContent` |
| `IMAGE_ENDPOINT_KEYS` | `openaiImagesGenerations`, `openaiImagesEdits` |

The full endpoint key set also includes `openaiEmbeddings`, `openaiAudioTranscriptions`, `openaiAudioSpeech`, `rerank`, `decision`.

| Function | Behavior |
|---|---|
| `parseModelKind(value, label = 'model kind')` | Return the value if among `MODEL_KINDS`, otherwise throw `${label} is invalid: ${JSON(value)}` |
| `hasChatEndpoint(endpoints)` | Any chat key is defined |
| `hasTextGenerationEndpoint(endpoints)` | Has `openaiCompletions` or any chat key |
| `hasImageEndpoint(endpoints)` | Any image key is defined |
| `kindForEndpoints(endpoints)` | Check in order: `openaiEmbeddings` → `embedding`, `rerank` → `rerank`, `openaiAudioTranscriptions` → `transcription`, `openaiAudioSpeech` → `speech`, `decision` → `decision`, defaulting to `generation`. Empty maps also yield `generation` |

## hue.ts

`UPSTREAM_HUE_DEGREES` is 360. `normalizeUpstreamHue(value)`: Non-number throws `upstreamHue must be a number, got ${typeof}`. Values other than integers in `[0, 360)` throw `upstreamHue must be an integer in [0, 360), got ${value}`, including NaN and Infinity. Return valid values unchanged, preserving `-0` as `-0`.

## layered-registry.ts

`createLayeredUpstreamRegistry({entryLabel, registryLabel})` creates a two-layer registry with builtins and overlays partitioned by plugin ID. Returned handle: `registry`, `registerBuiltin`, `subscribe`, `getVersion`, `clearPluginOverlaysForTesting`, `replaceAllBuiltinsForTesting`.

A registration is an object with `kind`, compared by reference. Each kind belongs to at most one plugin overlay. Overlays shadow same-named builtins. Version starts at 0.

Each change increments version by one, then synchronously invokes a snapshot of listeners subscribed at the start of the change. Unsubscribing another listener during a callback leaves its current notification intact. Listener exceptions stop subsequent notifications and propagate to the caller after state updates.

| Operation | Behavior |
|---|---|
| `registerBuiltin(r)` | Validate kind with `assertUpstreamKind`. Registering the same object again has no effect. Different objects sharing a kind throw `${entryLabel} "${kind}" is already registered in ${registryLabel}`. Additions bump version |
| `registry.find(kind)` | Prefer overlay, then builtin, otherwise undefined |
| `registry.get(kind)` | As above, throwing `${entryLabel} "${kind}" is not registered in ${registryLabel}` if absent |
| `registry.has(kind)` | Present in either layer |
| `registry.isBuiltin(kind)` | Present among builtins even if shadowed |
| `registry.list()` | List in builtin registration order, substituting corresponding overlays. Then list kinds absent from builtins in plugin overlay insertion order. Return a new array |
| `registry.kinds()` | Kinds of entries in `list()` |
| `registry.getPluginOwner(kind)` | ID of plugin providing overlay or null |
| `registry.setPluginOverlay(pluginId, rs)` | See below |
| `registry.clearPluginOverlay(pluginId)` | Return false if plugin lacks overlay, otherwise remove it, bump version and return true |
| `subscribe(listener)` | Return a repeatable unsubscribe function. Register each function only once |
| `getVersion()` | Current version |
| `clearPluginOverlaysForTesting()` | Return false without overlays, otherwise clear all, bump version once and return true |
| `replaceAllBuiltinsForTesting(rs)` | Fully validate new list first (duplicate rules as for `registerBuiltin`), then replace builtins, clear all overlays, bump version once and return previous builtin array. Even an empty list bumps version |

`setPluginOverlay` validates each item before changing any state:

1. `assertUpstreamKind(kind)`.
2. Duplicate kind within list: `Plugin "${pluginId}" registers duplicate ${entryLabel} "${kind}"`, even for the same object.
3. Kind owned by another plugin: `${entryLabel} "${kind}" from plugin "${pluginId}" conflicts with plugin "${ownerId}"`.

An empty list is equivalent to `clearPluginOverlay`. Return false if order, kinds and object identities all match the existing overlay (internal function `sameOverlay`). Reordering alone counts as a change. Otherwise replace the entire overlay, bump version once and return true. Updating a plugin preserves its position in plugin order. Clearing then setting again moves it to the end.

## metrics

### Types

| Type | Fields |
|---|---|
| `UpstreamMetricIdentity` | `name: string`, `labels` (string keys to string, number, boolean or null) |
| `UpstreamMetricObservation` | Identity plus `value: number` |
| `UpstreamMetricSample` | Identity plus `timestamp: number`, `value: number` |
| `UpstreamMetricDisplay` | `name`, `labelKey: string \| null`, optional `labelValues`, `unit` (`percent`, `usd`, `credits`, `count`, `none`), `axisPriority`, `windowSeconds: number \| null`, `emptyValue: number \| null`, `form` (`line`, `area`), `toDisplayValue(number)` |

### identity.ts

`normalizeUpstreamMetricIdentity(name, labels)` returns `{name, labels}`, rebuilding labels in ascending UTF-16 code unit order by key. Throws `TypeError`:

| Condition (in check order) | Message |
|---|---|
| Name is not a string or is empty | `Upstream metric name must be a nonempty string` |
| Labels is not an object | `Upstream metric labels must be an object` |
| Empty key | `Upstream metric label names must be nonempty strings` |
| Numeric value is NaN or infinite | `Upstream metric number labels must be finite` |
| Value is undefined, object or array | `Upstream metric labels must be flat JSON values` |

Perform the last three checks per key in sorted order. Preserve keys like `__proto__` as ordinary data. Integer keys still appear first in numeric order in the resulting object per JavaScript rules.

`upstreamMetricIdentityKey({name, labels})`: After normalization return compact JSON text of `[name, labels]`. `-0` serializes as `0`. String `"1"` and number `1` produce distinct keys.

### display.ts

| Symbol | Behavior |
|---|---|
| `QUOTA_DISPLAYS` | `remaining`, `used` |
| `upstreamMetricAxisPriority` | `subscriptionQuota` 100, `remainingQuota` 90, `includedBalance` 80, `entitlement` 70, `activityCost` 60, `extraUsage` 50, `purchasedBalance` 40, `unknown` 0 |
| `quotaPercentDisplay(options, storedDirection, display)` | Copy display and set `unit` to `percent`. `toDisplayValue(v)` returns v if `options.quotaDisplay` equals `storedDirection`, otherwise `100 - v`, without clamping |
| `formatUpstreamMetricIdentity(identity)` (internal) | Use name without labels, otherwise `name{k=v,k=v}`. Format strings as JSON text and other values with String. Keep original object label order without sorting |
| `groupUpstreamMetricSamples(samples)` | Group by identity key in first-occurrence order, preserving input order within groups. Build group `identity` from first sample's `name` and original `labels` reference. Invalid identity throws the errors above |
| `rawMetricDisplay(identity)` (internal) | `name` is formatted text, `labelKey`, `windowSeconds`, `emptyValue` are null, `unit` is `none`, `axisPriority` is 0, `form` is `line` and `toDisplayValue` is the identity function |
| `resolveUpstreamMetricDisplaySeries(samples, options, resolve)` | After grouping call `resolve(identity, options)` per group, using `rawMetricDisplay` for null results. Each result entry is `{identity, samples, display}` |

## model-config.ts

### `UpstreamModelConfig`

| Field | Type | Notes |
|---|---|---|
| `kind` | ModelKind | Declared value, potentially different from endpoint inference |
| `endpoints` | ModelEndpoints | Nonempty |
| `display_name` | Optional string | |
| `limits` | Optional ModelLimits | |
| `pricing` | Optional ModelPricing | |
| `generation` | Optional GenerationModelInfo | |
| `rerankTarget`, `decisionTarget` | Optional target | |
| `opaqueBlobCompatibilityScope` | Optional | |
| `upstreamModelId` | string | |
| `publicModelId` | Optional string | |
| `optionOverrides` | Optional sparse override | Per-model layer |

`publicModelId(model)`: Return trimmed `publicModelId` if nonempty after trimming, otherwise return `upstreamModelId` unchanged.

### Basic validators

| Symbol | Behavior and errors |
|---|---|
| `isRecord(value)` | Whether value is an object |
| `nonEmptyStringField(value, label)` | Non-string or empty after trimming: `Malformed ${label}: must be a non-empty string`. Return original untrimmed value |
| `optionalStringField(value, label)` | Undefined returns undefined. Non-string: `Malformed ${label}: must be a string`. Empty strings allowed |
| `finiteNumberField(value, label)` (internal) | `Malformed ${label}: must be a finite number` |
| `optionalMetadataRecord(value, label)` (internal) | Undefined returns undefined. Non-object: `Malformed ${label}: must be an object` |
| `optionalNonNegativeIntField(value, label)` (internal) | Undefined returns undefined. Otherwise require nonnegative integer: `Malformed ${label}: must be a non-negative integer` |

Internal constants: `MODEL_ENDPOINT_KEYS` is the Set of all 11 endpoint keys, `RERANK_PROTOCOL_SET` is `cohere-v1`, `cohere-v2`, `jina-v1`, `voyage-v1`, `dashscope-compatible`, `dashscope-native` and `DECISION_PROTOCOL_SET` is `typesafe-systemone`, `openai-decisions`, `gemini-decisions`.

### `endpointsField(value, label, {allowEmpty})`

1. Non-object: `Malformed ${label}: must be an object`.
2. In key order, unknown keys report `Malformed ${label}: unsupported endpoint ${key}` and non-object values report `Malformed ${label}.${key}: must be an object`.
3. No endpoints and `allowEmpty` is not true: `Malformed ${label}: must declare at least one endpoint`.

Return a new empty object for each value, discarding input value contents and retaining input key order.

### Small optional fields (internal)

- `limitsField(value, label)`: Undefined returns undefined. Non-object raises an error. Read only `max_context_window_tokens`, `max_prompt_tokens`, `max_output_tokens`, validating as finite numbers and emitting in that order. Allow either sign and fractions. Ignore unknown keys. Empty object yields empty object.
- `optionOverridesField(value, label)`: Undefined returns undefined, otherwise invoke `validateOptionOverridesRecord` with message `Malformed ${label}: must be an object`, `Malformed ${label}.${id}: ${reason}`, `Malformed ${label}: unknown option ids: a, b`.

### `pricingField(value, label)`

Undefined returns undefined. Check in order:

1. Non-object: `Malformed ${label}: must be an object`.
2. Keys outside `entries`: `Malformed ${label}: unknown fields: a, b`.
3. `entries` is not a nonempty array: `Malformed ${label}.entries: must be a non-empty array`.
4. For each item with path P equal to `${label}.entries[${i}]`:
   - Non-object: `Malformed P: must be an object`.
   - Keys outside `selector`, `rates`: `Malformed P: unknown fields: ...`.
   - If supplied, `selector` must be an object: `Malformed P.selector: must be an object`. Then normalize, reporting `Malformed P.selector: ${original message}` on failure with the original exception as cause.
   - Non-object `rates`: `Malformed P.rates: must be an object`.
   - Unknown metric in rates: `Malformed P.rates: unknown metrics: ...`.
   - Parse rates in `BILLING_METRICS` order, skipping undefined. Propagate parse exceptions unwrapped as `TypeError` or `RangeError` with messages starting with `P.rates.${metric}`.
5. `validateModelPricing` checks the whole value. Failure yields `Malformed ${label}: ${original message}` with the original exception as cause.

Each output entry includes `selector` for nonempty selectors, followed by `rates`. Rates follow `BILLING_METRICS` order with canonical decimal text values.

### `generationField(value, label)`

Undefined returns undefined. Non-object raises an error. Process three fields in order, ignoring unknown keys:

1. `modalities` must be an object. Require both `input` and `output`, validated by `modalityArrayField` with `text`, `image`, `audio` and `text`, `image` respectively.
2. `image_detail_original` must be boolean: `Malformed ${label}.image_detail_original: must be a boolean`. Preserve false.
3. Process `reasoning` via `reasoningField`.

Return undefined if all three are absent.

`modalityArrayField(value, label, allowed)` (internal): Non-array reports `must be an array`. Elements outside allowed report `Malformed ${label}: unknown modality ${JSON(entry)}`. Deduplicate in first-occurrence order. Empty array reports `must have at least one modality`.

`reasoningField(value, label)` (internal), with label R, in order:

| Field | Check |
|---|---|
| Value itself | Non-object: `Malformed R: must be an object` |
| `effort` | Non-object: `Malformed R.effort: must be an object` |
| `effort.supported` | Non-array: `...supported: must be an array`. Non-string or empty entry: `...supported: every entry must be a non-empty string`. Lowercases to `none`: `Malformed R.effort.supported: "none" is declared via R.can_disable`. Empty after deduplication: `...supported: must have at least one entry` |
| `effort.default` | Nonempty string: `Malformed R.effort.default: must be a non-empty string`. Must occur in supported: `Malformed R.effort.default: ${JSON(default)} not in effort.supported` |
| `budget_tokens` | Non-object raises an error. `min`, `max` are optional nonnegative integers. Both present and `max < min`: `Malformed R.budget_tokens: max must be >= min`. Preserve empty objects |
| `adaptive`, `can_disable` | Must be boolean: `must be a boolean`. False counts as omitted |
| Overall | No effort, budget_tokens or adaptive: `Malformed R: must have at least one of effort, budget_tokens, adaptive` |

Output key order: `effort` (`supported`, `default`), `budget_tokens` (`min`, `max`), `adaptive`, `can_disable`.

### Other model fields

- `kindField(value, endpoints, label)` (internal): Use `kindForEndpoints(endpoints)` for undefined, otherwise require one of `MODEL_KINDS`: `Malformed ${label}: must be one of generation, embedding, rerank, transcription, decision`. May disagree with endpoints.
- `rerankTargetField(value, label)` (internal): Undefined returns undefined. Non-object raises an error. Invalid protocol: `Malformed ${label}.protocol: unsupported rerank protocol ${JSON(protocol)}`. If supplied validate `path` via `validateUpstreamPath`, throwing error text directly without `Malformed` prefix. Ignore unknown keys.
- `decisionTargetField(value, label)` (internal): As above, first rejecting unknown keys before protocol: `Malformed ${label}: unknown fields: ...`. Protocol message uses the word `decision protocol`.
- `opaqueBlobCompatibilityScopeField(value, label)`: Undefined returns undefined. Non-object raises an error. Reject keys outside `bindToUpstream`, `key`. Require boolean `bindToUpstream`: `Malformed ${label}.bindToUpstream: must be a boolean`. If supplied check `key` with `nonEmptyStringField` and return original text.

### `modelField` and `modelsField`

`modelsField(value, upstreamLabel)`: Non-array throws `Malformed ${upstreamLabel} upstream config: models must be an array`. Call internal `modelField` for each entry with label `${upstreamLabel} models[${i}]`, throwing on the first error.

Check order in `modelField(value, label)` determines the first error, with label L:

1. The value itself is an object.
2. Validate `pricing`, `endpoints` (endpoints must be nonempty) and `kind`, `generation`, `rerankTarget`, `decisionTarget` individually.
3. Generation present and declared kind differs from `generation`: `Malformed L: generation field is only allowed when kind === 'generation'`.
4. When generation contains modalities check output:
   - `missing-image-output`: `Malformed L.generation.modalities.output: OpenAI image endpoints require 'image' output modality`.
   - `unexpected-text-output`: `Malformed L.generation.modalities.output: OpenAI image-only endpoints cannot declare 'text' output modality`.
5. The following three checks use kind inferred from endpoints:
   - Rerank without rerankTarget: `Malformed L: rerankTarget is required when endpoints select rerank`.
   - Non-rerank with rerankTarget: `Malformed L: rerankTarget is only allowed when endpoints select rerank`.
   - Non-decision with decisionTarget: `Malformed L: decisionTarget is only allowed when endpoints select decision`. Decision models may omit target.
6. Validate `display_name`, `limits`, `opaqueBlobCompatibilityScope`, `upstreamModelId`, `publicModelId`, `optionOverrides` in order.

Output key order: `kind`, `endpoints`, `display_name`, `limits`, `pricing`, `generation`, `rerankTarget`, `decisionTarget`, `opaqueBlobCompatibilityScope`, `upstreamModelId`, `publicModelId`, `optionOverrides`. Omit optional fields without values, retaining empty strings for `display_name` and `publicModelId`. Ignore unknown keys.

## model-prefix.ts

`ModelPrefixConfig` is `{prefix, addressable, listed}`, the last two fields being arrays of `unprefixed`, `prefixed`.

`MODEL_PREFIX_REGEX` is `/^[a-zA-Z0-9._-]+(\/[a-zA-Z0-9._-]+)*\/$/` and `MODEL_PREFIX_MAX_LENGTH` is 64. Internal `FORM_ORDER` is `unprefixed`, `prefixed`.

`normalizeModelPrefix(input)`: Null or undefined returns null. Check in order:

1. Non-object type: `modelPrefix must be an object or null`. Arrays pass this step then fail for invalid prefix.
2. Prefix is not a string or fails regex: `modelPrefix.prefix is invalid`.
3. UTF-16 length exceeds 64: `modelPrefix.prefix must be at most 64 characters`.
4. Process each of `addressable`, `listed` with `canonicalForms(input, fieldName)`. Non-array reports `modelPrefix.${field} must be an array` and invalid elements report `modelPrefix.${field} entry must be 'unprefixed' or 'prefixed', got ${JSON(item)}`. Deduplicate and sort in `FORM_ORDER` order.
5. Empty addressable: `modelPrefix.addressable must be non-empty`.
6. Listed contains items outside addressable: `modelPrefix.listed entry '${form}' is not in modelPrefix.addressable`.

## model.ts

### Types

| Type | Fields |
|---|---|
| `RerankTarget`, `DecisionTarget` | `protocol`, optional `path` |
| `GenerationModelInfo` | Optional `modalities {input, output}`, `image_detail_original: boolean`, `reasoning {effort? {supported, default}, budget_tokens? {min?, max?}, adaptive?, can_disable?}` |
| `ModelLimits` | Optional `max_output_tokens`, `max_context_window_tokens`, `max_prompt_tokens` |
| `OpaqueBlobCompatibilityScope` | `bindToUpstream: boolean`, optional `key` |
| `OpaqueBlobCompatibilityIdentity` | Optional `upstreamId`, `key` |
| `ModelMetadata` | `id`, `limits`, `kind`, `endpoints`, optional `display_name`, `owned_by`, `created`, `pricing`, `generation`, `opaqueBlobCompatibilityScope` |
| `UpstreamModel` | `ModelMetadata`, plus required `upstreamModelId`, `opaqueBlobCompatibilityScope`, `options` (final values of all options), optional `upstreamData` (owning upstream's private data), `rerankTarget`, `decisionTarget`, `optionOverrides` (upstream's sparse overrides for this model, present only if nonempty) |

Input modality is `text`, `image`, `audio` and output modality is `text`, `image`.

### Functions

| Symbol | Behavior |
|---|---|
| `materializeOpaqueBlobCompatibilityIdentity(scope, upstreamId, upstreamModelId)` | When `bindToUpstream` is true include `upstreamId`. For omitted `key` use `upstreamModelId`, retaining empty strings |
| `requireDecisionTarget(model)` | Missing target throws `Model ${id} has no decision target` |
| `requireRerankTarget(model)` | Missing target throws `Model ${id} has no rerank target` |
| `OUTPUT_MODALITY_ORDER` | `text`, `image` |
| `INPUT_MODALITY_ORDER` (internal) | `text`, `image`, `audio` |
| `defaultOutputModalitiesForEndpoints(endpoints)` | Both text and image endpoints yield `[text, image]`, image alone `[image]`, otherwise `[text]` |
| `outputModalityConstraintsForEndpoints(endpoints)` | Both empty without image endpoint. With image endpoint `required` is `[image]`. Without text endpoint `forbidden` is `[text]` |
| `validateOutputModalitiesForEndpoints(endpoints, output)` | Check missing image first and return `missing-image-output`, then extra text and return `unexpected-text-output`, otherwise null |
| `effectiveOutputModalities(model)` | For kind other than `generation` return `[]`. Otherwise use declared output (including empty array), falling back to default if absent |
| `modelSupportsTextOutput(model)`, `modelSupportsImageOutput(model)` | Effective output contains corresponding modality |
| `modelSupportsTextChat(model)` | Supports text output and has a chat endpoint |

`reconcileGenerationForEndpoints(generation, endpoints)` adapts modalities to a new endpoint set:

1. Return undefined generation or generation lacking modalities unchanged, including the empty object itself.
2. Add required entries to output, remove forbidden entries and sort in `OUTPUT_MODALITY_ORDER` order. Substitute default output if empty.
3. Sort input in `INPUT_MODALITY_ORDER` order and remove unknown entries. Input may be empty.
4. Delete modalities if input is exactly `[text]` and output equals default output, otherwise write new values.
5. Return undefined if the result lacks modalities, `image_detail_original` and `reasoning`, otherwise return a new object.

## options.ts

### Catalog

`UPSTREAM_OPTION_GROUPS`: `general`, `messagesAndTools`, `openaiChatCompletions`, `openaiResponses`, `anthropicMessages`, `geminiGenerateContent`.

`UPSTREAM_OPTION_SPECS` follows table order, `UPSTREAM_OPTION_IDS` lists its keys and internal `KNOWN_OPTION_IDS` is a Set with identical contents:

| id | Kind and values | group |
|---|---|---|
| `vendorDialect` | enum `standard`, `deepseek`, `qwen`, `mistral` | general |
| `usageCachedTokensAccounting` | enum `auto`, `exclusive` | general |
| `stripPromptCacheKey` | boolean | general |
| `onClientDisconnect` | enum `cancel`, `complete` | general |
| `instructionRole` | enum `preserve`, `system`, `developer`, `user` | messagesAndTools |
| `inlineSystem` | enum `keep`, `rewrite-disallowed`, `rewrite-all` | messagesAndTools |
| `emptyToolsToolChoiceNone` | boolean | messagesAndTools |
| `openaiChatCompletionsCustomTools` | enum `native`, `shim` | openaiChatCompletions |
| `openaiResponsesCompaction` | enum `native`, `native-decrypt`, `shim` | openaiResponses |
| `openaiResponsesWebSearch` | enum `native`, `shim` | openaiResponses |
| `openaiResponsesImageGeneration` | enum `native`, `shim` | openaiResponses |
| `openaiResponsesCollaboration` | enum `native`, `shim` | openaiResponses |
| `openaiResponsesCustomTools` | enum `native`, `shim` | openaiResponses |
| `openaiResponsesAgentMessages` | enum `native`, `shim` | openaiResponses |
| `openaiResponsesStandaloneToolOutput` | enum `native`, `shim` | openaiResponses |
| `openaiResponsesNullUnresolvedFunctionCallNamespace` | boolean | openaiResponses |
| `openaiResponsesStore` | enum `preserve`, `force-false` | openaiResponses |
| `openaiResponsesPersistentEffort` | presetOrString, preset `off`, `default`, `highest`, `minLength` 1 | openaiResponses |
| `anthropicMessagesWebSearch` | enum `native`, `shim` | anthropicMessages |
| `anthropicMessagesStripBillingAttribution` | boolean | anthropicMessages |
| `geminiGenerateContentWebSearch` | enum `native`, `shim` | geminiGenerateContent |
| `geminiGenerateContentUrlContext` | enum `native`, `shim` | geminiGenerateContent |

Azure, ChatGPT, Claude Code, Copilot, Custom, Kimi Code, Ollama, Vertex and the base template all default `onClientDisconnect` to `cancel`. Apply upstream overrides, then model defaults for automatic models or model overrides for manual models. The last defined value determines the source. Only an exact `complete` in the selected candidate's resolved `model.options` enables retention.

Individual upstream packages provide defaults. This module defines none. Specs also support `number` (`integer`, `min`, `max`) and `string` (`minLength`, `maxLength`), currently unused by options.

`isKnownUpstreamOptionId(id)` checks catalog membership. Values like `toString`, `__proto__` yield false.

### `describeOptionValueError(spec, value)`

Return null if valid, otherwise the first reason:

| Kind | Reason |
|---|---|
| boolean | `must be a boolean` |
| enum | `must be one of a, b` |
| number | `must be a finite number`, `must be an integer`, `must be >= N`, `must be <= N` |
| string | `must be a string`, `must be at least N characters`, `must be at most N characters` |
| presetOrString | See below |

presetOrString requires an object with exactly one key:

- Key `preset`: Value must be listed, otherwise `preset must be one of a, b`.
- Key `value`: Require string, otherwise `value must be a string`. Trimmed length below `minLength` yields `value must be at least N characters`. Untrimmed length above `maxLength` yields `value must be at most N characters`.
- Other shapes: `must be { preset: a | b } or { value: string }`.

Measure lengths in UTF-16 code units.

### Override validation

`validateOptionOverridesRecord(value, msg)`:

1. Non-object throws `msg.notObject`.
2. Process in key order, collecting unknown IDs and immediately throwing `msg.invalidValue(id, reason)` for invalid known values. Thus value errors precede unknown IDs.
3. Unknown IDs throw `msg.unknownIds(ids)` with IDs in key order.
4. Return a new object sorted by ascending ID code units. Rebuild presetOrString values as single-key objects, preserving untrimmed value text.

Undefined values for known IDs are invalid.

| Function | notObject | invalidValue | unknownIds |
|---|---|---|---|
| `parseOptionOverridesWire(value)` | `option_overrides must be an object` | `option_overrides.${id} ${reason}` | `Unknown option_overrides ids: a, b` |
| `normalizeOptionOverrides(overrides)` | `optionOverrides must be an object` | `optionOverrides["${id}"] ${reason}` | `Unknown optionOverrides ids: a, b` |

### Layered resolution

- `resolveEffectiveOptions(defaults, layers)`: Take all known options from defaults then apply layers in order, later layers overriding earlier ones. Skip undefined layers, undefined values and unknown IDs. Null is valid. Skip value validation. Sort results by ascending ID code units. Typical order is operator upstream overrides followed by the per-model layer.
- `resolveUpstreamOptionsWithSource(defaults, layers)`: Layers are `{scope: 'upstream' | 'model', overrides}`. Each option gets `{value, source}` with source set to the last layer providing a value, otherwise `default`. Results follow `UPSTREAM_OPTION_IDS` order.

## proxy-fallback-list.ts

`DIRECT_FETCH_ID` is `direct_fetch`, `DIRECT_CONNECT_ID` is `direct_connect` and `DIRECT_FALLBACK_IDS` contains both in that order. `isDirectFallbackId(id)` compares exactly.

`ProxyFallbackEntry` is `{id, colos?}`. `normalizeProxyFallbackList(entries)` trims IDs, skips empty IDs and keeps the first occurrence of each ID with its colos. Internal `normalizeColos` trims and uppercases each colo, removes empty and duplicate entries and omits the field if empty. Output contains only `id` and `colos`.

Uppercasing uses full Unicode mappings, e.g. `ß` becomes `SS` and `ﬁ` becomes `FI`.

## record.ts

`UPSTREAM_KIND_PATTERN` is `/^[a-z0-9][a-z0-9-]*$/`. `isValidUpstreamKind(kind)` performs matching. Invalid `assertUpstreamKind(kind)` throws `TypeError` with `Invalid upstream kind: ${kind}`. `UpstreamCatalogMode` is `remote`, `local-manual`, `hybrid`.

Fields of `UpstreamRecord`: `id`, `kind`, `name`, `enabled`, `usageRefreshIntervalMinutes`, `sortOrder`, `createdAt`, `updatedAt`, `config` (opaque), `state` (opaque, null without runtime state), `optionOverrides`, `disabledPublicModelIds` (match IDs before prefixing), `proxyFallbackList`, `modelPrefix` (nullable), `hue`.

`toUpstreamSnapshot(record)` returns `{id, kind, version, config, proxyFallbackList}`, retaining original config and list references.

`createSnapshotConfigReader(kind, parse)` returns a reader caching parse results by snapshot object identity without preventing snapshot collection:

1. Return a cached value directly if defined.
2. Snapshot kind mismatch: `TypeError`, `Expected ${kind} upstream record, got ${snapshot.kind}`.
3. Invoke `parse(snapshot.config)` and cache. If parse throws, skip caching and parse again next time.

Parse two snapshots with identical contents separately.

`UpstreamGoneError(upstreamId)`: `name` is `UpstreamGoneError` with property `upstreamId` and message `Upstream ${upstreamId} disappeared before its state could be written`. Distinguishes deleted rows from storage failures.

## url.ts

Internal `MAX_PATH_LENGTH` is 256 and `FORBIDDEN_PATH_SEGMENTS` in order are `//`, `/./`, `/../`.

`validateUpstreamPath(raw, field)` returns `{ok: true, value}` or `{ok: false, error}` without throwing. Trim first, then check in order:

| Condition | Error |
|---|---|
| Non-string | `${field} must be a string` |
| Empty | `${field} is required` |
| Does not start with `/` | `${field} must start with "/"` |
| UTF-16 length exceeds 256 | `${field} is too long` |
| Contains forbidden fragment (first match) | `${field} must not contain "${segment}"` |

Check the entire text, rejecting `//` even in the query. Trailing `/..` and `/.` pass.

`joinBaseAndPath(baseUrl, path)`: Strip all trailing `/` from baseUrl and concatenate path directly without further processing.
