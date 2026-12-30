# gateway/repo

SQLite persistence layer. `SqlRepo` groups all subrepositories. Each method has its own contract. Migrations are outside this specification. See [gateway-repo-migrations.md](gateway-repo-migrations.md) for table definitions and `internal/gateway/repo/testdata/migrations/schema.json` for the final schema.

| File | Contents |
|---|---|
| This file | Vector format, database semantics, shared helpers, `SqlRepo`, types |
| [gateway-repo-accounts.md](gateway-repo-accounts.md) | API keys, users, external identities, passkeys, groups, access records, sessions, settings, proxies, aliases, agent setup, plugins, maintenance leases |
| [gateway-repo-upstreams.md](gateway-repo-upstreams.md) | Upstreams, model catalog, upstream metrics |
| [gateway-repo-monitoring.md](gateway-repo-monitoring.md) | Usage, web search usage, performance and their overview queries |
| [gateway-repo-responses.md](gateway-repo-responses.md) | OpenAI Responses state, payload encoding, hashing, file spill, expiration sweeps |

Dependencies include `gateway-access-control`, `gateway-agent-setup-shared`, `gateway-contracts`, `json-shared`, `platform`, `poly-hash`, `pricing`, `protocols/openai-responses` (including `writeValueToHashStream`), `upstream-shared`, HKDF and SHA-256.

The contracts rely on JavaScript own-property key order (array indices first), `JSON.parse` error messages (V8 14.6), `JSON.stringify`, UTF-16 code unit ordering, `localeCompare` (default ICU locale, same results as `en`, numeric ordering off), millisecond precision in `Date.toISOString()`, `Map` insertion order and stable sorting.

## Vector format

Vectors live in `internal/gateway/repo/testdata/vectors/`. Each SQL class has a scenario file. Other files use the standard README format.

| File | Contents |
|---|---|
| `Sql*.json` | Scenarios |
| `payload.json` | `prepareStoredOpenAIResponsesPayload` and `parseStoredOpenAIResponsesPayload`. See the responses specification for extra fields |
| `hash.json`, `identity.json`, `codecs.json`, `monitoring.json`, `constants.json` | Pure functions and constants |

`constants.json` lists constants by `name`. The result of `createIncrementalByteHasher` is `{finalize, fromCheckpoint, resumed, spliced}`. In order, these fields record the results of writing `args[1]` sequentially to a stream and calling `finalize()`, calling `hasher.finalize` on its checkpoint, creating a stream from the checkpoint and writing `!`, and calling `writeCheckpoint` on an empty stream before writing `!`. For `compareOpenAIResponsesItemsByFreshness`, only the sign is recorded.

### Scenarios

```json
{"name":"…","symbol":"SqlSessionsRepo","args":[],"now":1780272000000,
 "setup":{"rows":[["table",[{"col":1}]]],"files":{"key":{"$bytes":""}},"sql":["…"]},
 "steps":[…],"after":{"table":[…]},"filesAfter":{…}}
```

1. Apply all migrations to an empty database, then normalize timestamps once. Set `created_at` on the seed user and seed access record, `updated_at` on the latter, `site_settings.updated_at` and `search_config.updated_at` to `2026-01-01T00:00:00.000Z`.
2. Enable `foreign_keys`, insert `rows` in order, execute `sql`, then write `files`. Omitted columns use schema defaults.
3. Freeze the clock at `now` (milliseconds) and execute `steps` in sequence.
4. `after` contains every table whose contents changed since the end of step 2. Unlisted tables must remain unchanged. The same rule applies to `filesAfter`, which contains the entire file store when present.

Any of the following steps can specify `now` to set the clock before execution. The value persists until changed.

