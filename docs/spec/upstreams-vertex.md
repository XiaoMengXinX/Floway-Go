# upstreams/vertex

Google Vertex AI supports `upstreams/vertex/{shared,runtime,control-plane}`. Credentials are ADC JSON documents. `authorized_user` exchanges a refresh token for an access token. `service_account` exchanges a JWT signed with a private key. Operators configure all models manually. There is no model discovery, scheduling or dedicated routing.

`src/index.ts` only re-exports symbols.

Dependencies

- `upstreams/core/runtime`: stage, `rawError`, `transportError`, `abortedError`, `isUnauthorizedOperationResponse` (`upstreams-core-stages.md`), `parseBufferedHttpBody`, `formatBufferedBodySnippet` (`upstreams-core-http.md`), `createOAuthFlightRegistry` (`upstreams-core-services.md`).
- `upstreams/core/shared`: `modelsField`, `publicModelId`, `kindForEndpoints`, `resolveEffectiveOptions`, `createSnapshotConfigReader`, `requireDecisionTarget`.
- `upstreams/core/control-plane`: `defineUpstreamControlPlaneRegistration`, `upstreamModelSchema`, `cloneValue`, `hasSecret`.
- `libs`: `isFailoverTransportError`, `decodeForgivingBase64`, `encodeBase64url`, `serializeDecisionRequest`, `setHeader`, `headersFromWebHeaders`, `secret`, `compose`, `defineStep`.

JavaScript behavior used here includes WHATWG `URL` parsing, `URLSearchParams` form encoding, `encodeURIComponent`, the whitespace sets of `trim` and `\s`, native `JSON.parse` error text, `JSON.stringify`, object spread key order (see the opening of `upstreams-ollama.md`) and WebCrypto `DataError`.

## 1. Vectors

See `internal/upstreams/vertex/testdata/vectors/` for the vectors and section 1 of `upstreams-ollama.md` for their format.

- The private key was generated solely for these vectors. Its public key is in `constants.json` under `test public key` (SPKI PEM). RS256 signatures are deterministic, allowing byte-for-byte request body comparisons.
- In `calls-acquireVertexAccessToken.json` and `calls-invalidateVertexAccessToken.json`, `input.credentials` contains JSON text passed through `parseVertexCredentials` first. `version` defaults to 1. `detach: false` omits `detach`. `onPersistError: true` supplies the callback and records calls as `["onPersistError", error]`. `lease.invalidate` calls `invalidate` on the latest lease for that upstream.
- `scenario-authenticate-request.json` covers authentication using pipeline `geminiGenerateContent` throughout. Other `scenario-<op>.json` use persisted tokens.
- In scenario `aborted during the exchange`, the detached token exchange keeps waiting after the caller leaves until the 15-second flight timeout. Go tests should allow a shorter timeout.
- For `DataError` compare only name and message, ignoring cause.

## 2. shared/model-id.ts

Model IDs are bare IDs or `publisher/model`.

| Symbol | Behavior |
|---|---|
| `VERTEX_GENERATION_ENDPOINT_KEYS` | `openaiChatCompletions`, `anthropicMessages`, `geminiGenerateContent` |
| `VERTEX_ENDPOINT_KEYS`, `VERTEX_ENDPOINT_SET` | The three entries above plus `decision`. The latter is a set with the same contents |
| `isVertexEndpointKey(key)` | Test set membership |
| `splitVertexModelId(id)` | Split at the first `/` and return `{publisher, model}`. Without `/` the publisher is undefined. Do not trim |
| `isValidParts({publisher, model})` | The publisher, if present, and model must be nonempty after trimming. The model must exclude `/` |
| `isValidVertexModelId(id)` | Apply `isValidParts` after splitting |
| `assertVertexModelId(id)` | Return the split result or throw `Error`: `Vertex model id {id} must be a bare model id or publisher/model` for invalid input |
| `isAnthropicVertexModelId(id)` | Valid with publisher undefined or `anthropic` |
| `assertAnthropicPublisher(id)` | First run `assertVertexModelId`. For other publishers throw `Error`: `Vertex model {id} is published by {publisher}, not anthropic, so it has no Anthropic Messages surface`. Return the model without its publisher |

`assertVertexManualModel({upstreamModelId, kind, endpoints})` checks in order and throws `Error`. `{id}` represents the original ID.

