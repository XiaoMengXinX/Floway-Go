# gateway/control-plane: Export and import

`GET /api/export` and `POST /api/import` support backups and migration. Files contain plaintext API keys, server secrets, password hashes, upstream credentials and proxy credentials. They also contain the SSO client secret and full ID token claims. See [gateway-control-plane.md](gateway-control-plane.md) for common rules.

Dependencies include `controlplane/upstreams` (`serializeUpstreamForExport`, `saveUpstream`), `controlplane/shared` (`isRecord`, `parseUpstreamIdsValue`, `PASSWORD_HASH_SCHEME`), `gateway/repo` (`groupNameKey`, `parseServerSecret` and the repositories), `gateway/contracts` (`parseUserPreferences`, `parseClientSettingsOverrides`, `parsePerformanceOperation`), `gateway/web-search` (`parseWebSearchConfigStrict`, `parseWebSearchConfigDefault`), `libs/pricing` (`canonicalizePricingSelector`, `parseNonNegativeDecimalString`, `BILLING_METRICS`), `upstreams/core` (`parseOptionOverridesWire`, `parseDisabledPublicModelIdsWire`, `normalizeProxyFallbackList`, `normalizeModelPrefix`, `normalizeUpstreamHue`, `normalizeUpstreamMetricIdentity`, `modelsField`, `DIRECT_FALLBACK_IDS`), `libs/proxy` (`parseProxyUri`) and `gateway/dump` (`notifyDisabledBestEffort`).

The `exportData`, `importData`, `writeFailures` and `groupedValidation` vectors are route scenarios. For `parseImportData` and `jsonValues`, `args[0]` overrides `testdata/import-minimal.json` and `$omit` lists keys to remove. The registry matches the scenarios without `withUpstreamKind`. On success, `data` lists only overridden keys.

## 1. File format

```json
{"version":40,"exportedAt":"<ISO timestamp>","data":{…}}
```

The keys in `data` appear in this order — `users`, `externalIdentities`, `passkeys`, `userPreferences`, `groups`, `accessRecords`, `apiKeys`, `upstreams`, `proxies`, `usage`, `searchUsage`, `upstreamMetrics`, `performanceIncluded`, `searchConfig`, `siteSettings`, `singleSignOn`, `clientSettings`, `performance` (last and only when included).

