# gateway/control-plane: schemas.ts

Schemas for all request bodies and queries. See [zod-behavior.md](zod-behavior.md) for Zod behavior, issue format and error text. The [HTTP wrapper](gateway-runtime.md#8-zod-validatorts) returns only the first issue's message.

Dependencies

| Module | Symbol |
|---|---|
| `gateway/access-control` | `accessPrincipalSchema`, `accessRecordInputSchema`, `accessTargetScopeSchema` |
| `gateway/contracts` | `CUSTOM_API_KEY_MAX_LENGTH`, `KEY_SOURCES`, `RETENTION_MAX_SECONDS`, `OPENAI_RESPONSES_RETENTION_*`, `STREAM_ITEM_SERIALIZATION_VALUES`, `ANTHROPIC_MESSAGES_CACHE_TTL_VALUES`, `SUPPORTED_LANGUAGES`, `isValidCodexAutoApprovalPattern`, `normalizeClientSettingsOverrides`, `isMetricsBucketGranularity`, `tokenUsageUnattributedUserId` |
| `upstreams/core/control-plane` | `optionOverridesSchema`, `disabledPublicModelIdsSchema`, `proxyFallbackListSchema`, `modelPrefixSchema`, `upstreamHueSchema`, `upstreamModelSchema`, `limitsSchema`, `generationSchema` |
| `upstreams/core/shared` | `MODEL_KINDS`, `QUOTA_DISPLAYS`, `UPSTREAM_KIND_PATTERN` |

Vectors in `schemas/testdata/vectors/<schema name>.json` yield `{success, data}` or `{success, issues}`. Issues omit `input`. `boundaries.json` selects the schema by each item's `symbol` and covers explicit undefined, non-BMP strings and ordering of multiple issues. `constants.json` lists exported constants, with `USERNAME_PATTERN` as regex text.

Conventions: `?` means `exactOptional`. The key may be absent. The inner schema validates explicit undefined and null. `| null` permits null. Objects discard unknown keys unless marked strict. Table field order determines issue and output order. Quoted text in parentheses gives custom messages. String min and max count Unicode code points, so a non-BMP character counts as one.

## Constants

| Symbol | Value |
|---|---|
| `USERNAME_PATTERN` | `/^[a-zA-Z0-9_.\-]{1,64}$/` |
| `SITE_NAME_MAX_LENGTH` | 64 |
| `EXPORT_VERSION` | 40 |

## Accounts

| schema | Fields |
|---|---|
| `passwordSchema` | String of 1 to 1024 characters |
| `usernameSchema` | String matching `USERNAME_PATTERN` (`username must be 1-64 chars of [A-Za-z0-9_.-]`) |
| `emailSchema` | Null or a string. Trim and lowercase, then enforce 254 UTF-16 units (`email must be at most 254 characters`) and Zod default email syntax (`email must be a valid email address` for missing, invalid type or syntax). Allow ASCII letters, digits, underscore, plus, hyphen, apostrophe and single internal dots in the local part. It cannot end in an apostrophe. Domain labels start with an alphanumeric and allow alphanumerics and hyphens. Require a dot and a final alphabetic label of at least two letters |
| `authLoginBody` | Trim the required string `username`. Accept empty, a username or a valid email. Otherwise report `username must be a valid email address, 1-64 chars of [A-Za-z0-9_.-], or empty for ADMIN_KEY login`. The required password string allows up to 1024 characters, including empty, and preserves whitespace |
| `updateOwnEmailBody` | Required `email: emailSchema` |
| `createUserBody` | `username: usernameSchema`, `email?: emailSchema`, `password: passwordSchema`, `isAdmin?: boolean`, `groupIds?: array of positive integers` (duplicates allowed) |
| `updateUserBody` | As above, all optional. An empty object is valid |
| `changeOwnPasswordBody` | `currentPassword` and `newPassword` both use `passwordSchema` |
| `updateOwnPreferencesBody` | `quotaDisplay?: QUOTA_DISPLAYS`, `language?: SUPPORTED_LANGUAGES \| null`, `uiTextEditor?: boolean`, `mergeModelVariants?: boolean`, `foldSmallSeries?: boolean`. If no known fields are present (`Provide at least one preference`) |

## Groups and permissions

| schema | Fields |
|---|---|
| `groupMemberIdsSchema` | Array of positive integers without duplicates (`memberIds contains duplicates`) |
| `createGroupBody` | Trim `name` first, then require 1 to 64 characters. `hue` is an integer from 0 to 359. `memberIds?` |
| `updateGroupBody` | As above, all optional. If none are present (`Provide a name, hue, or memberIds to update.`) |
| `accessRecordBody` | Identical to `accessRecordInputSchema` |
| `resolveAccessBody` | Strict: `principal: accessPrincipalSchema`, `scope: accessTargetScopeSchema`, `excludeRecordId?: positive integer` |
| `reorderAccessRecordsBody` | Strict: `expectedIds` and `ids` are arrays of at least two positive integers each. Both must be duplicate-free and represent the same set (`Reordering must preserve exactly the same rule IDs.`). Identical order is valid |

## API keys and client settings

| schema | Content |
|---|---|
| `dumpRetentionSecondsSchema` | Null or an integer from 1 to 315360000 |
| `openaiResponsesRetentionSecondsSchema` | `0` or a multiple of 86400 from 86400 to 315360000. See the Zod specification for union error format |
| `keySourceShape` | Fields: `key_source?: generate \| custom`, `custom_key?: string of up to 4096 characters` |
| `apiKeyUpstreamIdsSchema` | Optional. Null or an array of nonempty strings without duplicates (`upstream_ids contains duplicates`) |
| `streamingHttpProtocolBooleansSchema` | Strict, optional booleans: `openaiResponses`, `openaiChatCompletions`, `anthropicMessages`, `geminiGenerateContent`, `openaiCompletions`, `openaiAudioTranscriptions` |
| `earlyStreamResponseOverrideSchema` | Discriminated by `mode`, both strict: `{mode: 'all', value: boolean}`, `{mode: 'per-protocol', protocols}` |
| `codexAutoApprovalModelsSchema` | String array. Each item must satisfy `isValidCodexAutoApprovalPattern` (`Enter a non-empty regular expression.`) |
| `clientSettingsOverridesBody` | Strict, all optional: `randomizeUpstreams: boolean`, `openaiResponsesRetentionSeconds`, `earlyStreamResponse`, `streamItemSerialization`, `openaiResponsesPingKeepAlive: boolean`, `anthropicMessagesCacheTtl`, `codexAutoApprovalModels`. After validation, transform with `normalizeClientSettingsOverrides`, dropping empty `protocols` and ordering keys by declaration |
| `createKeyBody` | `name` (at least one character, untrimmed), `enabled?`, `upstream_ids?`, `dump_retention_seconds?`, `client_settings?`, `key_source?`, `custom_key?` |
| `rotateKeyBody` | Only `keySourceShape` |
| `updateKeyBody` | `createKeyBody` excluding `keySourceShape`, with `name` also optional |

## Upstream

All fields in `updateUpstreamBody` are optional.

| Fields | Content |
|---|---|
| `kind` | Matches `UPSTREAM_KIND_PATTERN` (`Invalid upstream kind`) |
| `name` | At least one character |
| `enabled` | boolean |
| `usage_refresh_interval_minutes` | Nonnegative integer |
| `sort_order` | Fails whenever present (`Use the upstream reorder endpoint to change sort_order.`) |
| `option_overrides`, `disabled_public_model_ids`, `proxy_fallback_list`, `model_prefix`, `hue` | Core schemas |
| `config` | Object with arbitrary keys and values. Arrays, null and primitives yield `expected record` |
| `manual_models` | Array of `upstreamModelSchema` |

`reorderUpstreamsBody` is strict. Both `expectedIds` and `ids` must be arrays of at least two nonempty strings each. Each must be duplicate-free, both must represent the same set and at least one position must differ (`Reordering must change the order while preserving exactly the same upstream IDs.`).

`upstreamOptionsQuery`: `view?: key \| view \| all`.

`validateCreateUpstreamBody` validates the upstream creation body. See [upstreams-core-control-plane.md](upstreams-core-control-plane.md).

## Proxy

| schema | Fields |
|---|---|
| `dialTimeoutSecondsSchema` | Integer from 1 to 600 |
| `createProxyBody` | `name` (1 to 200 characters), `url` (nonempty), `dial_timeout_seconds?: … \| null` |
| `updateProxyBody` | As above, all optional |
| `testProxyBody` | `url` (nonempty string), `dial_timeout_seconds?: … \| null`, `anchor?: ipify \| aws \| ident.me-v6` |
| `resetBackoffBody` | `upstream_id?`, nonempty |
| `proxyOptionsQuery` | `upstream_id`, nonempty |

The handler checks URI syntax by calling `parseProxyUri` outside the schema.

## Web search

`webSearchConfigSchema` specifies `backend: disabled \| tavily \| microsoft-web-iq \| jina`. Each of `tavily`, `microsoftWebIq` and `jina` has shape `{apiKey: string}`. The remaining field is `passthroughOpenAiSearch: {enabled: boolean, upstreamId: string, model: string}`.

When `enabled` is true, run both additional checks. Both issues can appear together. An empty trimmed `upstreamId` yields `Select an upstream` at path `passthroughOpenAiSearch.upstreamId`. An empty trimmed `model` yields `Select a model`.

## Model alias

| schema | Content |
|---|---|
| `generationAliasReasoningSchema` | Strict, optional: `effort` (nonempty string), `budget_tokens` (nonnegative integer), `adaptive` (boolean), `summary` (nonempty string). If `adaptive` is true and `budget_tokens` is present, report an error at `budget_tokens` with the message below |
| `generationAliasRulesSchema` | Strict, optional: `reasoning`, `verbosity`, `serviceTier` (nonempty string) |
| `aliasTargetSchema` | `target_model_id` (nonempty), `rules` (object with arbitrary keys and values) |
| `announcedMetadataSchema` | `limits?`, `generation?` |
| `aliasBaseShape` | Fields: `name` (nonempty), `kind: MODEL_KINDS`, `selection: random \| first-available`, `display_name: nonempty string \| null`, `visible_in_models_list: boolean`, `targets` (at least one item), `announced_metadata: … \| null`, `sort_order?: integer`. All except `sort_order` are required |
| `aliasBodyCore` | Object built from `aliasBaseShape` |
| `createAliasBody`, `updateAliasBody` | Both use `aliasBodyCore` plus `aliasBodyRulesRefinement` |

Conflict message for `adaptive`: `reasoning.adaptive=true cannot be combined with reasoning.budget_tokens — adaptive mode auto-determines the budget`.

`aliasBodyRulesRefinement(value, ctx)` runs after successful field validation and checks each target in order.

1. When `kind` is `generation`, use `generationAliasRulesSchema` to validate `rules`. Re-add each issue with `code: custom`, keeping the message and prefixing the path with `targets, <index>, rules`. Validation only emits issues and leaves `rules` unchanged, preserving key order.
2. For other kinds, any key in `rules` yields `rules must be empty for kind=<kind>` at path `targets, <index>, rules`.
3. Finally, if `kind` differs from `generation` and `announced_metadata.generation` is present, report `announced_metadata.generation is only allowed for kind='generation' aliases` at path `announced_metadata, generation`.

The second generation parse only collects issues. The final output retains the rules from the first parse in their original key order.

## Passkey bodies

Both finish bodies require an untrimmed `challengeId` string of 1–128 Unicode code points and a `response` object. Trim Passkey names, then allow up to 64 Unicode code points (`Passkey name must be at most 64 characters`). Registration accepts an optional `name` and maps blanks to `undefined`. The handler defaults a missing or undefined name to `Passkey`. `renamePasskeyBody` requires a nonblank `name` (`Passkey name is required`).

Require nonempty strings `id` and `rawId`, literal `type: "public-key"`, optional `authenticatorAttachment` (`platform` or `cross-platform`), an opaque object `clientExtensionResults` (`clientExtensionResults must be an object`) and a nested `response`. Strip unknown fields outside the opaque object. Optional fields reject null.

- `passkeyRegistrationFinishBody` requires nonempty nested strings `clientDataJSON` and `attestationObject`. Optional fields are strings `authenticatorData` and `publicKey`, string array `transports` and number `publicKeyAlgorithm`.
- `passkeyLoginFinishBody` requires nonempty nested strings `clientDataJSON`, `authenticatorData` and `signature`. Optional `userHandle` is a string.

## Site settings, import and export

See [single sign-on](gateway-control-plane-oidc.md) for `singleSignOnSettingsSchema`, `singleSignOnTestBody` and `oidcCompleteBody`.

In `siteSettingsBody`, `site_name` may be a string, null or absent. Enforce a maximum of 64 Unicode code points before trimming (`site_name must be at most 64 characters`). Then convert null, absence or a blank trimmed value to null. Otherwise use the trimmed text. Next require `public_origin` via `publicOriginSchema`. Then require `offload_large_request_fields` as a boolean or null without coercion. Strip extra keys. Return the first issue verbatim without a path as HTTP 400, e.g. `Invalid input: expected boolean, received undefined` for a missing override.

`publicOriginSchema` maps null and blank strings to null. For other strings use [`parsePublicOrigin`](gateway-contracts.md#single-sign-on). Report `External URL must be an absolute URL` for `invalid`, `External URL must use https, except on a loopback address` for `https-required` and `External URL must be an origin without a path, such as <origin>` for `origin-only`. Use the serialized origin of the trimmed input in the example.

`importBody`:

| Fields | Content |
|---|---|
| `version` | Exactly the number 40 (`version must be 40 — older export formats are not supported; re-export from the current deployment`) |
| `mode` | `merge \| replace` (`mode must be 'merge' or 'replace'`) |
| `data` | Optional, any value |

`exportQuery` accepts `include_performance?: string`. Repeated occurrences produce an array and a type error. This also applies to single-valued fields in the queries below.

## Monitoring queries

The `usageBaseQuery` fields `start?`, `end?`, `key_id?`, `include_key_metadata?` and `include_user_metadata?` are strings. The required `view` accepts `all-by-user \| self-by-key` (`view must be 'all-by-user' or 'self-by-key'`).

| schema | Content |
|---|---|
| `tokenUsageQuery` | `usageBaseQuery` |
| `webSearchUsageQuery` | Also includes `backend?: string` |
| `modelsQuery` | `aliases?` and `include_unlisted?` each accept `true \| false` |

`filterValues(item)` is optional. Accept a string or string array, normalize to an array, remove empty strings and validate each remaining value with `item`. Empty strings alone yield `[]`.

| Symbol | Content |
|---|---|
| `filterUserId` | Matches `/^[1-9]\d*$/` (`filter_user_id must be a positive integer`) |
| `filterTokenUsageOverviewUserId` | `"0"` or `filterUserId`. Only the latter branch of the union produces a continuable issue, so the error text remains as above |
| `monitoringOverviewQuery` | Fields: `start?`, `end?: string`. `bucket?` must satisfy `isMetricsBucketGranularity` (`Invalid bucket granularity`). `timezone?`, `timezone_offset_minutes?: string`. `filter_model?`, `filter_upstream?`, `filter_user_id?` and `filter_key_id?` use `filterValues` |
| `tokenUsageOverviewQuery` | `monitoringOverviewQuery` with `filter_user_id` replaced in place by the version allowing `0`. Add `format` (required literal `fixed-buckets`), `group_by?: keyId \| userId \| model \| upstream` and `cursor?` (up to 13 characters) |
| `performanceDimension` | Optional: `keyId`, `userId`, `model`, `upstream`, `operation`, `runtimeLocation` |
| `performanceQuery` | `monitoringOverviewQuery` plus `group_by?`, `format?` (literal `buckets`), `dimension?`, `cursor?` (up to 13 characters), `filter_operation?`, `filter_runtime_location?` |

`upstreamMetricsQuery`:

| Fields | Content |
|---|---|
| `upstream_id` | Nonempty |
| `start`, `end` | Match `/^-?\d+$/`, convert to a number and require a safe integer |
| `step` | Match `/^\d+$/`, convert to a number and require a positive integer |

Then require `end > start` (`Metrics interval end must be later than start`). This check still runs when all field issues are continuable. See the execution model in the Zod specification.