| Condition | Message |
|---|---|
| Invalid ID | Same as `assertVertexModelId` |
| Unsupported endpoint | `model {id} declares {joined with ", " in key order}; Vertex AI serves only openaiChatCompletions, anthropicMessages, geminiGenerateContent, decision` |
| Decision kind with endpoints other than exactly one `decision` | `decision model {id} must declare the decision endpoint alone` |
| Decision kind with a publisher | `decision model {id} must be a bare model id` |
| Other decision models | Pass |
| Kind other than generation at this point | `model {id} has kind {kind}; Vertex AI serves only generation and decision models` |
| Includes endpoint `decision` | `generation model {id} declares decision; only a decision model declares the decision endpoint` |
| Includes `anthropicMessages` | Also run `assertAnthropicPublisher(id)` |

## 3. runtime/config.ts

`VertexUpstreamConfig`:

| Field | Meaning |
|---|---|
| `projectId` | Resource path project, also used for billing when `authorized_user` lacks `quota_project_id` |
| `location` | `global`, multi-region or region |
| `credentials` | Trimmed original ADC JSON |

`parseVertexUpstreamConfig(value)` returns `{config, credentials}` where the latter field holds parsed `VertexCredentials`. Checks run in order and throw `Error`. Messages below omit the prefix `Malformed vertex upstream config: `.

| Order | Condition | Message |
|---|---|---|
| 1 | Value is not an object | `config must be an object` |
| 2 | Empty credentials | `credentials is required` |
| 3 | Invalid credentials | See section 4 |
| 4 | Empty location | `location is required` |
| 5 | Location fails to match `LOCATION` | `location {location} is not a Vertex AI location` |
| 6 | Empty projectId and credentials provide no project | `projectId is required when the credentials name no project` |
| 7 | projectId fails to match `PROJECT_ID` | `projectId {projectId} is not a Google Cloud project id` |

All three fields pass through `optionalTrimmedString(value, label)`. Undefined or blank input returns undefined. Non-strings (including null) produce `{label} must be a string`. Otherwise return the trimmed value. A missing projectId defaults to `credentialsProjectId(credentials)`, which remains untrimmed and must also pass step 7.

| Constant | Value |
|---|---|
| `PROJECT_ID` | `/^(?:[a-z0-9.-]+:)?[a-z][a-z0-9-]{4,28}[a-z0-9]$/` |
| `LOCATION` | `/^[a-z][a-z0-9-]*[a-z0-9]$/` |

| Symbol | Behavior |
|---|---|
| `parseVertexUpstreamRecord(record)` | On kind mismatch throw `Error`: `Expected vertex upstream record, got {kind}`. Return `{record: shallow copy with parsed config, credentials}` |
| `assertVertexUpstreamRecord(record)` | Return only the record above |
| `parseVertexUpstreamSnapshot` | `createSnapshotConfigReader("vertex", parseVertexUpstreamConfig)`, with `TypeError` on kind mismatch |
| `vertexStateSurvivesConfigChange(previous, next)` | Parse previous and return true if its `credentials` matches `next.credentials` textually. The next config is already normalized and needs no parsing |

`validateVertexManualModels(value)` uses the same prefix.

1. Run `modelsField(value, "vertex")`. Undefined and null also trigger the non-array error.
2. Empty array: `models must be a non-empty array`.
3. Any decision entry with `decisionTarget`: `decision target is not configurable on this upstream`.
4. Run `assertVertexManualModel` on each entry. On failure rethrow with the prefix and the original error as cause.

## 4. runtime/credentials.ts credential documents

`VertexCredentials`:

| `type` | Fields (JSON keys in parentheses) |
|---|---|
| `authorized_user` | `clientId` (`client_id`), `clientSecret` (`client_secret`), `refreshToken` (`refresh_token`), `quotaProjectId?` (`quota_project_id`), `tokenUri` (`token_uri`) |
| `service_account` | `clientEmail` (`client_email`), `privateKey` (`private_key`), `privateKeyId?` (`private_key_id`), `projectId?` (`project_id`), `tokenUri` |

`parseVertexCredentials(raw)` throws `Error` with prefix `Malformed {LABEL}: `. `LABEL` is `vertex upstream config: credentials`.

1. Invalid JSON: `must be the JSON document of application_default_credentials.json` with cause `SyntaxError`.
2. Non-object: `must be a JSON object`.
3. If `universe_domain` is present and differs from `DEFAULT_UNIVERSE_DOMAIN` (`googleapis.com`), report `universe_domain {value} is not supported`.
4. Read fields by `type` and throw on the first error.
   - `authorized_user`: `quota_project_id`, `client_id`, `client_secret`, `refresh_token`, `token_uri`.
   - `service_account`: `private_key`, PEM check, `private_key_id`, `project_id`, `client_email`, `token_uri`.
