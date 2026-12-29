# upstreams/claude-code credentials and OAuth

Covers `auth/oauth.ts`, `auth/identity.ts`, `auth/import.ts`, and `access-token.ts`. See [upstreams-claude-code.md](upstreams-claude-code.md) for vector formats, constants, logs, and state.

Dependencies include `upstreams-core-services.md` (`resolveOAuthAccessToken`, `OAuthTokenRateLimitError`), `upstreams-core-http.md` (`parseBufferedHttpBody`), `libs/pipeline` (`secret`, `headersFromWebHeaders`), and `libs/http` (`directFetcher`).

JavaScript behavior used here includes `JSON.parse` error text, `JSON.stringify`, `URLSearchParams` encoding, nonfatal `TextDecoder` decoding (strips the BOM), and UTF-16 slicing.

## 1. auth/oauth.ts

Both authorization flows (`ClaudeCodeOAuthFlowKind`) share the authorize URL, redirect URI, and token endpoint:

| kind | scope | Result |
|---|---|---|
| `oauth` | `CLAUDE_CODE_OAUTH_SCOPE` | Short-lived access token and rotating refresh token |
| `setup-token` | `CLAUDE_CODE_OAUTH_SETUP_TOKEN_SCOPE` | Access token valid for about a year without a refresh token |

`buildClaudeCodeAuthorizeUrl({state, codeChallenge, kind})` appends a query to `CLAUDE_CODE_AUTHORIZE_URL` with parameters in this order: `client_id`, `response_type=code`, `code=true`, `redirect_uri`, `scope`, `state`, `code_challenge`, `code_challenge_method=S256`. Use form encoding (spaces become `+`).

`ClaudeCodeOAuthSessionTerminatedError({code, message})` (`ClaudeCodeOAuthSessionTerminatedError.constructor`) sets the message to `Claude Code OAuth session terminated: {message}` and preserves `code` and `upstreamMessage` (original message). The credential is invalid and must be imported again. `code` is an OAuth error code, the stored account state, or `setup_token_expired`.

### claudeCodeTokenRequest(body, terminalCodes, fetcher, signal?)

`POST CLAUDE_CODE_OAUTH_TOKEN_URL` with headers `content-type: application/json` and `accept: application/json`, inserting the client identity header `user-agent` between them. The JSON body uses this key order:

| Function | Keys |
|---|---|
| `exchangeClaudeCodeAuthorizationCode({code, codeVerifier, state, kind, fetcher, signal?})` | `grant_type: "authorization_code"`, `code`, `client_id`, `redirect_uri`, `code_verifier`, `state`. For `setup-token` also include `expires_in: 31536000` |
| `refreshClaudeCodeAccessToken(refreshToken, fetcher, signal?)` | `grant_type: "refresh_token"`, `refresh_token`, `client_id` |

Send `state` or the upstream returns 400. Pass the signal to the fetcher only if supplied. Propagate fetcher failures directly.

Read the entire body, decode with `textDecoder` (nonfatal UTF-8), and parse. Treat empty text as `{}`. Use the parsed object or array as root, otherwise set root to null. Then proceed in order:

1. For status 429, use `OAuthTokenRateLimitError` with message `Claude Code OAuth /token returned 429: {message}`, set `status` to 429 and `body` to `parseBufferedHttpBody(raw bytes, content-type)`, take `retryAfter` from `retry-after` or null, and include all response headers regardless of JSON validity.
2. For invalid JSON, use `Error` with message `Claude Code OAuth /token returned {status} with non-JSON body: {first 256 code units}` and cause `SyntaxError`.
3. For non-2xx, throw `ClaudeCodeOAuthSessionTerminatedError({code, message})` if the code is nonempty and belongs to the terminal set. Otherwise use `Error` with message `Claude Code OAuth /token returned {status}: {message}`.
4. For 2xx, check the table in order and throw `Error` with prefix `Claude Code OAuth /token response`.

| Order | Condition | Suffix |
|---|---|---|
| 1 | Root is null | ` is not an object` (arrays pass this check) |
| 2 | `access_token` is not a nonempty string | ` missing access_token` |
| 3 | `expires_in` is not a finite number | ` missing expires_in` |
| 4 | `refresh_token` is present but is not a nonempty string (including null) | ` carries non-string refresh_token` |
| 5 | `scope` is not a string | ` missing scope`. Empty strings are valid |

Return `{access_token, expires_in, refresh_token?, scope}` and discard other fields.

`extractOAuthError(root, rawText)` returns `{code, message}`:

- If `error` is a string, use it as code. For an object (excluding arrays), read its string `code` as code and its string `message` as the nested message. With only `type`, code is null.
- For message, use the first string among `error_description`, `detail`, nested message, and code, falling back to the first 256 code units of the raw text. Empty strings count, so an empty `error_description` yields an empty message.

| Set | Contents |
|---|---|
| `EXCHANGE_TERMINAL_OAUTH_CODES` | `app_session_terminated` |
| `REFRESH_TERMINAL_OAUTH_CODES` | `app_session_terminated`, `invalid_grant`, `invalid_refresh_token`, `invalid_client`, `unauthorized_client`, `access_denied` |