| Form | Meaning |
|---|---|
| `{call, args, result \| error}` | Call `SqlRepo.<call>`. With `unordered: true`, the contract does not guarantee the order of the resulting array or Map |
| `{concurrent: [call…]}` | Start all calls simultaneously and compare individual results once all finish |
| `{sql, params?, changes}` | Execute directly on the same database |
| `{dump, rows}` | Compare the current contents of the listed tables |
| `{fileGetHook: {sql, return}}` | On the next `fileStore.get`, execute `sql` first. If `return` is null, that read returns null |

Additional step records

- `random` records bytes requested from the CSPRNG during this step, one hex string per request. Tests inject them in order.
- `mutatorCalls` records `saveState`'s `{current, version}` for each mutator invocation.
- `fileGets` lists file keys read during the step in order.

Table rows follow primary key order. Sort `usage` by `key_id, model, upstream, hour, pricing_selector, metric`, `usage_requests` by the first five of those columns, and `responses_items` and `responses_snapshots` by `api_key_id, id`.

The following markers supplement those in the README.

| Marker | Meaning |
|---|---|
| `{"$real": n}` | The cell has storage class REAL |
| `{"$now": true}` | Actual current time written by SQLite `strftime(…, 'now')` in `YYYY-MM-DDTHH:MM:SS.mmmZ` format |
| `{"$digest": {utf16Length, byteLength, sha256}}` | Strings over 1200 code units or binary data over 1200 bytes. Hash strings with SHA-256 over WTF-8. Binary data omits `utf16Length` |
| `{"$payloadV3": {storage, skeleton}}` | Normalized `payload_json`. For `inline`, `skeleton` is the decompressed JSON text. For `file`, the corresponding file holds the contents |
| `{"$gunzip": text}` | Decompressed text of a `.gz` file |
| `{"$repeat": [s, n]}`, `{"$concat": […]}` | Repetition and concatenation |
| `{"$bytePattern": {length, mul, add}}` | Byte i is `(i * mul + add) & 255`. `$base64Pattern` gives its standard base64 encoding |
| `{"$hexChain": {seed, count}}` | Concatenate `sha256hex("<seed>:<i>")` for i from 0 through count-1 |
| `{"$lazyText": [string \| {blob}]}` | List of `LazyText` chunks |
| `{"$mutations": [{sql?, return?, throws?}]}` | Mutator function. Call n uses entry n, repeating the last entry as needed. Execute `sql` first, then throw `throws` or return `return` |
| `{"$bucketForHour": {prefix} \| {const}}` | Return the first `prefix` characters of hour or a constant |

gzip output depends on the compressor, so vectors record the hash in `responses-items/v3/objects/…/<sha256>-…` as `{sha256}`. Apply the same substitution before comparing.

`{"sqlite": true, message}` denotes a SQLite error. `message` contains SQLite's error text without driver prefixes or suffixes. Other errors use `{name, message}`.

## Database semantics

See the platform specification for the `SqlDatabase` contract. The reference uses a single synchronous `node:sqlite` connection with the following semantics.

- `first()` returns the first row or null if there are none. `all()` returns all rows. `run()` returns `meta.changes`, counting only rows directly changed by the statement and excluding trigger and cascade changes.
- **Bind numbers as REAL.** All JS numbers, including integers, bind as doubles. Columns with INTEGER affinity convert integral values to INTEGER on write. Comparisons and arithmetic usually give the same results as integer binding. The unassigned user in the usage overview exposes a difference. See the monitoring specification.
- Reading an INTEGER column outside ±(2^53−1) throws `RangeError` with the message `Value is too large to be represented as a JavaScript number: <value>`.
- Each statement autocommits independently. An “atomic batch” runs through `runStatements` in one transaction. Any statement failure rolls back the entire batch and propagates the original error. “Read then write” operations run without a transaction, allowing intervening writes.
- Two parallel reads in `Promise.all` do not share a snapshot.
- Constraint errors propagate unchanged with SQLite-generated text such as `UNIQUE constraint failed: api_keys.key` or `FOREIGN KEY constraint failed`. Higher layers classify errors by this text, which Go driver wrappers must preserve.
- Booleans use 0/1 storage. For `x=1` conversions only 1 is true. For `x≠0` any nonzero value is true.
- An “ID set” binds as one JSON array parameter expanded by `json_each`, so the parameter limit does not restrict its size. Individual contracts specify how to handle empty sets and duplicates.
- `now` means `new Date().toISOString()`. `SQL now` means `strftime('%Y-%m-%dT%H:%M:%fZ','now')`.
- The contract leaves query order unspecified unless explicitly stated. This also applies to rows tied on all sort keys.

