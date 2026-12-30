# gateway/repo: Usage and performance

See [gateway-repo.md](gateway-repo.md) for shared conventions. Hours are UTC strings in `YYYY-MM-DDTHH` format, compared as text. All time ranges use `start <= hour < end`. `localeCompare` ordering uses the default ICU collation. For example, `b` and `B` precede `gpt`, and lowercase precedes uppercase for the same letter. Code unit order means JavaScript's default `sort()`.

## Usage (sql.ts)

Quantities and unit prices are decimal strings (`DecimalString` in the pricing module), with exact arithmetic throughout. `usage` stores one row per metric and `usage_requests` one per bucket. Bucket identity is `(key_id, model, COALESCE(upstream, ''), hour, pricing_selector)`, so NULL and empty upstream strings share a row, retaining whichever form was written first. `pricing_selector` stores the text from `canonicalPricingSelectorKey`.

`SqlUsageRepo`

`record(record)` accumulates usage as follows.

1. Validate metrics with `usageMetricRows`. On failure, still add `requests` to `usage_requests` separately, then throw the validation error. An invalid selector throws before any write.
2. In an atomic batch, increment the request row and issue one upsert per metric. Write quantity and unit price for new rows. For existing rows only add to quantity, preserving the first unit price even if NULL.
3. SQL adds quantities only when both are canonical 64-bit integer strings and their sum is at most 9223372036854775807. Otherwise the statement changes zero rows.
4. Call `addMetricWithCompareAndSwap` in parallel for each metric with zero changes. A change count other than 0 or 1 throws `Invalid usage metric <metric> change count: <value>`.

Step 4 runs after the batch commits, outside its transaction. If the response is lost after commit, propagate the original error without retrying to avoid double counting.

`addMetricWithCompareAndSwap(identity, row)` makes up to 100 attempts. Read the current quantity. If absent, run `INSERT OR IGNORE` and return on success. Otherwise sum with `addDecimalStrings` and update conditionally on the old quantity, returning on success. If the driver omits the row count, throw `SQL runtime did not report inserted usage row count` or `… updated usage row count`. On exhaustion throw `Failed to aggregate usage metric <metric> after 100 concurrent updates`.

| Method | Contract |
|---|---|
| `query({keyIds?, start, end})` | Undefined `keyIds` imposes no restriction. An empty array yields no results. Deduplicate values. Read both tables in parallel and assemble the results |
| `listAll()` | All records, assembled the same way |
| `set(record)` | Replace in one atomic batch. Delete all metric rows for this bucket, insert new ones and overwrite the request row with `requests`. Validate first, writing nothing on failure |
| `queryOverview(opts)` | `querySqlUsageOverview` |
| `deleteAll()` | Clear both tables atomically |

`usageBucketKey(row)` joins the five identity fields with NUL, using an empty string for a null upstream.

`assembleUsageRecords(metrics, requests)` processes metric rows by ascending rowid, then request rows. On first encountering a bucket, create a record with `requests` initialized to 0 and upstream taken from that first row. Finally apply a stable sort by hour. Within each hour, buckets with metrics come first in insertion order. Validation follows these rules.

- A noncanonical selector raises the error from `parsePricingSelectorKey`.
- An unknown metric raises the error from `parseBillingMetric` with label `usage.metric`.
- Invalid quantity or price syntax raises a decimal parsing error labeled `usage metric <metric> quantity` or `usage metric <metric> unit price`.
- A noncanonical value raises `TypeError('Stored usage metric <metric> quantity must be canonical: <JSON text>')`, with `unit price` substituted for prices.
- A repeated metric within one bucket raises `Duplicate stored usage metric: <metric>`.

## Web search usage (sql.ts)

Table `search_usage` has primary key `(backend, key_id, action, hour)`. `toWebSearchUsageRecord(row)` throws `TypeError('Invalid search usage action: <value>')` unless the action is `search` or `fetch_page`. Validate the backend with `assertWebSearchBackendName`.

