# gateway/control-plane: Usage, performance and request logs

See [gateway-control-plane.md](gateway-control-plane.md) for common rules and [gateway-control-plane-schemas.md](gateway-control-plane-schemas.md) for schemas.

Dependencies

| Module | Symbol |
|---|---|
| `gateway/repo` | `usage`, `webSearchUsage`, `performance`, `upstreamMetrics`, `apiKeys`, `users`, `upstreams`, `overviewBucketId`, `overviewBucketKey`. See [gateway-repo-monitoring.md](gateway-repo-monitoring.md) |
| `gateway/contracts` | `parseMetricsHour`, `metricsHourKey`, `metricsBucketHours`, `createMetricsBucket`, `percentileFromBuckets`, `compareApiKeysByName`, `sortApiKeyIdsByName`, `usageUpstreamFromDimensionValue`, `tokenUsageUnattributedUserId`, `WEB_SEARCH_BACKEND_NAMES` and response types. See [gateway-contracts.md](gateway-contracts.md) |
| `gateway/dump` | `DumpStore`, `DumpBroker`. See [gateway-dump.md](gateway-dump.md) |
| `libs/pricing` | `addDecimalStrings`, `multiplyDecimalStrings` |
| `controlplane/access` | `checkMany` |

Scenarios use `fixture: "monitoring"`. `shiftMonitoringHour`, `planMonitoringSlices`, `readMonitoringOverviewWindow`, `aggregate` and `coordinates` use the standard format.

