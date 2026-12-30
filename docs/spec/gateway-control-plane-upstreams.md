# gateway/control-plane: Upstreams and models

See [gateway-control-plane.md](gateway-control-plane.md) for common rules, vector formats and the `stub` test kind, and [gateway-control-plane-schemas.md](gateway-control-plane-schemas.md) for schemas.

Dependencies

| Module | Symbols |
|---|---|
| `upstreams/core/control-plane` | Members of `UpstreamControlPlaneRegistration`, `upstreamErrorMessage` and `cloneValue`. See [upstreams-core-control-plane.md](upstreams-core-control-plane.md) |
| `upstreams/core` | `upstreamRegistry`, `resolveEffectiveOptions`, `UpstreamModelsUnavailableError`, `normalizeProxyFallbackList`, `isDirectFallbackId`, `normalizeModelPrefix` |
| `gateway/catalog` | `MODEL_CATALOG_REVISION`, `isModelsCacheDue`, `scheduleUpstreamModelsRefresh`, `refreshModelsExplicit`, `isModelsRefreshConfigurationError`, `modelsRefreshErrorMessage`, `upstreamRequiresNetworkForModels`, `loadAddressableSurfaces`, `listedRealModels`, `mergeAliasesIntoModels`, `toPublicModel`. See [gateway-catalog.md](gateway-catalog.md) |
| `gateway/repo` | `upstreams`, `upstreamModels`, `proxies.list`, `modelAliases.list`, `serializeStoredConfig`, `serializeStoredState`. See [gateway-repo-upstreams.md](gateway-repo-upstreams.md) |
| `controlplane/access` | `resolveUpstreamAccesses`, `resolveUpstreamEditLevel`, `checkMany`, `loadSubjectAccessResolver` |

