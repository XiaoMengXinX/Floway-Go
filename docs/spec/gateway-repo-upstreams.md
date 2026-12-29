# gateway/repo: Upstream

See [gateway-repo.md](gateway-repo.md) for shared conventions. Upstreams consistently sort by ascending `sort_order, created_at, id`, called “standard order” below.

## gateway/repo/src/upstreams/json.ts

- `canonicalizeStoredJson(value)` recursively canonicalizes values. Sort object keys by UTF-16 code unit, drop keys with undefined values, then enumerate in JavaScript key order, so array indices always come first in ascending numeric order. Preserve array order and recurse into elements. Convert a Set to an array, canonicalize its elements and use default sorting, comparing string representations by code unit (`[1, 10, 9]`). Return primitives unchanged. Raw numbers from `JSON.rawJSON` are treated as ordinary objects and become `{"rawJSON":"<text>"}`. This cannot occur with values from the database or ordinary `JSON.parse`.
- `serializeStoredState(value)` returns null (SQL NULL) for null and undefined. For other values call `JSON.stringify` after canonicalization.
- `serializeStoredConfig(value)` treats undefined as null and returns the text `null` for null. Otherwise follow the same procedure as above.

## gateway/repo/src/upstreams/codecs.ts

All decoders use `parseStoredJson` without shape checks.

| Symbol | Error message |
|---|---|
| `decodeUpstreamConfig` | `Malformed upstream config JSON for <id>` |
| `decodeUpstreamState` | `Malformed upstream state JSON for <id>` |
| `decodeUpstreamModel` | `Malformed upstream model JSON for <id>` |
| `decodeUpstreamManualModel` | `Malformed upstream manual model JSON for <id>` |
| `decodeUpstreamOptionOverrides` | `Malformed upstream option_overrides JSON for <id>` |
| `decodeDisabledPublicModelIds` | `Malformed upstream disabled_public_model_ids JSON for <id>` |
| `decodeProxyFallbackList` | `Malformed upstream proxy_fallback_list_json for <id>` |

`encodeUpstreamModel` and `encodeUpstreamManualModel` canonicalize before calling `JSON.stringify`.

## gateway/repo/src/upstreams/parse.ts

- `parseUpstreamKind(id, value)` treats null as an empty string and calls `assertUpstreamKind`. On failure throw `Invalid upstream kind for <id>` with the original cause.
- `parseUpstreamHue(id, value)` calls `normalizeUpstreamHue`. On failure throw `Invalid upstream hue for <id>` with the original cause.

## gateway/repo/src/upstreams/models-sql.ts

### Constants and columns

| Symbol | Value |
|---|---|
| `UPSTREAM_STATE_WRITE_ATTEMPTS` | 4 |
| `JSON_INSERT_CHUNK_SIZE` | 100 |
| `UPSTREAM_META_COLUMNS` | `id, kind, name, enabled, sort_order, hue` |
| `UPSTREAM_COLUMNS` | `id, kind, name, enabled, usage_refresh_interval_minutes, sort_order, created_at, updated_at, version, config_json, state_json, option_overrides, disabled_public_model_ids, proxy_fallback_list_json, model_prefix, model_prefix_addressable, model_prefix_listed, models_cache_revision, models_cache_fetched_at, models_cache_error_message, models_cache_error_at, models_cache_failure_count, hue` |
| `UPSTREAM_COLUMNS_ALIASED` | As above with `u.` prefixed to each column |

### Row conversion

- `sqliteBoolean` returns 1 or 0.
- `requireChanges(result, label)` throws `SQLite driver omitted meta.changes for <label>` if the row count is missing. The label is `upstreams.<method>(<id>)`.
- `encodeModelPrefixColumns(prefix)` first calls `normalizeModelPrefix`. Null maps to three NULL columns. Otherwise `addressable` stores `unprefixed`, `prefixed` or `both` and `listed` also allows `none`.
- `formsFromStoredMode(mode, field, id)` maps `none` to `[]` and `both` to `['unprefixed', 'prefixed']`. Other valid modes produce singleton arrays. Unknown values throw `Invalid upstream <field> for <id>: <mode>`.
- `parseModelPrefixColumns(id, prefix, addressable, listed)` returns null if all columns are NULL and throws `Incomplete upstream model_prefix columns for <id>` if only some are NULL. Otherwise convert and normalize, throwing `Invalid upstream model_prefix columns for <id>` with the original cause on any failure.
- `parseModelsCacheState(row)` includes `lastError` when message is non-NULL. In that case a NULL `error_at` or `failure_count < 1` throws `Invalid upstream models cache error state for <id>`.
- `toUpstreamMeta(row)` maps `enabled≠0` to true and parses kind and hue.
- `toUpstreamRecord(row)` returns a complete record. Check config, state, version, kind, option overrides, disabled ids, proxy fallback list, prefix, hue and cache in that order. Throw `Invalid upstream version for <id>` unless version is a safe integer ≥1. Normalize the three list columns after decoding and propagate normalization errors unchanged.