Contents: [1. Visibility](#1-visibility), [2. monitoring-overview.ts](#2-sharedmonitoring-overviewts), [3. token-usage/routes.ts](#3-token-usageroutests), [4. token-usage/overview.ts](#4-token-usageoverviewts), [5. search-usage](#5-search-usage), [6. performance/routes.ts](#6-performanceroutests), [7. upstream-metrics/routes.ts](#7-upstream-metricsroutests), [8. dump.ts](#8-dumpts)

## 1. Visibility

- **Owned keys** include all the current user's keys, even deleted ones. Administrators also get only their own keys.
- **Visible users** satisfy `User.ViewStats` and always include the current user. Deleted users are eligible.
- **Visible upstreams** are existing upstreams satisfying `Upstream.View`.
- A usage record is visible to administrators, to anyone who can see the key owner or to anyone who can see the upstream. Keys with unknown owners belong to user 0 and are visible only to administrators or through upstream visibility.

In `shared/key-to-user.ts`, `buildKeyToUserMap(keys)` creates a new Map from key ID to user ID. Duplicate IDs retain their first insertion position and last value.

In `shared/usage-view.ts`, `resolveUsageView(c, view, rawKeyId)` handles `self-by-key` by returning `{view, scopeUserId: current user}`. For `all-by-user`, a nonempty `key_id` yields `{error: "bad_request", message: "key_id is not allowed in all-by-user mode"}`. Otherwise return `{view}`. Routes return 403 for `error` equal to `forbidden` and 400 otherwise. Currently only 400 occurs.

## 2. shared/monitoring-overview.ts

`MonitoringOverviewWindow` has shape `{start, end, bucket, timeZone?, timezoneOffsetMinutes}`. `start` and `end` are UTC hours in `YYYY-MM-DDTHH` format. The interval includes the start and excludes the end.

### readMonitoringOverviewWindow(query)

Check in order and return `{type: "error", error}` or `{type: "ok", value}`.

| Condition | error |
|---|---|
| Missing or empty `start` or `end` | `start and end query parameters are required (e.g. 2026-03-09T00)` |
| Invalid UTC hour | `start and end must be valid UTC hours (e.g. 2026-03-09T00)` |
| `start >= end` | `end must be later than start` |
| `Number(timezone_offset_minutes ?? "0")` is nonfinite or outside -1440 to 1440 | `timezone_offset_minutes must be between -1440 and 1440` |
| Unrecognized `timezone` supplied, including an empty string | `timezone must be an IANA time zone` |

The offset may be fractional. An empty string means 0. `timeZone` contains the canonical name (`us/pacific` becomes `America/Los_Angeles`). When absent, the key has value undefined. `bucket` defaults to `hour`.

### shiftMonitoringHour(hour, count)

Shift by `count` hours. Invalid input propagates `parseMetricsHour`'s `RangeError`.

### planMonitoringSlices(start, end, nowHour, previous, bucket)

Plan incremental reads. Data for the two most recent hours can still change, so the cursor advances at most to the hour before the current hour.

```
resumeFrom  = nowHour - 1
windowEnd   = max(start, min(end, nowHour + 1))
cursor      = min(windowEnd, resumeFrom)
resume      = previous exists and previous <= cursor
scanStart   = previous if resume and previous > start, otherwise start
reset       = !resume
```

All comparisons use strings. For `hourlyBuckets`, take `[resumeFrom, nowHour]` and, on `resume`, append `scanStart`. Keep only hours within `[scanStart, windowEnd)`, map to `overviewBucketId(bucket, hour)` and deduplicate in order.

When `start` is later than the next hour, `windowEnd` equals `start`, yielding an empty window with `cursor` earlier than `start`. A `previous` earlier than `start` still counts as a resume, with reads starting at `start`.

### Identity and metadata

`loadMonitoringOverviewIdentity(c)` reads owned keys, all users (including deleted users) and all upstreams in parallel. A single `checkMany` call completes the identity with fields `actor`, `ownedKeys`, `ownedKeyIds`, `ownedKeyNames`, `upstreams`, `users`, `visibleUserIds`, `visibleUpstreams`.

| Function | Result |
|---|---|
| `monitoringOverviewVisibility(identity, ownedKeysOnly)` | Return `{scope, metadataVisibility}`. `scope` is `{actorId, ownedKeyIds, visibility}`. Choose `visibility` in precedence order: `"owned-keys"` for `ownedKeysOnly`, `"all"` for administrators, otherwise `{userIds, upstreamIds}`. `metadataVisibility` is `{complete: isAdmin, userIds, upstreamIds}`. Sort user IDs numerically and strings by UTF-16 code unit because the dashboard compares serialized scopes |
| `monitoringUpstreamMetadata(identity, revealedIds)` | Existing upstreams visible or present in results, `[{id, name, hue}]`, sorted by ID using `localeCompare` |
| `monitoringIdentityMetadata(identity, revealedUserIds)` | Return `{users, keys}`. `users` contains visible or revealed users `[{id, username}]` sorted by ID. `keys` contains all owned keys `[{id, name, createdAt}]` sorted by name |
| `monitoringIdentityError(identity, keyIds)` | Any unowned key yields `{status: 404, error: "Unknown filter_key_id"}`, otherwise null. Also applies to administrators |
| `monitoringRecordVisible(identity, keyId, upstream, keyToUser)` | Visibility conditions from section 1. The upstream may be null |
| `compareOwnedKeyGroup(identity, leftId, rightId)` | Apply `compareApiKeysByName` using name (falling back to ID) and ID |

## 3. token-usage/routes.ts

### token-usage/aggregate.ts

`recordCostUsd(record)` computes the exact sum over metrics with `unitPrice` of `quantity * unitPrice`. Return null if no prices exist.

`accumulate(bucket, record)` sums `requests` and adds non-null record costs, treating the initial bucket cost as zero. Sum metrics by name and append new metrics at the end. With partial pricing, cost reflects only priced metrics.

`aggregateUsage(records, coordinateFor, compare)` joins the three coordinates below in order with one NUL character between them to form a Map key. Format userId as decimal text and leave embedded NULs unescaped. On collision, retain the first record's coordinates and accumulate subsequent records. Allocate a new result and metrics array per group, leaving input unchanged. Finish with a stable sort. Item key order is the coordinate field, `model`, `hour`, `requests`, `metrics: [{metric, quantity}]`, `cost`.

| Function | Coordinates | Sort order |
|---|---|---|
| `aggregateUsageForDisplay(records)` | `keyId`, model, hour | hour, keyId, model, all using `localeCompare` |
| `aggregateUsageByUserForDisplay(records, keyToUser)` | `userId`, model, hour | hour, numeric userId, model |

`usageUserIdForKey(keyId, keyToUser)` returns 0 for an unknown owner. Coordinates exclude upstream and pricing selector. Compute costs separately for differently priced records before summing.

### GET /api/token-usage: tokenUsage

1. Missing or empty `start` or `end` yields 400 with the text in section 2. Compare both as strings without format validation.
2. Handle errors from `resolveUsageView`.

For `view=all-by-user`, read all usage in range, keep visible records and aggregate by user. When `include_user_metadata` is exactly `1`, return `{view, records, users}` with `users` from `monitoringIdentityMetadata`. Otherwise return the `records` array directly.

For `view=self-by-key`, a nonempty unowned `key_id` yields 404 `{"error":"Unknown key_id"}` before reading usage. Otherwise read usage for owned keys (or the specified key) and append `keyName` and `keyCreatedAt` to each item. When `include_key_metadata` is exactly `1`, return `{view, records, keys}`. Otherwise return the array.

For both usage routes, `all-by-user` queries usage, all keys including deleted ones and monitoring identity in parallel. `self-by-key` first fetches all owned keys. Even a single-key selection returns metadata for all owned keys when requested. If metadata enrichment cannot find a record's key in the map, throw `usage row references unknown key <keyId> for user <userId>`. Prefix the message with `search ` for search usage.

Schema errors for `view` precede checks on `start` and `end`.

## 4. token-usage/overview.ts

`GET /api/token-usage/overview`: `tokenUsageOverview`.

`readUsageOverviewQuery(c)` combines the window from section 2 with `groupBy` (default `model`), `cursor` and four deduplicated filter sets. `readCursor(cursor)` treats invalid cursors as absent without an error.

1. Window errors yield 400.
2. `monitoringIdentityError`: 404.
3. Set `ownedKeysOnly` to `groupBy === "keyId"`. Validate `timezone` without using it.
4. Map `all` to `"all"` and `month` and `year` to `{calendar, timezoneOffsetMinutes}`. Other buckets use `{origin: start, hours}`, fixed-width intervals starting at `start` without calendar alignment.
5. Compute the range with `planMonitoringSlices` using the request hour as `nowHour`. Skip the query when `scanStart >= windowEnd`.
6. Call `usage.queryOverview` and map results to `{bucket, start, end, axes, dimensionValues}`. Set `bucket` to `overviewBucketKey`, `start` to `firstHour` and `end` to `lastHour` plus one hour. Sort `axes.keyId` by `compareOwnedKeyGroup` and `dimensionValues.keyIds` by `sortApiKeyIdsByName`. Sort the overall result by `start`.

A `bucket` value can recur because boundary hours form separate buckets that the client merges.

Response key order: `cursor`, `reset`, `start` (`scanStart`), `end` (`windowEnd`), `buckets`, `users`, `keys`, `scope`, `metadataVisibility`, `upstreams`. Include visible entries in `users` and `upstreams` plus those appearing in `dimensionValues`. First apply `usageUpstreamFromDimensionValue` to those upstream values and discard null results.

On the `userId` axis the group label for unknown owners is `0.0`. See the repository specification.

## 5. search-usage

`search-usage/aggregate.ts` groups by `JSON.stringify([backend, keyId or userId, hour])` and returns new objects. Assign unknown owners to user 0. Compare strings with `localeCompare` and userId numerically.

`aggregateWebSearchUsageByKey(records)` merges both actions into `{backend, keyId, hour, requests}` sorted by hour, keyId, backend. `aggregateWebSearchUsageByUser(records, keyToUser)` returns `{backend, userId, hour, requests}` sorted by hour, userId, backend.

In `search-usage/routes.ts`, `GET /api/search-usage` uses the `webSearchUsage` handler. It follows `tokenUsage` with these differences.

- After checking `start` and `end` but before checking the view, an invalid supplied `backend` (including an empty string or `disabled`) yields 400 `backend must be one of 'tavily', 'microsoft-web-iq', 'jina'`.
- Visibility depends only on the user.
- In `self-by-key`, add `keyName` and `keyCreatedAt` to each item only when metadata is included.

## 6. performance/routes.ts

`GET /api/performance/overview`: `performanceOverview`.

`readPerformanceQuery(c)` combines the window from section 2 with `groupBy` (default `model`) and six filter sets. Handle window errors first (400), then `monitoringIdentityError` (404), then select one of two response types by `format`.

**Global summary**. For non-administrators with `groupBy` other than `keyId` and no filters, compute the `none` summary over all data without visibility restrictions so ordinary users can see overall gateway performance. Other sections retain visibility filtering.

### Default format

Call `performance.queryOverview` with calendar-aligned buckets from `createMetricsBucket({bucket, start, timeZone, timezoneOffsetMinutes})`. Count `Nd` from `start`. For a global summary, query global data in parallel as an administrator with groupBy fixed to model and visibility lists and filters cleared. Substitute the global result's `axes.none`.

Return `{series, axes, dimensionValues, users, keys, upstreams}`. Sort `axes.keyId` by key name. When `groupBy` is `keyId`, sort `series` by bucket (`localeCompare`), then by key name. Sort `dimensionValues.keyIds` by name. Omit the cursor.

### format=buckets: performanceSlices

1. A `bucket` of `month`, `year` or `all` yields 400 `Performance queries require fixed-width buckets`.
2. A supplied invalid `cursor` (including an empty string) yields 400 `Cursor must be a valid UTC hour`.
3. Use fixed-width buckets starting at `start` and compute the range with `planMonitoringSlices`. Skip the query when `scanStart >= windowEnd`.
4. `dimension` defaults to `groupBy`. When equal, include totals and facets. Otherwise return only rows for that dimension for a supplemental read.
5. Call `performance.querySlices` with `ownedKeysOnly` set to `groupBy === "keyId"`, `includeFacets` true when dimension equals groupBy, and `includeTotals` true when includeFacets is true and the global summary is unused. Only when includeFacets is true, the global summary is active and `start < windowEnd`, run an additional parallel query with `dimension: "none"` and `bucket: "all"` covering `[start, windowEnd)` in full, even for incremental reads.

Response key order: `start`, `end`, `cursor`, `reset`, `buckets`, `edges`, `scope`, `metadataVisibility`, `users`, `keys`, `upstreams`, `globalSummary`.

- `edges` is `{ttft_ms, tpot_us}`, each field an array of `[lower, upper or null]` pairs. Histograms reference edges by index. Assign indices in encounter order, slice by slice, visiting `rows` before `total` and following histogram order within each row. Visit `rows` before sorting. Identify equal edges by `lower`.
- Each slice is `{bucket, start, end, rows, total?, dimensionValues}`. Sort `rows` by key name when `dimension` is `keyId`. Also sort `dimensionValues.keyIds` by key name.
- Each row is `{group, requests, errors, ttftSamples, tpotSamples, neutral, ttft, tpot}`. The last two fields are arrays of `[index, count]` pairs.
- `users` and `upstreams` include visible entries and those appearing in facets. When `dimension` is `userId` or `upstream`, also include row groups.
- Include `globalSummary` only when using the global summary and `dimension` equals `groupBy`. Use null for no data. `displayGlobalSummary(record)` produces count fields, `bucket: "all"` and, via `percentileFromBuckets`, `ttftMsP50, ttftMsP95, ttftMsP99, tpotUsP50, tpotUsP95, tpotUsP99`.

## 7. upstream-metrics/routes.ts

`GET /api/upstream-metrics` uses `upstreamMetrics`. First call `checkMany` to check `Upstream.View`. Only on success read `upstreams.getById`. Missing permission or upstream yields 404 `Upstream not found`. Edit alone is insufficient. Return `{records, start, end, step}` with `records` from `upstreamMetrics.query(upstream_id, start, end, step)`. Each item has keys `upstreamId`, `name`, `timestamp`, `value`, `labels`.

## 8. dump.ts

Mount `dumpRoutes` at `/api/dump`. All users, including administrators, can view only their own keys.

| Symbol | Content |
|---|---|
| `LIST_LIMIT_DEFAULT`, `LIST_LIMIT_MAX` | 100, 200 |
| `listQuery` | Optional fields: `limit` (apply `Number(value)` first, then require an integer from 1 to 200), `before` (nonempty), `q` (up to 200 characters after trimming), `failures: true \| false` |
| `ownedKey(c)` | Missing, deleted or unowned key yields `Key not found`. Disabled retention yields `Request logging is not enabled for this API key.` |

Both results yield 404 `{"error": …}`. Query validation comes first.

| route | Behavior |
|---|---|
| `GET /api/dump/keys/:keyId/records` | `{"records": DumpStore.list(id, {limit, q, failures, before})}`. Only `failures` equal to `true` takes effect |
| `GET /api/dump/keys/:keyId/records/:recordId` | Null `openWireStream` yields 404 `Record not found`. Otherwise return 200 with `content-type: application/json` and the stream as body. Failures before opening yield 500. Later failures interrupt the connection |
| `GET /api/dump/keys/:keyId/stream` | SSE, see below |

### SSE

Accept `?session=`. See [gateway-runtime.md](gateway-runtime.md#53-extracting-credentials).

1. Subscribe to the broker before reading the latest 100 records. This avoids missing new records in between but may produce duplicates. On read failure unsubscribe and return 500. Validate `limit` and `before` without using them. Apply `q` and `failures` to both the snapshot and live records.
2. Response headers: `content-type: text/event-stream`, `cache-control: no-cache`, `connection: keep-alive`, `transfer-encoding: chunked`.
3. Write events in order.

```
event: snapshot
data: {"records":[…]}

event: appended
data: {…one DumpMetadata…}

```

- Channel closure (key deletion, retention disabled or import) ends the stream normally.
- If `subscribe` throws synchronously, SSE has yet to start. Handle it as an ordinary 500. After writing the snapshot, exceptions during subscription iteration or appended event processing emit `event: error` with `data` set to `{"message": error message}` (use message for Error and String conversion otherwise), then end the stream.
- On entering the SSE callback, register a one-shot request abort listener that aborts the subscription controller. In finally on callback exit, remove the listener and abort the controller. Await writes sequentially. There are no heartbeats.

Live record filters

- For `failures=true`, keep records with a non-null `error`, `status` of at least 400 or `clientDisconnected: true`. A disconnect qualifies even without a status.
- For nonempty `q`, join `id`, `path`, `model`, upstream `name`, `status` and error text with spaces, treating null and undefined as empty. The lowercase result must contain lowercase `q`. When `kind` is `failed`, use `reason` as error text. Otherwise use `kind`. Case conversion follows Unicode rules, while snapshot SQL folds only ASCII.

Execute the scenario's `stream` array in order. `"read"` reads one event (recorded as `{read: text}`, with `<idle>` for nothing pending and `<end>` for completion). `{channel, publish}` publishes one metadata entry. `{channel, publishRaw}` publishes unencoded text. `{close}` closes the channel. `"abort"` simulates client disconnection. In vectors, `stream` records execution.