In `SqlWebSearchUsageRepo`, `record(args)` increments requests and `set(record)` overwrites them. Both validate the backend first. `query({backend?, keyId?, action?, start, end})` combines nonempty conditions with AND, treats empty strings as omitted and sorts by ascending hour. `listAll()` sorts by ascending hour. `deleteAll()` deletes all rows.

## Performance (sql.ts)

Tables `performance_summary` and `performance_buckets` use dimensions `hour, key_id, model, upstream, operation, runtime_location`.

| Symbol | Behavior |
|---|---|
| `performanceDimensionsFromRow(row)` | Map the six dimensions, parsing operation with `parsePerformanceOperation` |
| `performanceRecordKey(dims)` | Join the six dimensions with NUL |
| `performanceDimensionBinds(dims)` | Six values in the order above |
| `PERFORMANCE_SUMMARY_COUNT_COLUMNS` | `requests, ttft_samples_ok, errors_with_output, errors_no_output, neutral, tpot_samples, ttft_ms_sum, tpot_us_sum` |
| `buildPerformanceSummarySql(mode)` | SQL for upserting by dimension. `add` increments each column and `set` overwrites each column |
| `PERFORMANCE_SUMMARY_ADD_SQL`, `PERFORMANCE_SUMMARY_SET_SQL` | Results for the two modes |

`SqlPerformanceRepo`

| Method | Contract |
|---|---|
| `recordSample(sample)` | Atomic batch. Increment `requests` by 1. Increment `ttft_samples_ok` on success or `errors_with_output` otherwise. Add `ttftMs` to `ttft_ms_sum` and increment one `ttft_ms` bucket. When `tpotUs` is present (including 0), increment `tpot_samples`, add to the sum and increment one `tpot_us` bucket. Negative numbers, NaN and Infinity raise bucket errors before writing |
| `recordZeroOutputError(dims)` | Increment `requests` and `errors_no_output` by 1 |
| `recordNeutral(dims)` | Increment `requests` and `neutral` by 1 |
| `queryOverview(opts)`, `querySlices(opts)` | See below |
| `listAll()` | Equivalent to `rowsFor()`. Native SQLite reads summaries and buckets in one snapshot |
| `set(record)` | In one atomic batch overwrite the summary, delete buckets for these dimensions and insert the supplied buckets. Duplicate `(metric, lower)` pairs roll back the whole batch |
| `deleteAll()` | Delete buckets first, then summaries. Native SQLite runs both in a single transaction. Plugin adapters receive two separate calls |

- `upsertSummary(dims, counts, mode)` treats missing columns as 0 in `add` mode. In `set` mode a missing column throws `upsertSummary('set'): missing count column <column>`.
- `buildBucketStmt(dims, metric, {lower, upper})` inserts a row with count 1. On conflict increment by 1 and preserve `upper`.
- `rowsFor()` sorts summaries by ascending hour and each record's buckets by ascending `metric, lower`. A bucket without a corresponding summary throws `performance_buckets row has no matching summary for key <performanceRecordKey>`.

Sum columns have INTEGER affinity and store fractional inputs as REAL.

## gateway/repo/src/monitoring/performance-histogram.ts

`TTFT_UPPER_EDGES_MS` in milliseconds are 100, 200, 300, 500, 700, 1000, 1400, 2000, 2800, 4000, 5500, 8000, 12000, 16000, 24000, 36000, 60000, 120000 and 300000.

`TPOT_UPPER_EDGES_US` in microseconds are 500, 1000, 2000, 3333, 5000, 6667, 8333, 10000, 12500, 14286, 16667, 20000, 25000, 33333, 40000, 50000, 66667, 100000, 150000, 250000, 500000, 1000000, 2500000 and 10000000.

`bucketForValue(edges, value)` throws `bucketForValue: expected finite non-negative number, got <value>` unless the input is finite and nonnegative. Take `ceil(value)` and return the first interval satisfying `<= upper` as `{lower, upper}`, where `lower` is the preceding edge or 0. Beyond the final edge, `upper` is null. `bucketForTtftMs` and `bucketForTpotUs` use the two edge sets respectively.

