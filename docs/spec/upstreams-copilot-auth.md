# upstreams/copilot: credentials, state and authentication

This document introduces the GitHub Copilot upstream specifications. The remaining documents cover the following topics.

- [upstreams-copilot-models.md](upstreams-copilot-models.md): model catalog, variants, default options and pricing.
- [upstreams-copilot-quota.md](upstreams-copilot-quota.md): quota, seat, metrics, scheduled tasks and registration.
- [upstreams-copilot-pipelines.md](upstreams-copilot-pipelines.md): pipelines by operation.
- [upstreams-copilot-control-plane.md](upstreams-copilot-control-plane.md): management interfaces and dedicated routes.

Dependencies

- `upstreams/core`: `createSnapshotConfigReader`, `createOAuthFlightRegistry`, `formatBufferedBodySnippet`, `parseBufferedHttpBody`, `createBuildHttpRequestStage`, `abortedError`, `rawError`, `transportError`, `isUnauthorizedOperationResponse`, `UpstreamRuntimeRepo`.
- `libs/http`: `Fetcher`, `signalAbortReason`, `isFailoverTransportError`, `HTTP_TRANSPORT_FAILURE`.
- `libs/pipeline`: `secret`, `setHeader`, `deleteHeader`, `headersFromWebHeaders`, `defineStep`, `defineSpace`.
- npm package `oauth4webapi` 3.8.9. Section 6 covers all behavior used here.

JavaScript behavior includes the `trim` whitespace set, `toLowerCase`, `parseFloat`, `URLSearchParams` encoding, native `JSON.parse` error text and `Number.isSafeInteger`.

## 1. Client identity

Client identity constants and header construction come from `identity.go`. See the upstream client identity section of `docs/architecture.md` for rules.

| Constant | Value |
|---|---|
| `ClientID` | `Iv1.b507a08c87ecfe98` |
| `CopilotVersion` | `0.52.0` |
| `VSCodeVersion` | `1.124.2` |
| `EditorVersion` | `vscode/1.124.2` |
| `EditorPluginVersion` | `copilot-chat/0.52.0` |
| `UserAgent` | `GitHubCopilotChat/0.52.0` |
| `ClaudeAgentUserAgent` | `vscode_claude_code/2.1.112 (external, sdk-ts, agent-sdk/0.2.112)` |

Vectors use actual client IDs and versions. Random runtime UUIDs such as `editor-device-id`, `x-request-id` and `x-agent-task-id` appear as `<uuid:N>`.

## 2. Vectors

- `internal/upstreams/copilot/testdata/vectors/`: runtime.
- `internal/upstreams/copilot/shared/testdata/vectors/`: shared.
- `internal/upstreams/copilot/controlplane/testdata/vectors/`: control plane.

General conventions

- Random values use placeholders. `<uuid:N>` represents a UUID and `<random:N>` represents 16 random bytes in lowercase hex. Within a row identical placeholders represent identical values and distinct placeholders represent distinct values. Numbers have no further meaning.
- Errors may include `status`, `bodyText`, `cause`, `httpResponse` and `displayResponse`.
- `scenario-*.json` follows the format in `upstreams-core-scenarios.md`. `pipeline` names the operation. Each scenario starts with an empty in-process token cache. Simulate retry delays without waiting. The image processor stub returns UTF-8 text `webp:{width}x{height}:{input byte count}` or `webp:original:{input byte count}` for a null target.

Call vectors (files with `exchanges` and `trace`)

| Field | Meaning |
|---|---|
| `args` | Function data arguments. Tests supply the fetcher and repo |
| `row` | Stored upstream record. If absent use the record in `args`. True `removed` indicates deletion |
| `failSave`, `failMetric` | Failures of `saveState` and `recordUpstreamMetric` with messages `storage down` and `metrics down` respectively |
| `exchanges` | HTTP exchanges answered in order, `{response: {status, headers?, body}}` or `{error: {type?, message}}`. `headers` defaults to `content-type: application/json`. A string `body` is literal text, null means no body and other values represent JSON |
| `trace` | Ordered events `["http", {method, url, headers, body?}]`, `["repo.getUpstream", id]`, `["repo.saveState", id, new state or "unchanged" or "failed"]`, `["repo.metric", …]`, `["fetcher"]` |
| `waits` | Sequential retry delays in milliseconds |

