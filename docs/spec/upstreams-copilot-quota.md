# upstreams/copilot: quota, seat and registration

See [upstreams-copilot-auth.md](upstreams-copilot-auth.md) for the overview and vector conventions.

Dependencies include `upstreams/core` (`recordUpstreamMetrics`, `runScheduledUsageRefresh`) and `upstreams/core/shared` (`groupUpstreamMetricSamples`, `upstreamMetricIdentityKey`, `resolveUpstreamMetricDisplaySeries`, `upstreamMetricAxisPriority`).

JavaScript behavior includes `URLSearchParams` parsing, `Number(string)`, `Date.parse` (see `gateway-web-search.md` section 17), `toISOString` and own-property enumeration order.

## 1. Data sources

Two sources project quota into the same `CopilotQuotaSnapshot`.

1. The `x-quota-snapshot-{id}` header on data plane responses, collected passively with each request.
2. `GET /copilot_internal/user`, triggered by a scheduled task or operator.

| Type | Fields |
|---|---|
| `CopilotQuotaDetail` | `entitlement`, `overage_count`, `overage_permitted`, `percent_remaining`, `quota_remaining`, `unlimited` |
| `CopilotQuotaSnapshot` | `observed_at` (ISO), `reset_at: string \| null`, `quotas: {id: detail}` |
| `CopilotSeat` | `observed_at`, `plan: string \| null`, `sku: string \| null` |

Quota IDs form an open set. Common examples include `chat`, `completions`, `premium_interactions` and `premium_models`. Only the second source provides seat data, so store it separately.

## 2. shared

| Symbol | Behavior |
|---|---|
| `UNLIMITED_SENTINEL` | -1 |
| `isCopilotCreditQuota(id)` | `id === "premium_interactions"` |
| `copilotCreditsToUsd(credits)` | `credits / 100` |
| `resolveCopilotQuotaUnlimited(entitlement, unlimited)` | `unlimited \|\| entitlement === -1`. If false and `entitlement < 0` holds, throw `TypeError`: `Invalid Copilot quota entitlement` |
| `assertCanonicalCopilotQuotaUnlimited(entitlement, unlimited)` | If the preceding result differs from `unlimited`, throw `TypeError`: `Copilot quota unlimited flag is not canonical` |

`copilotMetrics(snapshot)` walks keys in order. First apply `assertCanonicalCopilotQuotaUnlimited`. Skip for `unlimited` or `entitlement === 0`. Otherwise emit `quota.remaining` with value `quota_remaining` followed by `quota.entitlement` with value `entitlement`, using labels `{quota: id}`.

### resolveUpstreamMetricDisplay(identity, options)

Return null unless the name is `quota.remaining`, `quota.used` or `quota.entitlement` and `labels.quota` is a string. Otherwise use the following fields.

| Field | Value |
|---|---|
| `name` | `{quantity}_{quota}` with quantity `remaining`, `used` or `entitlement` |
| `labelKey` | `upstreamVendors.copilot.monitoringSeries.{keyed}.{suffix}`. The keyed component is `premiumInteractions`, `chat`, `completions` or `other`. The respective suffixes are `remaining`, `usage` and `allowance` |
| `labelValues` | Only for `other`, set to `{name: quota}` |
| `unit` | For `premium_interactions` use `usd`, otherwise `count` |
| `axisPriority` | For entitlement use `upstreamMetricAxisPriority.entitlement`, otherwise `remainingQuota` |
| `windowSeconds`, `emptyValue` | null |
| `form` | For entitlement use `line`, otherwise `area` |
| `toDisplayValue` | For `usd` use `copilotCreditsToUsd`, otherwise identity |

`options` has no effect on the result.

### resolveUpstreamMetricDisplays(samples, options)

1. Group with `groupUpstreamMetricSamples` and index by identity key.
2. In group order process each group matching `quota.remaining` with a string `labels.quota`. The corresponding entitlement identity is `{name: "quota.entitlement", labels: {quota}}`. If absent throw `TypeError`: `Copilot quota {quota} has remaining observations without an entitlement series`.
3. When `options.quotaDisplay` is `remaining` use the original group. Otherwise substitute `quota.used` with labels `{quota}`. Each sample equals entitlement minus remaining at the same timestamp. Missing entitlement at that timestamp throws `TypeError`: `Copilot quota {quota} has no entitlement observation at {timestamp}`. For duplicate timestamps use the last entitlement.
4. Emit the selected series then the entitlement series and mark both groups used.
5. Append unused groups according to `resolveUpstreamMetricDisplaySeries`. Entitlements without remaining still appear individually and unknown metrics use the default display.

Failure to resolve the display throws `Copilot quota {quota} could not be displayed`, unreachable under current logic.

## 3. quota.ts