During exchange, `invalid_grant` usually means the user pasted an expired callback. Reauthorization suffices, so this error is nonterminal.

## 2. auth/identity.ts

`fetchClaudeCodeIdentity(accessToken, fetcher = directFetcher)` uses `GET CLAUDE_CODE_PROFILE_URL` with headers `authorization: Bearer {accessToken}` and `accept: application/json`.

Read and parse the text, treating empty text as null. E denotes the body's `error` (both body and `error` must be objects, including arrays). Check in order:

| Condition | Result |
|---|---|
| Invalid JSON at any status | `Error`: `Claude Code /api/oauth/profile returned non-JSON body ({status})` with cause `SyntaxError` |
| Status 403 and `E.type` equal to `permission_error` | Degraded identity, described below |
| Other non-2xx | `Error`: `Claude Code /api/oauth/profile returned {status}: {E.message, otherwise first 256 code units of raw text}` |
| Non-object | `Error`: `Claude Code /api/oauth/profile response is not an object` |
| F is `account` and its value is not an object | `Error` with the text below |
| F is `account.uuid` and its value is not a nonempty string | As above |
| F is `account.email` and its value is not a nonempty string | As above |

The last three rows use message `Claude Code /api/oauth/profile response missing {F}` with one backtick on either side of F, for example:

```
Claude Code /api/oauth/profile response missing `account.uuid`
```

On success return `{email, accountUuid, organizationUuid, subscriptionType, rateLimitTier}`. Read the last three fields from `organization` using `uuid`, `organization_type`, and `rate_limit_tier` respectively. Use null for anything other than a nonempty string. If `organization` is absent, all three are null.

`deriveSubscriptionType(organizationType)`:

| Input | Result |
|---|---|
| null | null |
| `claude_max`, `claude_pro`, `claude_team`, `claude_enterprise` | `max`, `pro`, `team`, `enterprise` |
| Other | Return null and call `logWarn("claude_code_unknown_organization_type", {organization_type})` |

**Degraded identity**: Tokens without the `user:profile` scope (such as setup tokens) receive 403 but can still be imported. Set `accountUuid` to `deriveDegradedAccountUuid(accessToken)` and the other fields to null, then call `logWarn("claude_code_identity_degraded_fallback", {account_uuid, reason: "profile_403_missing_user_profile_scope"})`.

`deriveDegradedAccountUuid` takes the first 32 lowercase hex characters of SHA-256(UTF-8 token) and inserts hyphens in an 8-4-4-4-12 pattern, leaving UUID version and variant bits untouched.

## 3. auth/import.ts

All three entry points return `{config, state}` constructed by `buildClaudeCodeImportResult`. Config contains one account identity with fields in order: `email`, `accountUuid`, `organizationUuid`, `subscriptionType`, `rateLimitTier`. The account in state is `active` with `stateUpdatedAt` and `accessToken.refreshedAt` both set to now and both snapshots null. Account key order is `accountUuid`, `state`, `stateUpdatedAt`, `accessToken`, `quotaSnapshot`, `usageProbeSnapshot`, `tokenKind`, `refreshToken`.

| Function | Steps |
|---|---|
| `importClaudeCodeFromCallback({code, pkceVerifier, state, fetcher})` | Exchange using `oauth`. If the refresh token is missing, throw `Error` with message `Claude Code OAuth /token response missing refresh_token on full-scope exchange` before requesting the profile. Otherwise read identity |
| `importClaudeCodeFromSetupTokenCallback(same arguments as above)` | Exchange using `setup-token` and read identity (usually degraded). Ignore any refresh token in the response and set `refreshToken` to null |
| `importClaudeCodeFromCredentialsJson(rawJson, fetcher = directFetcher)` | See below |

For the first two, calculate `expiresAt` as `now + expires_in * 1000` after reading identity.

### importClaudeCodeFromCredentialsJson

Input is the full text of the CLI's `~/.claude/.credentials.json`. Check in order with J denoting `credentials.json.claudeAiOauth`:

| Condition | Error |
|---|---|
| Invalid JSON | `Error`: `credentials.json is not valid JSON` with cause `SyntaxError` |
| Non-object | `TypeError`: `credentials.json must be a JSON object` |
| `claudeAiOauth` is not an object | `TypeError`: ``credentials.json missing `claudeAiOauth` object`` |
| `accessToken`, then `refreshToken`, fails the nonempty string check (`pickNonEmptyString`) | `TypeError`: `J.{key} must be a non-empty string` |
| `expiresAt` is not a finite number | `TypeError`: `J.expiresAt must be a finite number (unix ms)` |
| `expiresAt < 1000000000000` | `TypeError`: `J.expiresAt looks like seconds, expected milliseconds` |