## gateway/repo/src/monitoring/bucket-sql.ts

| Symbol | `'all'` | `{origin, hours}` | `{calendar, timezoneOffsetMinutes}` |
|---|---|---|---|
| `overviewBucketKey(bucket, hour)` | `all` without parsing hour | Start hour of the containing interval, aligned in both directions from origin | `YYYY-MM` or `YYYY` after subtracting offset minutes from UTC |
| `overviewBucketId(bucket, hour)` | Same as key | Same as key for hours equal to 1, otherwise integer `floor((hour - origin) / hours)` | Same as key |
| `overviewBucketSql(bucket, column)` | Constant text `'all'` | The column itself for hours equal to 1. Otherwise compute the integer ID using truncation toward zero (equivalent to floor when the range starts at or after origin) | Same text as key |
| `overviewBucketBinds(bucket)` | `[0, 0, 0]` | `[origin in Unix seconds, hours * 3600, 0]` | `[0, 0, offset * 60]` |

For invalid hours, `parseMetricsHour` throws `RangeError`. SQL expressions read `bucket_origin`, `bucket_seconds` and `bucket_offset_seconds` from the CTE named `settings`.

`hourlyBuckets` lists bucket IDs. Rows in those intervals form separate buckets by individual hour instead of aggregating across the interval. This handles partial intervals at the boundaries.

## Visibility, scope and filters

Usage and performance queries share these rules.

- **Scope**. When `scoped`, additionally require the actor to own the key (`api_keys.user_id` equals the actor id, including deleted keys).
- **Visibility**. The actor is an admin, the key owner is in `visibleUserIds` or the upstream is in `visibleUpstreams`.
- **Ownership**. A row is owned when the actor owns its key. The `keyId` dimension includes only owned rows, even for admins.
- **Filters**. Empty arrays impose no restriction. Combine fields with AND. Facets (`dimensionValues`) depend only on scope and visibility, independently of filters.

## gateway/repo/src/monitoring/usage-overview-sql.ts

`querySqlUsageOverview(db, opts)` reads in one statement and returns buckets by ascending `firstHour`. With no visible data it returns `[]`. Buckets with visible data entirely excluded by filters still appear with empty axes and retained facets.

| Symbol | Behavior |
|---|---|
| `overviewAxes` | `none, keyId, userId, model, upstream` |
| `overviewDimensions` | The four dimensions other than `none` |
| `scopedRange(table, scoped)`, `rangeBinds(opts, scoped)` | Range predicate and bindings. `scoped` takes `opts.ownedKeysOnly` |
| `overviewSql(scoped, bucket)` | SQL for the aggregation below |

Group values are `all` for `none`, the key id for `keyId`, the owner id as text for `userId`, the model for `model` and the prefix `upstream:` plus the id for `upstream` (`none` for NULL). Upstream filters use the same format.

Rows without a matching key belong to `tokenUsageUnattributedUserId` (0). This value binds as REAL, so **the userId axis uses group text `"0.0"`**. Other users use ordinary integer strings. Numeric conversion produces 0 in `dimensionValues.userIds`. The filter `[0]` and `visibleUserIds: [0]` also match. Go must produce the same `"0.0"`.

Aggregation semantics

- For each axis, bucket and group, `requests` sums request rows, defaulting to 0 if none exist.
- Each metric's quantity is an exact sum. Cost is the exact sum of `quantity * unitPrice` over rows with a unit price. It is null if all prices are absent and `"0"` for zero quantity with a price.
- Sort metrics by the earliest `usage` rowid for that metric in the group, breaking ties by name with `localeCompare`.
- `firstHour` and `lastHour` are the minimum and maximum hours across all visible rows in the bucket, regardless of filters.
- Sort axis records by group using `localeCompare`. When groups compare equal, groups with metrics precede request-only groups. Sort `keyIds`, `models` and `upstreams` by code unit and `userIds` numerically.
- Validate all visible metric rows in scope, including filtered-out rows. Error text matches `assembleUsageRecords`. Skip selector validation.