| Internal function | Behavior |
|---|---|
| `QUOTA_SNAPSHOT_HEADER_PREFIX` | `x-quota-snapshot-` |
| `isUnsafeQuotaId(id)` | Empty, `__proto__`, `constructor`, `prototype` |
| `parseNumber(raw)` | Null returns null. Return `Number(raw)` if finite, otherwise null. Empty text gives 0. Accept whitespace, `0x` and exponents |
| `finiteOrNull(v)` | Finite number or null |
| `resetInstantOrNull(raw)` | Return null for null, undefined, blank text or failed `Date` parsing. Otherwise return the original text |

### parseCopilotQuotaHeaders(headers, now)

Process each header whose lowercased name starts with the prefix. The remainder is the ID.

1. Skip unsafe IDs.
2. Parse the value with `URLSearchParams` (`parseQuotaDetail`), taking the first occurrence of duplicate keys. Skip the entire bucket if any of `ent`, `ov`, `rem` or `totRem` is null.
3. `unlimited` is `resolveCopilotQuotaUnlimited(ent, false)` and may throw, failing the entire parse.
4. detail: `entitlement` = ent, `overage_count` = ov, `overage_permitted` = `ovPerm === "true"`, `percent_remaining` = rem, `quota_remaining` = totRem.
5. Later entries overwrite duplicate IDs. `reset_at` takes the first valid `rst`.

Return null when there are no buckets so the caller retains the stored snapshot.

`+` represents a space in query encoding, so `rem=+5` is 5.

### projectCopilotUsageResponse(body, now)

Read `body.quota_snapshots` in key order, treating null and missing as empty and skipping unsafe IDs. For `projectQuotaDetail` apply these rules.

- Skip the bucket unless both `entitlement` and `quota_remaining` are finite numbers.
- `unlimited` = `resolveCopilotQuotaUnlimited(entitlement, detail.unlimited === true)`.
- For `percent_remaining` keep a finite value. Otherwise when `entitlement > 0` holds use `quota_remaining / entitlement * 100` (divide before multiplying), falling back to 0.
- `overage_count` defaults to 0. `overage_permitted` is true only for strict true.

Return null without buckets, otherwise `{observed_at: now, reset_at: resetInstantOrNull(body.quota_reset_date_utc), quotas}`. Legacy bodies (`limited_user_quotas`, `monthly_quotas`) therefore give null.

Body types are unchecked. A null body, null bucket or non-string `quota_reset_date_utc` throws native `TypeError`. See vectors for messages.

### Other functions

| Function | Behavior |
|---|---|
| `projectCopilotSeat(body, now)` | `plan` takes a nonempty string from `copilot_plan` and `sku` takes a nonempty string from `access_type_sku`. Return null if both are absent |
| `fetchCopilotUsage(githubHost, githubToken, fetcher)` | `GET {api origin}/copilot_internal/user` with headers `githubHeaders`. Leave the token untrimmed and return the raw response |
| `putCopilotSeat(upstreamId, seat, repo)` | Replace slot `seat` and set `fetchedAt` to the current time |
| `putCopilotQuota(upstreamId, snapshot, repo)` | Compute `copilotMetrics` first. On failure write nothing. Then replace slot `quotaSnapshot`, setting `fetchedAt` to `observed_at` in milliseconds. Finally run `recordUpstreamMetrics` with the same timestamp. All errors propagate |

## 4. copilotCaptureQuotaStage

Step named `copilot:capture-quota` below decode and above `readHttpResponseStage`. The request needs `upstream` and the response needs `outbound.http.framed`. Leave the response unchanged.

Collect when `framed` is ok and either `kind` is `ok` or `kind` is `error-body` with status 429. Skip 401, 403, 5xx, body read failures and connection failures. Subsequent protocol parsing failures leave collection unaffected.

`detachCopilotQuotaCapture(upstreamId, headers, scope)`:

1. Parse headers synchronously with `observed_at` set to header arrival time. On exception log warning `Failed to parse Copilot quota snapshot for {id}` and stop.
2. Stop for a null result.
3. Use `scope.detach` to run `putCopilotQuota` in the background. Log warning `Failed to persist Copilot quota snapshot for {id}` on failure.

Collection neither delays nor changes the response.

## 5. registration.ts

`copilotUpstreamRegistration` sets `kind` to `copilot`, `catalogMode` to `remote`, `defaultOptions` to `COPILOT_DEFAULT_OPTIONS`, `pipelines` to `copilotPipelines`, `getModels` to `getCopilotModels` and `runScheduledTask` to `runCopilotScheduledTask`.

`runCopilotScheduledTask(record, options)`:

1. Run `readCopilotUpstreamState(record.state)` and take `quotaSnapshot.fetchedAt`, defaulting to null.
2. Check whether due with `runScheduledUsageRefresh`. If due obtain the fetcher and continue.
3. `assertCopilotUpstreamRecord`, `fetchCopilotUsage`.
4. Non-2xx throws `Error`: `Copilot usage returned {status}: {first 256 code units of body}`.
5. Parse JSON and project quota and seat. For non-null results run `putCopilotQuota` then `putCopilotSeat`. Failure of the former prevents the seat write.

Only the quota snapshot timestamp affects the next run. Legacy accounts returning only seat data trigger a request every time. Passive snapshot updates postpone the scheduled request accordingly.