The clock stays fixed at `1800000000000` unless `nowMs` overrides it.

Each row of `acquireCopilotToken.json` contains steps sharing cache and storage. `op` is `acquire`, `resolve` (`resolveCopilotToken`), `invalidate` or `clearInProcess`. `auth` overrides the default `{id: "up", version: 1, githubHost: "github.com", githubToken: " test-github-token "}`. `set` modifies the record before the step and `remove` deletes it. `aborted` indicates a pre-aborted signal. In an exchange `abort: true` aborts during the request and `rowDuring` modifies the record before the response.

`constants.json` records default options, registration fields and `ITEM_ID_EVENT_TYPES`.

## 3. github-host.ts

| Symbol | Behavior |
|---|---|
| `GITHUB_DOTCOM_HOST` | `github.com` |
| `GHE_TENANT_HOST` | `/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.ghe\.com$/` |
| `normalizeGitHubHost(value)` | Trim and lowercase. Return if equal to `github.com` or matching the expression above, otherwise throw `Error`: `GitHub host must be github.com or a tenant hostname ending in .ghe.com` |
| `githubWebOrigin(host)` | `https://{normalized host}` |
| `githubApiOrigin(host)` | For `github.com` use `https://api.github.com` and for tenants use `https://api.{host}` |

Lowercasing uses full Unicode mappings. For example U+212A becomes `k`.

## 4. config.ts

`CopilotUpstreamConfig`:

| Field | Type |
|---|---|
| `githubHost` | String, normalized host |
| `githubToken` | Nonempty trimmed string |
| `user` | `{login: string, avatar_url: string, name: string \| null, id: integer}` |

`parseCopilotUpstreamConfig(value, err)` validates in order, reporting the first error as `err(field, expected)`.

| field | expected | Condition |
|---|---|---|
| `config` | `an object` | Non-object |
| `githubHost` | `a string` | Non-string |
| `githubHost` | `github.com or a tenant hostname ending in .ghe.com` | `normalizeGitHubHost` fails |
| `githubToken` | `a string` | Non-string |
| `githubToken` | `a non-empty string` | Empty after trimming |
| `user` | `an object` | |
| `user.login`, `user.avatar_url` | `a string` | Empty strings allowed |
| `user.name` | `a string or null` | Missing also fails |
| `user.id` | `an integer` | Not a safe integer. Negative values are allowed |

Return a new object and drop unknown keys. Internal functions `isRecord`, `stringField`, `nonEmptyStringField`, `githubHostField`, `nullableStringField`, `integerField` and `copilotUserField` each implement a row. `malformedConfig(field, expected)` is `Error`: `Malformed copilot upstream config: {field} must be {expected}`.

| Function | Behavior |
|---|---|
| `assertCopilotUpstreamRecord(record)` | On kind mismatch report `Error`, `Expected copilot upstream record, got {kind}`. Return a shallow record copy with config parsed by `malformedConfig` |
| `parseCopilotConfigFromSnapshot(snapshot)` | `createSnapshotConfigReader("copilot", …)`. On kind mismatch use `TypeError` with the same text |

## 5. state.ts

`CopilotUpstreamState` resides in the upstream record's `state`. Separate paths write four slots independently.

| Slot | Contents |
|---|---|
| `knownModels` | `{fetchedAt, models: {id: {snapshot, lastSeenAt}}}` |
| `copilotToken` | `{token, expiresAt, baseUrl}` with `expiresAt` in Unix seconds and `baseUrl` as the data plane address |
| `quotaSnapshot` | `{fetchedAt, data}` with `fetchedAt` in milliseconds |
| `seat` | `{fetchedAt, data: {observed_at, plan, sku}}` |

Each slot may be null. Every write uses a `saveState` mutator that spreads current state and replaces only its own slot.

`emptyCopilotUpstreamState()` sets all four slots to null. `readCopilotUpstreamState(raw)` returns empty state for null or undefined. Otherwise run `assertCopilotUpstreamState(raw)` and return four slots with missing values set to null.

`assertCopilotUpstreamState(value)` throws `TypeError` on the first failure in this order.

