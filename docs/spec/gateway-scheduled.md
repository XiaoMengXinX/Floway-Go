# gateway/scheduled

Scheduled maintenance cleans up expired data, collects files, runs upstream tasks and plugin jobs, and submits model catalog refreshes when due. The corresponding Go package is `internal/gateway/scheduled`.

Contents [1. Vectors](#1-vectors), [2. Timing and overlap](#2-timing-and-overlap), [3. index.ts](#3-indexts), [4. expiration-sweeps.ts](#4-expiration-sweepsts), [5. spilled-files.ts](#5-spilled-filests), [6. upstream-responses-state.ts](#6-upstream-responses-statets), [7. upstreams.ts](#7-upstreamsts), [8. models-refresh.ts](#8-models-refreshts), [9. Constants summary](#9-constants-summary)

Dependencies

| Module | Symbol |
|---|---|
| `gateway/repo` | `plugins`, `pluginScheduledJobs`, `pluginStorage`, `scheduledMaintenance`, `expirationSweeps`, `sessions`, `passkeyChallenges`, `openaiResponsesItems`, `openaiResponsesSnapshots`, `upstreamResponsesState`, `spilledFiles`, `apiKeys`, `clientSettings`, `upstreams`, `OPENAI_RESPONSES_REFRESH_GRANULARITY_MS` (86400000) |
| `gateway/dump` | `getDumpStore` |
| `gateway/catalog` | `listDueModelsRefresh`, `refreshModels`, `refreshAllUpstreamModels` |
| `gateway/dial` | `createPerRequestFetcher` |
| `gateway/contracts` | `resolveClientSettings` |
| `upstreams/core` | `upstreamRegistry`, `createUpstreamRuntimeRepo` |
| `libs/platform` | `getFileStore`, `getImageCacheStore`, `BackgroundScheduler` |

See [gateway-repo-responses.md](gateway-repo-responses.md) and [gateway-repo-accounts.md](gateway-repo-accounts.md) for the SQL semantics of repo methods. This specification covers call order and arguments only.

## 1. Vectors

`internal/gateway/scheduled/testdata/vectors/` contains one file per exported function plus `constants.json`. See [gateway-runtime.md](gateway-runtime.md#1-vectors) for shared markers. The table describes scenario fields.

| Field | Meaning |
|---|---|
| `now`, `setup {rows, sql, files}` | Follow the scenarios in [gateway-repo.md](gateway-repo.md). `{"$gunzip"}` follows the dump specification |
| `registrations` | Replace all upstream registrations. An absent `task` means no scheduled task. `task.fetch` requests the URL with the supplied fetcher and stores the JSON as state. `task.throwFor` throws `Error("task failed")` for the listed IDs. `models` supplies the catalog, with `"throw"` causing `Error("models failed")`. `catalogMode` defaults to `remote` |
| `http` | Upstream responses keyed by URL |
| `faults` | Failure messages for repo, store, or file methods. A string fails every call. An array specifies successive calls, with null indicating success |
| `hooks` | Fire once before the first invocation of the method named by `on` executes. `advanceMs` advances the clock and fires due timers. `overlap` runs another tick to completion at this point. Execute `sql` directly |
| `trace` | Call sequence. `<method>` records a call with arguments and `<method> =>` its result. `scheduler` submits a background task and `job.failed` records its failure. `enter` and `leave` mark entry into and exit from `withUpstreamKind` |
| `logs` | Argument lists written to stderr |
| `uuids` | UUIDs in consumption order |
| `after` | `{"$count": n}` compares only row counts |

`runScheduledMaintenance` runs four branches concurrently. The contract fixes the order within each branch of `trace`, leaving relative order across branches and across background tasks unspecified.

## 2. Timing and overlap

In platforms/node, `startScheduledMaintenance` starts two timers after loading plugins and before listening.

| Timer | Schedule |
|---|---|
| First run | Once, 30 seconds after startup |
| Recurring | Every 60 seconds from startup |

Ticks therefore run at 30, 60, 120, and 180 seconds. A failed tick logs `[scheduled-maintenance] sweep failed:` and the error without affecting later ticks. Timers fire on schedule even if the previous tick is still running.

Maintenance reads the runtime location once at startup. Later environment changes have no effect.

Overlapping ticks behave as follows.

| Work | Mutual exclusion | Effect of overlap |
|---|---|---|
| Storage cleanup | One database lease shared across processes | The later tick silently skips all storage cleanup and returns |
| Scheduled upstream tasks | None | Run again. Each vendor uses the persisted last observation time to determine whether work is due. See `runScheduledUsageRefresh` |
| Plugin jobs | Atomic claim per plugin and job | Skip a locked job. An expired lock permits another run |
| Catalog refresh | None | Resubmit unfinished refreshes. See concurrent refreshes in [gateway-catalog.md](gateway-catalog.md) |

Each tick samples `now` once at the start for all cleanup decisions. Lease renewals use the current time at invocation.

## 3. index.ts

| Constant | Value |
|---|---|
| `MAINTENANCE_CLAIM_TIMEOUT_MS` | 300000 |
| `MAINTENANCE_HEARTBEAT_INTERVAL_MS` | 60000 |

`unrefTimer(timer)` prevents the timer from keeping the process alive. Go needs no equivalent.

`runSweep(name, fn)` runs fn. On failure it logs `[scheduled] <name> failed` and the error and returns false. It never throws.

### runScheduledMaintenance

Start four concurrent branches and await them together.

1. `runSweep("upstreams.tasks", …)` (Section 7) awaits upstream tasks.
2. `runSweep("models.refresh", …)` (Section 8) submits refreshes without waiting.
3. `runSweep("plugins.jobs", …)` runs [plugin jobs](#plugin-jobs) independently of the storage claim.
4. Storage cleanup acquires the global claim.

Failures in the first three branches only produce logs. A storage lease error rejects the call while the other branches continue. Node uses eager plugin activation.

### Plugin jobs

List plugins by creation time and id. Keep enabled rows with archiveIncompatible=false and declared jobs, regardless of saved server status. With no candidates, return before reading job history. Otherwise read all history once and visit plugins and their declared jobs sequentially in order. Malformed manifest JSON or a repository failure ends this branch and logs `[scheduled] plugins.jobs failed`.

1. Sample the clock per job. Skip a row with `lastRunAt > now - intervalMs` or `lockedUntil > now`. A new job is due immediately.
2. After any job has run in this tick, recheck each plugin before its next eligible claim, then again after each run. Skip its remaining jobs if missing, disabled, archive-incompatible or changed in sha. The first claim can race with disable or uninstall.
3. Atomically claim by plugin and job id with the same due and lock checks. A failed claim skips the job. Set a fresh UUID token and a 300000 ms lock, preserving previous completion and error. The lock has no heartbeat.
4. In lazy mode lease `scheduledJobs:[jobId]`. Call the handler with `{pluginId,signal,runtimeLocation,kv,files}` and ungated storage. Ignore its return value. A missing handler fails with `Scheduled job "<job>" for plugin "<id>" is not registered on the active server runtime`. Activation errors also count as job failures.
5. Record the finish time, clear the lock and token, and clear or replace the error only if the token still matches. A stale completion changes nothing. Failures log `[scheduled] plugin job "<job>" (<id>) failed` and store the Error message, its name for an empty message, or String(thrown). Continue to the next job. The next interval starts at completion even on failure.

A completed job leaves its signal untriggered. The 300000 ms timeout includes activation. Abort the signal with `Scheduled job "<job>" exceeded lock timeout of 300000ms` and record that failure immediately, even if abort triggers a normal return. The handler may continue using storage and retains its lazy lease until it settles. Log a different late rejection with `[scheduled] plugin job "<job>" (<id>) rejected after lock timeout`. Another run can start after the interval.

Disable, enable and incompatible replacement preserve history. A successful archive update prunes undeclared jobs and keeps the tokens of retained jobs even if their intervals change. Uninstall deletes the plugin's job rows. Lifecycle changes leave running signals alone.

### Storage cleanup

```
tryClaim(token, now, now - 300000)
  ├─ false ► return
  └─ true  ► start heartbeat
       expirations.sweep            ► renew and verify ownership
       upstreamResponsesState.sweep ► renew and verify ownership
       spilledFiles.collect         ► renew and verify ownership
       imageCacheStore.sweepExpired ► renew and verify ownership
       sessions.sweep               ► renew and verify ownership
       passkeyChallenges.sweep      ► renew and verify ownership
       pluginStorage.sweepExpired
       stop heartbeat ► release(token)
```

- Use a new UUID as the token. If `tryClaim` itself fails, propagate the error without calling release.
- Each of the seven stage names supplies `<name>` in the log. Log individual stage failures and continue with subsequent stages.
- Skip all remaining stages if renewal and ownership verification fail.
- Always stop the heartbeat and release the lease after acquisition.
- Collect errors in order from renewal, heartbeat shutdown, and release. Count each error object only once. Throw a single error unchanged or throw `AggregateError(errors, "Scheduled maintenance failed")` for multiple errors in that order.

`pluginStorage.sweepExpired` uses the tick start time, including for disabled plugins. Delete expired KV rows first, then file rows, each in at most 20 batches of 500, stopping at a short batch. Delete physical blobs after each file batch. A KV failure skips files. A blob failure ends the sweep and leaves keys queued for the next spilled-file collection.

`sessions.sweep` and `passkeyChallenges.sweep` each call the corresponding store’s `deleteExpired` once with the original tick time as a UTC ISO string with milliseconds. Both ignore the count and log failures with the stage name and error as separate arguments.

Order matters because the first stage marks files as retired when deleting rows, allowing the third stage to delete those files in the same tick.

`startMaintenanceHeartbeat(maintenance, token)` calls `renew(token, current time)` every 60 seconds. Renewals run serially, queuing behind any pending renewal. Remember the first failure and stop renewing thereafter.

- `assertOwned()` immediately queues another renewal, waits for all renewals to finish, and throws on failure.
- `stop()` stops the timer, waits for pending renewals, and throws on failure without adding a renewal.

The 5-minute lease timeout spans five renewal intervals. After a crash, another tick can take over once more than 5 minutes have elapsed since the last renewal (strictly greater than 300000 milliseconds). After takeover, the previous holder receives `Scheduled maintenance lease was lost before renewal` on its next renewal and stops. The current stage runs uninterrupted.

## 4. expiration-sweeps.ts

`sweepExpirations(now)` processes the `expiration_sweeps` queue.

1. `expirationSweeps.backfillCleanupTracking(500)`.
2. Repeat up to `SWEEP_UNITS_PER_TICK` (4) times. Call `claim(token, now, now - 3600000)` with a new UUID and stop if it returns nothing. Clean up one batch for the domain and call `complete(token, revision, result)`.

Failures in step 1 or `claim` propagate directly and end the sweep. If cleanup or `complete` fails, use `{kind: "partial", retryAt: now + 60000}` to retry `complete`, log `[scheduled] <domain> expiration failed`, keyId, and the error, then continue to the next unit. If the second `complete` also fails, propagate the error and leave the claim until it expires after 1 hour. Only the outer `expirations.sweep failed` log appears in this case, with no per-key log.

For `partial`, `retryAt` is at least `now + 1`. This limits each key to one batch per tick regardless of backlog, preserving capacity for other keys. Inserting a row during cleanup changes the revision, so `complete` only releases the claim and preserves the new due time.

`adapters` dispatches by domain to `sweepKey(keyId, now)`.

**`openaiResponsesAdapter`** (`responses`) first deletes up to 100 expired snapshots and then up to 100 expired items. If either count reaches 100, return `{kind: "partial", retryAt: now + 1}`. Otherwise return `{kind: "drained", nextDueAt: findNextOpenAIResponsesCleanupAt(keyId)}`.

`findNextOpenAIResponsesCleanupAt(keyId)` returns null if the key is missing or deleted, retention is zero, or no rows remain. Use `resolveClientSettings` to obtain `openaiResponsesRetentionSeconds` for retention. Otherwise take the earliest `refreshed_at + retention * 1000 + 86400000 + 1` across items and snapshots. Add one day because `refreshed_at` rounds down to a day boundary.

**`dumpsAdapter`** (`dumps`) deletes up to 50 records. A count of 50 yields partial with `retryAt` as above. Otherwise, null retention (including a missing key) yields null for `nextDueAt`. For other cases use the oldest record's `created_at + retention * 1000 + 1` or null if no records remain.

Reaching the limit counts as unfinished work. Even if a full batch exactly exhausts the backlog, the next tick checks again.

`MAX_FILES_RETIRED_PER_SWEEP_UNIT` is `max(100, 50 * 2)`, or 100.

## 5. spilled-files.ts

`collectSpilledFiles(now)`

1. Call `claimCollectible(token, now, now - 3600000, 400)` with a new UUID. Return if there are no results.
2. Call `fileStore.deleteKeys(keys)` once. Missing files count as success.
3. `acknowledge(token)` deletes registration rows. If the returned count differs from the number of keys, throw `Error("Spilled-file collection acknowledged <n> of <m> claimed files")`.

Delete files before removing registrations. If step 2 fails, retain the claim and retry after 1 hour. `FILE_DELETE_BATCH_SIZE` is `100 * 4`, the maximum number of files the expiration stage can retire in one tick.

## 6. upstream-responses-state.ts

`sweepUpstreamResponsesState(nowMs)` calls `deleteExpiredBatch(nowMs, 500)` repeatedly until a call deletes fewer than 500 rows or 20 calls have run, limiting each tick to 10000 rows. Return the total count. Errors propagate directly and previously deleted batches stay committed.

## 7. upstreams.ts

`runUpstreamScheduledTasks(runtimeLocation, withUpstreamKind?)` reads all upstreams and concurrently runs the registered `runScheduledTask` for each upstream whose kind is registered with that hook, whose `enabled` flag is set, and whose `usageRefreshIntervalMinutes` exceeds 0. The hook checks the interval itself. Skip an undefined hook. An explicit `null` fails with `TypeError: runScheduledTask is not a function` and follows the same aggregation rules as other failures.

The hook receives `(record, {fetcher, repo})`. `repo` is `createUpstreamRuntimeRepo(repo)`. `fetcher(fresh)` creates a new fetcher for the supplied record (`createPerRequestFetcher(runtimeLocation, [fresh], repo)`) on every call so it uses the record's current proxy list.

An upstream failure leaves other upstreams unaffected. Wrap each failure in `Error("Scheduled upstream task failed for <id>")` with the original error as its cause. After all tasks finish, throw `AggregateError(errors, "Upstream scheduled tasks failed")` for any failures, even a single one, in order of occurrence. Failures of `upstreams.list` propagate directly.

There is no overall timeout or concurrency limit.

With `withUpstreamKind`, first group upstreams by kind in first-seen order. Include only enabled upstreams with positive intervals, including unregistered kinds. Process groups sequentially and run tasks within each group concurrently.

## 8. models-refresh.ts

`scheduleModelsCacheRefreshes(runtimeLocation, scheduler, withUpstreamKind?)`

- Without `withUpstreamKind` (Node), call `listDueModelsRefresh(repo, now)` and submit `refreshModels({upstreamId, version}, runtimeLocation)` to the scheduler as an independent task for each result. The scheduler logs failures with `[scheduled-maintenance background]`.
- With the callback, submit a single task, `refreshAllUpstreamModels(runtimeLocation, withUpstreamKind)`. Lease one kind at a time, select due rows within the lease and run those rows concurrently. Nest a provider lease per row for its custom metadata requirements.

Refreshes are still pending on return. Tasks run concurrently without a concurrency limit.

## 9. Constants summary

| Symbol | Value |
|---|---|
| `CLAIM_TIMEOUT_MS` (one each in expiration-sweeps and spilled-files) | 3600000 |
| `ERROR_RETRY_MS` | 60000 |
| `PARTIAL_RETRY_MS` | 1 |
| `OPENAI_RESPONSES_DELETE_BATCH_SIZE` | 100 |
| `DUMP_DELETE_BATCH_SIZE` | 50 |
| `SWEEP_UNITS_PER_TICK` | 4 |
| `MAX_FILES_RETIRED_PER_SWEEP_UNIT` | 100 |
| `BACKFILL_ROWS_PER_TICK` | 500 |
| `FILE_DELETE_BATCH_SIZE` | 400 |
| `UPSTREAM_RESPONSES_STATE_SWEEP_BATCH_SIZE` | 500 |
| `UPSTREAM_RESPONSES_STATE_SWEEP_MAX_BATCHES` | 20 |

Each tick can therefore process 200 dumps, 400 snapshots plus 400 items, or a mix across 4 units, along with 400 files and 10000 upstream state rows. Delete all expired image cache entries at once without batching.