Within each group, combine identical `(metric, quantity, unitPrice)` tuples and count their occurrences. For each metric, sort the distinct terms by quantity text and then price text, with null prices first. Split them into pages of 64 terms. Process pages across metrics in order of the earliest source row in each page. An unpriced term occupies a slot but adds no cost. A zero price still participates in addition.

Order matters near the decimal operand limit. A sum over 1,000 significant digits may be returned as the final result, but using it in another addition fails. Within a bucket, metric errors take precedence over request count errors.

Internal functions

- `safeInteger(value, label)` throws `TypeError('<label> must be a non-negative integer: <JSON text>')` for values that fail to match `^\d+$` and `RangeError('<label> exceeds the safe integer range: <value>')` for values outside the safe integer range. The label is `Usage overview requests` or `Usage overview metric occurrence count`.
- `parseStoredMetric(metric, quantity, unitPrice)` performs the validation above.
- `finishBucket(rows)` assembles one bucket. Impossible row shapes throw `TypeError` with messages `Stored Usage overview returned an invalid facet row`, `… returned an invalid aggregate coordinate`, `… request row omitted requests`, `… metric row is incomplete`, `… metric terms must be an array`, `… metric term must be an object` or `… metric terms must not be empty` (all prefixed with `Stored Usage overview`). Missing facet rows throw `Usage overview bucket has no authorized hours`.
- `finishOverview(rows)` processes validation rows first, then groups by bucket. Validation row errors are `Stored Usage overview validation terms are missing`, `… validation terms must be an array` and `… validation term must be an object`. A NULL bucket throws `Usage overview has an invalid bucket`.

## gateway/repo/src/monitoring/performance-overview-sql.ts

`querySqlPerformanceOverview(db, opts)`

1. Set `scoped` to `groupBy === 'keyId'`. Query distinct hours in scope regardless of visibility and call `bucketForHour` for each hour to build a mapping.
2. Execute the aggregate statement. If a new unmapped hour has appeared, call `bucketForHour` for it and retry. If an already mapped hour is still reported, throw `Performance overview did not accept bucket mapping for <hour>`.
3. Assemble the result.

The result is `{series, axes, dimensionValues}`. `series` groups by the bucket from `bucketForHour` and the `groupBy` dimension. `axes` provides one set of records over the entire range for `none` and each of the six dimensions, with bucket `all`.

| Record field | Source |
|---|---|
| `requests`, `tpotSamples`, `neutral` | Sums of the corresponding columns |
| `errors` | `errors_with_output + errors_no_output` |
| `ttftSamples` | `ttft_samples_ok + errors_with_output` |
| `ttftMsP50/P95/P99`, `tpotUsP50/P95/P99` | Histogram interpolation, null without samples |

To compute percentile p, sort buckets for the same group and metric by ascending upper, null last. Set `total` to the sum of counts and compute `rank = floor((total * p + 99) / 100)` using integer arithmetic. Choose the first bucket whose cumulative count reaches rank. Let `seen` be the cumulative count before that bucket. If upper is null, return lower. Otherwise evaluate `lower + (upper - lower) * 1.0 * (rank - seen) / (count + 1)` using double arithmetic in the indicated order.

The userId dimension excludes ownerless rows (usage assigns them to 0). The keyId dimension includes only owned rows. When `series` groups by keyId, the scoped range enforces this.

Sort records by bucket then group using `localeCompare`. Sort facet strings by code unit and `userIds` numerically.

Errors

| Condition | Message |
|---|---|
| In-scope bucket row without a summary, regardless of visibility | `performance_buckets row has no matching summary` |
| Different upper bounds for the same `(metric, lower)` in filtered data | `performance_buckets rows disagree on histogram bounds` |
| An hour remains unmapped | `Performance overview bucket map is incomplete` |
| Unknown operation | Error from `parsePerformanceOperation` |
| Total exceeds safe integer range | Error from `safeInteger` with label `Performance overview requests`, `… errors`, `… TTFT samples`, `… TPOT samples` or `… neutral requests` |