| Object | Message |
|---|---|
| Non-object | `CopilotUpstreamState must be a plain object` |
| Unknown key | `CopilotUpstreamState has unexpected key '{key}'` |

Then check `knownModels`, `copilotToken`, `quotaSnapshot` and `seat` in order, skipping null and undefined. W means `CopilotUpstreamState.{slot}`.

| Check | Applies to | Message |
|---|---|---|
| Object | All | `W must be a plain object` |
| No unknown keys | All except `knownModels` | `W has unexpected key '{key}'` |
| `token` nonempty string | `copilotToken` | `W.token must be a non-empty string` |
| `expiresAt` finite | `copilotToken` | `W.expiresAt must be a finite number` |
| `baseUrl` nonempty string | `copilotToken` | `W.baseUrl must be a non-empty string` |
| `fetchedAt` finite | Other three slots | `W.fetchedAt must be a finite number` |
| `models` object | `knownModels` | `W.models must be a plain object` without checking individual entries |
| `data` object | `quotaSnapshot`, `seat` | `W.data must be a plain object` |
| `data.quotas` object | `quotaSnapshot` | `W.data.quotas must be a plain object` |
| Each quota is an object | `quotaSnapshot` | `W.data.quotas.{id} must be a plain object` |
| `entitlement` number, `unlimited` boolean | `quotaSnapshot` | `W.data.quotas.{id} must include numeric entitlement and boolean unlimited` |
| `assertCanonicalCopilotQuotaUnlimited` | `quotaSnapshot` | See quota specification |

`assertCopilotTokenEntry`, `assertCopilotKnownModels`, `assertCopilotQuotaSnapshotEntry` and `assertCopilotSeatEntry` implement the respective slot checks. Allowed keys come from `ALLOWED_STATE_KEYS_MAP`, `ALLOWED_TOKEN_KEYS_MAP`, `ALLOWED_QUOTA_SNAPSHOT_KEYS_MAP` and `ALLOWED_SEAT_KEYS_MAP`. Own-property checks classify `constructor` and `__proto__` as unknown. Report the first unknown key in JavaScript key order.

## 6. github-device-flow.ts

`GITHUB_CLIENT_ID` is `Iv1.b507a08c87ecfe98` and `GITHUB_SCOPES` is `read:user`. `githubAuthorizationServer(host)` supplies endpoints `{web origin}/login/device/code` and `{web origin}/login/oauth/access_token`. `GITHUB_CLIENT` is `{client_id: GITHUB_CLIENT_ID}`. `GITHUB_CLIENT_AUTH` indicates a public client sending only `client_id` in the form without a secret.

Both requests use `POST` with headers `accept: application/json`, `content-type: application/x-www-form-urlencoded;charset=UTF-8` and `user-agent: {USER_AGENT}` in order, `redirect: "manual"` and no signal. `oauthRequestOptions(fetcher)` selects the supplied fetcher. Form field order follows.

| Request | Body |
|---|---|
| device code | `scope=read%3Auser&client_id=Iv1.b507a08c87ecfe98` |
| token | `device_code=…&grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Adevice_code&client_id=Iv1.b507a08c87ecfe98` |

### Shared JSON response rules

- `readJson` parses the body as JSON. On failure, if the content type essence (lowercase without parameters) differs from `application/json` throw `"response" content-type must be application/json`, otherwise throw `failed to parse "response" body as JSON` with cause `SyntaxError`. Successful parses skip content type checks. Non-object results produce `"response" body must be a top level object`.
- Field F errors: non-string `"response" body "F" property must be a string`, empty `"response" body "F" property must not be empty`, non-finite or nonnumeric `… must be a number`, positive required `… must be a positive number`, nonnegative required `… must be a non-negative number`.
- For nonnumeric `expires_in` first apply `parseFloat` and write the result back. For example `"900.7x"` becomes 900.7 and null produces `must be a number`.

Unless specified otherwise these errors have name `OperationProcessingError`.

### startGitHubDeviceFlow(githubHost, fetcher)