## Shared symbols

### gateway/repo/src/sql-batch.ts

`runStatements(db, statements)` returns `[]` for an empty list without accessing the database. If the database supports `batch`, it executes one transaction and returns statement results in order. Otherwise it calls `run()` individually without atomicity.

### gateway/repo/src/stored-json.ts

`parseStoredJson(raw, message)` calls `JSON.parse` and throws `Error(message)` on failure with the original error as the cause. It checks syntax only, leaving the shape unchecked.

### gateway/repo/src/index.ts

| Symbol | Behavior |
|---|---|
| `_repo` | Current process-wide repo, initially null |
| `initRepo(repo)` | Sets the repo. Each call overwrites the previous value |
| `getRepo()` | Throws `Error('Repo not initialized — call initRepo() first')` (em dash) if unset |

### gateway/repo/src/seed-admin.ts, spilled-files-policy.ts, migrations-dir.ts

| Symbol | Value |
|---|---|
| `SEED_ADMIN_USER_ID` | 1 |
| `SPILLED_FILE_STAGE_GRACE_MS` | 3600000 |
| `migrationsDir` | See the migration specification |

### gateway/repo/src/group-names.ts

`encoder` is a `TextEncoder`. `groupNameKey(name)` returns a comparison key equivalent to SQLite NOCASE, `JSON.stringify([prefix, byteLength])`. `prefix` takes the portion before the first NUL and lowercases only A–Z. `byteLength` counts UTF-8 bytes in the entire name, including three bytes per lone surrogate.

### gateway/repo/src/session-tokens.ts

`generateSessionToken()` returns 32 random bytes as 64 lowercase hex characters.

### gateway/repo/src/server-secret.ts

| Symbol | Behavior |
|---|---|
| `SERVER_SECRET_SUBKEY_BYTES` | 32 |
| `textEncoder` | UTF-8 encoder |
| `SERVER_SECRET_HKDF_SALT` | UTF-8 `floway:server-secret:v1` |
| `SERVER_SECRET_DOMAIN_INFO` | `floway:server-secret:subkey:v1:<domain>` with domain `affinity`, `responses-content` or `sidecar` |
| `parseServerSecret(value, field = 'serverSecret')` | Returns the input unchanged if it is a string matching `^[0-9a-f]{64}$` (no trailing newline). Otherwise throws `TypeError('<field> must be exactly 64 lowercase hexadecimal characters')` |
| `deriveServerSecretSubkey(secret, domain)` | Validates the secret, then computes HKDF-SHA256 using the decoded 32 bytes as IKM and the salt and info above, producing 32 bytes |
| `generateServerSecret()` | 32 random bytes in lowercase hex |

### gateway/repo/src/sql.ts: SqlRepo

`SqlRepo.constructor(db, fileStore?)` creates all subrepositories without accessing the database. The constructor passes `fileStore` only to `SqlOpenAIResponsesItemsRepo`. If omitted, the repository calls `getFileStore()` on demand. Each subrepository's `constructor` simply stores `db`.