When errors coexist, precedence is total overflow, unknown facet operation, histogram bound conflict, then orphan.

| Symbol | Behavior |
|---|---|
| `overviewAxes` | `series, none, keyId, userId, model, upstream, operation, runtimeLocation` |
| `overviewDimensions` | The last six dimensions |
| `scopedRange`, `performanceRangeBinds` | Range predicate and bindings, shared with slices |
| `performanceCoordinateSql(left, right)` | Join predicate matching all six dimensions column by column |
| `overviewHoursSql(scoped)` | Step 1 query in ascending hour order |
| `overviewGroupingSql`, `overviewGroupSql(source, grouping?)` | Expressions deriving group text from the axis. `series` uses `groupBy` |
| `performanceVisibilitySql`, `performanceFiltersSql` | Visibility and filter predicates |
| `overviewWhereSql(source)` | keyId requires ownership and userId requires an owner |
| `summaryAggregateSql`, `histogramAggregateSql`, `facetRowsSql` | Aggregation for each component |
| `performanceCubeDimensions`, `performanceCubeCoordinateSql` | `key_id, user_id, owned, model, upstream, operation, runtime_location` |
| `overviewSql(scoped)` | Complete statement |
| `safeInteger(value, label)` | Same as usage, additionally treating null as a non-integer |
| `finishOverview(rows)` | Assembly and errors as above. Impossible row shapes throw `TypeError` with `Stored Performance overview returned an invalid facet row` or `… returned an invalid aggregate coordinate` |

## gateway/repo/src/monitoring/performance-slices-sql.ts

`querySqlPerformanceSlices(db, query)` returns slices by `OverviewBucket`, preserving raw histograms without computing percentiles. The range sets `scoped` to `ownedKeysOnly`.

Each slice has shape `{firstHour, lastHour, rows, dimensionValues, total?}`. Sort by ascending `firstHour`.

- Group `rows` by `dimension`. Fields `group, requests, errors, ttftSamples, tpotSamples, neutral, buckets` have the same meanings as in the overview.
- When `includeTotals` is true, also return `total` with group `all`. Omit the key if no rows match. When `dimension` is `none`, omit `total` and return only the `all` group in `rows`. In this case setting `includeTotals` to true doubles every count and bucket count for that row because the `none` axis appears twice. The vectors capture this behavior.
- When `includeFacets` is false, all six arrays in `dimensionValues` are empty and buckets entirely excluded by filters disappear. When true, those buckets still appear with empty `rows`.
- `firstHour` and `lastHour` span grouped rows and facet rows in the bucket, so filters have no effect on these hours when `includeFacets` is true.
- `rows` and facets follow SQLite BINARY (UTF-8 byte) order. Even `userIds` sort as text, so `10` precedes `2`. The reference GROUP BY orders `buckets` by `metric` (`tpot_us` first), then `lower`.

| Symbol | Behavior |
|---|---|
| `dimensions` | `model, upstream, operation, runtimeLocation, userId, keyId` |
| `facetValuesSql` | VALUES fragment generated from the list above |
| `sliceSql(query)` | Complete statement |
| `sliceRowKey(row)` | `JSON.stringify([bucket, axis, group])` |
| `safeCount(value)` | Throw `RangeError('Performance count exceeds the safe integer range')` unless the value is a safe nonnegative integer |
| `finishSlices(rows, dimension)` | Assemble slices |

Orphan buckets and bound conflicts use the same error messages as the overview. Precedence is summary count overflow, orphan, bound conflict, then unknown operation. A histogram without a summary throws `Performance histogram has no summary`. An unknown facet axis throws `Performance slice has an invalid facet`. Operations are validated only in facets, so unknown operations produce no error when `includeFacets` is false. Check bound conflicts across all returned groups.