1. Send the device code request.
2. For status outside 200–299 return `{ok: false, error: "GitHub error: {body text}"}`.
3. For status other than 200 process a parseable `WWW-Authenticate` challenge as in the next section, otherwise throw `"response" is not a conform Device Authorization Endpoint response (unexpected HTTP status code)`.
4. Run `readJson`. In order require nonempty strings `device_code`, `user_code` and `verification_uri`, nonnegative `expires_in`, optional nonempty string `verification_uri_complete` and optional positive number `interval`.
5. Missing `interval`: `Error`, `GitHub device authorization response missing interval`.
6. Return `{ok: true, data}` with the full body as data, retaining unknown fields.

### pollGitHubDeviceFlow(githubHost, deviceCode, fetcher)

Empty `deviceCode` throws `TypeError`: `"deviceCode" must not be empty` before sending a request.

`normalizeGitHubDeviceCodeErrorStatus(response)` treats a 200 response with a JSON object body and nonempty string `error` as status 400 for further processing. Leave other responses unchanged. GitHub returns device flow errors with status 200.

Then apply the following rules.

| Condition in order | Result |
|---|---|
| Non-200 with parseable `WWW-Authenticate` challenge | Throw `WWWAuthenticateChallengeError`: `server responded with a challenge in the WWW-Authenticate HTTP Header` |
| Status 400–499 with content type other than `application/json` | Throw `"response" content-type must be application/json` |
| Status 400–499 with object body and nonempty string `error` | Return the body |
| Other non-200 | Throw `"response" is not a conform Token Endpoint response (unexpected HTTP status code)` |
| 200 | Validate and return the body |

For 200 validate in order. Run `readJson`. Require nonempty strings `access_token` and `token_type`. Lowercase `token_type` in place. Require nonnegative `expires_in` if present and nonempty string `refresh_token` if present. If present `scope` must be a string or report `"response" body "scope" property must be a string`. Require nonempty string `id_token` if present. If `token_type` is neither `bearer` nor `dpop` throw `UnsupportedOperationError`: ``unsupported `token_type` value``.

GitHub omits `id_token`. Library JWT validation for nonempty `id_token` lies outside this specification. Go may return an error in this case.

### fetchGitHubUser(githubHost, githubToken, fetcher)

`GET {api origin}/user` uses headers from section 7. Non-2xx throws `Error`: `GitHub user lookup failed: {status} {body text}`. Return parsed JSON without validation or filtering.

## 7. auth.ts: headers

| Constant | Value |
|---|---|
| `COPILOT_VERSION`, `VSCODE_VERSION`, `EDITOR_VERSION`, `EDITOR_PLUGIN_VERSION` | See section 1 |
| `USER_AGENT`, `CLAUDE_AGENT_USER_AGENT` | See section 1 |
| `COPILOT_API_VERSION` | `2026-06-01` |
| `GITHUB_API_VERSION` | `2025-04-01` |
| `GITHUB_REST_API_VERSION` | `2022-11-28` |

`editorDeviceId` is a process-local UUID v4 generated lazily on the first call to `getEditorDeviceId()` and reused throughout the process.

`githubHeaders(token)` for `/copilot_internal/*` contains `authorization: token {token}`, `accept: application/json`, `user-agent: {USER_AGENT}`, `x-github-api-version: 2025-04-01` and `x-vscode-user-agent-library-version: electron-fetch` in order.

`githubUserHeaders(token)` for `/user` contains `accept: application/vnd.github+json`, `authorization: token {token}`, `user-agent: {USER_AGENT}`, `x-github-api-version: 2022-11-28` and `x-vscode-user-agent-library-version: electron-fetch` in order. `/user` accepts only publicly released version dates and cannot substitute for the preceding entry.

`buildCopilotIdentityHeaders({identity?, interactionType?, extraHeaders?})` supplies identity headers shared by all Copilot data plane requests in this order.

