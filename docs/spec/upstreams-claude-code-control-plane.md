# upstreams/claude-code/control-plane

Covers `control-plane/src/index.ts` and `routes.ts`. See `upstreams-core-control-plane.md` for schemas and helpers, [upstreams-claude-code-auth.md](upstreams-claude-code-auth.md) for import and refresh, and section 12 of [upstreams-claude-code.md](upstreams-claude-code.md) for the usage probe.

Each item in `controlPlaneRoutes.json` represents one request with `route`, `body`, `stored` (stored record, absent by default), `exchanges`, and `accessError` (return value of `fullUpstreamActionError`). `result` is `{status, body}`. For 500, record only the error's `name` and `message`. `requests` lists upstream requests. `storedAfter` contains the resulting `config`, `state`, and `updatedAt`. `calls` records the call sequence: `access`, `getById`, `saveState`, `saveUpstream` (including runtime location), `metric`, `log`. The requesting user's ID is 1.

## 1. claudeCodeControlPlaneRegistration

Kind `claude-code` with `runtime` set to `claudeCodeUpstreamRegistration`. In `createBodyFields`, `config` accepts any value and `state` is optional and accepts any value. The methods below perform validation.

| Method | Behavior |
|---|---|
| `normalizeConfig(record)` | Call `assertClaudeCodeUpstreamRecord` and return the original config |
| `mergeConfigPatch()` | Always throw `Error` with message `Use POST /api/upstreams/claude-code/oauth/exchange to update claude-code credentials` |
| `validateCreateState(raw)` | Treat undefined as null and return after `readClaudeCodeUpstreamState`, so missing state causes an error |
| `normalizeImportState(raw)` | For undefined or null, throw `Error` with message `claude-code upstream is missing state — re-export with current code`. Otherwise validate and return |
| `serializeRedacted(base, upstream)` | See below |
| `serializeFull(base, upstream)` | `{...base, kind, config, state}` with deep copies of config and state |
| `serializeBlueprint(base)` | `{...base, kind, config: {accounts: []}, state: {accounts: []}}` |
| `createRoutes` | `createClaudeCodeControlPlaneRoutes` |

Both serialization methods validate the record first, then state, throwing on failure.

`serializeRedacted` includes the full config. Each account in state contains, in order, `accountUuid`, `tokenKind`, `state`, `stateMessage?`, `stateUpdatedAt`, `refreshTokenSet` (`hasSecret(refreshToken)`), `accessToken` (null or `{expiresAt, refreshedAt}`), `quotaSnapshot`, and `usageProbeSnapshot`. Omit the token and refresh token.

## 2. Routes

`createClaudeCodeControlPlaneRoutes(deps)` mounts under `/api/upstreams/claude-code`. All routes accept POST with a JSON body. Schema validation failures return 400 with `{"error": first issue message}`. Success returns 200.

| Route | Schema |
|---|---|
| `/oauth/authorize-url` | `claudeCodeOAuthAuthorizeUrlBody`, equivalent to `oauthAuthorizeUrlBody` |
| `/oauth/exchange` | `claudeCodeOAuthExchangeBody` |
| `/oauth/refresh` | `claudeCodeOAuthRefreshBody`, equivalent to `recordOnlyBody` |
| `/setup-token/authorize-url` | `claudeCodeSetupTokenAuthorizeUrlBody`, equivalent to `oauthAuthorizeUrlBody` |
| `/setup-token/exchange` | `claudeCodeSetupTokenExchangeBody`: `{record, callback: oauthCallbackSchema}` |
| `/probe` | `claudeCodeProbeBody`, equivalent to `recordOnlyBody` |

`oauthCallbackSchema` contains `{code, verifier, state}`, all nonempty strings.

`claudeCodeOAuthExchangeBody` includes `record` and optional `credentials_json` (nonempty string) and `callback`. Supply exactly one of the two optional fields or receive `Provide exactly one of credentials_json or callback`.

