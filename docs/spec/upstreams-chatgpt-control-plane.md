# upstreams/chatgpt/control-plane

Covers `control-plane/src/index.ts` and `routes.ts`. See `upstreams-core-control-plane.md` for schemas and helpers and `upstreams-chatgpt-auth.md` for import and refresh.

Each item in `controlPlaneRoutes.json` represents one request with `route`, `body`, `stored` (stored record, absent by default), `exchanges`, and `accessError` (return value of `fullUpstreamActionError`). `result` is `{status, body}`. For 500, record only the error's `name` and `message`. `requests` lists upstream requests. `storedAfter` contains the resulting `config`, `state`, and `updatedAt`. `calls` records the call sequence: `access`, `getById`, `saveState`, `saveUpstream` (including runtime location), `metric`, `log`.

## 1. chatgptControlPlaneRegistration

Kind `chatgpt`. In `createBodyFields`, `config` accepts any value and `state` is optional and accepts any value. The methods below perform validation.

| Method | Behavior |
|---|---|
| `normalizeConfig(record)` | Call `assertChatGPTUpstreamRecord` and return the original config |
| `mergeConfigPatch(existing, patch)` | Validate existing, then call `patchChatGPTIdentityMetadata` |
| `validateCreateState(raw)` | Treat undefined as null and return after `assertChatGPTUpstreamState` |
| `normalizeImportState(raw)` | For missing or null input, throw `Error` with message `chatgpt upstream is missing state — re-export with current code`. Otherwise validate and return |
| `serializeRedacted(base, upstream)` | Full config. Each state account contains `chatgptAccountId`, `state`, `state_message?`, `state_updated_at`, `refresh_token_set`, and `accessToken` (null or `{expiresAt, refreshedAt}`) |
| `serializeFull(base, upstream)` | Deep copies of config and state |
| `serializeBlueprint(base)` | Both config and state are `{accounts: []}` |
| `projectResponse(record, {includeQuota})` | If `includeQuota` is false, use `{}`, otherwise `{chatgpt_quota: getChatGPTQuota(…)}` |
| `createRoutes` | `createChatGPTControlPlaneRoutes` |

`serializeRedacted` requires the `accessToken` key. Older records missing this key throw `TypeError` with message `Cannot read properties of undefined (reading 'expiresAt')`.

## 2. Routes

All routes mount under `/api/upstreams/chatgpt` and accept POST with a JSON body. Schema validation failures return 400 with `{"error": first issue message}`. Success returns 200.

All routes except preview call `deps.fullUpstreamActionError(user, record.id)` first. For a non-null result, return `{"error"}` with its status.

| Route | Schema |
|---|---|
| `/import/preview` | `chatgptImportPreviewBody`: `{raw_json: nonempty string}` |
| `/import/exchange` | `chatgptImportExchangeBody` |
| `/oauth/authorize-url` | `chatgptOAuthAuthorizeUrlBody`, equivalent to `oauthAuthorizeUrlBody` |
| `/oauth/refresh` | `chatgptOAuthRefreshBody`, equivalent to `recordOnlyBody` |
| `/reset-credits` | `chatgptRateLimitResetCreditsBody`, equivalent to `recordOnlyBody` |
| `/reset-credits/consume` | `chatgptRateLimitResetConsumeBody`: `{record, credit_id: nonempty, idempotency_key: nonempty}` |

`chatgptImportExchangeBody` requires `record`. Optional fields are `json` (nonempty `raw_json` and nonnegative integer `source_index`), `callback` (nonempty `code` and `verifier`), and `manual` (nonempty `access_token`, optional strings or null for `refresh_token`, `id_token`, `account_id`, `email`, `plan_type`, and optional number, string, or null for `expires_at`). Supply exactly one of the three sources or receive `Provide exactly one of json, callback, or manual`.

### /import/preview

Return `{candidates: previewChatGPTJson(raw_json)}` or 400 on error. Skip upstream permission checks and writes.

### /oauth/authorize-url

Return `{authorize_url}`. The dashboard stores the PKCE verifier. The server receives only the challenge and state.