| Key | Fields per item in export order |
|---|---|
| `users` | `id`, `username`, `email`, `passwordHash`, `isAdmin`, `createdAt`, `deletedAt`, including deleted users |
| `externalIdentities` | `issuer, subject, userId, providerUsername, idTokenClaims, createdAt`, including bindings of deleted users |
| `passkeys` | `id, userId, name, publicKey, counter, deviceType, backedUp, transports, aaguid, createdAt, lastUsedAt`, ordered by `userId, createdAt, id` ascending |
| `userPreferences` | `userId`, `preferences` |
| `groups` | `id`, `name`, `hue`, `createdAt`, `deletedAt`, `memberIds`, including deleted groups |
| `accessRecords` | `principal`, `scope`, `sortOrder`, `values`, without ID or timestamps |
| `apiKeys` | `id`, `userId`, `name`, `key`, `serverSecret`, `createdAt`, `lastUsedAt?`, `enabled`, `upstreamIds`, `deletedAt`, `dumpRetentionSeconds`, including deleted keys |
| `upstreams` | Result of `serializeUpstreamForExport` |
| `proxies` | `id`, `name`, `url`, `dial_timeout_seconds` |
| `usage` | `keyId`, `model`, `upstream`, `hour`, `pricingSelector`, `requests`, `metrics: [{metric, quantity, unitPrice}]` |
| `searchUsage` | `backend`, `keyId`, `action`, `hour`, `requests` |
| `upstreamMetrics` | `upstreamId`, `name`, `timestamp`, `value`, `labels` |
| `performance` | `hour, keyId, model, upstream, operation, runtimeLocation, requests, ttftSamplesOk, errorsWithOutput, errorsNoOutput, neutral, tpotSamples, ttftMsSum, tpotUsSum, buckets` |
| `searchConfig`, `siteSettings` | Objects. `siteSettings` has shape `{siteName, publicOrigin, offloadLargeRequestFields}` in that order, preserving `null` |
| `singleSignOn` | Complete [settings object](gateway-control-plane-oidc.md#settings) |
| `clientSettings` | `scope`, `scopeId`, `settings` |

Lists follow the order returned by repository methods such as `listAll` and `listIncludingDeleted`. Exports exclude passkey challenges, sessions, agent setup leases, aliases, plugins, dumps, backoffs, the model catalog and stored Responses state.

## 2. data-transfer/routes.ts

`createDataTransferRoutes(registry, pluginManager)` returns `{exportData, importData}`. Both handlers share the injected dependencies.

### exportData

Include performance only when `include_performance` is exactly `1`. Otherwise `performanceIncluded` is false and the `performance` key is absent. Read group membership first, then the remaining tables in parallel, then batch-read manual models by all upstream IDs. Acquire a plugin lease for each group of upstreams in first-seen kind order. Call each [upstream serializer](gateway-control-plane-upstreams.md#1-upstreamsserializets) in turn and retain its result at the original index until final JSON encoding. After processing all groups, use the current time for `exportedAt`. Export the default web search configuration if none was saved. Invalid stored values yield 500. Any invalid upstream configuration fails the entire export.

Dangling proxy references are exported unchanged. Import rejects such files.

### importData

The following checks return 400 before any database writes. Report the first error in order.

1. `parseImportData` as described in section 4.
2. Errors from `validateApiKeyIdentities` prefixed with `invalid apiKeys: `.
3. In merge mode, read all local users (including deleted rows), bindings and passkeys concurrently, even for an empty credential list. Scan incoming users in order. Shared IDs must have the same exact issuer and subject or both be unbound. Otherwise report `invalid externalIdentities: user <id> is bound to a different external identity in this deployment`. Then scan incoming bindings in order. A pair owned by another ID yields `invalid externalIdentities: the external identity of user <incoming> already belongs to user <existing> in this deployment`. Matching bindings may refresh snapshots. Finally scan incoming passkeys in order. A different local owner yields `invalid passkeys: passkey <id> already belongs to user <existing> in this deployment`. The same owner may overwrite the credential.
4. Check active non-null emails case-insensitively. In merge mode, start with local active users whose IDs are absent from the payload. Then process incoming users in payload order for both modes. Report the first conflict as `invalid users: active user emails conflict for ids <first> and <second>`.
5. Conflicting names among undeleted groups by `groupNameKey` yield `invalid groups: active group names conflict for ids <first> and <second>`. In `merge` mode, consider undeleted database groups untouched by the import first, then imported groups.
6. Errors from `validateProxyFallbackReferences` prefixed with `invalid upstreams: `.

Writes proceed in the following order. There is no cross-repository transaction. An exception leaves completed writes intact. Concurrent conflicts in `saveUpstream` yield 409 `Upstream <id> changed concurrently`. Ordinary storage exceptions yield 500.

**replace** clears existing data first.

1. For each existing key (including deleted keys, sorted by name), call `notifyDisabledBestEffort(id, "replace-mode import")`.
2. Clear API keys, usage, web search usage, upstream metrics, upstreams, proxies, Responses snapshots and items, user preferences, client settings, rules and groups in parallel. Also clear performance if `performanceIncluded` is true. Otherwise preserve existing performance data.

Agent setup leases, aliases, plugins and dump records remain intact. Later steps overwrite web search configuration and site settings.

**Both modes** perform these steps.

1. Call [`restoreUsers`](gateway-repo-accounts.md#restoreusers) once with `{mode, users, externalIdentities, passkeys}`. In one atomic batch, replace first clears passkey challenges, passkeys, sessions, bindings and users. Both modes then write users, bindings and credentials in order. Merge preserves omitted credentials, sessions and challenges. A cross-owner credential conflict rolls back the batch. Earlier clears outside the batch can persist. After success call `userPreferences.save` per record.
2. Call `groups.restore(groups)`, then `accessRecords.save` per rule and `save` per proxy.
3. Call `save` per API key. In `merge` mode, if the ID previously had a retention period and the imported value is null, call `notifyDisabledBestEffort(id, "merge-mode retention disable")` after saving.
4. Call `set` per usage, web search usage and upstream metric record, overwriting old values at the same coordinates.
5. Process upstreams as described below.
6. Call `set` per performance record, write site settings, save `singleSignOn`, call `save` per client settings record, then write web search configuration.

For upstreams, `merge` combines database upstreams absent from the import with imported upstreams and renumbers them via `normalizeUpstreamOrder`, so retained upstreams are saved again too. Group by kind in first-seen order. For each group acquire a new lease, separate from parsing, and call `saveUpstream` for each upstream in turn. Set `previous` to the database record at that moment or null. Retained upstreams carry no manual model list. Registered kinds schedule background refreshes as needed. When the plugin is missing or disabled, preserve the imported config and state and skip model catalog writes and background refreshes. Manual models follow the separate input rules below.

Return `{"ok":true,"imported":{…}}`. The `imported` object gives input counts per list (including overwritten credentials) in key order — `users`, `externalIdentities`, `passkeys`, `userPreferences`, `groups`, `accessRecords`, `apiKeys`, `upstreams`, `proxies`, `usage`, `searchUsage`, `upstreamMetrics`, `performance`.

`replace` deletes the requesting session, requiring a fresh dashboard sign-in.

### Internal functions

`validateApiKeyIdentities(records, existing, mode)` first checks each payload record for internal duplicates in ID, raw key and server secret order. Once all pass, merge mode compares each record against existing keys in input order, checking raw key before server secret. Returns null on success.

| Condition | Message |
|---|---|
| Duplicate ID | `duplicate apiKeys id <id> at indexes <i> and <j>` |
| Duplicate raw key | `duplicate apiKeys raw key used by <firstId> and <secondId>` |
| Duplicate server secret | `duplicate apiKeys server secret used by <firstId> and <secondId>` |
| In `merge`, raw key belongs to another existing key (including deleted keys) | `apiKeys raw key for <id> conflicts with existing api key <existingId>` |
| In `merge`, server secret belongs to another existing key | `apiKeys server secret for <id> conflicts with existing api key <existingId>` |

`validateProxyFallbackReferences(upstreams, proxies, existingProxyIds)` requires each reference to identify an imported proxy, a direct ID or, in `merge` mode, an existing proxy. Otherwise it reports `upstream <id> references unknown proxy <ref>`.

`normalizeUpstreamOrder(upstreams)` performs a stable sort by `sortOrder`, `createdAt` (using `localeCompare`) and `id` (using `localeCompare`). It returns a new array, shallow-copying each item and its record separately and replacing the record’s `sortOrder` with the zero-based index. The input stays unchanged.

Username conflicts surface as UNIQUE errors during writes without a preliminary check.

## 3. Building blocks in data-transfer/import-schema.ts

| Symbol | Description |
|---|---|
| `SEARCH_USAGE_HOUR_PATTERN` | `/^\d{4}-\d{2}-\d{2}T\d{2}$/` without calendar date validation |
| `LEGACY_UPSTREAM_PREFIXES` | `openai:`, `copilot:` |
| `PERFORMANCE_METRICS` | `ttft_ms`, `tpot_us` |
| `invalidUsageField` | `record has invalid usage fields` |
| `malformedPerformance` | `record fields are missing or malformed` |
| `malformedBucket` | `bucket metric/lower/upper/count fields are missing or malformed` |
| `hasOwn(value, key)` | Tests for an own property, even if its value is undefined |
| `isLegacyUpstreamIdentity(value)` | Tests for either legacy prefix at the start |
| `messageFor(cause)` | Uses `message` for an Error, otherwise `String(cause)` |
| `addIssue(ctx, message)` | Adds a `custom` issue |
| `parsedBy(parser)` | Schema using `parser` as a transform. Thrown messages become issues |
| `parseValue(schema, value)` | Returns data on success and throws `Error(firstIssue.message)` on failure |
| `isJsonValue(value)` | Accepts null, booleans, strings, finite numbers and arrays or objects whose elements or values recursively qualify. Rejects undefined |

In the field schemas below, `<f>` denotes the field name. Type and content errors may have different messages.

| Symbol | Requirement | Message |
|---|---|---|
| `recordBoundarySchema(msg)`, `parseRecord(value, msg)` | Non-null, non-array object. Loose mode preserves unknown fields and returns a new object | `msg` |
| `objectIncludingArraySchema(msg)` | Any non-null object, including arrays | `msg` |
| `nonEmptyStringSchema(f)` | String nonempty after trimming. Returns the trimmed value | `<f> must be a string` or `<f> must be a non-empty string` |
| `nonEmptyStringWithError(msg)` | Nonempty string without trimming | `msg` |
| `nullableStringSchema(f)` | String or null without format validation | `<f> must be null or an ISO string` |
| `positiveIntegerSchema(f)` | Integer greater than zero | `<f> must be a positive integer` |
| `nonNegativeSafeIntegerSchema(msg)`, `performanceInteger` | Nonnegative safe integer | `msg` or `malformedPerformance` for the latter |
| `finiteSortOrderSchema` | number | `sort_order must be a finite number` |
| `upstreamIdsSchema` | `parseUpstreamIdsValue` | Its error with the field named `upstream_ids` |
| `dumpRetentionSchema` | Map undefined and null to null, otherwise require an integer from 1 to 315360000 | `dumpRetentionSeconds must be null or a positive integer up to 315360000` |
| `proxyFallbackEntrySchema` | `{id: string, colos?: string[]}` | `proxy_fallback_list entries must be objects`；`proxy_fallback_list entry .id must be a string`；`proxy_fallback_list entry .colos must be an array`；`proxy_fallback_list entry .colos members must be strings` |
| `proxyFallbackListSchema` | Array of the preceding type, empty for undefined, then normalized by `normalizeProxyFallbackList` | `proxy_fallback_list must be an array` |

`sequentialArraySchema(schema, arrayError, validateRecord?)` parses items sequentially and stops at the first error, producing a single issue without an index. Run `validateRecord(record, index, prior)` after each successful item parse.

`parseCollection(label, schema, value, {arrayError, optional?, validateInput?, validateRecord?})` follows these rules.

- If `optional` and the value is undefined, return an empty list. Null remains invalid.
- A non-array yields `invalid <label>: <arrayError>`.
- For each item run `validateInput`, the schema and `validateRecord` in order. Report the first error as `invalid <label> at index <i>: <message>`.

Thus the lowest failing index always wins. Discard unknown fields unless strict mode is specified.

## 4. parseImportData(value, registry, withUpstreamKind?)

Returns `{type: "ok", data}` or `{type: "invalid", error}`. Complete each check before starting the next.

| Order | Check |
|---|---|
| 1 | A non-object value yields `data is required` |
| 2 | `apiKeys`, `apiKeySchema` |
| 3 | `users` via `userSchema`. Then require user ID 1 or report `invalid users: payload must include user 1 (the primary administrator)` |
| 4 | Required `externalIdentities` via `externalIdentitySchema`, empty allowed |
| 5 | Required `passkeys` array, empty allowed. Missing or non-array values yield `invalid passkeys: passkeys must be an array` |
| 6 | Optional `userPreferences` |
| 7 | `groups`. Then require every member in the payload or report `invalid groups at index <i>: member user <id> does not match any user in the payload` |
| 8 | `accessRecords` via `accessRecordInputSchema`. Then require each principal in the payload or report `invalid accessRecords at index <i>: principal <kind> <id> does not match the payload` |
| 9 | Require each API key owner in the payload or report `invalid apiKeys at index <i>: user_id <id> does not match any user in the payload` |
| 10 | Optional `clientSettings` |
| 11 | `usage`, `usageSchema` |
| 12 | `upstreams`. Then reject duplicate IDs with `invalid upstreams: duplicate upstream id <id> at indexes <i> and <j>` |
| 13 | Optional `proxies`. Then reject duplicate IDs with `invalid proxies: duplicate proxy id <id> at indexes <i> and <j>` |
| 14 | `searchUsage`, `searchUsageSchema` |
| 15 | `upstreamMetrics`, `upstreamMetricsSchema` |
| 16 | `searchConfig` via `parseWebSearchConfigStrict` with prefix `invalid searchConfig: ` |
| 17 | `siteSettings` via `siteSettingsSchema` with prefix `invalid siteSettings: ` |
| 18 | Required `singleSignOn` via [settings validation](gateway-control-plane-oidc.md#settings), prefix `invalid singleSignOn: `. Skip discovery. While enabled, first require a non-null payload origin or report `invalid singleSignOn: External URL must be configured in siteSettings while single sign-on is enabled`. Then require every default group in the payload with null `deletedAt`, even in merge. Report `invalid singleSignOn: default groups <missing IDs in input order joined by comma and space> do not match any active group in the payload` |
| 19 | Non-boolean `performanceIncluded` yields `performanceIncluded must be a boolean` |
| 20 | If false and the `performance` key exists, report `performance must be omitted unless performanceIncluded is true` |
| 21 | If true, check `performance` via `performanceSchema` |

For non-array lists, `arrayError` is `<key> must be an array` except for `performance`, which uses `performance must be an array when included`. Individual `performance` errors begin with `invalid performance record at index <i>: `.

Upstreams and keys referenced by rules, usage and similar records need not exist in the payload.

### Record schemas

**`apiKeySchema`** reports `record must be an object` for non-objects. Check in order — `enabled` (`enabled must be a boolean`), `upstreamIds`, `userId`, `deletedAt`, `id`, `name`, `key`, `serverSecret` (via `parseServerSecret`), `createdAt`, `lastUsedAt` (omit if undefined, otherwise require a nonempty string), `dumpRetentionSeconds` (optional).

**`userSchema`** starts with `validateInput`. Reject non-objects with `record must be an object`, reject a nonpositive or noninteger `id` and report duplicates as `duplicate user id <id>`. Fields follow in order.

| Field | Requirement |
|---|---|
| `id` | Positive integer |
| `username` | Must match `USERNAME_PATTERN` or report `username must match ^[a-zA-Z0-9_.-]{1,64}$` |
| `email` | Required nullable [emailSchema](gateway-control-plane-schemas.md), normalized even for deleted users |
| `passwordHash` | Null or a string starting with `pbkdf2-sha256$`. Ignore the remainder. Error message is `passwordHash must be null or start with pbkdf2-sha256$` |
| `isAdmin` | `isAdmin must be a boolean` |
| `deletedAt`, `createdAt` | Nullable string and nonempty string respectively |

**`externalIdentitySchema`** checks fields in export order. Preserve whitespace in `issuer` and `subject` and require at least one UTF-16 unit (`<field> must be a non-empty string`). Accept arbitrary issuer text. Require `userId` to satisfy JS Number.isInteger and be positive (`userId must be a positive integer`). Keep `providerUsername` verbatim including empty (`providerUsername must be a string`). Accept any string-keyed object for `idTokenClaims` (`idTokenClaims must be a JSON object`). Require string `createdAt`, trim and require nonempty text without date parsing (`createdAt must be a string`, `createdAt must be a non-empty string`).

After each row, check in order against all payload users including deleted rows and preceding bindings. Compare issuer and subject exactly.

1. Missing owner gives `user <id> does not match any user in the payload`.
2. Non-null password hash gives `user <id> signs in through a provider and cannot have a password`.
3. Repeated owner gives `duplicate external identity for user <id>`.
4. Repeated pair gives `duplicate external identity <subject> at <issuer>`.

**`passkeys`** uses strict records with all fields required in export order. Prefix the first row error with `invalid passkeys at index <i>: ` (zero-based).

- Trim `id`, `publicKey` and `createdAt` and require nonempty strings. Import checks neither key encoding nor timestamp syntax. `lastUsedAt` accepts null or any verbatim string.
- Require a positive integer `userId`, a trimmed `name` of 1–64 Unicode code points and a nonnegative safe integer `counter`.
- Require `deviceType` to be `singleDevice` or `multiDevice`, boolean `backedUp`, a string array `transports` and string `aaguid`. Preserve transport order, duplicates and empty strings.

After validating each row, check its owner against payload users including deleted rows (`user <id> does not match any user in the payload`), then reject bound users (`user <id> signs in through a provider and cannot have passkeys`), then reject repeated trimmed IDs (`duplicate passkey id <id>`). A user may have multiple credentials regardless of password or site origin.

**`userPreferencesSchema`** uses `validateInput` to check for `record must be an object`, a positive integer `userId`, `user <id> does not match any user in the payload` and `duplicate preferences for user <id>`. The `preferences` key is required and parsed by `parseUserPreferences`. Null yields defaults.

**`groupTransferSchema`** is strict. Its `validateInput` follows the user checks with `duplicate group id <id>` for duplicates. Require `name` to contain 1–64 characters without trimming (`name must be a non-empty string`, `name must be 64 characters or fewer`), `hue` to be an integer from 0 to 359, then check `createdAt` and `deletedAt`. Require `memberIds` to be an array of unique positive integers (`memberIds entries must be a positive integer`, `memberIds contains duplicates`).

**`clientSettingsRecordSchema`** is strict. For user references, compare `Number(scopeId)` against the payload’s numeric user IDs, including values beyond the signed 64-bit range.

| Condition | Message |
|---|---|
| Invalid `scope` | `scope must be one of global, user, key` |
| `scopeId` | Nonempty string |
| `settings` | Message from `parseClientSettingsOverrides` |
| For `global`, `scopeId` differs from `global` | `global clientSettings scopeId must be 'global'` |
| For `user`, `scopeId` fails to match `/^[1-9]\d*$/` | `user clientSettings scopeId must be a positive integer string` |
| Missing reference in `validateRecord` | `user <id> does not match any user in the payload` or `api key <id> does not match any api key in the payload` |
| Duplicate in `validateRecord` | `duplicate clientSettings for <scope>:<scopeId>` |

**`usageSchema`** requires `record must be an object`. In order, `usageFieldsSchema` checks `keyId`, `model` (nonempty), `upstream` (string or null), `hour` and `requests` (nonnegative safe integer). Any failure yields `invalidUsageField`. A legacy prefix in `upstream` yields `upstream must use a raw upstream id, not a legacy provider-prefixed identity`. A non-object `pricingSelector` yields `pricingSelector must be an object` and an invalid selector yields `invalid pricingSelector: <message>`. Output the canonical form. Finally check `metricsSchema`. Output the fields above followed by `pricingSelector` and `metrics`.

`metricsSchema` uses `sequentialArraySchema(metricSchema, "metrics must be an array")` and reports duplicates as `duplicate usage metric: <metric>`. In `metricSchema` (`metrics must contain objects`), a `metric` outside `BILLING_METRICS` yields `unknown usage metric: <JSON.stringify(value)>`, using `undefined` for a missing value. Parse `quantity` and `unitPrice` with `parseNonNegativeDecimalString` using labels `metric quantity` and `metric unitPrice` respectively. The `unitPrice` field can be null but must be present. Output normalized decimals.

**`searchUsageSchema`** accepts arrays at the boundary. Its messages in order are `record must be an object`, `invalid backend`, `keyId must be a non-empty string`, `action must be "search" or "fetch_page"`, `hour must be a valid UTC hour (YYYY-MM-DDTHH)` and `requests must be a non-negative safe integer`.

**`upstreamMetricsSchema`** uses strict `upstreamMetricWireSchema`. Require nonempty `upstreamId`, both `name` and `labels` present with arbitrary values, nonnegative integer `timestamp` and numeric `value`. Use default Zod messages, then call `normalizeUpstreamMetricIdentity(name, labels)`. Output keys in order — `upstreamId`, `name`, `labels`, `timestamp`, `value`. Sort label keys.

**`siteSettingsSchema`** is strict in both modes. Require `siteName` first (null or a string of at most 64 Unicode code points before trimming), then `publicOrigin` via [`publicOriginSchema`](gateway-control-plane-schemas.md#site-settings-import-and-export), then `offloadLargeRequestFields` (null or boolean). Trim names and map blanks to null. Use the first default Zod issue, including `Too big: expected string to have <=64 characters` for long names.

**`performanceSchema`** accepts arrays at the boundary (`record is not an object`).

1. Parse `operation` via `parsePerformanceOperation`. Failure yields `malformedPerformance`.
2. Any `performanceFieldsSchema` error yields `malformedPerformance`. Fields include `hour`, `keyId`, `model`, `upstream` (nonempty, no legacy prefix), `runtimeLocation`, eight counters (`requests`, `ttftSamplesOk`, `errorsWithOutput`, `errorsNoOutput`, `neutral`, `tpotSamples`, `ttftMsSum`, `tpotUsSum`) and `buckets` (array).
3. `ttftSamplesOk + errorsWithOutput + errorsNoOutput + neutral must equal requests`.
4. `tpotSamples must not exceed ttftSamplesOk + errorsWithOutput`.
5. In `performanceBucketsSchema`, parse each item via `performanceBucketSchema`. A non-object yields `bucket is not an object`. Errors in `metric`, `lower`, `upper` (nullable, otherwise greater than `lower`) and `count` all yield `malformedBucket`. A duplicate `(metric, lower)` yields `duplicate bucket entry for {metric: <metric>, lower: <lower>}`.
6. Histogram totals must match counters as specified by `ttft_ms bucket sum (<n>) must equal ttftSamplesOk + errorsWithOutput (<m>)` and `tpot_us bucket sum (<n>) must equal tpotSamples (<m>)`.

Output the fields from step 2 except `buckets`, followed by `operation` and `buckets`. Bucket boundaries need not match the current edge table.

**`proxySchema`** requires `record must be an object`. Require a nonempty `id` distinct from direct IDs (`id must not be a reserved direct-transport sentinel`) and nonempty `name` and `url`. Failure of `parseProxyUri` yields `url did not parse: <message>`. Require `dial_timeout_seconds` to be null or a positive integer with no upper limit. Type errors yield `dial_timeout_seconds must be null or a positive integer` and zero or negative values yield `dial_timeout_seconds must be a positive integer`.

### createUpstreamWireSchema(registry)

Check in order and stop at the first error.

1. `record must be an object`.
2. Presence of `enabled_fixes` yields `legacy 'enabled_fixes' field is no longer supported; re-export from the current deployment`. The same applies to `flag_overrides`.
3. Accept a bare slug or `<pluginId>:<slug>` in both import modes (schema version 40). The plugin ID matches `[a-z0-9][a-z0-9._-]{0,63}` and the slug matches `[a-z0-9][a-z0-9-]*`. Report `kind must be a valid upstream kind slug` for invalid input.
4. Check `enabled`, `sort_order` (round down) and `id`. Legacy ID prefixes yield `id must use a raw upstream id, not a legacy provider-prefixed identity`.
5. Check `name`, `usage_refresh_interval_minutes` (all errors yield `usage_refresh_interval_minutes must be a nonnegative integer`), `created_at` and `updated_at`.
6. Check `option_overrides` (required, via `parseOptionOverridesWire`), `disabled_public_model_ids` (defaults to `[]`), `proxy_fallback_list`, `model_prefix` (defaults to null) and `hue` (required).
7. Process by kind.

| | Registered | Unregistered |
|---|---|---|
| Manual model | If `validateManualModels` exists, call it with `wire.manual_models`, possibly undefined. Otherwise ignore | When supplied, parse with `modelsField(value, kind)` |
| State | `normalizeImportState(wire.state)` or null if the function is absent | Deep-copy. Missing or undefined becomes null. Require JSON or report `state must be a valid JSON value` |
| Config | `normalizeImportConfig` falling back to `normalizeConfig` | Deep-copy. Require the key and a JSON value or report `config must be a valid JSON value` |

For registered kinds check manual models, state and config in order. For unregistered kinds check config, state and manual models. Report messages thrown by the registration verbatim. An explicit `null` for `validateManualModels` or `normalizeImportState` fails at that step with `registration.<hook> is not a function`.

Return `{record, manualModels?}`. Ignore extra export fields such as `option_defaults` and `pluginUnavailable`.

### parseUpstreamsCollection(value, registry, withUpstreamKind?)

Without `withUpstreamKind`, use `parseCollection("upstreams", …)`. Otherwise group by kind and parse each group within its kind’s lease. Put invalid kinds in a separate group without a lease. After parsing all groups report the error with the lowest index, giving the same message as ungrouped parsing.