| Field | Class |
|---|---|
| `upstreamMetrics` | `SqlUpstreamMetricsRepo` |
| `passkeys`, `passkeyChallenges` | `SqlPasskeysRepo`, `SqlPasskeyChallengesRepo` |
| `externalIdentities`, `singleSignOn` | `SqlExternalIdentitiesRepo`, `SqlSingleSignOnRepo` |
| `users`, `userPreferences`, `groups` | `SqlUsersRepo`, `SqlUserPreferencesRepo`, `SqlGroupsRepo` |
| `accessRecords`, `sessions`, `apiKeys` | `SqlAccessRecordsRepo`, `SqlSessionsRepo`, `SqlApiKeyRepo` |
| `usage`, `webSearchUsage`, `performance` | `SqlUsageRepo`, `SqlWebSearchUsageRepo`, `SqlPerformanceRepo` |
| `siteSettings`, `clientSettings`, `webSearchConfig` | `SqlSiteSettingsRepo`, `SqlClientSettingsRepo`, `SqlWebSearchConfigRepo` |
| `upstreams`, `upstreamModels` | `SqlUpstreamRepo`, `SqlUpstreamModelsRepo` |
| `proxies`, `proxyBackoffs`, `modelAliases` | `SqlProxyRepo`, `SqlProxyBackoffRepo`, `SqlModelAliasesRepo` |
| `openaiResponsesItems`, `openaiResponsesSnapshots`, `upstreamResponsesState` | `SqlOpenAIResponsesItemsRepo`, `SqlOpenAIResponsesSnapshotsRepo`, `SqlUpstreamResponsesStateRepo` |
| `spilledFiles`, `expirationSweeps`, `scheduledMaintenance` | `SqlSpilledFilesRepo`, `SqlExpirationSweepsRepo`, `SqlScheduledMaintenanceRepo` |
| `agentSetup`, `plugins` | `SqlAgentSetupRepo`, `SqlPluginsRepo` |

`SqlRepo.readUserDirectory()` returns `{users, groups, memberships}`. All three parts come from one SQL statement and share a snapshot. Users and groups include only undeleted rows, each sorted by ascending id. Memberships include only rows where both the group and user are undeleted, sorted by ascending `groupId, userId`. Each entry is `{groupId, userId, createdAt}`. With no data, all three arrays are empty.

## Types

Field names match JSON keys. `timestamp string` denotes an ISO 8601 string with millisecond precision and `ms` denotes a numeric Unix timestamp in milliseconds.