### /import/exchange

1. If `record.kind` differs from `chatgpt`, return 400 with `Upstream is not a ChatGPT upstream`.
2. Import from the selected source. Only callbacks require network access, so resolve the fetcher only then. Set `override` to `record.proxy_fallback_list` and `upstreamId` to the nonempty `record.id`. Any failure returns 400 with message `upstreamErrorMessage(error)`.
3. If `record.id` is nonempty, read from storage. Return 404 with `Upstream not found` for a missing record or 400 for a kind mismatch. Replace the entire credential with the new config and state, update `updatedAt`, and save through `deps.saveUpstream({previous, next, refreshContext: {runtimeLocation, scheduler}})`.
4. Return `{patch: {config, state}}` including the credential.

### /oauth/refresh

Check in order. A kind mismatch returns 400 as above. Empty `record.id` returns 400 with `refresh requires a persisted upstream`. Failure of `assertChatGPTUpstreamState(record.state)` returns 500. An account whose state differs from `active` returns 400 with `ChatGPT upstream is {state}; re-run OAuth exchange to recover`. Fetcher resolution failure returns 400.

Once a control-plane token exchange starts, a client disconnect does not cancel it. The 15-second refresh timeout ends the caller’s wait. A late token response or an in-progress save can still update the account. On a late `invalid_grant`, the refresh checks for a concurrent rotation and can retry once with the new refresh token if the access token is stale. The callback exchange has no refresh timer.

Check status against the request state and refresh using stored state. Force refresh and tolerate a missing account when writing back the refresh token.

| Failure | Response |
|---|---|
| `ChatGPTOAuthSessionTerminatedError` | Write `refresh_failed` and return 400 with `ChatGPT refresh failed: {message}. Re-run OAuth exchange to recover.` |
| `ChatGPTAccessOnlyCredentialError` | 400 with the original message |
| Other (including 429) | 502 |

On success, reread storage and return `{patch: {state}}` or 404 if missing. Avoid 401 because the dashboard interprets it as logout.

### reset credits

`chatgptActionAccess({record, request})` obtains `{accessToken, accountId, fetcher}` and reports failures as `ChatGPTActionError(status, message)`:

| Condition in evaluation order | Status and message |
|---|---|
| Request kind mismatch | 400 `Upstream is not a ChatGPT upstream` |
| Empty ID | 400 `ChatGPT reset credits require a persisted upstream` |
| Missing stored record | 404 `Upstream not found` |
| Stored kind mismatch | 400 as in the first row |
| Account does not match config | 400 `Configured ChatGPT account is missing from stored state` |
| Account state differs from `active` | 400 `ChatGPT upstream is {state}; re-run OAuth exchange to recover` |
| Fetcher resolution failure | 400 |
| Terminal token refresh error | Write `refresh_failed` and return 400 with the same message as `/oauth/refresh` |
| Other token refresh failure | 502 |

The last two cases come from `ensureChatGPTControlPlaneAccessToken`. Config and state validation failures are ordinary errors. `actionFailure(error)` maps `ChatGPTActionError` to its own status and everything else to 502.

`withChatGPTResetAccess({access, operation, upstreamId})` invalidates the current token if the operation fails with `ChatGPTRateLimitResetRequestError` carrying status 401. Use another retained token or acquire a new one and repeat the operation once. Other failures do not trigger retries. Store the updated token in access for subsequent calls. A 401 means the operation did not run, so retrying with the same idempotency key is safe.

`/reset-credits` returns `{reset_credits}` and uses `actionFailure` on failure. Pass the request signal to upstream calls.

`/reset-credits/consume`:

1. Obtain access, using `actionFailure` on failure.
2. Run consume. Any failure returns 502.
3. If the outcome code is `reset` or `already_redeemed`, call `clearChatGPTQuota`.
4. Reload the credits list.
5. Return `{outcome, reset_credits, refresh_error}`. Failures in steps 3 and 4 leave the status unchanged. Join messages with `; ` to form `refresh_error`. If the list read fails, `reset_credits` is null.
