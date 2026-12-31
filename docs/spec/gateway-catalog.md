# gateway/catalog

The model catalog refreshes and stores each upstream's models, merges them into a public catalog, synthesizes aliases, and resolves requested model IDs to candidate upstreams. The corresponding Go package is `internal/gateway/catalog`.

Contents [1. Vectors](#1-vectors), [2. Catalog caching](#2-catalog-caching), [3. upstreams/models-cache-contract.ts](#3-upstreamsmodels-cache-contractts), [4. upstreams/models-refresh.ts](#4-upstreamsmodels-refreshts), [5. upstreams/catalog.ts](#5-upstreamscatalogts), [6. listing/addressable.ts](#6-listingaddressablets), [7. listing/alias.ts](#7-listingaliasts), [8. models-load.ts](#8-models-loadts), [9. upstreams/resolution.ts](#9-upstreamsresolutionts)

Dependencies

| Module | Symbol |
|---|---|
| `gateway/repo` | `upstreams`, `upstreamModels`, `modelAliases`, `groups`, `accessRecords`. See [gateway-repo-upstreams.md](gateway-repo-upstreams.md) |
| `gateway/access-control` | `createAccessResolver` and its `planModelUse` and `satisfies` methods |
| `gateway/dial` | `createPerRequestFetcher`, `createValidatedPerRequestFetcher`, `InvalidProxyConfigurationError` |
| `gateway/contracts` | `composeAliasDisplayName` and types including `PublicModel` |
| `upstreams/core` | `upstreamRegistry`, `upstreamRequiresNetworkForModels` (re-exported by this package), `UpstreamModelsUnavailableError`, `createUpstreamRuntimeRepo`, `toUpstreamSnapshot` |
| `upstreams/core/shared` | `kindForEndpoints`, `effectiveOutputModalities`, `defaultOutputModalitiesForEndpoints`, `OUTPUT_MODALITY_ORDER` |
| `es-toolkit` | `isEqual` (deep equality ignoring key order), `uniqWith` (keeps the first occurrence) |

JavaScript behavior includes Map and Set insertion order, stable sorting, UTF-16 code unit comparison, `localeCompare` (default ICU locale, numeric comparison off), `toLowerCase`, `Date.toISOString`, WHATWG URL and `URLSearchParams`, `encodeURIComponent`, `JSON.parse` error text, and `Response` construction rules.

## 1. Vectors

Vectors live in `internal/gateway/catalog/testdata/vectors/`. See [gateway-runtime.md](gateway-runtime.md#1-vectors) for shared markers and [gateway-scheduled.md](gateway-scheduled.md#1-vectors) for scenario fields `setup`, `faults`, `trace`, `logs`, and `after`.

| File | Format |
|---|---|
| `constants`, `isModelsCacheDue`, `sortByModelId`, `toPublicModel` | Ordinary functions |
| `storedModelErrorMessage` | The result gives the length and final 3 code units |
| `modelsRefreshErrorMessage` | The argument describes an error. A string represents an `Error`, `{value}` a non-Error, and `{unavailable: {response?, cause?}}` an `UpstreamModelsUnavailableError` |
| `mergeIntoCatalog` | Merge a list of `[upstream id, model, public id?]` tuples in order. List results in `byId` order and derive `upstreams` through `distinctUpstreamsFromContributions` |
| `mergeAliasesIntoModels` | `realModelIds` and `callerIds` reference entries in `gatewayModels` |
| `enumerateModelCandidates` | Use database `testdata/catalog-setup.json`. Consume the random numbers in `mathRandom` in order, exhausting them exactly. Results are abbreviated unless `full: true` requests the full result |
| `loadAddressableSurfaces`, `loadModels` | Use the same database with additional changes in `sql`. `calls` lists repo calls. The contract leaves concurrent call order unspecified |
| `refreshModels` | Refresh scenarios described below. `symbol` distinguishes `refreshModels` from `refreshModelsExplicit` |
| `concurrentRefresh` | Start two identical refreshes simultaneously. Omit `version` from the result. The contract leaves the winner unspecified |
| `listDueModelsRefresh`, `refreshAllUpstreamModels`, `scheduleUpstreamModelsRefresh` | Scenarios. Argument `"withUpstreamKind"` indicates that the callback is supplied |
| `scenario-modelListingEndpoints` | Model listing endpoints through authentication and the data plane, described below |

In refresh scenarios, `registrations[].discover` describes `getModels`.

| Field | Behavior |
|---|---|
| `models` | Return directly |
| `throw` | Throw a value described as in `modelsRefreshErrorMessage` or an additional form, `{message, cause}` |
| `fetch: {url, init}` | Request with the supplied fetcher (default `GET`), process as in `fetchUpstreamModels`, and return the JSON `data` field |
| `fetch` plus `text` | Throw `Error("HTTP <status>: <body>")` |
| `fetch` plus `after` | Throw `after` after a successful request |

`http` supplies responses by URL without automatically added headers. `error` indicates connection failure. Execute `sql` before responding to simulate concurrent changes. All upstreams use `direct_fetch`. The `trace` field's `http` entries are actual requests. `random` supplies random bytes for new versions.

`scenario-modelListingEndpoints` supplements the data plane specification for functions requiring this package and gateway/runtime, namely `serveModels`, `serveGeminiModelInfo`, `loadGeminiModels`, `loadCodexCatalog`, and `resolveCodexCatalog`. Use `catalog-setup.json` with two additional API keys. `raw-k2` belongs to user 2 with unrestricted upstreams. `raw-k3` belongs to user 3 and is limited to `["b"]`. Collapse strings longer than 200 characters to `{"$longText": {length, sha256, head}}`, represent `stack` as `<stack>`, and omit `content-length`. Run scenarios in file order in one process. `codex, second request…` relies on the preceding scenario's cache and therefore makes no HTTP requests.

## 2. Catalog caching

The database stores the model catalog. Request handling reads only the database and **never waits for upstreams**. Every listing and resolution queries the database again without an in-memory cache.

```
      Due check (every 60s)        Control plane save, manual refresh
                 │                          │
                 ▼                          ▼
        refreshModels (automatic)   scheduleUpstreamModelsRefresh / refreshModelsExplicit
                 └──────────┬───────────────┘
                            ▼
                  getModels (network or local projection)
                   │                    │
           Success ▼            Failure ▼
     publishModelsRefresh         recordModelsRefreshFailure
     Replace all models, clear error   Keep models, failure_count + 1
```

- **Stale catalog**. Keep using an expired catalog until a new one is published successfully. Failures leave existing models visible and intact. Staleness has no time limit.
- **No successful refresh yet**. An upstream with no model rows appears in neither listings nor candidates and triggers no on-demand load.
- **Local catalog** (no network required). After one successful projection at the current revision, the catalog stays fresh indefinitely. The control plane clears or flags it on configuration changes.
- **Version**. Each configuration change or publication generates a new random `version`. Refresh writes require the version observed at startup of that refresh, preventing results for old configurations from overwriting newer ones.

### Concurrent refreshes

Refreshes for the same upstream run without locking or coalescing. Multiple refreshes can run concurrently, each contacting the upstream independently.

| Case | Result |
|---|---|
| All succeed | The first publication wins and changes the version. The others receive `lost-race` and discard their results |
| All fail | Failures preserve the version. Each increments `failure_count` by 1, accelerating backoff |
| Failure then success | Publication succeeds and clears the error |
| Success then failure | The changed version prevents recording the failure |
| Configuration changes during refresh | Success yields `lost-race`. Failures go unrecorded |

Individual refreshes have no dedicated timeout. The dial layer and upstream determine duration. The next tick resubmits refreshes lasting over 60 seconds.

## 3. upstreams/models-cache-contract.ts

| Symbol | Value |
|---|---|
| `MODEL_CATALOG_REVISION` | 50 |
| `AUTOMATIC_REFRESH_INTERVAL_MS` | 600000 |
| `MAX_STORED_MODEL_ERROR_LENGTH` | 16384 |

`isModelsCacheDue(cache, now, requiresNetwork)` returns true if the revision differs from the current one (even if greater) or `fetchedAt` is null. Otherwise return false for local catalogs and `now - fetchedAt >= 600000` for catalogs requiring network access.

The revision identifies the format of the persisted model cache. This value covers only the cache format. The [migration ledger](gateway-repo-migrations.md) tracks the database schema separately.

`storedModelErrorMessage(message)` takes the first 16383 code units and appends `…` when the input exceeds 16384 code units. This may split a surrogate pair. SQLite writes convert lone surrogates to U+FFFD.

## 4. upstreams/models-refresh.ts

### Determining when a refresh is due

`MODELS_REFRESH_BACKOFF_DELAYS_MS` contains 60000, 300000, 1800000, and 7200000.

`modelsRefreshRetryAt({at, failureCount})` adds to `at` the delay indexed by `failureCount` (starting at 1). Use the last entry after 4 failures.

`isRowDueForModelsRefresh(row, now)` requires a registered kind, either no error or `retryAt <= now`, and a true result from `isModelsCacheDue`.

`groupRowsByKind(rows)` groups by kind in first-seen order.

`listDueModelsRefresh(repo, now?, withUpstreamKind?)` filters `upstreams.listEnabledModelsCacheRows()` and returns `{id, kind, version}` in standard order. With `withUpstreamKind`, evaluate each kind sequentially inside the callback and group results by kind. Even unregistered kinds enter the callback.

### runSavedRefresh (internal)

`refreshModels(target, runtimeLocation)` runs in automatic mode and `refreshModelsExplicit(target, runtimeLocation)` in explicit mode. `target` is `{upstreamId, version}`.

| Step | automatic | explicit |
|---|---|---|
| 1. Read the upstream. It is missing or the version differs | `{kind: "superseded"}` | Same as automatic |
| 2. Unregistered kind | `{kind: "not-due"}` | Throw `Upstream "<kind>" is not registered in upstreamRegistry` |
| 3. Catalog refresh is not due | `{kind: "not-due"}` | Ignore this check |
| 4. Backoff is active | `{kind: "backoff"}` | Ignore this check |
| 5. Read manual models unless `catalogMode` is `remote`, in which case use an empty list | Propagate failures directly without recording them | Same as automatic |
| 6. Create the fetcher | `createPerRequestFetcher` | `createValidatedPerRequestFetcher` |
| 7. Run `getModels` as described under credential redaction | | |
| 8. Publish | | |

Step 3 precedes step 4, so a catalog with an error that is not yet due yields `not-due`. Skip the `enabled` check.

When no network access is required, step 6 uses `localOnlyModelsFetcher` without creating a fetcher. Calling it immediately fails with `Unexpected network fetch while refreshing a local-only upstream catalog`.

Manual and post-save refreshes evaluate the active registration's `modelRefreshPluginRequirements` before discovery. A failure stops discovery even in eager mode. In lazy mode, lease the current upstream kind with its other contribution requirements. If activation is needed to discover the hook, lease the kind first.

`getModels` receives `(record, {fetcher, repo: createUpstreamRuntimeRepo(repo), manualModels, signal})`. The manual refresh signal reflects cancellation of the request. Spread the awaited result into an array in step 7. A non-iterable such as `undefined` or `{data: []}` raises `TypeError: (intermediate value) is not iterable`. Record the failure and leave the catalog intact.

**Failure in steps 6 or 7**

1. In explicit mode, if `isModelsRefreshConfigurationError(error)` is true, propagate the error directly without recording it. Users can immediately correct proxy configuration errors, so these errors should leave backoff unchanged.
2. Otherwise call `recordModelsRefreshFailure({id, version, error: {message, at: current time}})` with message `storedModelErrorMessage(modelsRefreshErrorMessage(error))`. If the version has changed, skip the write without reporting the version mismatch.
3. If recording itself fails, throw `AggregateError([original error, recording error], modelsRefreshErrorMessage(original error))`.
4. Rethrow the original error.

**Success**. After `tagModelEntries`, call `publishModelsRefresh({id, version, revision: MODEL_CATALOG_REVISION, fetchedAt: current time, models})`. Return the corresponding result below.

- Successful publication yields `{kind: "discovered", entries, publication: "published", version: new version}`.
- A version change yields `{kind: "discovered", entries, publication: "lost-race"}`.

`entries` contains the full `getModels` result, including duplicates and empty IDs. The repo deduplicates on save. Publication errors propagate directly without counting as upstream failures. An empty list is valid and clears the catalog.

`tagModelEntries(catalogMode, manualModels, models)` labels all `local-manual` entries `manual` and all `remote` entries `auto`. In `hybrid` mode, if an entry's `upstreamModelId` matches a manual model's `upstreamModelId`, label it `manual`. Otherwise label it `auto`.

### Batch refresh and scheduling

`refreshAllUpstreamModels(runtimeLocation, withUpstreamKind?, now?)` refreshes all due upstreams concurrently and waits for completion. Log individual failures with `[models-refresh] scheduled refresh failed for <id>` and the error without throwing. With `withUpstreamKind`, process kinds sequentially and run refreshes concurrently within each group.

The control plane calls `scheduleUpstreamModelsRefresh(record, runtimeLocation, scheduler, withUpstreamKind?)` after saving an upstream. Skip disabled upstreams, unregistered kinds, and upstreams requiring no network. Otherwise start an automatic refresh immediately and submit it to the scheduler. On failure log `[models-refresh] background refresh failed for <id>` and the error and finish the task successfully. Due time and backoff still apply, so the control plane must invalidate the cache first.

### Error text

`errorMessage(error)` uses the message for an Error and `String` otherwise.

`modelsRefreshErrorMessage(error)` handles an `UpstreamModelsUnavailableError` as follows.

1. With `displayResponse`, start with `HTTP <status>`. Append `: <body>` if the trimmed body is nonempty. If headers exist, append a blank line followed by one `<name>: <value>` per line.
2. Otherwise, if a cause exists, use its `errorMessage`.

In all other cases use `errorMessage(error)`.

`isModelsRefreshConfigurationError(error)` checks whether the error is an `InvalidProxyConfigurationError`.

### Credential redaction

`withRedactedCredentialEcho(fetcher, discover)` wraps the fetcher, tracks credentials seen across all requests in the refresh, and removes them from upstream error responses and thrown errors to keep echoed keys out of storage and displays.

Collect the following values before sending each request.

| Source | Values collected |
|---|---|
| URL username and password | Original percent-encoded text and form-decoded values |
| Nonempty query values whose names satisfy `isCredentialQueryParam` | Decoded values and raw text after `=` |
| `credentialHeaders` including `authorization`, `x-api-key`, `api-key`, `x-goog-api-key` | Full values. For `authorization` also collect the captured suffix matching `/^\S+\s+(.+)$/` |
| `refresh_token` in a string request body | If `content-type` starts with `application/json` and the body contains `"refresh_token"`, parse as JSON. If it starts with `application/x-www-form-urlencoded`, parse as form data. Collect only nonempty strings |

- Resolve URLs against `https://execution.floway`. Invalid URLs throw `TypeError("Invalid URL")`. Invalid request body JSON throws `SyntaxError`. Both occur before sending.
- Split the query on `&` and parse each segment separately as form data.

`isCredentialQueryParam(name)` returns true for either of the following conditions.

- Insert `_` between a lowercase letter or digit and an uppercase letter (`/([a-z0-9])([A-Z])/g`), lowercase the result, and split on `-` or `_`. The condition holds if any segment belongs to `credentialQueryWords`, namely `key`, `token`, `secret`, `password`, `credential`, `auth`, `sig`, or `signature`.
- The name matches `/^(?:x?api|access|refresh|client|auth)(?:key|token|secret|password|credential|sig|signature)$/i`.

Thus `APIKey`, `X-Amz-Signature`, and `userToken` qualify as credentials. `monkey`, `tokens`, `usertoken`, `HTTPToken`, and `my.token` do not.

`redact(text)` generates four forms per credential, using the raw value, JSON-escaped content, `encodeURIComponent`, and form encoding. Deduplicate, sort by descending length, and replace every occurrence in turn with `[REDACTED]`.

Return the response unchanged for status 200 through 299 or when no credentials have been collected. Otherwise read the entire body and return a new response.

- Decode the body as UTF-8, stripping the BOM. For valid JSON, compact it with `JSON.stringify(JSON.parse(body))` before replacement. Otherwise replace directly. Preserve an absent body.
- Apply replacement to every header value, retaining repeated `set-cookie` entries separately. Keep `statusText` unchanged.
- If the original response has a body but lacks `content-type`, the new response includes `content-type: text/plain;charset=UTF-8`. This appears in the stored error text.

If `discover` throws an Error after credentials have been collected, redact its message and stack. For an `UpstreamModelsUnavailableError` whose cause is an Error, redact the cause's message and stack as well. Leave other errors' causes untouched. Rethrow the same error object.

## 5. upstreams/catalog.ts

### Types

`InternalModel` extends `ModelMetadata` with optional `aliasedFrom {selection, targets}`, present only on synthesized alias entries. `CatalogUpstreamMeta` is `{id, kind, name, hue}`. `ModelContribution` is `{upstream, model}`.

Create `CatalogAccumulator` with `createCatalogAccumulator()`. All three Maps use the public ID as the key, namely `byId`, `contributionsById`, and `stateById`.

### mergeIntoCatalog(acc, upstream, surfacedModel, publicId)

**First occurrence** (`internalModelFromSingle`). Set `id` to publicId, copy `limits`, `kind`, and `opaqueBlobCompatibilityScope`, and shallow-copy `endpoints`. Set `display_name`, `owned_by`, `created`, `pricing`, and `generation` only when present. For kind `generation`, always provide `generation` with an explicit boolean `image_detail_original` defaulting to false when undeclared.

**Subsequent occurrences** follow these steps in order.

1. Append the contribution.
2. Take the union of `endpoints`. Shallow-merge values for matching keys, with later values taking precedence.
3. Set `kind = kindForEndpoints(merged endpoints)`.
4. If `generation` was absent and the new contribution has it, adopt the new value.
5. When the new model's kind is `generation`, apply the following rules.
   - Compute `image_detail_original` as the logical AND across generation contributions. Use the new value directly if there were no earlier generation contributions.
   - Take the union of each contribution's `effectiveOutputModalities` in `OUTPUT_MODALITY_ORDER` order. If any contribution declared `modalities` or the union differs from the default output for the merged endpoints, write `generation.modalities`. Otherwise omit it. For `input` prefer the existing value, then the new one, then `["text"]`.
6. For `opaqueBlobCompatibilityScope`, if either `bindToUpstream` or `key` differs from the first contribution, set the scope permanently to `{bindToUpstream: true}`.

Keep the first contribution's values for all other fields. Merge order therefore determines the display name, limits, and pricing.

Preserve source models by copying each object before modifying it.

`distinctUpstreamsFromContributions(contributions)` deduplicates by ID in first-seen order.

### sortByModelId(items, idOf)

Use a stable sort. Compute each ID's key with `modelIdSortKey` and compare keys with `compareSortKeys` in the following order.

1. IDs without `/` first.
2. Leading ASCII letters (`PREFIX_RE` matches `/^[a-zA-Z]+/`, lowercased, empty if absent), ascending by code unit.
3. Compare sequences of isolated single digits (`STANDALONE_DIGIT_RE` matches a digit with no adjacent digits) element by element, larger first. When one sequence prefixes the other, put the longer one first.
4. Full lowercase ID, descending by code unit.
5. Original ID, descending by code unit.

An example order is `gpt-5.1-mini`, `gpt-5.1`, `gpt-5`, `gpt-4.1`, `gpt-4o`, `gpt-4`. Multi-digit numbers such as `10` and `20250929` take no part in step 3.

## 6. listing/addressable.ts

`AddressableIdEntry` represents a directly usable model ID with `id`, `unlisted` (true if requestable but hidden from listings, otherwise undefined), merged `model`, `upstreams`, and `contributions`.

### Assembly

| Symbol | Behavior |
|---|---|
| `listedRealModels(entries)` | For entries without `unlisted`, return their `model` values |
| `toUpstreamMeta(row)` | Keep only `id`, `kind`, `name`, and `hue` |
| `surfaceUpstreamModel(model, upstreamName, form, publicId)` | For `prefixed` return a copy with `id` set to publicId and `display_name` set to `<upstream name>: <original display_name or original id>`. For `unprefixed` return the original object |
| `finalizeCatalogEntries(acc, listedIds)` | Build entries and sort with `sortByModelId` |

`assembleAddressableEntries(upstreams, modelsByUpstream, auth)` merges in upstream, model, then form order. `modelPrefix` determines the forms. Without it use only `unprefixed`, otherwise use the `addressable` list. The `prefixed` public ID concatenates the prefix and model ID. Mark the ID listed if there is no prefix or `listed` includes that form. Listing by any upstream makes the ID listed.

When `auth` is non-null and the upstream belongs to `plan.upstreamsWithModelRules`, check `Model.Use` for each distinct public ID and skip denied IDs. Upstreams without model rules need no further check because the query already excluded disallowed upstreams.

`assembleResolvedMatches(matches)` applies the same merge to the results of `upstreamModels.resolve` using the requested ID as the public ID.

`collectVisibleAliasTargetIds(aliases)` collects all nonempty target IDs of visible aliases, deduplicated in first-seen order.

### catalogFilterForModelUse(upstreamFilter, plan)

| `globalAllowed` | `upstreamFilter` | Result |
|---|---|---|
| false | null | `include` set to `candidateUpstreamIds` |
| false | List | `include` the list members in `candidateUpstreamIds`, preserving list order |
| true | List | `include` the list members outside `deniedUpstreamIds`, preserving list order |
| true | null | Null (no filter) if nothing is denied, otherwise `exclude` set to `deniedUpstreamIds` |

Preserving list order means `preserveIncludeOrder: true`.

### loadSubjectAccessResolver(subject, repo)

Read the user's group IDs, load rules with the user and each group as principals, then create the resolver.

### loadAddressableSurfaces(subject, upstreamFilter, aliasesPromise?, repo?)

Return `{callerAddressable, gatewayAddressable, aliases}`. The caller catalog contains IDs available to the caller. The gateway catalog computes alias metadata common to all callers. `aliases` always contains the full list.

| Case in evaluation order | caller | gateway |
|---|---|---|
| Admin with null `upstreamFilter` | Entire catalog | Same array |
| Empty `upstreamFilter` array | `[]` | `[]` without querying the catalog |
| Admin | Query in list order | `resolve({modelIds, upstreamIds: null})` for visible alias targets |
| Other user with empty `include` after filtering | `[]` | `[]` without querying the catalog |
| Other user | Query using `catalogFilterForModelUse` and then check each model | Resolve visible alias targets as in the filtered admin case |

- The order in `upstreamFilter` determines merge order and thus affects display names and limits.
- Without alias targets, skip `resolve` and use `[]` for the gateway catalog.
- The first row's gateway catalog contains all IDs. The other cases contain only alias targets. Both approaches produce the same alias calculations.
- Independent queries run concurrently without sharing a database snapshot.

## 7. listing/alias.ts

### mergeAliasesIntoModels(input)

The input is `{realModels, gatewayAddressableModelIds, callerAddressableModelIds, aliases, narrowTargets}`. Return `realModels` in original order excluding names that collide with alias entries, then append the alias entries. If there are no alias entries, return a shallow copy of `realModels`.

`synthesizeListedAliases(input)` selects aliases with `visibleInModelsList` set to true, orders them with `sortAliases` (ascending `sortOrder`, then name by `localeCompare`), calls `synthesizeOne` for each, and discards null results. Hidden aliases remain usable in requests.

### synthesizeOne

1. Build `gatewayAvailable` from targets present in the gateway catalog whose `kind` matches the alias. Preserve configuration order and duplicate targets. Return null if empty.
2. Return null if none of these targets appear in the caller catalog.
3. Construct the entry as follows.

| Field | Value |
|---|---|
| `id`, `kind` | The alias's `name` and `kind` |
| `display_name` | Use the alias's `displayName`, including an empty string. For null use `composeAliasDisplayName(target id, rules)` if exactly one target is configured, otherwise the alias name |
| `limits`, `generation` | Compute automatically, then override with `announcedMetadata` |
| `endpoints` | `unionEndpoints` takes the union across all `gatewayAvailable` targets |
| `opaqueBlobCompatibilityScope` | `commonOpaqueBlobCompatibilityScope` uses the shared value if all agree, otherwise `{bindToUpstream: true}` |
| `pricing` | Use the target's pricing if exactly one target is available, otherwise omit |
| `aliasedFrom` | `buildAliasedFrom` includes `selection` and the target list. When `narrowTargets` is true, retain only targets present in the caller catalog without checking kind |

Metadata depends solely on the gateway catalog, so every user sees the same values.

`mergeWithOverride(computed, override)` replaces the entire computed `limits` or `generation` block whenever the override supplies it, even for an empty object. There is no field-by-field merge.

### Automatic metadata

Use a lower bound that every available target can satisfy.

`intersectField(items, pick, merge)` returns undefined for an empty list or if any item's field is undefined. Otherwise return `merge(all values)`.

`intersectArrays(arrays)` retains elements of the first array present in every other array, in first-array order.

`intersectLimits(list)` takes the minimum for each field in `LIMIT_KEYS` (`max_context_window_tokens`, `max_prompt_tokens`, `max_output_tokens`).

`computeAutomaticMetadata(availableTargets, aliasKind)` omits generation for kinds other than `generation`. Otherwise first reduce each target's capabilities according to its rules. If any target then lacks generation, omit generation entirely. Otherwise use `intersectGeneration`.

`effectiveGenerationForIntersection(generation, target)` treats capabilities fixed by rules as unsupported because clients can no longer configure them.

- Leave the value unchanged if there are no reasoning rules or the model lacks `reasoning`.
- If a rule sets `effort`, remove `reasoning.effort`. Apply the same rule to `budget_tokens`. When `adaptive` is true, remove `adaptive`. When false, leave it unchanged.
- If none of `effort`, `budget_tokens`, or `adaptive` remain, remove the entire `reasoning` block. If this leaves generation empty, return undefined.

`intersectGeneration(list)` returns undefined for an empty result object.

| Field | Rule |
|---|---|
| `modalities` | Intersect `input` and `output` separately. Omit the field if either intersection is empty |
| `image_detail_original` | Use logical AND when all targets declare the field, allowing false. Otherwise omit it |
| `reasoning` | `intersectReasoning` |

`intersectReasoning(list)`

| Field | Rule |
|---|---|
| `effort` | Intersect `supported` and omit the field for an empty intersection. Keep `default` only if all agree and the value remains in the intersection. Otherwise use the first element of the intersection |
| `budget_tokens` | Take the greatest `min` and the smallest `max`. Omit the block if either is missing or `min > max` |
| `adaptive` | True when all declare it |
| `can_disable` | True when at least one of the first three fields exists and all declare it |

If all three preceding fields are absent, return undefined even if all agree on `can_disable`.

## 8. models-load.ts

`toPublicModel(model)` builds a `/v1/models` entry with keys in the following order.

`id`, `object: "model"`, `type: "model"`, `display_name` (use the ID if absent and preserve empty strings), `limits`, `kind`, `endpoints`, `opaqueBlobCompatibilityScope` (default `{bindToUpstream: true}`), followed when present by `owned_by`, `created` and `created_at`, `pricing`, `generation`, and `aliasedFrom`.

`created_at` is the ISO timestamp for `created * 1000` milliseconds with millisecond precision. Values outside the Date range throw `RangeError("Invalid time value")` and fail the entire listing. `aliasedFrom` contains only `selection` and `targets`.

`loadModelListingCatalog(subject, upstreamFilter, repo)` starts reading aliases concurrently with `loadAddressableSurfaces` and returns `{callerAddressable, gatewayAddressable, realModels: listedRealModels(caller), aliases}`.

`loadModels(subject, upstreamFilter, repo)` merges aliases with `narrowTargets: true` and returns `{object: "list", has_more: false, first_id, last_id, data}`. Both IDs are null for an empty list. Sort real models as in Section 5 and always place aliases last.

## 9. upstreams/resolution.ts

### enumerateModelCandidates(input)

Accept `{subject, upstreamIds, randomizeUpstreams, model, kind, repo?}` and return `{candidates, sawModel}`. Read only the database, without network access or fetcher creation.

Each candidate is `{upstream: UpstreamSnapshot, model, rules?}`. Include `rules` only for alias-derived candidates, using `{}` when no rules exist. Candidates for the same upstream share a snapshot.

`sawModel` distinguishes two failures. False means the caller cannot use the ID, treating absence and lack of permission identically. True with empty `candidates` means the ID exists but the kind differs.

1. For an empty `upstreamIds` array, return an empty result without querying.
2. Read in parallel the alias named `model`, direct matches from `resolve({modelIds: [model], upstreamIds})`, and group memberships for non-admin users.
3. **An alias takes precedence over a real model with the same name**. For an alias, `orderAliasTargets` determines target order. `first-available` follows configuration order and `random` shuffles. Without an alias or direct matches, return an empty result.
4. In parallel, call `resolve` on all deduplicated alias targets and read access rules for non-admin users. If nothing matches, return an empty result with `sawModel` set to false.
5. For non-admin users, check each match against the target `(upstream id, matched input id)` for `Model.Use`. Use the ID in the request or target, including its prefix. If all matches are denied, return an empty result with `sawModel` set to false. Skip permission checks on the alias itself.
6. Without an alias, call `buildTargetCandidates`.
7. If the alias kind differs from the requested kind, return `{candidates: [], sawModel: true}`.
8. Call `buildTargetCandidates` for each target in order, attach the target's `rules`, and concatenate. If any target has an allowed match, set `sawModel` to true.
9. Deduplicate by keeping the first candidate with matching `model.id`, `upstream.id`, and deeply equal `rules`. Retain multiple candidates for the same model when rules differ.

Alias targets match real models only. Resolution stops there without following another alias.

`buildTargetCandidates(matches, kind, randomizeUpstreams, snapshotFor)` sets `sawModel` to true for any match. Remove kind mismatches and group by upstream in first-seen order, retaining original order within each group. When `randomizeUpstreams` is true, shuffle only the groups, keeping unprefixed and prefixed matches for the same upstream adjacent.

`shuffled(items)` uses Fisher–Yates. Iterate from the last index i down to 1, compute `j = floor(random() * (i + 1))`, and swap i and j. For n elements draw exactly `n - 1` random numbers, with no draws for 0 or 1 element. Shuffle alias targets first, then independently shuffle each target's upstreams.

Candidate order determines failover attempt order. With non-null `upstreamIds` and randomization off, follow list order. The last occurrence determines each repeated ID's position.