5. Other types: `type must be authorized_user or service_account, got {original string or typeof for non-strings}`. Missing gives `undefined` and null gives `object`.

| Function | Behavior |
|---|---|
| `requiredString(document, field)` | Return the original string if nonempty after trimming, otherwise `{field} must be a non-empty string` |
| `optionalString(document, field)` | Undefined, null and empty strings return undefined. Non-strings produce `{field} must be a string`. Return the original value even for whitespace-only strings |
| `tokenUriField(document)` | Default to `GOOGLE_TOKEN_URI`. URL parse failure produces `token_uri must be a Google OAuth token endpoint` with cause. `origin + pathname` must belong to `ALLOWED_GOOGLE_TOKEN_URIS` and both `search` and `hash` must be empty, otherwise `token_uri {original value} is not an allowed Google OAuth token endpoint`. Return normalized `origin + pathname` |

WHATWG parsing accepts and normalizes away surrounding whitespace, host case differences, `:443`, `/./`, userinfo and a lone trailing `?` or `#`.

For PEM validation, trimmed `private_key` must match `PKCS8_PEM`: `/^-----BEGIN PRIVATE KEY-----([\s\S]+?)-----END PRIVATE KEY-----\s*$/` and the capture must remain nonempty after whitespace removal, otherwise report `private_key must be a PKCS #8 PEM key`. Base64 and DER validation waits until signing, when invalid keys fail. Two consecutive PEM blocks also pass because the capture includes the intervening markers. `privateKey` retains its original value.

| Constant | Value |
|---|---|
| `GOOGLE_TOKEN_URI` | `https://oauth2.googleapis.com/token` |
| `ALLOWED_GOOGLE_TOKEN_URIS` | Previous entry plus `https://accounts.google.com/o/oauth2/token` |
| `CLOUD_PLATFORM_SCOPE` | `https://www.googleapis.com/auth/cloud-platform` |
| `JWT_LIFETIME_SECONDS` | 3600 |
| `REFRESH_SKEW_MS` | 300000 |
| `IN_PROCESS_TTL_MS` | 60000 |

- `credentialsProjectId(credentials)` gives `projectId` for service accounts and `quotaProjectId` for users.
- `credentialsRequestHeaders(credentials, projectId)` gives `[["x-goog-user-project", quotaProjectId ?? projectId]]` for users and `[]` for service accounts.
- `textEncoder` and `textDecoder` are shared UTF-8 codecs. Decoding is nonfatal and strips the BOM.

## 5. runtime/credentials.ts token exchange

`mintAccessToken(credentials, fetcher, signal?)`:

1. `now` reads the current time.
2. `tokenRequestBody(credentials, floor(now / 1000))`.
3. `POST {tokenUri}` with headers `content-type: application/x-www-form-urlencoded` and `accept: application/json` and a form-encoded text body. Pass the signal if present.
4. Read the entire response body before checking the following conditions.

| Condition | Result |
|---|---|
| Non-2xx | `VertexTokenExchangeError` |
| Invalid JSON | `Error`: `Google OAuth token exchange returned a non-JSON body (HTTP {status}): {text}` with cause `SyntaxError` |
| Non-object, `access_token` is not a nonempty string, or `expires_in` is not a positive finite number | `Error`: `Google OAuth token exchange returned invalid token payload: {text}` |
| Otherwise | `{token, expiresAt: now + expires_in * 1000}` where now is the time before the request |

Keep the full text.

`tokenRequestBody` uses a fixed field order and `URLSearchParams` encoding (leave `A-Z a-z 0-9 * - . _` unescaped, encode spaces as `+` and use uppercase `%XX` for the rest).

| Credentials | Fields |
|---|---|
| user | `grant_type=refresh_token`, `client_id`, `client_secret`, `refresh_token` |
| service account | `grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer`, `assertion` |

`serviceAccountAssertion(credentials, nowSeconds)` generates an RS256 JWT (RSASSA-PKCS1-v1_5, SHA-256). Each segment uses unpadded base64url. `base64UrlJson` emits JSON using `JSON.stringify` in fixed key order.