| Header | Value |
|---|---|
| `editor-version` | `vscode/1.124.2` |
| `editor-plugin-version` | `copilot-chat/0.52.0` |
| `editor-device-id` | `getEditorDeviceId()` |
| `user-agent` | When `identity` is `claude-code-proxy` use `{CLAUDE_AGENT_USER_AGENT}`, otherwise `{USER_AGENT}` |
| `x-github-api-version` | `2026-06-01` |
| `x-vscode-user-agent-library-version` | `electron-fetch` |
| `x-request-id` | Fresh UUID v4 per call |
| `x-agent-task-id` | Same as `x-request-id` |
| `copilot-integration-id` | `vscode-chat`, sent only when `identity` differs from `claude-code-proxy` |
| `openai-intent` | For `claude-code-proxy` use `messages-proxy`, for `model-access` use `model-access`, otherwise `conversation-agent` |
| `x-interaction-type` | For `claude-code-proxy` use `messages-proxy`, for `model-access` use `model-access`, otherwise `interactionType` defaulting to `conversation-agent` |

`identity` defaults to `vscode-chat`. Then process each entry of `extraHeaders` with `setHeader`, overwriting matching names.

`buildCopilotHeaders(token, options?)` serves the data plane, starting with `Authorization` (Secret, `Bearer {token}`) followed by `buildCopilotIdentityHeaders(options)`. Callers pass only `extraHeaders`. The apply-identity stage rewrites Claude Code proxy identity after build.

`buildCopilotModelAccessHeaders(token)` serves `/models`, starting with plain string `Authorization: Bearer {token}` followed by `buildCopilotIdentityHeaders({identity: "model-access"})`. Omit `content-type`.

## 8. auth.ts: token

Exchange the long-lived GitHub token for a short-lived Copilot token. `baseUrl` comes with the token and shares its lifetime.

### exchangeCopilotToken(githubHost, githubToken, fetcher, signal?)

Perform one exchange without caching or retries.

1. Empty after trimming: `Error`, `Copilot githubToken must be a non-empty string`.
2. `GET {api origin}/copilot_internal/v2/token` with headers `githubHeaders`.
3. Non-2xx: `CopilotTokenFetchError(head, body)` with body `parseBufferedHttpBody(bytes, content-type)`.
4. Subsequent failures are all `CopilotTokenResponseError`.

| Condition in order | Message |
|---|---|
| Invalid JSON | `Copilot token exchange returned invalid JSON` with cause `SyntaxError` |
| Non-object | `Copilot token exchange response must be a JSON object` |
| `token` is a non-string or blank after trimming | `Copilot token exchange response missing token` |
| `expires_at` is not a finite number | `Copilot token exchange response missing finite expires_at` |
| `endpoints` is a non-object or `endpoints.api` is a non-string or blank after trimming | `Copilot token exchange response missing endpoints.api` |

Return `{token, expiresAt, baseUrl}` with original untrimmed values.

`CopilotTokenFetchError` has message `Copilot token fetch failed: {status} {bodyText}`, `bodyText` set to `formatBufferedBodySnippet(body)` and fields `head`, `body`, `status` and `bodyText`. `isCopilotTokenFetchError` checks by type.

### acquireCopilotToken(auth, fetcher, repo, {signal?, detach?, log?})

`auth` is `{id, version, githubHost, githubToken}`. Return `{token, freshlyMinted}`.

```
Blank after trimming ► throw (same text as above)
In-process cache hit ► {token, false}
single flight, key = JSON.stringify([id, version])
 ├─ getById: null ► Error "Copilot upstream {id} disappeared mid-token-refresh"
 ├─ Same record version and valid stored token ► cache in process ► {token, false}
 └─ Exchange with retries ► cache in process ► persist ► {token, true}
```

- Validity (`isTokenValid`) requires a nonempty token and `expiresAt > floor(now / 1000) + 60`.
- In-process cache `inProcessTokenCache` stores `{version, entry, cachedAt}` by upstream ID. Hits require matching versions, a valid token and `now - cachedAt < 60000` (`IN_PROCESS_TTL_MS`). Hits leave `cachedAt` unchanged.
- If the record version differs from `auth.version` (`loadValidPersistedToken`), ignore the stored token and exchange again. Skip persistence if versions still differ at write time.
- `persistMintedTokenBestEffort`: if the mutator sees a version different from `auth.version` return original state. Otherwise spread current state and replace `copilotToken`. Storage failures only log warnings and leave results unchanged.
- When `readCopilotUpstreamState` throws for malformed state, reads fail directly and saves treat it as a storage failure.
- `tokenFlights` is a `createOAuthFlightRegistry()` with a 15-second timeout covering reads, retries and delays. Without `detach` concurrent calls run independently and the signal acts directly on the request. With `detach` individual caller aborts leave the flight unaffected.

