# upstreams/chatgpt credentials and OAuth

Covers `auth/jwt.ts`, `auth/oauth.ts`, `auth/credential.ts`, `auth/import.ts`, and `access-token.ts`. See `upstreams-chatgpt.md` for vector formats, constants, and state.

Dependencies include `upstreams-core-services.md` (`resolveOAuthAccessToken`, `OAuthTokenRateLimitError`), `parseBufferedHttpBody`, `UpstreamGoneError`, `libs/json` (`decodeCanonicalBase64url`), and `libs/pipeline` (`secret`, `headersFromWebHeaders`).

JavaScript behavior used here includes `JSON.parse` error text, `URLSearchParams` encoding, `Date.parse`, and nonfatal `TextDecoder` decoding (strips the BOM).

## 1. auth/jwt.ts

Decode only. Skip signature verification.

`decodeJwtPayload(token, label)` splits on `.`. Unless there are exactly three segments, throw `Error` with message `{label} must have 3 segments, got {n}`. Apply `decodeBase64UrlToUtf8` and `JSON.parse` to the second segment. On failure, throw `{label} payload is not base64url-encoded JSON` with the original error as the cause. For noncanonical base64url, the cause is `TypeError` with message `Invalid canonical Base64URL JWT segment`. If the result is not an object, throw `{label} payload is not an object`.

`parseChatGPTTokenClaims(token, label = "token")`:

| Field | Source |
|---|---|
| `email` | From `https://api.openai.com/profile`, use `email`, falling back to top-level `email` |
| `chatgptAccountId`, `chatgptUserId`, `planType` | From `https://api.openai.com/auth`, use `chatgpt_account_id`, `chatgpt_user_id`, and `chatgpt_plan_type` |
| `expiresAt` | `pickExpiry` multiplies `exp` by 1000 if it is a positive finite number |

`pickStringOptional` reads strings, returning null for nonstrings and empty strings. All missing values default to null.

| Function | Behavior |
|---|---|
| `tryParseChatGPTAccessTokenClaims(token)` | Use label `access_token` and return null on any failure |
| `parseChatGPTIdTokenPlanType(idToken)` | Use label `id_token`. Return undefined if the auth claim or plan is missing. Throw `id_token https://api.openai.com/auth claim is not an object` if auth is not an object and `id_token has malformed chatgpt_plan_type claim` if plan is not a nonempty string |

## 2. auth/oauth.ts

`buildChatGPTAuthorizeUrl({state, codeChallenge})` appends a query to `CHATGPT_AUTHORIZE_URL` with parameters in this order: `response_type=code`, `client_id`, `redirect_uri`, `scope`, `state`, `code_challenge`, `code_challenge_method=S256`, `id_token_add_organizations=true`, `codex_cli_simplified_flow=true`, `originator=codex_cli_rs`. Use form encoding (spaces become `+`).

`chatgptTokenExpiresAt(seconds)` evaluates to `now + seconds * 1000`.

`ChatGPTOAuthSessionTerminatedError({code, message})` sets the message to `ChatGPT OAuth session terminated: {message}` and preserves `code` and `upstreamMessage`. The refresh token is invalid and the credential must be imported again.

### chatgptTokenRequest(body, terminalCodes, fetcher, signal?)

`POST CHATGPT_OAUTH_TOKEN_URL` with headers `content-type: application/x-www-form-urlencoded`, `user-agent: codex-cli/0.91.0`, and `accept: application/json` in that order. Body parameter order:

| Flow | Parameters |
|---|---|
| `exchangeChatGPTAuthorizationCode({code, codeVerifier, fetcher, signal?})` | `grant_type=authorization_code`, `client_id`, `code`, `redirect_uri`, `code_verifier`. Omit `state` because sending it yields 400 |
| `refreshChatGPTAccessToken(refreshToken, fetcher, signal?)` | `grant_type=refresh_token`, `refresh_token`, `client_id`, `scope` |

Read the entire body, decode as nonfatal UTF-8 (`textDecoder`), and parse it. Treat an empty body as `{}`. For non-JSON bodies, retain only the raw text.

Non-2xx responses:

1. If `error` is a string, use it for both code and message. For an object, read its string fields `code` and `message`.
2. If the message is still missing, use top-level `detail`, then the first 256 code units of the raw text.
3. For status 429, use `OAuthTokenRateLimitError` with message `ChatGPT OAuth /token returned 429: {message}`, set `body` to `parseBufferedHttpBody(raw bytes, content-type)`, take `retryAfter` from `retry-after`, and include all response headers.
4. If the code belongs to the terminal set, use `ChatGPTOAuthSessionTerminatedError`.
5. Otherwise, use `Error`, `ChatGPT OAuth /token returned {status}: {message}`.