- Header: `{"alg":"RS256","typ":"JWT"}`. If `privateKeyId` exists, append `"kid"`.
- payload: `iss` (`clientEmail`), `scope` (`CLOUD_PLATFORM_SCOPE`), `aud` (`tokenUri`), `iat` (`nowSeconds`), `exp` (`nowSeconds + 3600`).

Strip whitespace from the PEM capture, apply `decodeForgivingBase64` and import as PKCS #8. Failures prevent the request.

| Case | Error |
|---|---|
| Invalid base64 or two PEM blocks | `SyntaxError`: `Found a character that cannot be part of a valid base64 string.` |
| Invalid or truncated DER | `DataError`: `Invalid keyData` |
| Non-RSA key | `DataError`: `Invalid key type` |

For `VertexTokenExchangeError(status, body, headers)`, `name` is `VertexTokenExchangeError` and the message is `Google OAuth token exchange failed with HTTP {status}: {formatBufferedBodySnippet(body)}`. `body` holds the result of `parseBufferedHttpBody(bytes, content-type)` and `headers` copies the response headers. There is no failover flag.

## 6. runtime/credentials.ts token cache

Two cache levels store tokens, an in-process `inProcessTokenCache` mapping upstream IDs to `{entry, cachedAt, version}` and the upstream state. `isAccessTokenFresh(entry)` is `expiresAt > now + 300000`.

`acquireVertexAccessToken({upstreamId, version, credentials, fetcher, repo, forceRefresh = false, signal?, detach?, onPersistError?})` returns a lease.

```
Non-forced, same in-memory version, unexpired, now - cachedAt < 60000 ► {token, false}
Otherwise enter single flight keyed by JSON.stringify([upstreamId, version, forceRefresh])
 ├─ Non-forced: read upstream record
 │    ├─ Missing ► Error "Vertex upstream {id} disappeared mid-token-refresh"
 │    ├─ Malformed state ► throw
 │    └─ Same version and unexpired persisted token ► cache in memory ► {token, false}
 └─ mintAccessToken ► cache in memory ► saveState ► {token, true}
```

- `oauthFlights` is this module's own `createOAuthFlightRegistry()` with a 15000 ms timeout. See `signal` and `detach` semantics in `upstreams-core-services.md`. With `detach`, concurrent callers share an exchange and one caller aborting leaves others unaffected. Without `detach` each call runs independently.
- Callers sharing a flight receive the same `freshlyMinted`.
- `cachedAt` records the memory write time, resetting even when loading a persisted token.
- Memory hits skip signal checks. A signal already aborted before the flight causes failure with its reason.
- `saveState` writes `{accessToken: entry}` only if the current version matches the requested version. Write failures leave the result unchanged. Call `onPersistError` with the error if available, otherwise warn with `Failed to persist Vertex access token for {id}:` and the error.
- Memory entries use the ID as key, so new versions overwrite older entries.

`createLease` creates the lease `{token, freshlyMinted, invalidate()}`. `invalidate` calls the following function with that token.

`invalidateVertexAccessToken({upstreamId, rejectedToken, repo})` deletes the memory entry if its token equals `rejectedToken`. Then `saveState` sets a matching persisted token to null and skips the write on mismatch. A late 401 therefore leaves newer tokens intact. This operation ignores version and propagates `saveState` failures directly.

## 7. runtime/state.ts

`VertexUpstreamState` is `{accessToken: {token, expiresAt} | null}`. `expiresAt` uses Unix milliseconds.

`readVertexUpstreamState(raw)` returns `{accessToken: null}` for null. Otherwise validate and return a new object. Errors are `TypeError`.

| Order | Condition | Message |
|---|---|---|
| 1 | Non-object (including undefined) | `VertexUpstreamState must be a plain object` |
| 2 | Keys outside `ALLOWED_STATE_KEYS` (`accessToken`) | `VertexUpstreamState has unexpected key '{key}'` |
| 3 | `accessToken` is neither null nor an object (including missing) | `VertexUpstreamState.accessToken must be a plain object` |
| 4 | Keys outside `ALLOWED_TOKEN_KEYS` (`token`, `expiresAt`) | `VertexUpstreamState.accessToken has unexpected key '{key}'` |
| 5 | Token is not a nonempty string | `VertexUpstreamState.accessToken.token must be a non-empty string` |
| 6 | expiresAt is not a finite number | `VertexUpstreamState.accessToken.expiresAt must be a finite number` |

Steps 3 through 6 run in `readVertexAccessTokenEntry`.