### retryCopilotTokenFetch(fn, signal, log?)

Allow up to four attempts with successive delays of 1000, 2000 and 4000 ms (`TOKEN_MIN_TIMEOUT_MS`, `TOKEN_BACKOFF_FACTOR`, `TOKEN_MAX_RETRIES`). Fail immediately in the following cases.

1. Signal aborted: throw `signalAbortReason(signal)` in place of the original error.
2. `CopilotTokenFetchError` with status outside 500–599 (`isRetryableTokenFetchStatus`).
3. `CopilotTokenResponseError`.
4. `isNonRetryableTransportConfigError`: the error carries `HTTP_TRANSPORT_FAILURE` but does not qualify for failover.
5. Attempts exhausted: throw the last error.

Retry other errors including plain unmarked errors and `AbortError` when the signal remains active. Log warning `Retry {n}/3 after {milliseconds}ms: {message}` before each wait. On abort `sleepAbortable(ms, signal)` fails immediately with `signalAbortReason` and removes the timer and listener.

Ignore `Retry-After`. A 429 fails immediately.

### Other functions

| Function | Behavior |
|---|---|
| `invalidateCopilotToken(upstreamId, rejectedToken, repo)` | Delete the in-process token if equal to `rejectedToken`. Then run `saveState`, setting a matching stored token to null and otherwise returning original state. This preserves newer tokens acquired concurrently |
| `clearInProcessCopilotTokenCache()` | Clear the entire in-process cache |

## 9. pipelines/common/lib/auth.ts

`resolveCopilotToken(auth, fetcher, repo, signal, {detach?, log?})` converts failures to `OperationError`.

| Condition in order | Result |
|---|---|
| Pre-aborted signal | `abortedError(signal)` without reading storage |
| Success | `ok({token, freshlyMinted})` |
| Failure with aborted signal | `abortedError(signal, error)` |
| `CopilotTokenFetchError` | `rawError(head, body)` retaining status and all headers |
| Failover transport error including `OAuthRefreshTimeoutError` after 15 seconds | `transportError(error)` without head |
| Otherwise | Throw |

Other cases include malformed exchange responses, deleted records, malformed state and ordinary errors lacking a failover flag.

## 10. copilotAuthenticateRequestStage

Step named `copilot:authenticate-request`. `copilotAuthSpace` declares request key `copilot.auth` (token entry).

| Item | Contents |
|---|---|
| request needs | `upstream` |
| request provides | `copilot.auth` |
| response needs | `response` |
| shortCircuit | `response`, always a failure |
| services | `http.fetcher`, `repo` |

```
Signal aborted ► aborted
Parse config (throw on failure)
resolveCopilotToken ── failure ► short-circuit with that failure
 └─ next(with copilot.auth)
      ├─ Non-401 or newly exchanged token ► return response
      └─ 401 with cached token
           ► cancel first call
           ► return aborted if signal aborted
           ► invalidateCopilotToken
           ► return aborted if signal aborted
           ► resolveCopilotToken again, returning any failure
           ► next again, returning the result directly
```

- `isUnauthorizedOperationResponse` determines whether the response qualifies as a 401.
- `detach` uses `scope.detach`, so token refresh completes even after request cancellation.
- Token requests use `services.http.fetcher(upstream)` and the same proxy as the data plane but bypass `http.capture`.
- Retry at most once. Skip retries for 403, 429, 5xx and connection failures.
- Short-circuit responses lack `outbound.dialStartedAt`.
- Only later stages repeat. Earlier stages such as variant selection and image compression run once.

## 11. createCopilotBuildHttpRequestStage(op, build)

Wrapper around `createBuildHttpRequestStage` named `copilot:{slug}:build-http-request` with both `needs` and `consumes` set to `copilot.auth`. `build(input)` returns `{path, method, headers?, body}`. The final request follows.

- `url`: `{baseUrl}{path}` by direct concatenation.
- `headers`: `buildCopilotHeaders(token, {extraHeaders: headers without authorization})`. Client headers are never forwarded.
- `method` and `body` unchanged.