Contents — [1. serialize.ts](#1-upstreamsserializets), [2. models-cache-projection.ts](#2-upstreamsmodels-cache-projectionts), [3. save-upstreams.ts](#3-save-upstreamsts), [4. upstreams/routes.ts](#4-upstreamsroutests), [5. upstreams/models.ts](#5-upstreamsmodelsts), [6. models/routes.ts](#6-modelsroutests)

In `serialization.json`, `args` starts after the registry argument and all vectors use the four common scenario registrations. Run `saveUpstreams.json` against `base.json`, adding `refreshContext` to each change with location `LOCAL`. These unregistered kinds schedule no refresh. Compare `after` per the common scenario rules and also compare `error.status` for conflicts. The `writeFailures.json` vectors are route scenarios.

## 1. upstreams/serialize.ts

`serializeBase(upstream, optionDefaults)` emits keys in order — `id`, `name`, `enabled`, `usage_refresh_interval_minutes`, `sort_order`, `created_at`, `updated_at`, `option_overrides`, `option_defaults`, `disabled_public_model_ids`, `proxy_fallback_list` (each entry is `{id}` or `{id, colos}`), `model_prefix` (nullable), `hue`.

For registered kinds evaluate `runtime.optionDefaultsForRecord(upstream)` for the specific record. If absent or returning null or undefined, use `runtime.defaultOptions`. The base uses this defaults object directly, shallow-copies `option_overrides` and `disabled_public_model_ids`, rebuilds each fallback with a copied colos array and deep-copies any non-null model prefix. For unregistered kinds, full and export serialization deep-copy config. Export also deep-copies state and manual_models.

`serializeDegraded(upstream, config)` handles unregistered kinds by extending the base (`option_defaults: null`) with `kind`, `config`, `state: null` and `pluginUnavailable: true`.

| Function | Registered | Unregistered |
|---|---|---|
| `serializeUpstreamRedacted(registry, upstream, manualModels = [])` | `registration.serializeRedacted(base, upstream, manualModels)` | Degraded with `config` set to `{}` |
| `serializeUpstreamFull(registry, upstream, manualModels = [])` | `registration.serializeFull(base, upstream, manualModels)` | Degraded with original `config` |
| `serializeUpstreamForExport(registry, upstream, manualModels)` | `serializeFull` | Base (`option_defaults: null`), `kind`, original `config` and original `state`, plus `manual_models` for nonempty manual models. Omits `pluginUnavailable` |
| `serializeUpstreamBlueprint(registry, kind)` | `serializeBlueprint(createUpstreamBlueprintBase(defaultOptions))` | `registry.get` throws `Upstream control-plane registration "<kind>" is not registered in UpstreamControlPlaneRegistry` |

`createUpstreamBlueprintBase(optionDefaults)` initializes the base without `hue`. Strings are empty, `enabled: false`, numbers are zero, `option_overrides: {}`, both lists are `[]` and `model_prefix: null`.

For `GET /api/export`, retain each `serializeFull` result by reference at its original index in `data.upstreams`. Finish all [serializer calls](gateway-control-plane-transfer.md#exportdata) before encoding the array. A serializer exception aborts the export before any result is encoded.

Encode in array order using JavaScript JSON semantics. Getters and `toJSON` observe mutations by later serializers. Call `toJSON` with the decimal index string even if the method is non-enumerable. Preserve strings, numbers, arrays and the exact tokens of `JSON.rawJSON` values. Both `null` and `undefined` elements encode as `null`. An encoding exception fails the entire export.

Registration errors such as invalid stored configuration propagate directly. A single invalid record therefore causes the entire `GET /api/upstreams` request to return 500.

## 2. upstreams/models-cache-projection.ts

`reshapeModelForDashboard(model)` emits keys in order — `upstreamModelId`, `publicModelId` (the model’s `id`), `kind`, `endpoints`, `display_name` (unless undefined, preserving empty strings), `limits` (if it has keys), `pricing`, `generation`, `rerankTarget`, `decisionTarget` (when present), `opaqueBlobCompatibilityScope`, `optionOverrides` (when present). The result is a new object sharing nested object references with the input. Omit all other fields.

Both projections test the JavaScript truthiness of `requiresNetworkForModels(record)`. A hook returning `null` or `undefined` selects local behavior. Without the hook, only `local-manual` catalogs use local behavior.

`loadCachedModelsForDashboard(registry, record)` returns `[]` for unregistered kinds and catalogs that do not fetch remotely, even when a cache timestamp is stored. A remote catalog with no `fetchedAt` returns null. Otherwise return all models from `auto`, including disabled models, in `listByUpstream` order.

`modelsCacheStatus(registry, record, modelCount)` returns `{fetchedAt, lastError, modelCount}`. All three fields are null for unregistered kinds. Catalogs that do not fetch remotely return null for `fetchedAt` and `lastError` while preserving `modelCount`. Remote catalogs use the stored timestamp and error, projecting the error as null or `{message, at}`. Neither projection updates persisted cache state.

## 3. save-upstreams.ts

Save the upstream, determine how to update the model catalog in the same transaction and decide whether to refresh in the background. Use the runtime `upstreamRegistry`, independently of the control-plane registry.

| Internal function | Behavior |
|---|---|
| `supportsManualModelsForKind(kind)` | True for a registered kind whose `catalogMode` differs from `remote` |
| `projectManualEntries(record, models)` | For each result of `registration.projectManualModels(record, models)` add `source: "manual"`. Return an empty list if the function is absent or returns `null` or `undefined` |

Below, “network required” means `upstreamRequiresNetworkForModels(next)`. The `set-fresh` action always writes `MODEL_CATALOG_REVISION` and the current time. “Refresh” means calling `scheduleUpstreamModelsRefresh` after saving. Equality compares text from `serializeStoredConfig`, so key order and undefined do not affect comparisons.

### planInsertModelsWrite(next, manualModels)

| Condition | Models | Cache | Refresh |
|---|---|---|---|
| Unregistered kind | No write | Unchanged | No |
| No network required | Manual projection | `set-fresh` | No |
| Network required, manual models present | Manual projection | `preserve` | Yes |
| Network required, no manual models | No write | Unchanged | Yes |

### planReplaceModelsWrite(previous, next, nextManualModels)

First determine which components changed.

- `kind`, `config`, `optionOverrides` (options) and `proxyFallbackList` (transport).
- Manual models. For a kind that supports manual models, compare the supplied list with the stored one (empty if the previous kind lacks support). Omission and `undefined` reuse the stored list unchanged. An explicit `[]` clears it. A plugin action passing `null` retains the stored definitions but counts as a change for catalog planning.

An input change means a change in kind, config, options or manual models. Use the first matching row.

| Condition | Models | Cache | Refresh |
|---|---|---|---|
| Next kind unregistered | No write | Unchanged | No |
| Inputs and transport unchanged, newly re-enabled, catalog due, no network required | Manual projection | `set-fresh` | No |
| Same, network required | No write | Unchanged | Yes |
| Inputs and transport unchanged, other cases | No write | Unchanged | No |
| Only transport changed | No write | If `lastError` exists, `mark-stale`, otherwise `preserve` | If `lastError` exists or catalog never fetched |
| No network required | Manual projection | `set-fresh` | No |
| `hybrid`, same kind and `sameRemoteConnection(previous, next)` | See below | See below | See below |
| `hybrid`, other cases | Manual projection | `clear-cache` | Yes |
| `remote`, only options changed among inputs (transport may also change) | No write | `mark-stale` | Yes |
| `remote`, other cases | Empty list | `clear-cache` | Yes |

For `hybrid` with unchanged kind and a truthy `sameRemoteConnection(previous, next)` result, retain fetched models first, then decide whether to refresh.

1. Read the manual `upstreamModelId` values before running the defaults and projection hooks. Append stored `auto` models to the manual projection, excluding IDs from that initial set.
2. If options or kind defaults (`optionDefaultsForRecord` evaluated separately for previous and next) change, replace retained models’ `options` with `resolveEffectiveOptions(nextDefaults, [next.optionOverrides])`.
3. If a manual model was removed or transport changed with a `lastError`, apply `mark-stale` and refresh. Otherwise apply `preserve` and refresh only if the catalog has never been fetched.

Treat registrations lacking `sameRemoteConnection` as a connection change.

### insertUpstream, saveUpstream, appendUpstream, saveUpstreams

| Function | Behavior |
|---|---|
| `insertUpstream(mode, next, manualModels, refreshContext, withUpstreamKind?)` | Follow the plan above using `upstreams.insert` (`explicit`) or `insertAtEnd` (`end`). A null result throws `HTTPException(409, "Upstream <id> changed concurrently")`. Refresh if needed and return the saved record |
| `saveUpstream({previous, next, manualModels, refreshContext}, withUpstreamKind?)` | A null `previous` is equivalent to `insertUpstream("explicit", …)`. Otherwise call `upstreams.replace`, setting `replaceState` according to whether the two states produce different `serializeStoredState` text. Write supplied arrays. For omitted or `undefined` `manualModels`, write an empty list only when the previous kind supports manual models and the next one does not. Handle conflicts and refresh as above |
| `appendUpstream(next, {manualModels?, refreshContext, withUpstreamKind?})` | `insertUpstream("end", …)` |
| `saveUpstreams(changes, withUpstreamKind?)` | Await each `saveUpstream` in order. Return undefined if all succeed. Rethrow the first failure unchanged, preserving completed writes and skipping subsequent changes |

`refreshContext` has shape `{runtimeLocation, scheduler}`. Returned records reflect save time. Responses do not wait for background refreshes and therefore contain pre-refresh catalog information.

## 4. upstreams/routes.ts

`createUpstreamRouteHandlers(registry, pluginManager)` returns the handlers below. All use of a kind’s registration occurs within its plugin lease.

### Internal functions

| Symbol | Behavior |
|---|---|
| `loadKnownProxyIds()` | Set of all proxy IDs |
| `pruneDeletedProxyEntries(entries, known)` | Keep only direct IDs and existing proxies. Use `entries.filter`, skipping array holes. A missing or null list, a non-callable `filter` or a nullish entry raises a TypeError. The database stays unchanged |
| `normalizeModelPrefixField(input)` | Call `normalizeModelPrefix` and convert exceptions to error text |
| `validateProxyFallbackList(entries, known)` | Report the first entry that is neither a direct ID nor an existing proxy as `unknown proxy id in fallback list: <id>` |
| `sameIds(left, right)` | Equal lengths and pairwise equal items |
| `normalizeConfig(registration, record)`, `validateManualModels(validator, raw)` | Call the registration and convert exceptions to error text via `upstreamErrorMessage` |
| `mergeConfigPatch(registration, existing, patch)` | A non-object patch yields `config must be an object`. Use `registration.mergeConfigPatch` when available, converting exceptions to error text. Otherwise shallow-merge the patch over stored config (empty if not an object), deep-copying values |

`inspectModelUse(c, subject, items)` evaluates the current user’s `Model.Use` for each upstream and returns null for admins or `Map<id, {allowed, allowedModelCount}>` otherwise.

1. For non-admins with no items return an empty Map immediately. For other non-admins use `loadSubjectAccessResolver` with an empty `targetGroups` set and `subjectUserId` set to the current user ID. Each `grants[i]` indicates whether the `upstream` target satisfies `Model.Use`.
2. Check individual models for enabled upstreams with a model rule setting `Model.Use` when either `grants[i]` is true or at least one model rule allows access and the upstream is in the current API key’s `upstreamIds` (always included for unrestricted or absent API keys).
3. Evaluate each addressable ID of these upstreams (`listAddressableIdsForUpstreams`) against an exact model target. Count a model once if any form is allowed.
4. For individually checked upstreams, set `allowed` to `grants[i]` or a positive count, and `allowedModelCount` to the count. Otherwise set `allowed` to `grants[i]` and `allowedModelCount` to null.

API key restrictions only affect upstreams without an overall grant in step 2. They never hide upstreams with an overall grant.

### Response composition

Await `projectResponse(record, {includeQuota})` (default `{}`) before building the base. Reuse the same record so the serializer sees any mutations. Compose the Dashboard response in this order. Later keys replace earlier values in place.

1. Spread the serializer result, then read `proxy_fallback_list` directly from the original result, even if non-enumerable. This reads an enumerable getter twice. Replace the list with the result of `pruneDeletedProxyEntries`. Filter by `entry.id` (including inherited IDs) and keep each matching object intact. Ignore other properties of discarded entries.
2. Set `modelsCache` to `modelsCacheStatus(registry, record, modelCount)` using `modelCount` from `countActiveByUpstream` or null if absent.
3. Spread the projection’s own enumerable properties, including array indices and class instance fields.
4. Route-specific keys.

Detail and update use full serialization for `edit: full` and redacted serialization otherwise. Set `includeQuota` to `view` or full access. Listing and creation always use redacted serialization with `includeQuota: true`. A proxy filtering error stops before cache hooks and returns 500. POST and PATCH writes remain committed.

Detail and update read manual models when `validateManualModels !== undefined`. Listing batch-reads all visible items and uses the same test to pass stored models or `[]` to the serializer. Reading never invokes the validator.

For the following hooks, only `undefined` selects the default. Explicit `null` fails when called.

| Hook | HTTP status and message |
|---|---|
| `mergeConfigPatch` | 400 `registration.mergeConfigPatch is not a function` |
| `validateCreateState` | 400 `Invalid state for <kind>: registration.validateCreateState is not a function` |
| `validateManualModels` on POST or PATCH | 400 `validator is not a function` |
| `stateSurvivesConfigChange` | 500 `stateSurvives is not a function` |
| `projectResponse` | 500 `registration.projectResponse is not a function` |

### GET /api/upstreams: listUpstreams

Read all upstreams, known proxy IDs and model counts in parallel, then resolve permissions. Keep rows where `view` is true or `edit` differs from `off`. If any are visible, batch-read their manual models and acquire leases by kind in first-seen order.

Within each kind, start projections concurrently in record order. For immediately fulfilled promises, call all projections before running serializers in record order. Without a projection hook, call serializers directly in record order. Add `editLevel`, `view` and `reorderGroup` to each redacted result and restore the original row order.

`reorderGroup` identifies contiguous runs that can be reordered together. In overall upstream order (including invisible upstreams), consecutive full-access upstreams share the first ID in their run. An upstream without full access receives null and breaks the run.

### POST /api/upstreams/reorder: reorderUpstreams

1. If `expectedIds[0]` is missing or lacks full access, return 409 `Upstreams changed since last load. Refresh and try reordering again.`.
2. Expand in both directions to the contiguous full-access run. If its ID sequence differs at all from `expectedIds`, return 409 `Upstreams changed or cross a Full-access boundary. Refresh before reordering.`.
3. In `ids` order, assign the run’s original `sortOrder` values sequentially. Leave other runs untouched, preserving gaps in sort values.
4. If `upstreams.reorder(allIds, assignments)` returns null, return 409 with the step 1 message. Success returns `{"ok":true}`.

### GET /api/upstream-options: listUpstreamOptions

Read `upstreams.listMeta()` first, then check permissions by view. The `view` default is `key`. In this mode, an unexpected null Model.Use projection for a non-admin throws `Non-admin Model.Use resolution returned an admin projection`.

| View | Admins | Others |
|---|---|---|
| `all` | All | 403 `Admin privileges required` |
| `view` | All | Those with `Upstream.View` |
| `key` | All | Those for which `inspectModelUse` returns `allowed` |

Return `[{id, name, kind, enabled, hue, modelCount}]`, stably sorted by `sortOrder`, including disabled upstreams. Set `modelCount` to null when the catalog has never been fetched and there are no models. Otherwise use `allowedModelCount`, falling back to the total number of enabled models when null.

### GET /api/upstreams/blueprint: getUpstreamBlueprint

Admin only. Use the first `kind` query value. Missing, empty or unregistered values yield 400 `kind must be one of: <all kinds joined by ", ">`. Success returns `serializeUpstreamBlueprint` plus `modelsCache: {fetchedAt: null, lastError: null, modelCount: null}`, omitting `hue`.

### GET /api/upstreams/:id: getUpstream

If `view` is false and `edit` is `off`, or the record is missing, return 404 `Upstream not found`.

Return the permission-based representation followed by `cachedModels`, `editLevel` and `view`. Set `cachedModels` to the result of `loadCachedModelsForDashboard` or null when `inspectModelUse` denies use of this upstream. Users with edit access but no use permission therefore cannot see the model list.

### POST /api/upstreams: createUpstream

See the [route specification](gateway-control-plane.md#validation-for-post-apiupstreams) for body validation. Check in order. The first failure yields 400 unless marked 409.

1. If the kind is no longer registered, return 409 `Plugin for upstream kind "<kind>" is unavailable`.
2. Reject unknown proxies in the normalized fallback list.
3. Reject failed `model_prefix` normalization.
4. If available, use `validateManualModels` to validate `manual_models` (possibly undefined, at the registration’s discretion).
5. If available, use `validateCreateState` to validate `state`. Failure yields `Invalid state for <kind>: <message>`. Otherwise set state to null and ignore `state` in the body.
6. `normalizeConfig`.

For new records set `id` to `shortId("up")`. By default, `enabled` is true, the refresh interval is zero, `option_overrides` is `{}` and `disabled_public_model_ids` is `[]`. Use the current time for both timestamps. Save at the end via `appendUpstream`.

Return 201 with the redacted representation and no extra keys. ID conflicts yield 409 `Upstream <id> changed concurrently`.

### PATCH /api/upstreams/:id: updateUpstream

Check in order.

| Order | Condition | Result |
|---|---|---|
| 1 | `edit` is `off` or record missing | 404 `Upstream not found` |
| 2 | Kind unregistered and body includes `config` or `manual_models` | 409 `Plugin for upstream kind "<kind>" is unavailable; config cannot be edited while the plugin is disabled or missing.` |
| 3 | `edit` is `models` and body includes keys other than `disabled_public_model_ids` and `manual_models` | 403 `Models-only edit access cannot change: <keys in schema order joined by ", ">` |
| 4 | `edit` is `models` and `manual_models` supplied for an unsupported kind | 403 `Models-only edit access cannot change <kind> manual models` |
| 5 | `kind` differs from stored kind | 400 `kind cannot be changed` |
| 6 | `manual_models` supplied for an unsupported kind | 400 `<kind> upstream does not support manual_models` |
| 7 | `config` merge fails | 400 |
| 8 | Unknown proxy in fallback list | 400. Check only the submitted list. Stored dangling references do not affect other changes |
| 9 | Invalid `model_prefix` | 400 |
| 10 | `manual_models` validation fails | 400 |
| 11 | `normalizeConfig` fails | 400. Always runs for registered kinds, even if the body omits `config` |

Then apply these rules.

- Retain omitted fields and set `updatedAt` to the current time. Even an empty body triggers a save and a new version.
- If present, call `stateSurvivesConfigChange(oldConfig, newConfig)`. Clear state on a falsy result. A truthy value such as `1` preserves state.
- Save via `saveUpstream`. Concurrent changes yield 409.

After saving, resolve permissions again and read model counts in parallel. A failure here yields 500 with the save already in effect. Choose the representation using **post-save** permissions, then add `editLevel` (at request start) and `view` (after saving). Use the validated manual models for both save and response. Keep the stored list if `manual_models` was omitted or the validator returned `undefined`, even for a submitted `[]`.

### DELETE /api/upstreams/:id: deleteUpstream

Admin only. A missing record yields 404 `Upstream not found`. Success returns `{"ok":true}`. Database cascades delete model, manual model and backoff rows. References in historical usage, rules and API keys remain.

## 5. upstreams/models.ts

`MODEL_LISTING_FAILURE_CODE` equals `upstream_model_listing_failed`. The `malformedConfigResponse(error)` predicate requires an Error with a message matching `/Malformed .* upstream config/`.

`POST /api/upstreams/:id/list-models` is created by `createFetchSavedModels(registry, pluginManager)`. Skip body reading, refresh immediately and wait for the result regardless of expiration or backoff. This also works for disabled upstreams.

1. If `edit` is `off` or the record is missing, return 404 `Upstream not found`.
2. An unregistered kind yields 409 `Plugin for upstream kind "<kind>" is unavailable`.
3. `refreshModelsExplicit({upstreamId, version}, runtimeLocation)`.

| Result | Response |
|---|---|
| Result differs from `discovered`, `publication` is `lost-race` or the reread version differs from the result | 409 `Upstream changed during models refresh` |
| Success | 200 `{kind, data, modelsCache}`. The `data` array contains `auto` entries transformed by `reshapeModelForDashboard` in upstream response order |
| Throws `UpstreamModelsUnavailableError` | 502 as below |
| Proxy configuration error (`isModelsRefreshConfigurationError`) or `malformedConfigResponse` is true | 400 `{error: message, modelsCache}` |
| Other errors | 500 |

For the two known exceptions above, reread the record first. Return 409 instead if deleted or the version changed. The 502 body follows.

```json
{"error":{"message":"…","type":"api_error","code":"upstream_model_listing_failed","upstreamResponse":{…}},"modelsCache":{…}}
```

Set `message` to `modelsRefreshErrorMessage(error)` and `upstreamResponse` to the error’s nullable `displayResponse` with credentials already masked by the catalog. The `modelsCache` reflects the state after recording the failure.

## 6. models/routes.ts

The `GET /api/models` handler `controlPlaneModels` returns the model catalog available to the current user.

1. Admins have unrestricted upstream scope, even with API key restrictions. For others use the API key’s `upstreamIds`.
2. Call `loadAddressableSurfaces(subject, scope, aliases)`. Skip reading aliases when `aliases=false`.
3. Obtain listed real models via `listedRealModels`. When including aliases, call `mergeAliasesIntoModels` with `narrowTargets` true for non-admins.
4. When `include_unlisted=true`, append addressable unlisted entries whose IDs are absent from the list above.

`toControlPlaneModel(model, upstreams)` extends `toPublicModel(model)` with `upstreams: [{kind, id, name, hue}]`. Alias rows have `upstreams` set to `[]`. The `toUnlistedControlPlaneModel(entry)` helper does the same, setting `id` to the entry ID and `display_name` to the model name or that ID, then appending `unlisted: true`.

Return `{object: "list", has_more: false, first_id, last_id, data}` with both IDs null for an empty list.

Any processing error yields 502 `{"error":{"message": message,"type":"api_error"}}` without logging. The impossible internal state reports `Missing upstream index for listed model <id>`.