### Write helpers

Every child statement requires an upstream row matching both `id` and the new `version` for this write. If the parent row CAS fails, child statements match zero rows, leaving the winner's data intact.

- `nextRowVersion(previous?)` draws eight random bytes and computes `version = (u32le(byte 0..3) & 0xFFFF) * 2^32 + u32le(byte 4..7)`, a nonnegative 48-bit number. Redraw if it equals 0 or `previous`. Versions are used only for equality comparisons and do not increase monotonically.
- `chunk(items, size)` splits items in order and returns `[]` for empty input.
- `dedupeModelsForStorage(entries)` drops entries with an empty `model.id` and keeps the first occurrence of each `(id, kind)` pair.
- `buildModelsReplacementStatements(db, id, version, models)` deduplicates first. For an empty list, delete all model rows for the upstream. Otherwise delete rows whose `(model_id, kind)` is outside the new set, then upsert in groups of 100. Set `disabled` according to whether the upstream row's current `disabled_public_model_ids` contains the model id. Update existing rows only when `upstream_model_id`, `source`, `disabled` or `model_json` changes.
- `buildManualModelsReplacementStatements(db, id, version, manualModels)` deletes all old rows and inserts in groups of 100. `position` is the index in the full list and `public_model_id` is `publicModelId(model)`. Preserve duplicates.
- `buildSyncDisabledStatement(db, id, version, idsJson)` recomputes `disabled` from the new list and updates only changed rows.
- `cacheSetClause(action)`

| action | revision | fetched_at | Three error columns |
|---|---|---|---|
| `preserve` | Unchanged | Unchanged | Unchanged |
| `mark-stale` | NULL | Unchanged | Clear |
| `clear-cache` | NULL | NULL | Clear |
| `set-fresh` | Write | Write | Clear |

Clearing sets message and at to NULL and `failure_count` to 0.

- `appendChildWriteStatements(db, id, version, manualModels, modelsWrite, syncDisabledJson?)` appends manual model replacement when `manualModels` is defined. If `modelsWrite.models` is defined, append model replacement. Otherwise append disabled flag synchronization when `syncDisabledJson` is present.

### SqlUpstreamRepo

| Method | Contract |
|---|---|
| `list()` | Full records in standard order |
| `listIds()` | Ids in standard order without parsing other columns |
| `listMeta()` | Metadata in standard order |
| `getMetaByIds(ids)` | Deduplicate and ignore missing ids. Empty input returns `[]`. Standard order takes precedence over input order |
| `getById(id)` | Record or null |
| `listEnabledModelsCacheRows()` | Enabled upstreams in standard order as `{id, version, kind, config, modelsCache}` |
| `insert(input)`, `insertAtEnd(input)` | See `insertInternal` |
| `delete(id)` | Return whether a row matched. Deletion cascades to model, manual model and backoff rows |
| `deleteAll()` | Delete all rows |

`insertInternal(mode, {upstream, manualModels?, modelsWrite?})`

1. Generate a version, normalize and serialize fields. Invalid prefixes, options or disabled ids propagate their original errors before writing.
2. In an atomic batch, insert the upstream, leaving an existing id unchanged, then run the child statements. `explicit` uses `upstream.sortOrder`. `end` ignores the input value and computes `max(sort_order) + 1` inside INSERT, using 0 for an empty table.
3. Only `set-fresh` writes revision and fetched_at. Other actions set both to NULL. Error columns start at their initial values.
4. If the id already exists, return null and leave the original data and children intact. Otherwise reread and return the record.

`replace({previous, upstream, replaceState?, manualModels?, modelsWrite?})`

1. Match `upstream.id` and `previous.version`, update all configuration columns except `id` and `created_at` and write a new version. Set `updated_at` from `upstream.updatedAt`.
2. Write the state column only when `replaceState` is true. If omitted, compare the serialized text of `previous.state` and `upstream.state` and write only if different. This prevents configuration-only edits from overwriting tokens rotated in the meantime.
3. Update cache columns according to `modelsWrite.cacheAction`, defaulting to `preserve`.
4. If the normalized disabled list differs from the previous one and `models` is omitted, synchronize `disabled` on existing model rows.
5. Execute everything in one atomic batch. On a miss return null with no changes. Otherwise reread and return the record.

`reorder(expectedIds, assignments)`

- If assignment ids repeat or any id is absent from `expectedIds`, return null without accessing the database.
- In one statement, update the listed rows only if all upstreams in standard order exactly match `expectedIds`. Write `sort_order`, set `updated_at = now` and assign the same new version to all updated rows.
- If the update count differs from the assignment count (including a sequence mismatch), return null. Otherwise return metadata in assignment order. Empty assignments return `[]`.

`publishModelsRefresh({id, version, revision, fetchedAt, models})` atomically checks the version, writes revision and fetched_at, clears errors, changes the version and replaces model rows. Return the new version on success or null on a miss. Preserve `updated_at`.

`recordModelsRefreshFailure({id, version, error})` writes message and at conditionally on version and increments `failure_count` by 1 without changing the version. Return whether a row matched.

