# gateway/control-plane

Dashboard and management API. The dashboard is a standalone static web bundle that directly uses the HTTP contract in these specifications. Methods, paths, check order, error text, statuses, JSON key order and headers must match exactly.

| File | Contents |
|---|---|
| This file | Package layout, vector format, common HTTP rules, route table, `routes.ts`, `index.ts`, `agent-setup.ts` |
| [gateway-control-plane-schemas.md](gateway-control-plane-schemas.md) | `schemas.ts` schemas for all bodies and queries |
| [gateway-control-plane-accounts.md](gateway-control-plane-accounts.md) | `auth`, [passkeys](gateway-control-plane-accounts.md#passkeys), `users`, `api-keys` and password, token and ID helpers in `shared/` |
| [gateway-control-plane-oidc.md](gateway-control-plane-oidc.md) | Single sign-on settings, discovery, browser sign-in and provisioning |
| [gateway-control-plane-access.md](gateway-control-plane-access.md) | `access-control`, `groups` |
| [gateway-control-plane-settings.md](gateway-control-plane-settings.md) | `client-settings`, `site-settings`, `search-config`, `model-aliases` |
| [gateway-control-plane-upstreams.md](gateway-control-plane-upstreams.md) | `upstreams`, `models`, `shared/save-upstreams.ts` |
| [gateway-control-plane-proxies.md](gateway-control-plane-proxies.md) | `proxies` |
| [gateway-control-plane-monitoring.md](gateway-control-plane-monitoring.md) | `token-usage`, `search-usage`, `performance`, `upstream-metrics`, `dump.ts` and monitoring helpers in `shared/` |
| [gateway-control-plane-transfer.md](gateway-control-plane-transfer.md) | `data-transfer` export and import |
| [gateway-control-plane-plugins.md](gateway-control-plane-plugins.md) | `plugins` |

Contents: [1. Go package layout](#1-go-package-layout), [2. Vectors](#2-vectors), [3. Common rules](#3-common-rules), [4. Route table](#4-route-table), [5. index.ts](#5-indexts), [6. routes.ts](#6-routests), [7. agent-setup.ts](#7-agent-setupts)

Dependencies

| Module | Symbol |
|---|---|
| `gateway/runtime` | `controlPlaneAuthMiddleware`, `zValidator`, `internalErrorResponse`, `userFromContext`, `sessionIdFromContext`, `authMethodFromContext`, `apiKeyFromContext`, `effectiveUpstreamIdsFromContext`, `resolveAuthenticatedAdminKey`, `getRuntimeInfo`, `getRuntimeLocation`, `shortId`, `backgroundSchedulerFromContext`, `gatewayRuntimeBindingsFromContext` |
| `gateway/repo` | Repositories described in the files listed in [gateway-repo.md](gateway-repo.md) |
| `gateway/contracts`, `gateway/access-control`, `gateway/catalog`, `gateway/dump`, `gateway/web-search` | Listed in each file |
| `gateway/agent-setup` | `createAgentSetupPublicRoutes`, `createAgentSetupControlRoutes`, `AgentSetupRepository` |
| `gateway/plugins` | `PluginManager`, `PluginOperationError` |
| `upstreams/core/control-plane` | `UpstreamControlPlaneRegistry`, `validateCreateUpstreamBody`, `UpstreamControlPlaneRouteDeps`. See [upstreams-core-control-plane.md](upstreams-core-control-plane.md) |
| `upstreams/<vendor>/control-plane` | Per-kind registrations passed to the registry by `gateway/app` |
| `upstreams/core`, `upstreams/core/shared` | `upstreamRegistry`, `isValidUpstreamKind` (`/^[a-z0-9][a-z0-9-]*$/`) and others |
| Hono 5.0.3 | Route matching, `logger`, `cors`, SSE |

JavaScript semantics in use include `JSON.stringify`, own-property key order, `Number(string)` conversion, the `String.trim` whitespace set, `localeCompare` (default ICU locale, same results as `en`, numeric disabled), WHATWG URL, `encodeURIComponent` and `decodeURIComponent`, `Intl.DateTimeFormat`, Map and Set insertion order and stable sorting.

## 1. Go package layout

The baseline has cross-references within one package. For example, `users/wire.ts` is used by `access-control`, and `access-control` is used by `auth`. The following layout follows dependency order and avoids cycles.

| Directory under `internal/gateway/controlplane/` | Package name | Source files | Sibling dependencies |
|---|---|---|---|
| `shared` | `shared` | `shared/passwords.ts`, `api-key-tokens.ts`, `field-validators.ts`, `upstream-ids.ts`, `owned-key.ts`, `sort-order.ts`, `users/wire.ts` | |
| `schemas` | `schemas` | `schemas.ts` | |
| `access` | `access` | `access-control/*`, `groups/routes.ts` | `shared`, `schemas`, `routing` |
| `accounts` | `accounts` | `auth/routes.ts`, `users/routes.ts`, `api-keys/routes.ts` | `shared`, `schemas`, `access`, `routing` |
| `settings` | `settings` | `client-settings/*`, `site-settings/*`, `search-config/*`, `model-aliases/*` | `shared`, `schemas`, `routing` |
| `upstreams` | `upstreams` | `upstreams/*`, `shared/save-upstreams.ts`, `models/routes.ts` | `shared`, `schemas`, `access`, `routing` |
| `proxies` | `proxies` | `proxies/*` | `schemas`, `access`, `routing` |
| `monitoring` | `monitoring` | `token-usage/*`, `search-usage/*`, `performance/*`, `upstream-metrics/*`, `shared/monitoring-overview.ts`, `shared/usage-view.ts`, `shared/key-to-user.ts` | `schemas`, `access`, `shared`, `routing` |
| `dump` | `cpdump` | `dump.ts` | `shared`, `routing` |
| `transfer` | `transfer` | `data-transfer/*` | `shared`, `schemas`, `upstreams`, `routing` |
| `plugins` | `cpplugins` | `plugins/routes.ts` | `routing` |
| `routing` | `routing` | Request dispatch, middleware, validation and health route | |
| `routes` | `routes` | Dynamic upstream actions and Agent Setup | `routing` |
| `cptest` | `cptest` | Test support for reading `testdata/base.json` and running section 2 scenarios | `routing`, `shared` |

- [`controlplane.CreateControlPlaneApp`](../../internal/gateway/controlplane/controlplane.go) builds the router. `CreateControlPlaneRoutes` registers the handlers with their dependencies and returns a function that releases the registry subscription.
- Scenario tests use `cptest` to run requests against a configured router.
- Packages under `upstreams/<vendor>/controlplane` have no dependency on this group. They receive `UpstreamControlPlaneRouteDeps`'s `saveUpstream` and `fullUpstreamActionError`.
- The clock, random bytes, UUIDs, API key tokens and timers are injectable.

## 2. Vectors

Location: `internal/gateway/controlplane/<area>/testdata/vectors/`, where area is the directory above. Markers follow [README](README.md), [gateway-runtime.md](gateway-runtime.md#1-vectors) and [gateway-repo.md](gateway-repo.md#scenarios). Entries without `steps` use the standard README format or the format specified in each file. All others are route scenarios.

### Shared data

`internal/gateway/controlplane/testdata/`:

| File | Contents |
|---|---|
| `base.json` | `now`, `env`, `actors` (names to request headers), `rows` (rows inserted in order) |
| `monitoring.json` | Usage, performance, web search usage and upstream metric `rows` |
| `import-minimal.json` | Base payload for `parseImportData` vectors |

Main actors in `base.json`

| Name | Identity |
|---|---|
| `admin`, `admin-key` | User 1 via session and `x-floway-admin-key` respectively |
| `alice` | User 2, group 1. View and models-level Edit on `up_custom`. Can view user 3 |
| `bob` | User 3, group 1. Full Edit on `up_custom` and `up_stub` |
| `carol` | User 4, administrator, group 2 |
| `erin` | User 6, no rules |
| `key:<name>` | Corresponding user's API key |

Upstreams in order: `up_custom` (`custom`), `up_azure` (`azure`), `up_stub` (`stub`), `up_plug` (unregistered kind `acme-offline`), `up_off` (disabled `ollama`). The fallback list for `up_custom` references missing proxy `px_gone`.

### Registry

Scenarios register four kinds in order: `custom`, `azure`, `ollama`, `stub`. The first three use real registrations. Tests implement `stub` as follows.

| Member | Behavior |
|---|---|
| runtime | `catalogMode: "remote"`, `defaultOptions: {}`, no pipeline. `getModels` requests `GET {baseUrl}/models` with only the `authorization: Bearer {apiKey}` header. Use `fetchUpstreamModels` to extract the JSON `data` array. A non-array is invalid |
| `createBodyFields` | `config: {baseUrl: string, apiKey?: string}`, `state?` accepts any value |
| `normalizeConfig` | Keep only string fields `baseUrl` and `apiKey`. If `baseUrl` is not a nonempty string, throw `Malformed stub upstream config: baseUrl must be a non-empty string` |
| `validateCreateState`, `normalizeImportState` | Map undefined and null to null. Otherwise require an object with a string `token` and keep only `token`. Throw `state.token must be a string` on mismatch |
| `stateSurvivesConfigChange` | `baseUrl` stays unchanged |
| `serializeRedacted` | Base, `kind`, `config: {baseUrl, apiKeySet}`, `state` set to null or `{tokenSet: true}` |
| `serializeFull` | Base, `kind`, normalized `config`, original `state` |
| `serializeBlueprint` | base, `kind`, `config: {baseUrl: "", apiKey: ""}`, `state: null` |
| `projectResponse` | `{quota: includeQuota ? {of: id} : null}` |
| `createRoutes` | See below |

`stub` lacks `validateManualModels` and `mergeConfigPatch`. Middleware adds `x-stub: 1` to all responses from its routes.

| route | Behavior |
|---|---|
| `GET /whoami` | `{userId, authMethod, sessionId, apiKeyId, hasClientSettings}` with null for missing values |
| `POST /check` | Pass the body's `id` to `fullUpstreamActionError`. For null return `{ok: true}`, otherwise return its status and `{error}` |
| `POST /set-token` | Given body `{id, token}`, read the record, use the new `state: {token}` to call `saveUpstream` and return `{state}` |
| `GET /fail` | Throw `Error("stub route failed")` |

### Scenario fields

```json
{"name":"…","symbol":"…","sql":["…"],"steps":[
  {"method":"PATCH","path":"/api/…","as":"admin","json":{},
   "response":{"status":200,"headers":[["…","…"]],"body":"…"},"after":{}}]}
```

Each scenario uses an isolated SQLite database. Run migrations first, retaining initial user 1, permission rules and singleton rows. Fix initial `users.created_at`, `access_records.created_at` and `updated_at`, `site_settings.updated_at` and `search_config.updated_at` at `2026-01-01T00:00:00.000Z`. Enable foreign keys. Insert `base.json`, fixture and scenario-specific `rows` in that order, then execute `sql` in order. Each `rows` contains ordered `[table name, array of rows]` pairs. INSERT writes only columns present in each row. Steps share one app, database, file store and clock.

`$repeat: [text, n]` expands to text repeated n times. `$utf8` represents the corresponding UTF-8 bytes. `$now: true` denotes SQLite's current UTC time in `YYYY-MM-DDTHH:mm:ss.sssZ` format, independent of the scenario's JS clock. `$digest` compares the original string's UTF-16 length, UTF-8 byte count, lowercase SHA-256 hex and first 80 code units using fields `utf16Length, byteLength, sha256, head`. `pattern` matches the return value against the supplied regex. Top-level `random` and `after` in function vectors have the same meanings as in steps.

| Scenario field | Meaning |
|---|---|
| `bare: true` | Skip insertion of `base.json`'s `rows` |
| `builtin: true` | Use real registrations for the eight built-in kinds in section 6, excluding `stub` |
| `fixture: "monitoring"` | Also insert `monitoring.json`'s `rows` |
| `rows`, `sql`, `files` | Additional rows, SQL and file store contents |
| `env` | Override environment variables from `base.json`. `NO_COLOR` affects only logging |
| `faults` | Map `<repository>.<method>` to error messages. Each call throws `Error(message)`. The same applies to `broker.closeChannel` |
| `hooks` | Before the first invocation of the method named by `on`, execute `sql`, then advance the clock by `advanceMs` |
| `plugins` | Plugin manager method return values. `{operationError: {code, message, inUse?, diagnostics?}}` throws `PluginOperationError` and `{error}` throws `Error` |
| `assets` | SDK assets mapped from paths to content. Omission leaves `pluginSdkAssets` absent |
| `socket` | Socket dial responses. If omitted, mock connect throws `socket blocked in scenario`. See the [proxy specification](gateway-control-plane-proxies.md#1-vectors) |
| `fixedTokens: true` | Every generated API key token has the same value, `<api-key-token-1>` |
| `output: true` | Record stdout |

| Step field | Meaning |
|---|---|
| `method` (default `GET`), `path`, `headers` | Request with host `http://gw.test` and an already encoded path |
| `as` | Name in `base.json`'s `actors`. Place corresponding headers first |
| `json` | Use compact JSON of the value as body. Precede `headers` with `content-type: application/json` |
| `body` | Raw string. When constructing the Request without an explicit media type, Fetch adds `text/plain;charset=UTF-8` automatically |
| `now` | Set the clock first to this value in Unix milliseconds. Subsequent steps inherit it |
| `overlay` | In `registry.json`, change the control-plane registry before sending the request. See section 6 |
| `exchanges` | Platform fetch responses: `url`, `status` (default 200), `headers`, `body` (non-strings encoded as JSON), `error` (connection failure), `sql` (executed before responding). Consume exactly all exchanges |
| `response` | `headers` contains all headers in lowercase sorted by name, excluding transport-added `content-length` and `date`. `body` is verbatim. Omit empty bodies and use `$bytes` for non-UTF-8 data |
| `stream` | See the [monitoring specification](gateway-control-plane-monitoring.md#8-dumpts) |
| `random`, `uuids` | Random bytes (hex) and UUIDs obtained in order during this step, excluding randomness used for API key tokens |
| `trace` | External calls in occurrence order, see below |
| `logs` | Argument lists written to stderr, encoding errors as `$error` |
| `output` | Argument lists written to stdout |
| `after` | Database changes made by this step, mapping table names to `{put, del}`. `put` contains complete new or changed rows. `del` contains arrays of deleted primary key values. Sort ascending in primary key column order, using rowid for tables without explicit primary keys. Use post-write order for put and pre-write order for del. `usage_requests` identifies rows by `key_id, model, upstream, hour, pricing_selector`. `usage` additionally uses `metric`. Unlisted tables and rows must remain unchanged |

Comparison rules

- Compare `body` byte for byte. First replace `"stack":"…"` in responses with `"stack":"<stack>"` and stack frames in logs with `<stack>`.
- Identify API key tokens by `/sk-[A-Za-z0-9]{20}T3BlbkFJ[A-Za-z0-9]{20}/` and replace them with `<api-key-token-N>` in order of first appearance within a scenario, scanning the response first, then `logs` and `after`.
- Capture `after` after all background tasks finish. Include changes from SQL executed by hooks and exchanges. For `writeFailures.json`, compare operations completed before failure. Even 500 or 409 responses may change the database.

Events in `trace`

| Event | When recorded |
|---|---|
| `["background"]` | Background task submission |
| `["http", {url, method, headers, body?}]` | Outbound fetch |
| `["broker.closeChannel", keyId, reason]` | Dump channel closure |
| `["readAsset", path]` | SDK asset read |
| `["connect", host, port]` and others | Socket operations, see proxy specification |
| `["<method>", …arguments]` | Plugin manager calls excluding repository and file store arguments |

In scenarios, the plugin manager's `withPluginLease` directly executes the callback without recording the call.

## 3. Common rules

### Request processing order

```
Public Agent Setup routes ──► Return on match, skipping all layers below
        │ No match
logger ► CORS ► public routes ► authentication (/api/*, /auth/*) ► ordinary routes ► admin check (/api/*) ► admin routes ► 404
```

- Protected routes authenticate first, perform any required administrator check, then validate the schema. Ownership, existence and permission checks inside handlers all follow schema validation.
- Each section 4 handler accepts a Hono Context and asynchronously returns a Response. Read validated json or query data according to the listed schema, path parameters from the current match and authenticated identity and runtime dependencies from context. Success returns 200 unless explicitly specified otherwise. See [gateway-runtime.md](gateway-runtime.md#8-zod-validatorts) for input validation.
- JSON validation reads the body only for media type `application/json` or supported `application/*+json`. Read or parse failures yield 400 `Malformed JSON in request body`. For missing or mismatched media types validate `{}`, which can reach the handler and write to the database, for example clearing settings. If a comma remains after removing double-quoted parameter contents, return 400 `Invalid Content-Type`. Use native JSON.parse with JS Number semantics.
- Most permission checks inside handlers hide resources with 404. See individual routes.
- `/api/*` also matches `/api` and `/auth/*` also matches `/auth`.
- Unmatched `/api/…` yields 401 when unauthenticated, 403 `Admin privileges required` for non-administrators and 404 for administrators. Unmatched `/auth/…` yields 401 or 404. Method and path mismatches behave identically.
- The 404 response is text `404 Not Found` with `content-type: text/plain; charset=UTF-8`.

### Route matching

Hono semantics differ from Go's `http.ServeMux` in several ways.

- Matching is case-sensitive with no slash merging or redirects. `/api/keys/` and `/api/keys` are distinct paths.
- Decode paths using `decodeURI` semantics before matching literal segments. Thus `st%75b` equals `stub`. `%2F` stays within a single segment.
- Each parameter occupies one nonempty segment. Percent-decode it, retaining undecodable portions such as `%zz` verbatim.
- Select the first match in registration order without giving literal segments priority. See section 4. `/api/upstreams/blueprint`, `/api/upstreams/reorder` and `/api/proxies/backoffs` precede their respective parameterized routes.
- Match and execute `HEAD` as `GET`, returning the same status and headers with no body.
- WHATWG URL parsing removes `.` and `..` path segments (including `%2e%2e`) before routing.

### Responses

- JSON responses use compact `JSON.stringify` text and `content-type: application/json` without charset. Omit undefined fields.
- Every response passing through CORS includes `access-control-allow-origin: *`, including 401, 404, 500 and public route responses.
- Errors use `{"error": "<text>"}` except where individual routes specify otherwise.
- Only [OIDC browser sign-in](gateway-control-plane-oidc.md) uses attempt cookies. See those routes, passkey start and finish, plugin assets, public Agent Setup routes and the dump stream for cache headers.

### Numeric path parameters

`parseRecordId`, `parseGroupId` and `parseUserId` behave identically. Accept `Number(raw)` if it is an integer of at least 1, otherwise return null. `0x2`, `2e0` and whitespace-padded values such as ` 2` are all valid and equal 2.

### Errors

In `controlPlaneOnError(error, c)`, `HTTPException` returns its status and `{"error": message}`. Other errors use `internalErrorResponse` (500, writes to stderr). Sources of `HTTPException` include JSON and content type errors (400) and concurrency conflicts in `saveUpstream` and `appendUpstream` (409, `Upstream <id> changed concurrently`).

Repository exceptions without explicit route handling become 500 responses with the original message verbatim.

## 4. Route table

Authenticated routes accept any valid credential including an API key. Session routes also require a dashboard session after body validation. Body and query entries give schema names.

| Method and path | Access | Schema | Handler |
|---|---|---|---|
| `GET /api/health` | Public | | Constant `{"status":"ok","service":"floway"}` |
| `GET /favicon.ico` | Public | | 204, no body |
| `POST /auth/login` | Public | `authLoginBody` | `authLogin` |
| `GET /auth/oidc/start` | Public | | `startOidcSignIn` |
| `POST /auth/oidc/complete` | Public | `oidcCompleteBody` | `completeOidcSignIn` |
| `POST /auth/passkey/login/start` | Public | | `startPasskeyLogin` |
| `POST /auth/passkey/login/finish` | Public | `passkeyLoginFinishBody` | `finishPasskeyLogin` |
| `GET /api/bootstrap` | Public | | Site name, public origin, runtime, passkey and SSO offers |
| `/api/plugins/sdk/…` | Public | | `createPluginSdkRoutes` |
| `POST /auth/logout` | Authenticated | | `authLogout` |
| `GET /auth/me` | Authenticated | | `authMe` |
| `/api/plugins/…` | See plugin specification | | `createPluginRoutes` |
| `GET /api/client-settings` | Authenticated | | `getClientSettings` |
| `GET /api/keys` | Authenticated | | `listKeys` |
| `POST /api/keys` | Authenticated | `createKeyBody` | `createKey` |
| `POST /api/keys/:id/rotate` | Authenticated | `rotateKeyBody` | `rotateKey` |
| `PATCH /api/keys/:id` | Authenticated | `updateKeyBody` | `updateKey` |
| `DELETE /api/keys/:id` | Authenticated | | `deleteKey` |
| `GET /api/token-usage` | Authenticated | `tokenUsageQuery` | `tokenUsage` |
| `GET /api/token-usage/overview` | Authenticated | `tokenUsageOverviewQuery` | `tokenUsageOverview` |
| `GET /api/search-usage` | Authenticated | `webSearchUsageQuery` | `webSearchUsage` |
| `GET /api/performance/overview` | Authenticated | `performanceQuery` | `performanceOverview` |
| `GET /api/upstream-metrics` | Authenticated | `upstreamMetricsQuery` | `upstreamMetrics` |
| `GET /api/models` | Authenticated | `modelsQuery` | `controlPlaneModels` |
| `GET /api/upstreams` | Authenticated | | `listUpstreams` |
| `GET /api/upstreams/blueprint` | Administrator | | `getUpstreamBlueprint` |
| `POST /api/upstreams/reorder` | Authenticated | `reorderUpstreamsBody` | `reorderUpstreams` |
| `/api/upstreams/:kind/*` | Authenticated | | Kind-specific routes, see section 6 |
| `GET /api/upstreams/:id` | Authenticated | | `getUpstream` |
| `PATCH /api/upstreams/:id` | Authenticated | `updateUpstreamBody` | `updateUpstream` |
| `POST /api/upstreams/:id/list-models` | Authenticated | | `createFetchSavedModels` |
| `GET /api/proxy-options` | Authenticated | `proxyOptionsQuery` | `listProxyOptions` |
| `GET /api/upstream-options` | Authenticated | `upstreamOptionsQuery` | `listUpstreamOptions` |
| `/api/dump/…` | Authenticated | | `dumpRoutes` |
| `POST /api/setup`, `PUT /api/setup`, `POST /api/setup/heartbeat` | Authenticated | | `agentSetupControlRoutes` |
| `PATCH /api/users/me/email` | Authenticated | `updateOwnEmailBody` | `updateOwnEmail` |
| `PATCH /api/users/me/password` | Authenticated | `changeOwnPasswordBody` | `changeOwnPassword` |
| `PATCH /api/users/me/preferences` | Authenticated | `updateOwnPreferencesBody` | `updateOwnPreferences` |
| `GET /api/users/me/passkeys` | Session | | `listPasskeys` |
| `POST /api/users/me/passkeys/register/start` | Session | | `startPasskeyRegistration` |
| `POST /api/users/me/passkeys/register/finish` | Session | `passkeyRegistrationFinishBody` | `finishPasskeyRegistration` |
| `PATCH /api/users/me/passkeys/:id` | Session | `renamePasskeyBody` | `renamePasskey` |
| `DELETE /api/users/me/passkeys/:id` | Session | | `deletePasskey` |
| `PUT /api/users/me/client-settings` | Authenticated | `clientSettingsOverridesBody` | `putOwnClientSettings` |
| `GET /api/permissions` | Authenticated | | `getPermissionsData` |
| `GET /api/access-records` | Authenticated | | `listAccessRecords` |
| `POST /api/access-resolve` | Authenticated | `resolveAccessBody` | `resolveAccess` |
| `DELETE /api/users/:id/passkeys` | Administrator | | `clearPasskeys` |
| `GET /api/users`, `GET /api/user-directory` | Administrator | | `listUsers`, `getUserDirectory` |
| `POST /api/users` | Administrator | `createUserBody` | `createUser` |
| `PATCH /api/users/:id` | Administrator | `updateUserBody` | `updateUser` |
| `DELETE /api/users/:id` | Administrator | | `deleteUser` |
| `DELETE /api/users/:id/external-identity` | Administrator | | `releaseRemovedUser` |
| `GET /api/groups` | Administrator | | `listGroups` |
| `POST /api/groups` | Administrator | `createGroupBody` | `createGroup` |
| `PATCH /api/groups/:id` | Administrator | `updateGroupBody` | `updateGroup` |
| `DELETE /api/groups/:id` | Administrator | | `deleteGroup` |
| `POST /api/access-records` | Administrator | `accessRecordBody` | `createAccessRecord` |
| `POST /api/access-records/reorder` | Administrator | `reorderAccessRecordsBody` | `reorderAccessRecords` |
| `PUT /api/access-records/:id` | Administrator | `accessRecordBody` | `updateAccessRecord` |
| `DELETE /api/access-records/:id` | Administrator | | `deleteAccessRecord` |
| `PUT`, `DELETE /api/groups/:id/members/:userId` | Administrator | | `setGroupMember(true)`, `setGroupMember(false)` |
| `POST /api/upstreams` | Administrator | Section 6 | `createUpstream` |
| `DELETE /api/upstreams/:id` | Administrator | | `deleteUpstream` |
| `GET /api/proxies` | Administrator | | `listProxies` |
| `GET /api/proxies/backoffs` | Administrator | | `listAllBackoffs` |
| `POST /api/proxies` | Administrator | `createProxyBody` | `createProxy` |
| `POST /api/proxies/test` | Administrator | `testProxyBody` | `testProxy` |
| `POST /api/proxies/:id/backoffs/reset` | Administrator | `resetBackoffBody` | `resetProxyBackoffs` |
| `GET /api/proxies/:id/backoffs` | Administrator | | `listProxyBackoffs` |
| `PATCH /api/proxies/:id` | Administrator | `updateProxyBody` | `updateProxy` |
| `DELETE /api/proxies/:id` | Administrator | | `deleteProxy` |
| `GET /api/aliases` | Administrator | | `listAliases` |
| `POST /api/aliases` | Administrator | `createAliasBody` | `createAlias` |
| `PUT /api/aliases/:id` | Administrator | `updateAliasBody` | `updateAlias` |
| `DELETE /api/aliases/:id` | Administrator | | `deleteAlias` |
| `GET /api/site-settings` | Administrator | | `getSiteSettings` |
| `PUT /api/site-settings` | Administrator | `siteSettingsBody` | `putSiteSettings` |
| `GET /api/single-sign-on` | Administrator | | `getSingleSignOn` |
| `PUT /api/single-sign-on` | Administrator | `singleSignOnSettingsSchema` | `putSingleSignOn` |
| `POST /api/single-sign-on/test` | Administrator | `singleSignOnTestBody` | `testSingleSignOn` |
| `PUT /api/client-settings/global` | Administrator | `clientSettingsOverridesBody` | `putGlobalClientSettings` |
| `GET /api/search-config` | Administrator | | `getWebSearchConfigRoute` |
| `PUT /api/search-config` | Administrator | `webSearchConfigSchema` | `putWebSearchConfigRoute` |
| `POST /api/search-config/test` | Administrator | `webSearchConfigSchema` | `testWebSearchConfigRoute` |
| `GET /api/export` | Administrator | `exportQuery` | `exportData` |
| `POST /api/import` | Administrator | `importBody` | `importData` |

`gates.json` records responses to unauthenticated requests on protected routes, rejection of ordinary users on administrator routes and management API handling of invalid JSON, arrays and non-JSON media types. `validation.json` also records public login body validation, settings changes and direct authentication requirements for plugin management. `setupPaths.json` records matching of public scripts and adjacent paths before logging, CORS and authentication. `kinds.json` covers built-in kind subroutes.

## 5. index.ts

`createControlPlaneApp(registry, pluginManager)` composes the app in this order.

1. Set `onError` to `controlPlaneOnError`.
2. Mount public Agent Setup routes at `AGENT_SETUP_ROUTE_PATH` before logging, CORS and authentication. Tokens stay out of logs and responses omit CORS headers.
3. Apply `logger` to all remaining requests.
4. Apply `cors` to the same requests.
5. `createControlPlaneRoutes`.

This module also exports `createUpstreamBlueprintBase` for plugin drivers.

`gateway/app` appends the data plane and final 404 handler to the same app. Both pass through steps 3 and 4.

### logger

Write two lines per request to stdout.

```
<-- <METHOD> <path and query>
--> <METHOD> <path and query> <status> <elapsed>
```

- Take the path and query verbatim from the request URL without decoding. Query parameters `key` and `session` also appear.
- Color statuses by hundreds digit, using `\x1b[32m` for 2, `\x1b[36m` for 3, `\x1b[33m` for 4 and `\x1b[31m` for 5, ending with `\x1b[0m`. Disable color whenever environment variable `NO_COLOR` exists, even if empty. Skip terminal detection.
- For elapsed times below 1000 milliseconds use `<n>ms`. Otherwise use rounded seconds followed by `s`, inserting `,` every three digits in the integer part.
- Write the second line as soon as the handler returns a response, without waiting for stream completion.

### cors

Set `origin` to `*`. All `OPTIONS` requests return 204 here regardless of path existence, skipping authentication and routing.

| Header | Value |
|---|---|
| `access-control-allow-origin` | `*` |
| `access-control-allow-methods` | `GET,HEAD,PUT,POST,DELETE,PATCH,QUERY` |
| `access-control-allow-headers` | Take the request's `access-control-request-headers`, trim each item and join with `,`. Omit if the header is absent |
| `vary` | Set to `Access-Control-Request-Headers` when emitting the preceding header |

Omit `access-control-max-age` and credentials.

## 6. routes.ts

| Symbol | Content |
|---|---|
| `UPSTREAMS_API_BASE_PATH` | `/api/upstreams` |
| `upstreamKindBasePath(kind)` | `/api/upstreams/<kind>` |
| `controlPlaneOnError` | See section 3 |
| `adminOnlyMiddleware` | If `user.isAdmin` is false, return 403 `{"error":"Admin privileges required"}`. API keys owned by administrators also pass |

`createControlPlaneRoutes(registry, pluginManager)` registers the section 4 routes and supplies `saveUpstream` and `fullUpstreamActionError` to each kind as `UpstreamControlPlaneRouteDeps`.

### Validation for POST /api/upstreams

Read JSON following the rules for `zValidator`'s `json` target, then call `validateCreateUpstreamBody(registry, body)`. Failure returns 400 with its `error`. When the body's `kind` is a string of positive length (without trimming or prior slug validation), run the entire validation inside that kind's plugin lease so plugin-provided registrations are available.

`kind must be one of: …` lists all kinds in the current registry, starting with built-ins in registration order (see [createDynamicUpstreamActionRoutes](#createdynamicupstreamactionroutes)), followed by plugin kinds.

### Plugin lease

`pluginManager.withPluginLease({upstreams: [kind]}, bindings, fn)` ensures the plugin needed by the kind is active during execution. The Node plugin manager runs in `eager` mode and executes `fn` directly. Always look up registrations inside the lease for consistent results in other modes.

### createDynamicUpstreamActionRoutes

`createDynamicUpstreamActionRoutes(registry, pluginManager, routeDeps)` returns a Hono subapp mounted at `UPSTREAMS_API_BASE_PATH`. It handles `/api/upstreams/:kind/*` by dispatching to the result of that kind's `createRoutes(routeDeps)`. Continue matching later routes in any of the following cases.

1. The path lacks the prefix `/api/upstreams/<kind>/` or the kind fails `isValidUpstreamKind` after decoding the segment once.
2. The kind is unregistered or lacks `createRoutes`.
3. No handler for the kind matches both the method (`HEAD` treated as `GET`) and remaining path. An entry with both `method === "ALL"` and `path === "/*"` alone does not count as a match. Evaluate case 1 outside the lease and cases 2 and 3 inside it.

On a match

- Forward the five authentication values (`apiKey`, `user`, `sessionId`, `authMethod`, `clientSettings`) unchanged to the subroute without reauthentication.
- Run the subapp with the original Request, env and available executionCtx. Temporarily store authentication values by Request object identity. Restore them in the subapp's independent context and clear the mapping on both return and exception. A missing mapping throws `Missing forwarded AuthVars for dynamic upstream action request`.
- Handle subroute errors with `controlPlaneOnError` using the full path for `path`.
- Subroute middleware also applies to error responses.
- Each kind checks access itself with `fullUpstreamActionError`. This layer skips administrator checks.

Cache the result of `createRoutes(deps)` by kind. Every registry change (registration, setting or clearing a plugin overlay) synchronously clears the cache so subsequent requests immediately use the new routes.

`routes/testdata/vectors/registry.json` switches the `fixture` plugin overlay within one app. A string `overlay` overrides `stub` with that version's registration, reusing the same object for the same version. It provides only `GET /revision`, returning `{version, instance, userId}`. Each overlay subapp construction increments the scenario-wide instance counter by one, starting at 1. Consecutive assignments of the same registration trigger no registry change. Null clears the overlay. Omission preserves it.

Built-in kinds in registration order are `copilot`, `custom`, `azure`, `vertex`, `chatgpt`, `claude-code`, `kimi-code`, `ollama`. `custom`, `azure` and `vertex` lack `createRoutes`. All remaining routes use `POST` with JSON bodies.

| Path after `/api/upstreams` | Schema | Handler | Specification |
|---|---|---|---|
| `/chatgpt/import/preview` | `chatgptImportPreviewBody` | `chatgptImportPreview` | [chatgpt](upstreams-chatgpt-control-plane.md) |
| `/chatgpt/import/exchange` | `chatgptImportExchangeBody` | `chatgptImportExchange` | Same as above |
| `/chatgpt/oauth/authorize-url` | `chatgptOAuthAuthorizeUrlBody` | `chatgptOAuthAuthorizeUrl` | Same as above |
| `/chatgpt/oauth/refresh` | `chatgptOAuthRefreshBody` | `chatgptOAuthRefresh` | Same as above |
| `/chatgpt/reset-credits` | `chatgptRateLimitResetCreditsBody` | `chatgptRateLimitResetCredits` | Same as above |
| `/chatgpt/reset-credits/consume` | `chatgptRateLimitResetConsumeBody` | `chatgptRateLimitResetConsume` | Same as above |
| `/claude-code/oauth/authorize-url` | `claudeCodeOAuthAuthorizeUrlBody` | `claudeCodeOAuthAuthorizeUrl` | [claude-code](upstreams-claude-code-control-plane.md) |
| `/claude-code/oauth/exchange` | `claudeCodeOAuthExchangeBody` | `claudeCodeOAuthExchange` | Same as above |
| `/claude-code/oauth/refresh` | `claudeCodeOAuthRefreshBody` | `claudeCodeOAuthRefresh` | Same as above |
| `/claude-code/setup-token/authorize-url` | `claudeCodeSetupTokenAuthorizeUrlBody` | `claudeCodeSetupTokenAuthorizeUrl` | Same as above |
| `/claude-code/setup-token/exchange` | `claudeCodeSetupTokenExchangeBody` | `claudeCodeSetupTokenExchange` | Same as above |
| `/claude-code/probe` | `claudeCodeProbeBody` | `claudeCodeProbe` | Same as above |
| `/copilot/oauth/device-login/start` | `copilotOAuthDeviceLoginStartBody` | `copilotOAuthDeviceLoginStart` | [copilot](upstreams-copilot-control-plane.md) |
| `/copilot/oauth/device-login/poll` | `copilotOAuthDeviceLoginPollBody` | `copilotOAuthDeviceLoginPoll` | Same as above |
| `/copilot/quota` | `copilotQuotaBody` | `copilotQuota` | Same as above |
| `/kimi-code/usage` | `kimiCodeUsageBody` | `kimiCodeUsage` | [kimi-code](upstreams-kimi-code.md#13-control-planeindexts) |
| `/ollama/usage` | `ollamaUsageBody` | `ollamaUsage` | [ollama](upstreams-ollama.md#15-control-planeindexts) |

Check authentication, body schema, `fullUpstreamActionError(user, record.id)` and other handler checks in order. `/chatgpt/import/preview` skips permission checks and is available to any authenticated user. Permission errors use body `{"error": …}` except for `/copilot/oauth/device-login/poll`, which uses `{"status":"error","error": …}`. `routes/testdata/vectors/kinds.json` uses `builtin: true` to record these checks and the blueprint for each built-in kind.

Registration before `/:id` gives kind routes priority for subpaths of upstreams whose IDs equal kind names. `POST /api/upstreams/stub/list-models` still reaches `list-models` when the kind lacks that route.

## 7. agent-setup.ts

Connect gateway repositories and identity to route factories in `gateway/agent-setup`. That package defines request and response formats. This section covers only injected dependencies.

| Symbol | Content |
|---|---|
| `AGENT_SETUP_ROUTE_PATH` | `/api/setup` |
| `repository` | Obtain the current `getRepo().agentSetup` on every call, forward arguments unchanged to the method of the same name, return its Promise directly and propagate errors |
| `repository.findByToken(token: string)` | Return `AgentSetupRecord` or null |
| `repository.latestByUserId(userId: number)` | Return the user's latest `AgentSetupRecord` or null |
| `repository.insertForUser({userId, token, configurationJson, now, expiresAt})` | Create and return `AgentSetupRecord` |
| `repository.updateConfiguration({userId, token, expectedRevision, configurationJson, now, expiresAt})` | Update conditionally and return `AgentSetupMutation` |
| `repository.renewLease({userId, token, expiresAt})` | Update expiration and return `AgentSetupRenewal` |
| `agentSetupPublicRoutes` | In `createAgentSetupPublicRoutes`, `userExists(id)` checks that `users.getById(id)` is non-null. `resolveApiKey(userId, keyId)` calls `apiKeys.getById(keyId)` and returns `{name, secret: key}` if the user owns the key, otherwise null |
| `agentSetupControlRoutes` | In `createAgentSetupControlRoutes`, set `publicScriptBasePath` to `/api/setup`. `getUserId` returns the current user's numeric ID and `listSelectableApiKeyIds` returns IDs from `apiKeys.listByUserId` in their original order |

Disabled keys remain selectable and allow script retrieval. Deleted keys allow neither.

See [repository.ts](gateway-agent-setup-shared.md#repositoryts) for field types and write rules and [Agent Setup routes](gateway-agent-setup.md#8-routests) for requests and responses. Under `/api/setup/:token/`, `GET` and `HEAD` match filenames `claude.sh`, `claude.ps1`, `codex.sh`, `codex.ps1`, `pi.sh`, `pi.ps1`, `pi.js`, `omp.sh`, `omp.ps1`, `omp.js`. These exact paths reach the public handler for any nonempty token segment. HEAD performs the same lease checks and returns 200 immediately on success.

Observable behavior of public routes

- Missing or expired tokens (`expiresAt <= now`), deleted users, deleted keys and keys now owned by others all yield the same 404 with an empty body.
- All responses include `cache-control: no-store`, `pragma: no-cache`, `expires: 0`, `referrer-policy: no-referrer` and `x-content-type-options: nosniff`. All except 500 also include `content-type: text/plain; charset=utf-8`.
- `/api/setup/<segment starting with 43 base64url characters>` and all descendant paths terminate here for every method, including `OPTIONS`, before logging and CORS.
- Internal errors yield 500 `{"error":{"type":"internal_error"}}`. Logs omit the error message.

`POST /api/setup`, `PUT /api/setup` and `POST /api/setup/heartbeat` use `agentSetupCreateBody`, `agentSetupUpdateBody` and `agentSetupHeartbeatBody` respectively. Control route schema errors use a separate envelope (`{"success": false, "error": {…}}`). See [zod-behavior.md](zod-behavior.md#failure-responses). Invalid JSON still yields `{"error": "Malformed JSON in request body"}`.
