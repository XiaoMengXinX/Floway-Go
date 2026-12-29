# upstreams/copilot/control-plane

See [upstreams-copilot-auth.md](upstreams-copilot-auth.md) for the overview and vector conventions. Vectors are in `internal/upstreams/copilot/controlplane/testdata/vectors/`.

Dependencies include `upstreams/core/control-plane` (`recordOnlyBody`, `upstreamRecordEnvelope`, `resolveControlPlaneFetcher`, `upstreamErrorMessage`, `isRecord`, `cloneValue`, `hasSecret`), `gateway/runtime` (`zValidator`, `getRuntimeLocation`, `backgroundSchedulerFromContext`, `userFromContext`), `gateway/repo` (`getRepo`) and `upstreams/core` (`createUpstreamRuntimeRepo`).

## 1. copilotControlPlaneRegistration

`kind` is `copilot`, `runtime` is `copilotUpstreamRegistration` and `createRoutes` is `createCopilotControlPlaneRoutes`. There is no `validateManualModels`, `stateSurvivesConfigChange`, `normalizeImportState` or `projectResponse`.

| Field | Behavior |
|---|---|
| `createBodyFields` | `config` must be present with any value. `state` is optional with any value |
| `normalizeConfig(record)` | `parseCopilotUpstreamConfig` with error text `Malformed copilot upstream config: {field} must be {expected}`. Skip kind validation |
| `normalizeImportConfig(record)` | As above with error text `{field} must be {expected}` |
| `mergeConfigPatch()` | Always throw `Error`: `Use POST /api/upstreams/copilot/oauth/device-login/poll to update copilot credentials` |
| `validateCreateState(raw)` | Return null for null or undefined. Otherwise validate with `readCopilotUpstreamState` and return the original object without filling missing slots |

Serialization starts with `base` and appends `kind`, `config` and `state` in order.

| Function | `config` | `state` |
|---|---|---|
| `serializeRedacted` | `{githubHost, user, githubTokenSet: hasSecret(githubToken)}` | null or `{copilotToken: null or {baseUrl}, seat, quotaSnapshot}` with missing seat and quotaSnapshot set to null. Omit `knownModels` |
| `serializeFull` | Deep copy of full config | Deep copy of original state |
| `serializeBlueprint` | `{githubHost: "github.com", githubToken: "", user: {login: "", avatar_url: "", name: null, id: 0}}` | null |

Both first run `assertCopilotUpstreamRecord` and then `assertCopilotUpstreamState` for non-null state, propagating failures. If state lacks key `copilotToken` (distinct from a null value), `serializeRedacted` throws native `TypeError`: `Cannot read properties of undefined (reading 'baseUrl')`.

## 2. Route vectors

Each row of `createCopilotControlPlaneRoutes.json` represents one request.

| Field | Meaning |
|---|---|
| `path`, `body` | Request path relative to `/api/upstreams/copilot` and JSON body |
| `row` | Stored record |
| `denied` | Return value of `fullUpstreamActionError`, defaulting to allow |
| `failSave`, `saveFails` | Failure of `saveState` and failure of `deps.saveUpstream` with message `Concurrent upstream modification`, respectively |
| `exchanges` | GitHub HTTP exchanges |
| `result` | `{status, body}`. The gateway's 500 handler handles uncaught errors. Vectors record `{internalError: {name, message}}` and compare only those two fields |
| `trace` | Additional events beyond the common ones include `["access", id]`, `["saveUpstream", {previous, next, runtimeLocation}]` and `["metrics.record", observations]` |

The record uses `proxy_fallback_list` set to `direct_fetch` and runtime location `LOCAL`.

## 3. Common prerequisites

All three routes use `POST` under `/api/upstreams/copilot`. Error responses use `{error}`. Errors for `poll` also include `status: "error"` except for schema errors.