`saveState(id, mutate)` makes up to four attempts, each in the following order.

1. Read `state_json` and version. A missing row throws `UpstreamGoneError(id)`.
2. Decode (NULL becomes null), call `mutate(current, version)` and serialize the result. Propagate mutator errors unchanged.
3. If the text exactly matches the text read, return without writing. Noncanonical stored text causes a write even when the logical value is unchanged.
4. Update `state_json` conditionally on the original text (NULL-safe comparison) and version, preserving version and `updated_at`. Return on a match, otherwise retry immediately.

Four consecutive misses throw `Upstream <id> state write lost 4 consecutive races`. The mutator may run multiple times.

### SqlUpstreamModelsRepo

`extractPrefixPairs(modelIds)` considers every `/` in every id. Take the leading portion including that `/` as prefix and the remainder as rest, yielding `{inputId, prefix, rest}`. The prefix may contain at most 64 UTF-16 code units (`MODEL_PREFIX_MAX_LENGTH`) and rest must be nonempty.

`resolve({modelIds, upstreamIds})` returns all matches capable of handling the ids.

- Remove empty strings and duplicates. If no ids remain or `upstreamIds` is an empty array, return `[]`. A null `upstreamIds` imposes no restriction.
- Consider only enabled upstreams and models that are not disabled. An `unprefixed` match requires `model_id` equal to the input and either no upstream prefix or addressable set to `unprefixed` or `both`. A `prefixed` match requires the upstream prefix to equal a pair's prefix, addressable set to `prefixed` or `both` and `model_id` equal to rest. Both forms can match the same id on one upstream.
- SQL sorts by standard order, model kind and form (unprefixed first). If `upstreamIds` is non-null, apply a further stable sort by upstream position in the list (last position for duplicate ids), then form.
- Multiple matches on one upstream share a single record object. `matchedInputId` is the original input.

`listCatalog(filter)` returns `{upstreams, modelsByUpstream}`.

- An empty `include` array returns both collections empty without querying. When both `include` and `exclude` are present, intersect their constraints. An empty `exclude` has no effect. Include only enabled upstreams.
- `upstreams` follows standard order. If `preserveIncludeOrder` is true and `include` is present, sort by position in `include`.
- `modelsByUpstream` includes only upstreams with at least one model that is not disabled. The model SQL has no ORDER BY. The reference obtains `model_id` order via `idx_upstream_models_upstream_active`. For duplicate model ids within an upstream, stably sort that upstream's list by kind in code unit order. The two reads do not share a snapshot.

| Method | Contract |
|---|---|
| `listAddressableIdsForUpstreams(ids)` | Empty input returns `[]`. Consider models that are not disabled on enabled upstreams, counting each id once across kinds. Emit `{upstreamId, modelId, addressableId}` for each addressable form. Without a prefix use the original id. `unprefixed` and `prefixed` produce one entry each. `both` produces the original id followed by the prefixed id |
| `countActiveByUpstream(ids?)` | Undefined selects all. An empty array returns an empty Map. Count distinct model ids that are not disabled, including on disabled upstreams. Return null for a zero count if the catalog was never fetched (`fetched_at` is NULL). Omit missing ids |
| `listByUpstream(id, {source?})` | Include disabled rows, sort by ascending `kind, model_id` and return `{source, model}` |
| `getByKey(id, modelId, kind)` | Include disabled rows. Return the model or null |
| `listManualModels(id)` | Ascending position order |
| `listManualModelsByUpstreams(ids)` | A `Map` containing every distinct input id in input order with empty arrays for missing ids. Empty input skips the query |

## gateway/repo/src/upstreams/metrics-sql.ts

Table `upstream_metrics` has primary key `(upstream_id, metric_name, metric_labels, bucket)` and at most one row per series per minute.

| Symbol | Behavior |
|---|---|
| `UPSTREAM_METRICS_INTERVAL_MS` | 60000 |
| `columns` | SELECT columns and aliases are `upstreamId`, `name`, `labelsJson`, `timestamp` and `value` |
| `encodeIdentity(record)` | After `normalizeUpstreamMetricIdentity`, encode labels with `JSON.stringify` using the already sorted keys. Invalid names or labels throw `TypeError` |
| `decodeRecords(rows)` | Parse and renormalize labels. Key order is `upstreamId, name, timestamp, value, labels` |

`SqlUpstreamMetricsRepo`

| Method | Contract |
|---|---|
| `record(record)` | Set `bucket = floor(timestamp / 60000)`. For an existing row in the same bucket, overwrite timestamp and value only when the new timestamp is at least the old one |
| `set(record)` | Same as above with unconditional overwrite |
| `listAll()` | Ascending `timestamp, upstreamId, name, labelsJson` order |
| `query(upstreamId, start, end, step)` | Select `start <= timestamp < end`, group by `trunc((timestamp - start) / step)` and return the row with the greatest timestamp per series per group. Order as in `listAll` |
| `deleteAll()` | Delete all rows |