Then read identity with the supplied access token. If `subscriptionType` is one of the four known values and if `rateLimitTier` is a nonempty string, independently override the corresponding identity fields, including for degraded identity. Use the access token and `expiresAt` unchanged without checking expiry or refreshing. Set `tokenKind` to `oauth`.

## 4. access-token.ts

`REFRESH_SKEW_MS` is 300000. `isAccessTokenFresh(entry)` uses `expiresAt > now + 300000` for both kinds of `tokenKind`.

`toOAuthAccountState(account)`:

| Field | Value |
|---|---|
| `active` | `state === "active"` |
| `refreshToken` | For `oauth` use `refreshToken`, for `setup-token` use null |
| `accessToken` | `{entry, tokenKind}` or null if the token is absent |
| `accessTokenUsable` | Token exists and is fresh |

### acquireClaudeCodeAccessTokenLease(args)

`args` is `{upstreamId, repo, fetcher, force?, signal?, detach?, timeoutMs?, initialAccount?}`. Call `resolveOAuthAccessToken` with these arguments:

| Parameter | Value |
|---|---|
| `key` | `JSON.stringify(["claude-code", upstreamId])` |
| `force` | `args.force === true` |
| `loadAccount` | Use `initialAccount` on the first call if available, then read storage on every call. A missing record throws `Error` with message `Claude Code upstream {id} not found`. If the account is not `active`, throw `ClaudeCodeOAuthSessionTerminatedError({code: account state, message: stateMessage})` without another write |
| `loadForRecovery` | Read storage. Return null if the record is missing, the account is not `active`, or its kind is `setup-token` |
| `mint` | Call `refreshClaudeCodeAccessToken` with the flight signal. If the response lacks a refresh token, throw `Error` with message `Claude Code refresh response missing refresh_token` |
| `persist` | See below |
| `onUnrefreshable` | See below |
| `isRefreshRaceError` | `ClaudeCodeOAuthSessionTerminatedError` with code `invalid_grant` |
| `onRefreshRaceRecovered` | `logInfo("claude_code_refresh_race_recovered", {upstream_id, account_uuid, rotated_refresh_token_prefix})` with the first six code units of the new refresh token as the last field |
| `onRefreshError` | On `ClaudeCodeOAuthSessionTerminatedError`, call `persistTerminalState` with reason `oauth_refresh_failed`, message `upstreamMessage`, and oauthCode `code`. Skip writes for other errors |

`invalid_grant` may indicate that another process just rotated the refresh token, so reread storage first. Other terminal codes immediately invalidate the credential.

**persist** uses entry `{token, expiresAt: now + expires_in * 1000, refreshedAt: now}`. Save the new refresh token and entry together in one `saveState` write, taking other fields from storage at write time to preserve concurrent quota updates. If the stored account has switched to `setup-token`, return a state with unchanged contents while still returning the newly minted token to this caller. Propagate `saveState` failures directly. Then call `logInfo("claude_code_refresh_token_rotated", {upstream_id, account_uuid, expires_in_seconds, refreshed_at})` using the account read before refresh. The returned `tokenKind` is `oauth`.

**onUnrefreshable** (setup token) returns a fresh token with `freshlyMinted` set to false even under `force`. Otherwise call `persistTerminalState` with reason `setup_token_expired` and null oauthCode, then throw `ClaudeCodeOAuthSessionTerminatedError({code: "setup_token_expired", message})` with message `Setup token expired or absent; re-import to recover`. Treat tokens with less than five minutes remaining as expired.

**persistTerminalState**(repo, upstreamId, previousAccount, fields) writes `state: "refresh_failed"`, `stateMessage`, `stateUpdatedAt` (read the time once before writing), and `accessToken: null`, preserving the refresh token. It does not check whether the stored account was imported again, so accounts reimported during refresh are also marked failed. Then call `logWarn("claude_code_account_state_flip", {upstream_id, account_uuid, from_state, to_state: "refresh_failed", reason, oauth_code, message})` with the first two state fields taken from `previousAccount`.

An empty message writes an empty string to `stateMessage`. The resulting state fails validation and all reads fail with `… stateMessage must be a non-empty string on terminal state` until reimport.

Return `ClaudeCodeAccessTokenLease`:

| Field | Value |
|---|---|
| `entry`, `tokenKind`, `freshlyMinted` | |
| `authorizationHeader` | `Secret("Bearer {token}")` |
| `invalidate()` | For `oauth`, call `invalidateClaudeCodeAccessToken`. For `setup-token`, do nothing |

Concurrency: With `detach`, concurrent refreshes for the same upstream share one token request and a caller's abort affects only that caller. Without `detach`, each caller sends a separate request. `force` stays separate from ordinary refreshes. The default timeout is 15000 milliseconds.

`ensureClaudeCodeAccessToken(args)` returns `{entry, freshlyMinted}`.

`invalidateClaudeCodeAccessToken({upstreamId, repo, rejectedToken})` checks whether the account is `oauth` and the stored token equals `rejectedToken`. If so, set `accessToken` to null. Otherwise return the original reference without writing. This prevents a late 401 from clearing a new token obtained by another request.