Every route calls `deps.fullUpstreamActionError(user, record.id)` first. For a non-null result, return `{"error"}` with its status.

Routes requiring network access obtain a fetcher through `resolveControlPlaneFetcher({override: record.proxy_fallback_list, upstreamId: nonempty record.id, runtimeLocation})`. Failure returns 400 with message `upstreamErrorMessage(error)`. An unsaved proxy list in the request takes precedence over the stored list.

### authorize-url

Both routes return `{authorize_url: buildClaudeCodeAuthorizeUrl({state, codeChallenge: challenge, kind})}` with kinds `oauth` and `setup-token` respectively. Skip the `record.kind` check. The dashboard stores the PKCE verifier.

### exchange

`/oauth/exchange` and `/setup-token/exchange` follow the same steps:

1. If `record.kind` differs from `claude-code`, return 400 with `Upstream is not a Claude Code upstream`.
2. Resolve the fetcher.
3. Import from `credentials_json`, `callback`, or a setup token callback. Any failure (including 429) returns 400 with message `upstreamErrorMessage(error)`.
4. If `record.id` is nonempty, read storage. Return 404 with `Upstream not found` for a missing record or 400 for a kind mismatch (as in step 1). Replace the entire credential with the new config and state, update `updatedAt`, and save through `deps.saveUpstream({previous, next, refreshContext: {runtimeLocation, scheduler}})`.
5. Return `{patch: {config, state}}` including the credential. If `record.id` is empty, return without writing.

The stored record is checked only after import, so a 404 means the authorization code has already been consumed.

### /oauth/refresh

In order:

| Condition | Response |
|---|---|
| Kind mismatch | 400 as above |
| Empty `record.id` | 400 `refresh requires a persisted upstream` |
| `record.state` validation failure | 500 |
| Account state differs from `active` | 400 `Claude Code upstream is {state}; re-run OAuth exchange to recover` |
| Account is `setup-token` | 400 `Setup-token credentials cannot be refreshed; re-run setup-token exchange to rotate` |
| Fetcher resolution failure | 400 |

These checks use the request state. Then pass `force: true` to `ensureClaudeCodeAccessToken`, which uses stored state:

| Result | Response |
|---|---|
| `ClaudeCodeOAuthSessionTerminatedError` | 400 `Claude Code refresh failed: {upstreamMessage}. Re-run OAuth exchange to recover.` |
| Other failures, including 429 and missing records | 502 with the original message |
| Success | Reread storage and return `{patch: {state}}`. If missing, return 404 with `Upstream not found` |

If the stored account has a fresh setup token, send no request and return 200 with the stored state.

### /probe

1. For a kind mismatch, return 400 with `Quota probe is only supported for claude-code upstreams`.
2. Resolve the fetcher.
3. Obtain an access token:
   - If `record.id` is nonempty, call `ensureClaudeCodeAccessToken` to read stored state and refresh if necessary.
   - If empty, read `record.state`. If the token is absent, return 400 with `Draft account has no fresh access token; run OAuth refresh first` without logging. Skip expiry checks.
   - On failure, return 503 with `Claude Code refresh failed: {upstreamMessage}` for terminal errors or 502 with the original message for other errors (including invalid `record.state`).
4. Call `fetchClaudeCodeUsageProbe`. Failure returns 502 with the original message.
5. Call `mergeClaudeCodeUsageProbe(readClaudeCodeUpstreamState(record.state), probe)` using the request state as the base. Invalid state returns 500 before any storage write.
6. If `record.id` is nonempty, call `persistClaudeCodeUsageProbe` using stored state as the base.
7. Return `{fetched_at, body, patch: {state: result of step 5}}` with `body` containing the upstream content.

On failure in step 3 or 4, call `logInfo("claude_code_admin_action", {upstream_id, action: "quota_probe", actor: user ID, outcome: "error", error: original error message})`. On success, log the same event before returning, setting `outcome` to `ok` and omitting `error`.