| Type | Fields |
|---|---|
| `ApiKey` | `id: string`, `userId: number`, `name`, `key`, `serverSecret`, `createdAt` timestamp string, `lastUsedAt?` timestamp string (key absent if never used), `upstreamIds: string[] \| null` (null imposes no further restriction), `enabled: boolean`, `deletedAt \| null`, `dumpRetentionSeconds: number \| null` (null disables retention) |
| `ApiKeyUpdate` | Any subset of `name`, `key`, `enabled`, `upstreamIds`, `dumpRetentionSeconds` |
| `User` | `id: number`, `username`, `email \| null`, `passwordHash \| null` (null disables password login, including provider-only accounts), `isAdmin`, `createdAt`, `deletedAt \| null` |
| `Group` | `id: number`, `name`, `hue: 0..359`, `createdAt`, `deletedAt \| null`. `GroupWithMembers` also has `memberIds: number[]` |
| `Session` | `id`, `userId`, `createdAt`, `lastSeenAt`, `expiresAt` (string or null) |
| `ExternalIdentity` | `issuer, subject, userId, providerUsername, idTokenClaims, createdAt` |
| `Passkey` | `id`, `userId: number`, `name`, `publicKey`, `counter: number`, `deviceType` (singleDevice or multiDevice), `backedUp: boolean`, `transports: string[]`, `aaguid`, `createdAt`, `lastUsedAt: string \| null` |
| `PasskeyChallenge` | `id`, `kind` (registration or authentication), `userId: number \| null`, `challenge`, `rpId`, `origin`, `expiresAt`, `createdAt` |
| `SingleSignOnSettings` | `enabled, providerName, issuer, clientId, clientSecret, scopes, defaultGroupIds, sessionTtlHours` |
| `SiteSettings` | `siteName: string \| null, publicOrigin: string \| null, offloadLargeRequestFields: boolean \| null` |
| `ClientSettingsRecord` | `scope: 'global' \| 'user' \| 'key'`, `scopeId`, `settings` |
| `ProxyRecord` | `id`, `name`, `url`, `createdAt`, `updatedAt`, `dialTimeoutSeconds: number \| null` |
| `BackoffRow` | `proxyId`, `upstreamId`, `failCount`, `expiresAt` (Unix seconds), `lastError \| null`, `lastErrorAt \| null` (Unix seconds) |
| `ProxyDialBackoffPolicy` | `initialDelaySeconds`, `maxDelaySeconds` |
| `ModelAliasRecord` | `id`, `name`, `kind`, `selection: 'random' \| 'first-available'`, `displayName \| null`, `visibleInModelsList`, `targets: AliasTarget[]` (order matters), `announcedMetadata \| null`, `sortOrder`, `createdAt`, `updatedAt` |
| `StoredPluginRecord` | `id`, `name`, `version`, `sha256`, `archiveKey`, `manifestJson`, `enabled`, `createdAt`, `updatedAt`, plus `StoredPluginEvaluation` |
| `StoredPluginEvaluation` | `archiveIncompatible: boolean`, `archiveDiagnosticsJson \| null`, `serverStatus: 'active' \| 'incompatible' \| 'failed' \| 'not-provided' \| null`, `serverDiagnosticsJson \| null`, `serverCompatFingerprint \| null` |
| `StoredUpstreamMeta` | `id`, `kind`, `name`, `enabled`, `sortOrder`, `hue` |
| `StoredUpstreamRecord` | `UpstreamRecord` plus `version: number`, `modelsCache` |
| `UpstreamModelsCacheState` | `revision: number \| null`, `fetchedAt: ms \| null`, `lastError: {message, at: ms, failureCount} \| null` |
| `UpstreamModelEntry` | `source: 'manual' \| 'auto'`, `model: UpstreamModel` |
| `UpstreamModelsCacheAction` | `{kind: 'preserve' \| 'mark-stale' \| 'clear-cache'}` or `{kind: 'set-fresh', revision, fetchedAt}` |
| `UpstreamModelsWritePayload` | `models?: UpstreamModelEntry[]`, `cacheAction` |
| `ResolvedUpstreamModelMatch` | `matchedInputId`, `matchedForm: 'unprefixed' \| 'prefixed'`, `upstream: StoredUpstreamRecord`, `model` |
| `CatalogUpstreamRow` | `id`, `kind`, `name`, `hue`, `modelPrefix \| null` |
| `UpstreamCatalogFilter` | `include?`, `exclude?`, `preserveIncludeOrder?` |
| `StoredOpenAIResponsesItem` | `id`, `apiKeyId`, `payload: {item: unknown}`, `itemHash`, `refreshedAt: ms` |
| `StoredOpenAIResponsesSnapshot` | `id`, `apiKeyId`, `itemIds: string[]`, `refreshedAt: ms` |
| `StoredUpstreamResponsesState` | `upstreamId`, `apiKeyId`, `prefixHash`, `responseId`, `parentPrefixHash \| null`, `expiresAt: ms` |
| `UpstreamResponsesStateMatch` | `prefixHash`, `responseId`, `expiresAt` |
| `ExpirationSweepClaim` | `domain: 'responses' \| 'dumps'`, `keyId`, `revision` |
| `ExpirationSweepCompletion` | `{kind: 'drained', nextDueAt: ms \| null}` or `{kind: 'partial', retryAt: ms}` |
| `OverviewBucket` | `'all'`, `{origin: hour, hours: number}` or `{calendar: 'month' \| 'year', timezoneOffsetMinutes}` |

`UpstreamResponsesStateBackend` defines the `lookupLongestPrefix`, `upsert` and `deleteAncestors` methods. Keep this interface separate from `SqlUpstreamResponsesStateRepo` because the data plane also provides a non-SQL implementation.