For 2xx, check in order and throw `Error` with prefix `ChatGPT OAuth /token response`. A non-object yields `is not an object` (arrays count as objects), followed by the checks for `missing access_token`, `missing refresh_token`, and `missing expires_in` (must be a finite number). Return `id_token` only for a nonempty string. An exchange missing `id_token` throws `… missing id_token`. A non-JSON 2xx response therefore yields `missing access_token`.

| Set | Contents |
|---|---|
| `EXCHANGE_TERMINAL_OAUTH_CODES` | `app_session_terminated` |
| `REFRESH_TERMINAL_OAUTH_CODES` | The preceding set plus `invalid_grant`, `invalid_refresh_token`, `invalid_client`, `unauthorized_client`, `access_denied` |

During exchange, `invalid_grant` usually means the user pasted an expired callback. Restarting PKCE suffices, so this error is nonterminal.

## 3. auth/credential.ts

`normalizeChatGPTCredential(input)` returns `{accessToken, refreshToken, expiresAt, identity}`:

1. Validate in order. For `access token` use `requireString`. For `refresh token`, `id token`, `ChatGPT account ID`, `email`, `ChatGPT user ID`, and `plan type` use `optionalString` (quoted strings are location labels).
2. For `normalizeExpiry(expiresAt)`, map undefined, null, and 0 to null. If the value is not a nonnegative finite number, throw `TypeError` with message `access token expiry must be a non-negative finite unix timestamp in milliseconds`.
3. Parse the ID token if present and propagate errors. Parse access token claims on a best-effort basis, using `EMPTY_CLAIMS` (all null) on failure.
4. If no explicit account ID is supplied and the tokens specify different account IDs, throw `Error` with message `id_token and access_token identify different ChatGPT accounts; provide the intended account ID explicitly`.
5. For each of the four identity fields, prefer the explicit value, then the ID token, then the access token. For `expiresAt` prefer the access token's `exp`, then the input value. Ignore the ID token's `exp`.

## 4. auth/import.ts

`buildChatGPTImportResult(credential, now)` returns `{config, state}`. The config contains a single account identity. Set state to `active`, both `state_updated_at` and `refreshedAt` to now, `openaiDeviceId` to a random UUID v4, and `quotaSnapshot` to null. Include `planType` and `planObservedAt: now` only when the plan is known.

| Function | Behavior |
|---|---|
| `importChatGPTFromManual(input)` | Map snake_case fields to `normalizeChatGPTCredential` and process `expires_at` with `parseSourceExpiry(value, "manual expires_at")` |
| `importChatGPTFromCallback({code, codeVerifier, fetcher})` | Normalize after exchange and calculate `expiresAt` from `expires_in` |
| `previewChatGPTJson(rawJson)` | List supported accounts without credentials. Each item is `{sourceIndex, name, email, chatgptAccountId, chatgptUserId, planType, renewable, expiresAt, issues}`. For accounts that fail parsing, the remaining fields are null or false and `issues` is `[error message]` |
| `importChatGPTFromJson(rawJson, sourceIndex)` | An index that is not a nonnegative integer yields `TypeError` with message `ChatGPT JSON source index must be a non-negative integer`. A missing index yields `ChatGPT JSON source index {i} does not exist`. An unsupported account yields `ChatGPT JSON source index {i} is not an OpenAI OAuth account` |

### parseChatGPTJsonSources(rawJson)

`parseJsonObject` throws `Error` with message `ChatGPT credential JSON is not valid JSON` (cause `SyntaxError`) for invalid JSON and `ChatGPT credential JSON root must be a JSON object` for a non-object.

Identify the structure by key presence (own properties):

| Key | Structure |
|---|---|
| `tokens` | Codex `auth.json`, one account at index 0 with name null |
| `credentials` | The root itself is an account with location label `ChatGPT JSON root` |
| `accounts` | Account array with location label `ChatGPT JSON accounts` |
| `data` is an object containing `accounts` | Account array with location label `ChatGPT JSON data.accounts` |

If none match, throw `TypeError` with message `ChatGPT credential JSON does not match a supported structure`. If more than one matches, throw `Error` with message `ChatGPT credential JSON is ambiguous: multiple supported structures are present`.

`parseAccountSources(value, W)` throws `W must be an array` for a non-array. Each item must be an object (`W[{i}] must be a JSON object`). The index is the original array position and remains unchanged after filtering.

`makeAccountSource` uses `name` if it is a nonempty string, otherwise null. Parse credentials only when needed. `isSupportedAccount` requires `platform` to be absent or equal to `openai` and `type` to be absent or equal to `oauth`. Both comparisons ignore case. Null counts as present.

`normalizeAuthJsonRoot(root)` uses prefix `Codex auth JSON` and reads `tokens.access_token` (required), `tokens.refresh_token`, `tokens.id_token`, `tokens.account_id ?? root.account_id` (location label `Codex auth JSON account_id`), and `tokens.expires_at`. If `tokens` is not an object, report `Codex auth JSON tokens must be a JSON object`.