1. Validate the body with `zValidator`. Failure returns 400 with `{error: first issue message}`.
2. If `deps.fullUpstreamActionError(user, record.id)` is non-null, return its status and error. Unsaved records have an empty string ID.
3. If `record.kind` differs from `copilot`, return 400 with `Upstream is not a Copilot upstream`.
4. `parseCopilotDraftConfig(record.config)` checks for a non-object or non-string `githubHost` and throws `Copilot config must include a GitHub host` in either case. Process the host with `normalizeGitHubHost`.
5. Run `resolveControlPlaneFetcher({override: record.proxy_fallback_list, runtimeLocation})`. With no `upstreamId`, use the request's proxy policy.

Errors in steps 4 and 5 return 400 with text from `upstreamErrorMessage`. `/quota` checks the token between those steps.

## 4. POST /oauth/device-login/start

The body is `recordOnlyBody` (`copilotOAuthDeviceLoginStartBody`). Call `startGitHubDeviceFlow`. For `ok: false` return 502 with its error. Success returns 200 with all data. Exceptions return 502 with the error text.

## 5. POST /oauth/device-login/poll

The body (`copilotOAuthDeviceLoginPollBody`) is `{record, deviceCode}` and `deviceCode` must be a nonempty string.

Check `pollGitHubDeviceFlow` results in order.

| Condition | Response |
|---|---|
| `error` is `authorization_pending` | 200, `{status: "pending"}` |
| `error` is `slow_down` | 200, `{status: "slow_down"}` without a new interval |
| Any other nonempty `error` | 400 with error `error_description`, defaulting to `error` if null or undefined |
| Missing `access_token` | 500, `Unknown response` |

Then run `fetchGitHubUser` followed by `exchangeCopilotToken` once without retry. Exceptions from polling through this point return 502 with the error text.

Fetch seat on a best-effort basis. If `fetchCopilotUsage` succeeds and `projectCopilotSeat` is non-null, record it as `{fetchedAt: now, data}`. Ignore non-2xx results. Log and ignore exceptions as warnings.

`configPatch` is `{githubHost, githubToken: access_token, user}` with the full user object returned by GitHub.

| Case | State |
|---|---|
| Empty `record.id` | Empty state plus new `copilotToken` and `seat`. Skip persistence |
| Saved, host and `user.id` unchanged | Stored state with `copilotToken` replaced. Use the new `seat` if available, otherwise retain the old value |
| Saved, host or `user.id` changed | Empty state plus new `copilotToken` and `seat` |

For saved records proceed as follows.

1. Run `getRepo().upstreams.getById(record.id)`. Null returns 404 with `Upstream not found`. A kind mismatch returns 400 with `Upstream is not a Copilot upstream`.
2. Set `updatedAt` to `max(now, previous + 1 ms)`. If the original value cannot be parsed, throw `Error`: `Copilot upstream {id} has an invalid updatedAt timestamp`.
3. Run `clearInProcessCopilotTokenCache()` to clear caches for all upstreams.
4. Run `deps.saveUpstream({previous, next, refreshContext: {runtimeLocation, scheduler}})`. The next record replaces only `config`, `state` and `updatedAt`.

Exceptions in these steps reach the gateway as 500 errors without conversion to 502.

Success returns 200 with `{status: "complete", user, patch: {config, state}}`. State always includes all four slots because the frontend replaces it wholesale.

## 6. POST /quota

The body is `recordOnlyBody` (`copilotQuotaBody`). If `config.githubToken` is not a nonempty string, return 400 with `Copilot upstream has no GitHub token`.

1. Run `fetchCopilotUsage(githubHost, githubToken, fetcher)` with the request token without reading storage.
2. For non-2xx responses use error `GitHub API error: {status} {body text}`. Map upstream 401 and 403 to 502 and preserve other statuses.
3. Project quota and seat with the same timestamp.
4. For nonempty `record.id`, run `putCopilotSeat` then `putCopilotQuota`, each only for a non-null result. Log failures as warnings only.
5. Return 200 with the quota snapshot. With no buckets return `null` and leave the stored snapshot unchanged.

Exceptions in steps 1 through 3 return 502 with the error text.

`CopilotControlPlaneRoutes` and `CopilotDashboardUpstreamRecord` are types only.
