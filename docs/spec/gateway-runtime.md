# gateway/runtime

Request authentication, JSON response encoding, request validation, runtime injection points, and Node process startup, background tasks, and shutdown. The corresponding Go directory is `internal/gateway/runtime`.

Related specifications include [gateway-dump.md](gateway-dump.md), [gateway-scheduled.md](gateway-scheduled.md), and [gateway-catalog.md](gateway-catalog.md). Section 9 describes the four packages.

Contents [1. Vectors](#1-vectors), [2. Process lifecycle](#2-process-lifecycle), [3. Injection points](#3-injection-points), [4. encoded-json-response.ts](#4-encoded-json-responsets), [5. middleware/auth.ts](#5-middlewareauthts), [6. middleware/internal-error-response.ts](#6-middlewareinternal-error-responsets), [7. Helper functions](#7-helper-functions), [8. zod-validator.ts](#8-zod-validatorts), [9. Go package layout](#9-go-package-layout)

Dependencies include `gateway/contracts` (`resolveClientSettings`, `ResolvedClientSettings`, `RuntimeInfo`), `gateway/repo` (`apiKeys`, `users`, `sessions`, `clientSettings`, `SEED_ADMIN_USER_ID`), `gateway/dump` (the `DumpStore` and `DumpBroker` types), `libs/platform` (`getEnvOptional`, `getRuntimeKind`, `timingSafeEqual`, `getHttpContentEncoders`, `createEncodedResponse`, `BackgroundScheduler`), Zod 4.6.7, and Hono 5.0.3.

JavaScript behavior used here includes the whitespace sets of `String.trim` and `\s` (including NBSP and BOM), Unicode mapping in `toUpperCase` (`ß` becomes `SS`), `Headers.get` joining repeated headers with `, `, WHATWG `URLSearchParams`, `JSON.stringify`, and V8 error text.

## 1. Vectors

Vectors live in `internal/gateway/runtime/testdata/vectors/` and follow the markers in the [README](README.md). The four packages also use the following markers.

| Marker | Meaning |
|---|---|
| `{"$utf8": s}` | The UTF-8 bytes of s. Use `$bytes` for invalid UTF-8 |
| `{"$repeat": [s, n]}` | The string s repeated n times |
| `{"$digest": {utf16Length, byteLength, sha256, head}}` | A string longer than 4000 code units. `sha256` hashes the UTF-8 bytes and `head` contains the first 80 code units |
| `{"$secret": v}` | A pipeline Secret |

Represent an Error as `{name, message, cause?, errors?, code?}` following [upstreams-core-scenarios.md](upstreams-core-scenarios.md). Use error objects directly for `cause` and the elements of `errors`. Represent non-Error values as `{"thrown": value}` and SQLite errors as `{"sqlite": true, message}`. Exclude `stack` from comparisons and write `<stack>` wherever it occurs.

| File | Additional fields |
|---|---|
| `uninitialized` | |
| `negotiateContentEncoding` | |
| `encodedJsonResponse` | `encoders` is `node` (zstd and br registered) or `portable`. `body` contains the decoded content. For encoded responses, write `content-length` as `<encoded length>`. The actual value must equal the number of bytes sent |
| `runtimeInfo` | `env` supplies environment variables |
| `shortId` | `uuids` lists UUIDs in consumption order |
| `contextAccessors` | `args[0]` holds values already set on the request |
| `internalErrorResponse` | `args[0]` describes the thrown error. `$cyclic` and `$bigintCause` are JavaScript-specific causes that Go need not construct |
| `zValidator` | `args[1]` names the schema. `body` uses `{name: string of at least 1 character, version?: literal 2}` (the version message is `version must be 2`), and `query` uses `{limit?: coerce to integer <= 10, tag?: string or string array}`. Render `HTTPException` as `{error: message}` |
| `auth` | Initialize the database from `testdata/auth-setup.json`. `env` supplies environment variables. `withoutSeedAdmin` deletes user 1 first. `after` lists tables whose contents changed |

For `auth`, `result` on success is `authenticated: {vars, upstreamIds}`. Both `apiKey` and `user` list only `id`, and `clientSettings` lists only one field. Data plane failures use `failure`. Control plane failures use `response`, with `HEAD` set to null for a bodyless response (`json`).

## 2. Process lifecycle

This section defines startup order and shutdown behavior through the way `platforms/node` uses these four packages. The platforms/node specification covers the HTTP server, file system, and other implementation details.

### 2.1 Startup order

Each step must finish before the next begins. If any step fails, the process exits with a nonzero status without starting to listen.

1. Register the background scheduler and WebSocket upgrade resolvers.
2. Initialize the platform in order, starting with the environment, runtime kind (`node`), `timingSafeEqual`, external resource fetcher, fetch and content decoder, content encoders (zstd, br), file store (create `FLOWAY_FILES_DIR`, default `./data/files`), socket dial, SQLite (create the parent directory of `FLOWAY_DB_PATH`, default `./data/floway.db`, and enable `foreign_keys`), image cache store, image processor, dump store, and dump broker.
3. Read `PORT` (default `8788`, converted with `Number`), `HOST` (default `127.0.0.1`), and `RUNTIME_LOCATION` (uppercase, using `LOCAL` for an empty string).
4. If `NODE_ENV` is exactly `production` and `ADMIN_KEY` is unset or empty, write the following text to stderr and exit with status 1. The database file and directories exist at this point. Migrations have yet to run.

   `FATAL: NODE_ENV=production requires ADMIN_KEY. Passwordless admin login is only allowed on dev instances.`
5. Run migrations.
6. Create the repo and set `initRepo` and `GatewayRuntimeBindings`.
7. Create a temporary plugin directory under the system temporary directory with prefix `floway-plugins-` and register cleanup on exit.
8. Create the application and load all enabled plugins. Record missing or invalid archives, module loading failures, and exceptions from `setup()` in the affected plugin's report and continue startup. Database errors and archive read I/O errors abort startup. The plugin specification covers the details.
9. Start the maintenance timers as described in [gateway-scheduled.md](gateway-scheduled.md).
10. Start listening. On success, write `Floway listening on http://localhost:<actual port>` to stdout.

Startup skips the initial model catalog refresh. The first maintenance tick 30 seconds after startup or a control plane upstream save triggers the first refresh. Until then, use the existing catalog in the database.

### 2.2 Background tasks

`BackgroundScheduler` accepts a task that **has already started**. Node only attaches a failure logger. It neither tracks nor awaits tasks and imposes no limit on their number.

| Source | Log |
|---|---|
| Request background tasks (dump writes, catalog refreshes after upstream saves, pipeline background work) | `[background]`, error |
| Catalog refreshes submitted by a maintenance tick | `[scheduled-maintenance background]`, error |

Task failures have no effect on responses already returned or on other tasks. Client disconnects leave submitted tasks running.

Go uses goroutines. The request's `context.Context` is canceled when the handler returns, so background tasks must use a context independent of that cancellation (`context.WithoutCancel`).

### 2.3 Shutdown

The reference implementation exits without draining.

- On `SIGINT` or `SIGTERM`, synchronously delete the temporary plugin directory, remove the signal handler, and send the same signal to the process itself. The process terminates immediately with an exit status reflecting that signal.
- Leave the listening socket open and database leases unreleased. Exit without waiting for in-flight requests, WebSockets, background tasks, or maintenance ticks.
- Maintenance timers do not keep the process alive.

Persistent mechanisms recover interrupted work.

| Interruption point | Recovery |
|---|---|
| Maintenance tick | Another worker can take over the lease after 5 minutes |
| Expiration sweep or file collection | Another worker can take over the claim after 1 hour |
| Dump write after the file but before the row | The file remains `staged` until collection deletes it after 1 hour. The dump is lost |
| Catalog refresh | The catalog remains unchanged. The next tick finds it due again |
| SQLite transaction | Rollback |

Adding time-limited draining in Go would extend platform behavior and requires a separate project decision. Recovery must work independently of draining.

## 3. Injection points

Three process-wide variables start at null. `init` overwrites them directly without locking.

| Source file | Variable | init | getter | When uninitialized |
|---|---|---|---|---|
| `background.ts` | `_resolver` | `initBackgroundSchedulerResolver(resolver)` | `backgroundSchedulerFromContext(c)` | `Error("Background scheduler resolver not initialized — call initBackgroundSchedulerResolver() first")` |
| `bindings.ts` | `resolver` | `initGatewayRuntimeBindingsResolver(fn)` | `gatewayRuntimeBindingsFromContext(c)` | `Error("GatewayRuntimeBindings resolver not initialized — call initGatewayRuntimeBindingsResolver() at platform startup")` |
| `websocket.ts` | `_resolver` | `initWebSocketUpgradeResolver(resolver or null)` | `webSocketUpgradeResolver()` | Returns null. The caller reports the error |

The first two getters invoke the resolver per request and return its result without caching. Node shares one bindings object across all requests.

`GatewayRuntimeBindings` contains `repo`, `fileStore`, `imageProcessor`, `externalResourceFetcher`, `dumpStore`, `dumpBroker`, and optionally `pluginSdkAssets`. `PluginSdkAssetStore.readAsset(relPath)` returns bytes or null if the asset is missing.

WebSocket types

| Type | Members |
|---|---|
| `WebSocketSocket` | `readyState`, `send(string or bytes)`, and optional `close(code?, reason?)` |
| `WebSocketHandlers` | Optional `onOpen` and required `onMessage`, `onClose`, `onError`. Each takes an event and a socket |
| resolver | `(c, handlers, upgradeHeaders?) → Response`. Append `upgradeHeaders` to the 101 response, preserving duplicates |

The Go application passes [`gwruntime.Resolvers`](../../internal/gateway/runtime/runtime.go) to request handlers. Missing background or bindings resolvers return the errors above. The upgrade resolver can be nil.

## 4. encoded-json-response.ts

### Constants and internal functions

| Symbol | Description |
|---|---|
| `textEncoder` | UTF-8 |
| `PREFERRED_CONTENT_ENCODINGS` | `zstd`, `br`, `gzip`, `deflate` in priority order |
| `QVALUE_PATTERN` | `/^(?:0(?:\.\d{0,3})?\|1(?:\.0{0,3})?)$/` (the table escape `\|` denotes a single vertical bar) |
| `toOwnedBytes(bytes)` | Ensures the bytes reside outside shared memory. Go uses `[]byte` directly |
| `normalizeCoding(coding)` | Lowercases the coding and maps `x-gzip` to `gzip` |

### negotiateContentEncoding(acceptEncoding, availableCodings)

Returns the selected encoding or null for no encoding. An empty or missing header or an empty set of available encodings yields null.

Split on `,`, trim each segment, skip empty segments, then split on `;`.

1. Discard the segment if the coding is empty or contains whitespace.
2. Process parameters in order. Skip empty parameters. Discard the segment if a parameter lacks `=`. For a parameter named `q` (case-insensitive), discard the segment unless its value matches `QVALUE_PATTERN`. Ignore other parameters. The last `q` wins. Without `q`, the weight is 1.
3. For repeated normalized codings, keep the highest weight.

Return null if no valid segments remain. Iterate in `availableCodings` order. Use each coding's explicit weight, falling back to the weight of `*` and then 0. Replace the selection only for a strictly higher weight, so the first coding wins ties. Return null if the maximum is 0.

Return null if `identity` has an explicit weight strictly above the selected weight. Encode on ties. `identity;q=0` receives no special treatment. If no encoding is available, return an unencoded response without generating a 406.

### appendVaryHeader(headers, token) (internal)

Set `vary` to the token if absent or empty. Leave it unchanged if it contains `*` or the same token (split on commas, trim, and compare case-insensitively). Otherwise append `, <token>`.

### encodedJsonResponse(requestHeaders, data, init?)

1. The body contains the UTF-8 bytes of `JSON.stringify(data)`. Undefined data yields an empty body. Serialization errors propagate directly.
2. Start with `init.headers`. If `content-type` is missing, set it to `application/json` without a charset.
3. Always append `Vary: Accept-Encoding`, even for unencoded responses.
4. Consider only registered members of `PREFERRED_CONTENT_ENCODINGS`. Skip encoding for an empty body.
5. When encoding, set `content-encoding` and set `content-length` to the encoded length. Otherwise set `content-length` to the original length. Both cases override the caller's length.
6. The status defaults to 200. Set `statusText` only when supplied.

There is no minimum length. Even `{}` qualifies for encoding. Node uses quality 4 for br and the default level for zstd. The exact encoded bytes fall outside the contract.

## 5. middleware/auth.ts

`utf8` is a `TextEncoder` that converts keys to bytes for fixed-length comparison.

### 5.1 Authentication results on the request

All five `AuthVars` values are optional. They are `apiKey`, `user`, `sessionId`, `authMethod` (`session`, `admin-key`, `api-key`), and `clientSettings`.

| Authentication method | Values written |
|---|---|
| session | `user`, `sessionId`, `authMethod` |
| admin key | `user`, `authMethod` |
| API key | `apiKey`, `user`, `clientSettings`, `authMethod` |

Accessors

| Function | When absent |
|---|---|
| `apiKeyFromContext(c)` | `Error("apiKeyFromContext: no API key on this request; this route must be reached via API-key auth")` |
| `userFromContext(c)` | `Error("userFromContext: no authenticated user on this request")` |
| `sessionIdFromContext(c)` | Returns undefined |
| `authMethodFromContext(c)` | `Error("authMethodFromContext: no authentication method on this request")` |
| `clientSettingsFromContext(c)` | `Error("clientSettingsFromContext: no client settings on this request; this route must be reached via API-key auth")` |
| `effectiveUpstreamIdsFromContext(c)` | Returns `apiKey.upstreamIds`. A missing API key or null value yields null, meaning unrestricted access. An empty array stays empty, meaning no upstreams are available |

### 5.2 AuthFailure

`{status: 401, reason, message}`

| reason | message |
|---|---|
| `missing_credentials` | `Missing API key.` on the data plane and `Unauthorized` on the control plane |
| `session_not_allowed` | `Session tokens are only valid on dashboard routes; data-plane requests must use an API key.` |
| `admin_key_not_allowed` | `x-floway-admin-key is only valid on control-plane routes; data-plane requests must use an API key.` |
| `admin_key_login_only` | `ADMIN_KEY is only valid via the x-floway-admin-key header on control-plane routes or POST /auth/login (leave username blank).` |
| `invalid_api_key` | `Invalid API key.` |
| `api_key_disabled` | `API key is disabled.` |

`ResolvedApiKeyAuth` is either `{ok: true, apiKey, user, clientSettings}` or `{ok: false, failure}`. Only the last two reasons apply to failures here.

### 5.3 Extracting credentials

`presentOrUndefined(v)` trims whitespace and treats an empty result as absent.

`extractApiKey(c)` uses the first nonempty source below or returns null if all are absent.

1. Query parameter `key`, decoded with `URLSearchParams` (`+` becomes a space). Use only the first occurrence. An empty first value counts as absent even if later occurrences have values.
2. `x-api-key`
3. `x-goog-api-key`
4. `authorization` after stripping the leading `/^Bearer\s+/i`. Use the entire value if the prefix is absent. Thus `Basic xyz` is a key named `Basic xyz`, and a standalone `Bearer` is also a key. Both yield `invalid_api_key`.

Whitespace-only values defer to later sources.

`extractSessionToken(c)` uses `x-floway-session` whenever present, even when empty. If absent, only method `GET` with a decoded path matching `/^\/api\/dump\/keys\/[^/]+\/stream$/` accepts the first occurrence of query parameter `session`. `HEAD`, `POST`, and paths with trailing slashes reject query credentials. Path decoding preserves `%2F`. An empty token means no session, so try other credentials. An empty header still suppresses the query lookup.

### 5.4 resolveAuthenticatedApiKey(repo, rawKey)

1. If `apiKeys.findByRawKey(rawKey)` finds nothing, return `invalid_api_key`.
2. If `users.getById(apiKey.userId)` finds nothing (deleted user), return `invalid_api_key` even if the key is also disabled.
3. If `enabled` is false, return `api_key_disabled`.
4. Return the key, user, and `resolveClientSettings(clientSettings.getEffectiveLayers(user.id, apiKey.id))`.

Results are uncached. WebSocket calls this function for every logical request, so key rotation, disabling, deletion, and settings changes take effect immediately.

### 5.5 authenticateApiKey(c, missingMessage) (internal)

A missing key yields `missing_credentials`. If `ADMIN_KEY` is nonempty and equals the key (`timingSafeEqual`), return `admin_key_login_only` without querying the database. Otherwise run Section 5.4. On success, write the authentication results and return null.

### 5.6 authenticateDataPlaneRequest(c)

Check in order and return a failure or null.

1. A nonempty `x-floway-session` yields `session_not_allowed`. Ignore empty values.
2. The presence of `x-floway-admin-key`, even when empty, yields `admin_key_not_allowed`.
3. Run Section 5.5 with missing credentials message `Missing API key.`.

Skip validity checks for the first two credentials.

### 5.7 resolveAuthenticatedAdminKey(c, repo, presentedKey)

| `ADMIN_KEY` | Result |
|---|---|
| Nonempty | Accept only a byte-for-byte match with presentedKey without trimming. Otherwise return null |
| Unset or empty and `isProductionRequest` is true | null |
| Unset or empty in all other cases | Accept any value, including the empty string |

On success return user 1. If that user is missing or deleted, throw `Error("ADMIN_KEY auth: seed admin (user 1) is missing")`.

On Node, the internal `isProductionRequest(c)` checks `NODE_ENV === "production"` case-sensitively.

### 5.8 controlPlaneAuthMiddleware

The first credential present determines the outcome. Failure ends authentication without fallback.

1. For a nonempty session token, call `sessions.getByIdAndTouch(token)` (updates `last_seen_at`). If absent, return 401 `{"error": "Invalid session"}`. If the user is missing, call `sessions.deleteById(token)` first and return the same 401.
2. If `x-floway-admin-key` is present (even empty), apply Section 5.7. For null, return 401 `{"error": "Invalid admin key"}`.
3. For an API key, apply Section 5.5 with missing credentials message `Unauthorized`. On failure return 401 `{"error": <message>}`.

On success write the authentication results and run the next handler. The control plane accepts any valid API key. Individual routes check administrator privileges separately. Repo errors propagate directly.

## 6. middleware/internal-error-response.ts

`internalErrorResponse(error, c)` writes the error to stderr before returning 500.

```json
{"error": {"type": "internal_error", "name": "…", "message": "…", "stack": "…", "cause": …, "method": "GET", "path": "/a b"}}
```

Preserve the key order shown above and omit undefined fields. `path` is the decoded path without the query.

`serializeErrorCause(cause)` recursively converts an Error to `{name, message, stack, cause}`. Preserve undefined, null, strings, numbers, and booleans. Preserve other values if `JSON.stringify` can serialize them. Otherwise use `String(cause)`.

The control plane error handler checks for `HTTPException` first and returns its status and `{"error": message}` directly, bypassing this function.

## 7. Helper functions

| Symbol | Behavior |
|---|---|
| `getRuntimeLocation(request)` | On Node, uppercase `RUNTIME_LOCATION`, using `LOCAL` when unset or empty. Read it on every call without trimming |
| `getRuntimeInfo(request)` | `{kind: "node", runtimeLocation}` |
| `shortId(prefix)` | `<prefix>_` followed by the first 24 characters of a random UUIDv4 after removing hyphens |

## 8. zod-validator.ts

`zValidator(target, schema)` creates middleware that retrieves the target data and validates it against the schema. On success, save the output for the handler. On failure, return 400 `{"error": <first issue message>}`. The message omits the field path and defaults to `Invalid input` if there are no issues. See [zod-behavior.md](zod-behavior.md) for Zod messages.

The control plane uses only the `json` and `query` targets.

`json`

1. If `content-type` still contains `,` after removing quoted content, fail with `HTTPException(400, "Invalid Content-Type")`.
2. If the media type (trimmed, lowercased text before `;`) fails to match `/^application\/([\w.-]+\+)?json$/i`, use `{}` without reading the body. A missing `content-type` therefore produces the schema's first message for an empty object.
3. Read the body and apply `JSON.parse`. Any failure, including an empty body, yields `HTTPException(400, "Malformed JSON in request body")`. Strip a leading BOM from the body.

`query` collects values for each name in encounter order, using a string for one value and an array for multiple values. In both names and values, convert `+` to a space and percent-decode, preserving undecodable fragments verbatim. A missing `=` yields an empty string. Skip empty names.

`CtxWithJson`, `CtxWithQuery`, and `AuthedContext` are types only. Go can parse and validate directly in each route.

## 9. Go package layout

The reference dependencies are acyclic. Each of the four directories forms one package.

| Go directory | Package name | Contents | Dependencies |
|---|---|---|---|
| `internal/gateway/dump` | `dump` | All dump source files | `gateway/contracts`, `gateway/repo`, `upstreams/core` (types related to `HttpCapture`), `platform`, `pipeline` (`isSecret`), `jsonx`, `protocols/common`, `zodx` |
| `internal/gateway/runtime` | `gwruntime` | Authentication, JSON responses, internal errors, request validation, `Bindings` | `gateway/contracts`, `gateway/repo`, `gateway/dump`, `platform`, `jsonx`, `zodx` |
| `internal/gateway/catalog` | `catalog` | Catalog merging, listing, resolution, and refresh | `gateway/accesscontrol`, `gateway/contracts`, `gateway/dial`, `gateway/repo`, `upstreams/core`, `upstreams/core/shared`, `httpx`, `platform` |
| `internal/gateway/scheduled` | `scheduled` | All work for one maintenance tick | `gateway/catalog`, `gateway/contracts`, `gateway/dial`, `gateway/dump`, `gateway/repo`, `upstreams/core`, `platform` |

```
contracts ─► repo ─► dump ─► runtime ─► control-plane, data-plane
               └──► dial ─► catalog ─► control-plane, data-plane
                                └────► scheduled (also depends on dump) ─► internal/server
```

- `runtime` and `catalog` are independent. The package name `gwruntime` avoids a collision with the standard library.
- The server registers the dump store and broker through [the dump registry](../../internal/gateway/dump/registry.go). Its getters report an error until initialization.
- `catalog.NewReader` and `catalog.NewRefresher` take a repository. `scheduled.New` constructs a maintenance runner from the same repository. Tests can substitute individual operations to control time, failures and execution order.
- `internal/server` owns the maintenance timers and process shutdown. The scheduled runner performs one maintenance tick at a time.