`normalizeAccountRecord(account, W)` requires `W.credentials` to be an object. Read `access_token` (required), `refresh_token`, `id_token`, `chatgpt_account_id ?? account_id`, `email`, `chatgpt_user_id`, `plan_type`, and `expires_at`.

`parseSourceExpiry(value, where = "expires_at")` returns milliseconds or null:

| Input | Result |
|---|---|
| undefined, null, empty string, 0, `"0"` | null |
| Nonnegative finite number | Multiply by 1000 |
| String of digits | Seconds. Multiply by 1000 and throw `{where} must be a finite unix-seconds value` on overflow |
| Other strings | `Date.parse`, so `"1.5"` and `"-5"` parse as dates |
| Other | `TypeError`: `{where} must be a unix-seconds number or ISO 8601 string` |

`"00"` yields 0 rather than null.

## 5. access-token.ts

`REFRESH_SKEW_MS` is 300000.

| Function | Behavior |
|---|---|
| `isChatGPTAccessTokenUsable(entry, renewable)` | If `expiresAt` is null, return `!renewable`, otherwise `expiresAt > now + (renewable ? 300000 : 0)` |
| `chatgptPlanObservation(entry)` | Null if `planType` is absent, otherwise `{planType, observedAt: planObservedAt ?? refreshedAt}` |
| `observationTime(observation)` | Parse `observedAt`, using negative infinity for invalid values |
| `latestPlanObservation(first, second, fallback)` | Latest item by time, with ties going to the first |

`mergeChatGPTAccessTokenEntry(incoming, current, fallbackPlan)` keeps the current token fields if the current `refreshedAt` parses and the incoming timestamp is either unparseable or no later. Otherwise use the incoming token fields. Select the plan independently using the latest observation among incoming, current, and fallback. This prevents older plans from overwriting newer ones.

`persistAccessToken(options)` writes the merged result through `saveState` and returns the effective entry:

- Skip the write if the JSON text of the merged result matches the current value.
- If the account is missing, skip the write and report `console.warn`: `{where}: ChatGPT account {accountId} not found in upstream {upstreamId}`.
- On `UpstreamGoneError`, report `console.warn`: `{where}: ChatGPT upstream {upstreamId} disappeared mid-request` and still return the entry. Propagate other storage errors.
- `where` is `ensureChatGPTAccessToken`.

`invalidateChatGPTAccessToken(repo, upstreamId, accountId, expectedToken)` clears the stored token and returns null if it matches the expected token. For a different token, return its entry without writing. If already null, return null without writing. A missing account throws `Error` with message `invalidateChatGPTAccessToken: ChatGPT account {id} not found in upstream {upstreamId}`.

`mintChatGPTAccessToken(refreshToken, fetcher, persistRotation, signal?)`:

1. `refreshChatGPTAccessToken`.
2. Wait for `persistRotation(new refresh token)` to finish. The old token is already invalid, so write failures must surface.
3. If `id_token` is present, read the plan. Malformed data throws at this point, after the new refresh token has been saved.
4. Return the entry with `refreshedAt` set to the current time. Include `planType` and `planObservedAt` if a plan is available.

### resolveChatGPTAccessToken(repo, upstreamId, accountId, mint, force = false, options = {})

Call `resolveOAuthAccessToken`:

| Parameter | Value |
|---|---|
| `key` | `JSON.stringify(["chatgpt", upstreamId, accountId])` |
| `signal`, `detach`, `timeoutMs` | From options |
| `loadAccount` | Use `options.initialAccount` on the first call if available, then read from storage. `ChatGPT upstream {id} not found`, `ChatGPT account {accountId} not found in upstream {id}` |
| `loadForRecovery` | Read from storage, returning null if the record or account is missing |
| account state | Generated by `toOAuthAccountState` with `renewable` set to `refresh_token !== null` |
| `persist` | `persistAccessToken` with the pre-refresh entry's plan observation as fallback |
| `isRefreshRaceError` | `ChatGPTOAuthSessionTerminatedError` with code `invalid_grant` |
| `onRefreshRaceRecovered` | `console.info`: `ChatGPT refresh-race recovered for upstream {id} account {accountId}: sibling rotated, using their access token` |
| `onUnrefreshable` | Throw `ChatGPTAccessOnlyCredentialError`, as described below |

The caller handles terminal errors by writing `refresh_failed`.

| Conditions for `ChatGPTAccessOnlyCredentialError` in evaluation order | message |
|---|---|
| force | `ChatGPT access-only credentials cannot be refreshed; re-import the credential` |
| Token expired | `ChatGPT access token has expired and cannot be refreshed; re-import the credential` |
| Otherwise | `ChatGPT access-only credential has no usable access token; re-import the credential` |

`ensureChatGPTAccessToken(…)` returns the entry. `acquireChatGPTAccessTokenLease(…)` returns `{entry, freshlyMinted, authorizationHeader: Secret("Bearer {token}"), invalidateAndCheckSibling}`. The last member invalidates first, then returns the remaining token if usable under the renewable rules, otherwise null.