## 8. runtime/endpoints.ts

`vertexApiBaseUrl(location, version)`:

| location | base |
|---|---|
| `global` | `https://aiplatform.googleapis.com/{version}` |
| `us`, `eu` (`MULTI_REGIONS`) | `https://aiplatform.{location}.rep.googleapis.com/{version}` |
| Otherwise | `https://{location}-aiplatform.googleapis.com/{version}` |

`locationUrl(config, version = "v1")` is `{base}/projects/{projectId}/locations/{location}` with projectId unencoded. `modelPathSegment(model)` applies `encodeURIComponent` and converts `%40` back to `@`.

In the table L means `locationUrl(config)` and M means `modelPathSegment(model)`.

| Function | URL |
|---|---|
| `vertexGeminiUrl(config, id, action)` | `L/publishers/{encodeURIComponent(publisher ?? "google")}/models/M:{action}`, with `streamGenerateContent` additionally taking `?alt=sse` |
| `vertexAnthropicMessagesUrl(config, model)` | `L/publishers/anthropic/models/M:streamRawPredict` |
| `vertexAnthropicCountTokensUrl(config)` | `L/publishers/anthropic/models/count-tokens:rawPredict` |
| `vertexOpenAIChatCompletionsUrl(config)` | `L/endpoints/openapi/chat/completions` |
| `vertexDecisionsUrl(config)` | `locationUrl(config, "v1beta1")/decisions` |

`action` is `streamGenerateContent` or `countTokens`. A lone surrogate in the ID throws `URIError`: `URI malformed`.

## 9. runtime/pipelines/index.ts

`vertexPipelines` registers six operations. Pipeline names use `vertex:{slug}` and build stages use `vertex:{slug}:build-http-request` (created by `buildVertexHttpRequest`).

Stage order from outermost inward is build, `attachAnthropicBetaHeaderStage` (both Anthropic operations only), `vertexAuthenticateRequestStage`, `createDecodeProtocolResponseStage(op)`, `readHttpResponseStage` and `sendHttpStage`.

All use `POST`. `JSON_HEADERS` is `[["content-type", "application/json"]]` and accounts for all build headers. Client headers are never forwarded.

| op | url | JSON body |
|---|---|---|
| `openaiChatCompletions` | `vertexOpenAIChatCompletionsUrl` | `{...payload, stream: true, model: openAIModelField(id)}` |
| `anthropicMessages` | `vertexAnthropicMessagesUrl(config, M)` | `{...stripModelField(payload), anthropic_version, stream: true}` with the model only in the URL |
| `anthropicMessagesCountTokens` | `vertexAnthropicCountTokensUrl` | `{...payload, anthropic_version, model: M}` |
| `geminiGenerateContent` | `vertexGeminiUrl(…, "streamGenerateContent")` | Payload unchanged |
| `geminiGenerateContentCountTokens` | `vertexGeminiUrl(…, "countTokens")` | In order, `contents`, `systemInstruction`, `tools`, `generationConfig`. Omit missing fields, retain null and drop other fields |
| `decision` | `vertexDecisionsUrl` | `serializeDecisionRequest(requireDecisionTarget(model).protocol, id, payload)` |

- `id` is `model.upstreamModelId` and M is `assertAnthropicPublisher(id)`. Publisher errors throw during build before authentication or any request.
- `VERTEX_ANTHROPIC_VERSION` is `vertex-2023-10-16`, overriding `anthropic_version` in the payload.
- `openAIModelField(id)` defaults to `google/{id}` when publisher is missing, otherwise keep it unchanged.
- `stripModelField(payload)` returns a new object without key `model` and preserves the remaining order.

## 10. runtime/pipelines/stages/authenticate-request.ts

`vertexAuthenticateRequestStage` is a step named `vertex:authenticate-request`. Requests require `upstream` and `outbound.http.headers` and provide `outbound.http.headers`. Responses require `response`. The step may short-circuit with `response`. It wraps decode and therefore sees decoded results.

`attachAuthHeaders` applies `setHeader` in order to entries of `credentialsRequestHeaders` followed by `authorization` (Secret, `Bearer {token}`).

`acquireLease(upstream, credentials, scope, forceRefresh)` calls `acquireVertexAccessToken` with the snapshot ID and version, `services.http.fetcher(upstream)`, `services.repo` and `scope.signal`. `detach` goes through `scope.detach`. `onPersistError` logs warning `Failed to persist Vertex access token` with fields `{upstreamId, error}`. Token requests bypass capture and do not count toward `outbound.dialStartedAt`. Convert failures in order.

| Condition | Result |
|---|---|
| Aborted signal | `abortedError(signal, error)` |
| `VertexTokenExchangeError` | `rawError({status, headers: headersFromWebHeaders(headers)}, body)` retaining Google's status |
| `isFailoverTransportError` (including flight timeout) | `transportError(error)` without head |
| Other errors such as malformed responses, invalid keys or missing records | Throw |

Execution flow

```
Signal aborted ► aborted
Parse snapshot
acquireLease(force=false) ── failure ► short-circuit
next(attach auth headers)
 ├─ isUnauthorizedOperationResponse false ► return
 ├─ lease.freshlyMinted ► invalidate ► return this 401
 └─ Cached token:
      cancel first call
      signal aborted ► aborted
      invalidate
      signal aborted ► aborted
      acquireLease(force=true) ── failure ► short-circuit
      next(attach headers with new token)
      still 401 ► invalidate
      return second result
```

- Retry once only for HTTP 401 in `protocol` or `raw` form. A 401 body read failure, 403, 429 or any other status triggers neither retry nor token invalidation.
- Use HTTP status regardless of `code` in the error body.
- `invalidate` failures propagate directly.
- On retry attach headers again from the build result.
- Short-circuit responses lack `outbound.dialStartedAt`.

## 11. runtime/models.ts, defaults.ts and registration.ts

`projectVertexModels(record, manualModels)` validates the record before projecting each entry.

| Field | Value |
|---|---|
| `id`, `upstreamModelId` | `publicModelId(model)`, `model.upstreamModelId` |
| `limits` | Copy, defaulting to `{}` |
| `display_name`, `pricing` | Include when present, even if `display_name` is an empty string |
| `kind`, `endpoints` | Inferred from endpoints and configured value, respectively |
| `generation` | Only when configured for generation |
| `decisionTarget` | Always `{protocol: "gemini-decisions"}` for decision |
| `options` | `VERTEX_DEFAULT_OPTIONS` overlaid with record options then model options |
| `opaqueBlobCompatibilityScope` | Configured value, defaulting to `{bindToUpstream: true}` |

There are no built-in prices. Leave `owned_by`, `created` and `upstreamData` unset.

`VERTEX_DEFAULT_OPTIONS` and `OLLAMA_DEFAULT_OPTIONS` differ in only three fields. `openaiResponsesStore` is `preserve` and both `geminiGenerateContentWebSearch` and `geminiGenerateContentUrlContext` are `native`.

`vertexUpstreamRegistration` sets `kind` to `vertex`, `catalogMode` to `local-manual`, `pipelines` to `vertexPipelines` and `projectManualModels` to `projectVertexModels`. `getModels(record, {manualModels = []})` returns the same projection without making requests. Projection errors throw synchronously instead of rejecting a promise. Go treats both alike. There are no other optional members.

## 12. control-plane/index.ts

`vertexControlPlaneRegistration`:

| Member | Contents |
|---|---|
| `kind`, `runtime` | `vertex`, `vertexUpstreamRegistration` |
| `createBodyFields` | `config: vertexConfigSchema`, `manual_models: vertexManualModelsSchema` (required) |
| `normalizeConfig(record)` | `assertVertexUpstreamRecord(record).config` fills empty projectId from the credentials project |
| `stateSurvivesConfigChange` | `vertexStateSurvivesConfigChange`. Changing location or projectId preserves the token |
| `validateManualModels` | `validateVertexManualModels` |

There is no `createRoutes`.

- `vertexConfigSchema`: `projectId?` is a string, `location` a nonempty string and `credentials?` a string. Missing credentials pass schema validation and fail at `normalizeConfig`.
- `vertexManualModelsSchema`: array of `upstreamModelSchema` with at least one entry and message `manual_models must be a non-empty array`.

Serialization appends `kind`, `config`, `manual_models` and `state` after the base in order.

| Function | `config` | `manual_models` | `state` |
|---|---|---|---|
| `serializeRedacted` | `{projectId, location, credentialsSet}` | Deep copy | null or `{accessToken: null \| {expiresAt}}` without token |
| `serializeFull` | Deep copy of parsed config including credentials | Deep copy | null or full state including token |
| `serializeBlueprint` | `{projectId: "", location: "global", credentials: ""}` | `[]` | null |
