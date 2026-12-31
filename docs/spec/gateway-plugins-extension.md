# Gateway plugin extensions

## Scenario format

Each item in `internal/gateway/plugins/testdata/vectors/{control,pipelines,broken}.json` is an independent app scenario. Use the original bytes of plugin archives in `plugins/<install>.flwplg` under the same testdata directory. control covers custom actions, configuration, models, restarts, built-in overrides, and fallback. pipelines covers HTTP, SSE, short-circuiting, exceptions, and cancellation. broken covers failure paths by plugin name from audit through partial activation. See the [host interface](gateway-plugins-host.md) for standalone reproduction conditions for hostCases, platformCases, and languageCases.

- Initialize an empty FileStore and a fully migrated SQLite database. Seed admin id=1 and regular user 2 with username=alice. The baseline creation time is `2026-01-01T00:00:00.000Z`. Test key ids `k_admin` and `k_alice` correspond to users 1 and 2 respectively. Set name to `Key <id>`, enabled=1, key to `raw-<id>`, and server_secret to the lowercase hexadecimal SHA-256 digest of the UTF-8 id. Use fixture values only. The environment is node, production. The mock fixes ADMIN_KEY at `admin-secret`.
- Initial UTC is `2026-06-01T00:00:00.000Z`. For upstreams, set sort_order to the array index, name=id, enabled=1, hue=210, version=7, option_overrides={}, disabled_public_model_ids=[], proxy_fallback_list_json to `[{"id":"direct_fetch"}]`, and created_at and updated_at to the baseline creation time. config defaults to `{baseUrl:"https://<id with the first underscore replaced by a hyphen>.test/v1",apiKey:"sk-1"}` and state to null. Set models_cache_revision to MODEL_CATALOG_REVISION and models_cache_fetched_at to the initial time in milliseconds minus 60000. Apply row overrides to DB fields last.
- Each models entry is `[id,endpoints,extra?]`. Start model_json with `{id,upstreamModelId:"up-<id>",limits:{},kind,endpoints,upstreamData:{},options,opaqueBlobCompatibilityScope:{bindToUpstream:true}}`. Take options from the upstream options or {} and apply extra overrides last. If the first endpoint key contains Embeddings, use embedding. For rerank or decision, use the same name as kind. Otherwise use generation. Set source to auto and disabled=0 in upstream_models.
- Advance the clock by 1000ms before each step. For restart, call resetForTesting, rebuild the app, call loadAllEnabled, and compare the fields specified in reports. Otherwise append path to `http://gw.test` and send a request. install defaults to POST `/api/plugins` with the archive as body and as=admin. Other requests default to POST when json or body is present and GET otherwise. An explicit method overrides the default. For as=admin use `x-floway-admin-key`. For key and alice use the corresponding fixture's Bearer key. Omitting as means anonymous access. When json is present, use JSON.stringify and content-type application/json, then apply headers.
- Select the first unused exchanges entry matching the original URL. For error, throw an Error with the same message. Otherwise default status to 200 and use the literal string, JSON for an object, or an empty body. Each sse array item produces a separate UTF-8 chunk formatted as `data: <string or JSON>\n\n`. Close after the last item. Headers default to application/json or text/event-stream. In trace, http records the method, URL, Headers iteration order, and decoded request body. http.cancelled records reason.name or the string representation of the reason. unusedExchanges counts unused entries, allowing routing to fail before sending.
- response includes status, headers, and a UTF-8 body when nonempty (preserve the BOM and use `$bytes` for invalid UTF-8). If an installation result specifies only a body object, project onto the listed fields. For abortAfter=N, read only N chunks, record chunks (`<end>` for early termination), then abort the request and cancel the reader. Await registered background tasks. logs holds warn/error arguments and output holds other console arguments. Ignore request logger lines. `<stack>` represents a stack value or frames in logs, `<opaque>` a long opaque field, and `<random>` the randomly generated part of an id. Compare all remaining JSON text and SSE ordering exactly.

## Registration lifecycle

The default factory receives the synchronous host import function. Await `setup(ctx)` and ignore its return value. The context starts with `pluginId, kv, files`, then adds every method below in order, regardless of declarations. Each preflight and activation creates a new session. Registrations made after setup settles have no effect on the committed overlay.

| Method | Registration contract |
|---|---|
| `registerUpstream(registration)` | One per declared kind. See [upstream validation](gateway-app.md#staged-registration) |
| `registerCustomModelMetadata(enricher)` | One function per plugin. Only the first call can supply it |
| `registerModelsTransform(id, transform)` | Function taking entries and context |
| `registerModelsFormatter(id, formatter)` | Object with `match(ctx)` and `format(entries, ctx)` |
| `registerPipelineStage(id, step)` | Step compiled at its declared anchor |
| `registerScheduledJob(id, handler)` | Function invoked by the [scheduler](gateway-scheduled.md#plugin-jobs) |
| `registerControlRoutes(app)` | One Hono app with callable fetch and an array of routes |

For catalog entries, stages and jobs, check nonempty string id, declaration and duplicate in call order. A declared id counts as seen before handler validation. Retain the first registration and report missing ids last in declaration order. Process transforms before formatters. Registration errors produce server `SETUP_THROW` diagnostics. Healthy siblings can activate. The control route method synchronously throws on undeclared use, repeated registration or invalid app, in that order. An uncaught throw fails the entire setup. Missing declared routes produce a diagnostic with detail `controlRoutes`. See the [manager](gateway-plugins-manager.md#setup-and-evaluation) for combined status and rollback.

## Upstream registrations

`defineUpstreamControlPlaneRegistration()(registration)` preserves the object reference. The top-level registration kind equals runtime.kind. The activated control-plane and runtime objects are separate shallow copies. Nested fields and functions remain shared. pipelines contains only entries that passed preflight. For ordinary methods, pay attention to the receiver at each call site, especially the extracted createRoutes during preflight and registration.createRoutes at runtime.

## Control-plane calls

In the signatures below, record is an UpstreamRecord with camelCase runtime fields. config and state are values managed by the kind, and state may be null. On the wire, base and request fields use snake_case. See [upstreams-core-control-plane.md](upstreams-core-control-plane.md) and [upstreams-core-shared.md](upstreams-core-shared.md) for complete types.

| Registration field | Invocation, return value, and defaults |
|---|---|
| createBodyFields | Zod raw shape. Dynamic creation requests use validateCreateUpstreamBody after acquiring a lease by kind. See the control-plane specification for schema composition and issues |
| normalizeConfig(record) | Synchronously returns normalized config on creation and update. Updates merge the patch first, then pass the complete next record. Validation exceptions become 400 responses |
| mergeConfigPatch?(existing,patch) | patch must be a record. Supports custom synchronous merging. By default, use structuredClone to copy the old config object and patch, then shallow-merge them. Use {} for a non-record old config |
| validateCreateState?(raw), validateManualModels?(raw) | On creation validate manual_models before state. Inputs may be undefined. validateManualModels returns an array of model configurations or undefined to omit the write. Both creation and update call the manual validator as a standalone function. Updates validate only when manual_models is submitted |
| stateSurvivesConfigChange?(previousConfig,nextConfig) | After update normalization, extract the function and call it directly. Set state to null on a falsy result |
| normalizeImportState?(raw), normalizeImportConfig?(record) | During backup import, validate models and obtain state first, using null without a state hook. Then extract normalizeImportConfig or normalizeConfig and call it as a standalone function |
| serializeBlueprint(base) | Synchronously returns a blueprint containing kind. In order, base has empty strings for id/name, enabled=false, usage_refresh_interval_minutes/sort_order=0, empty strings for created_at/updated_at, option_overrides={}, the original runtime.defaultOptions reference for option_defaults, separate fresh empty arrays for disabled_public_model_ids and proxy_fallback_list, and model_prefix=null |
| serializeRedacted(base,record,manualModels), serializeFull(base,record,manualModels) | Synchronously returns the wire record for the corresponding access level. manualModels defaults to []. base also includes hue and actual field values. option_defaults prefers runtime.optionDefaultsForRecord(record), falling back to defaultOptions for nullish results. Exports use Full. When the plugin is unavailable, the gateway applies its fallback rules. Backups preserve original config, state, and nonempty manual_models |
| projectResponse?(record,{includeQuota}) | Returns a Promise. Await extra fields first, then call the appropriate serializer, prune deleted proxies, add modelsCache, and finally spread the extra fields, which may override earlier keys |
| createRoutes?(deps) | Synchronously returns a Hono sub-app with relative paths. Create and cache it on the first real request using this kind. Registry notifications clear the entire action cache |

The actual deps passed to `createRoutes` include `listPluginsWithContribution(type)` for enabled providers, `saveUpstream({previous,next,manualModels?,refreshContext:{runtimeLocation,scheduler}}) → Promise<StoredUpstreamRecord>` and `fullUpstreamActionError(user,upstreamId) → Promise<null|{status:403 or 404,error:string}>`. On creation previous is null. The kind callback in saveUpstream acquires a lease using the current getRepo and getFileStore. Plugin actions invoke their own permission checks. Regular authentication runs before the action.

`/api/upstreams/:kind/*` applies for a built-in slug or namespaced kind such as `acme.demo:vendor` when the path starts with the exact kind prefix followed by a slash and a subpath matches. Treat the colon as literal, including when received as `%3A`. Look up the registration within the lease. Match HEAD subpaths as GET. A match only on `ALL /*` counts as unmatched. Without an action, continue outer routing. On a match, forward the original Request with env and any executionCtx preserved. Temporarily store apiKey, user, sessionId, authMethod, and clientSettings in a WeakMap keyed by the original Request. Sub-app middleware restores each value. Delete the entry in finally. Missing forwarding context throws `Missing forwarded AuthVars for dynamic upstream action request`. See [gateway-control-plane-upstreams.md](gateway-control-plane-upstreams.md) for errors and CRUD order.

## Runtime calls

- Required fields are `defaultOptions`, `catalogMode`, `getModels(record,{fetcher,repo,manualModels?,signal?}) → Promise<UpstreamModel[]>`, and `pipelines`. By default, `requiresNetworkForModels?(record)` returns true unless catalogMode is local-manual. For remote, pass empty manualModels when refreshing saved models. Otherwise read listManualModels. fetcher is the current request's Fetcher or a dedicated offline Fetcher. Offline fetch rejects with `Unexpected network fetch while refreshing a local-only upstream catalog`. repo is the result of createUpstreamRuntimeRepo. Spread the result into a new array. See [gateway-catalog.md](gateway-catalog.md) for failure persistence and version conditions.
- `projectManualModels?(record,manualModels)` synchronously returns an UpstreamModel array, defaulting to [] when saving manual models. `sameRemoteConnection?(previous,next)` determines whether the remote connection can be reused. `optionDefaultsForRecord?(record)` selects default options per record. The fetcher in `runScheduledTask?(record,{fetcher,repo}) → Promise<void>` takes record and asynchronously returns a Fetcher. See [gateway-scheduled.md](gateway-scheduled.md) for scheduling.
- pipelines maps optional ProtocolOp keys to Pipeline values. See shared constants in hostCases for exact key order. `upstreamSpace` defines keys shared by upstream and downstream. `protocolOpSpaces[op]` provides an independent space for each op. `UPSTREAM_REQUEST` requires upstream, model, and payload. `UPSTREAM_ANTHROPIC_REQUEST` also requires an anthropicBeta string array. `UPSTREAM_OPENAI_RESPONSES_REQUEST` also requires action (generate or compact). The gateway may also provide `inbound.http.headers`. `OPERATION_RESPONSE` requires response. The optional `outbound.dialStartedAt` uses monotonic clock milliseconds. compose uses required/optional themselves. Stage declarations use required()/optional().
- stage.execute receives the request record and scope. UpstreamServices provides `http.fetcher(snapshot)`, optional http.capture, repo, optional ws, gracefulInterrupt, responsesSession, and fileStore. Wrap successful operations in a Result with `operationOk(head,body)`. A Resource body transfers the right to consume it along with the body. Both `protocolError(status,error,headers=[])` and `rawError(head,body)` carry head. `transportError(error,head?)` permits an absent head before dialing. `abortedError(signal?,fallbackReason?)` preserves the cancellation reason. isUnauthorizedOperationResponse recognizes only protocol or raw responses with head.status equal to 401.
- Streams advance on demand. Generators yield Result values built with ok/err. Yielding again after err reports `Stream yielded a value after terminal Err`. An ordinary value reports `Stream must yield Result values created with ok() or err()`. See the [host interface](gateway-plugins-host.md) for cancellation and scope cleanup and [upstreams-core-stages.md](upstreams-core-stages.md) for HTTP stages.

## Plugin storage

All methods return Promises. Check the [activation gate](gateway-plugins-manager.md#storage-activation) first, then key, data and options. Closed handles reject with `Plugin "<id>" cannot invoke <surface> during setup(ctx) or dry-run preflight; capture <surface> in setup(ctx) and call it inside runtime handlers instead.` Substitute `ctx.kv` or `ctx.files`. Resolve the repository and file store on each call for the owning plugin id. Keys are nonempty strings of at most 512 UTF-16 units without NUL. Lone surrogates become U+FFFD. An entry expires at `expiresAt <= now` in Unix milliseconds, even before cleanup. A numeric TTL must be a positive safe integer with a safe expiry sum. Only compareAndSet accepts null to clear expiry.

Both stores support `list({prefix,cursor,limit}?)` returning `{items,nextCursor}`. Use literal case-sensitive prefixes, ascending UTF-8 byte order, an exclusive key cursor and limit 1–10000 (default 1000). Return the last key as cursor only when another live match exists, otherwise null. Each page is a fresh read. Deletion removes expired rows too and returns true only for a live row.

### KV

`get` returns null or `{key,value,version,expiresAt,updatedAt}`. JSON must serialize to at most 1048576 UTF-8 bytes. Reject nonfinite top-level numbers. Nested nonfinite numbers serialize as null. Malformed stored JSON rejects the read or whole list page. A missing or expired entry starts at version 1. Each successful mutation of a live value increments its version.

- `set(key,value,options?)` returns the version. Omitting `ttlMs` clears expiry.
- `setIfAbsent` only creates. `compareAndSet(key,expectedVersion,value,options?)` requires a live match and validates a positive safe version before the value. It preserves expiry on omission and clears it on null. Both return `{ok:true,version}` or `{ok:false}`.
- `increment(key,delta=1,options?)` atomically adds a finite delta with SQLite arithmetic and returns the new number. A missing or expired key starts from zero. Nonnumeric values and nonfinite sums fail without mutation. Omitted TTL preserves live expiry. With `ttlMs`, `ttlMode` defaults to `reset` and `create-only` preserves live expiry. A mode requires a TTL.

### Files

`head` and list entries expose `{key,contentType,sizeBytes,expiresAt,updatedAt}`. `get` adds `data` and `getStream` adds `body`. Both accept `{range:{offset,length}}`, clamp at EOF and retain the full size. Missing blobs return null even when metadata remains visible.

`put` accepts UTF-8 strings or Uint8Array, defaulting to `text/plain; charset=utf-8` or `application/octet-stream`. Trim a supplied nonblank content type. `putStream` validates options before reading a ReadableStream of Uint8Array chunks and cancels on failure. Write a new `plugins-data/<pluginId>/<uuid>` blob completely, then sample time for metadata and expiry. Omitted TTL clears expiry. Last metadata write wins. On failure clean up the new blob and preserve the original error. Overwrites queue the old blob for collection. Delete removes metadata before awaiting blob deletion, leaving failed deletions queued.

## Custom model metadata

`GET /api/upstreams/custom/metadata-providers` lists `{providers:[{id,name}]}` with localized names, including standby providers. Custom upstreams select unique plugin ids in `config.metadataProviders`. Disabled model fetching skips providers. The manual refresh signal propagates client cancellation and remains untriggered on a normal return. In lazy mode a manual or post-save refresh leases the kind and requested providers together when the kind is registered. Otherwise lease the kind first and nest the provider lease. Inference and model listing do not request these providers.

Resolve every provider before fetching. The first missing provider raises `UpstreamPluginDependencyUnavailableError` and manual refresh returns 409 with `{error,modelsCache}`. Remove models overridden manually. In configured order check abort, then call each enricher with copied `{model,rawItem?}` entries and `{pluginId,upstreamId,baseUrl,authStyle,kv,files,signal}`. Await a replacement array validated as manual model configurations. Require unique upstreamModelId and unique catalog id per kind. Preserve rawItem, created and owned_by by upstreamModelId. New ids lack rawItem. A failure aborts refresh. Place manual models first and discard conflicting automatic entries again.

## Models catalog

After authentication lease `modelsCatalog:["*"]` in lazy mode. Sort formatters and transforms separately across plugins by ascending order (default 0), then id in UTF-16 order. On list endpoints call formatter methods with the formatter as receiver. The first synchronous boolean true from `match(ctx)` wins before loading the catalog. Otherwise choose Gemini, Codex, Pi, OMP, TypeSafe, Claude Code or default in that priority. Load all visible models and aliases, apply transforms sequentially, then format. A selected plugin must return a Response, passed through unchanged. Only the built-in Codex formatter loads its client catalog, after transforms. Control-plane lists and inference selection use their own data.

Each entry is `{model,contributions:[{upstream:{id,kind,name,hue},model}]}`. Aliases concatenate reachable target contributions in order, including duplicates. Freeze the plugin-facing array, entries, public models, contribution arrays and their upstream and model objects. Nested fields such as limits remain mutable. Validate every transformed array and freeze it before the next handler. Duplicate ids and additional fields are allowed. Invalid output or handler exceptions fail the request with the client's 502 error format. Lease failures reach the global 500 handler.

The frozen context supplies `pluginId,kv,files,user,apiKey,headers,url,signal`. Reuse frozen user and key objects per request. The key exposes its own `id,name,upstreamIds`. Give each handler fresh headers and URL, applying the [control route](#control-routes) credential filter and always reserializing the query.

Gemini filters after transformation for generation models with chat or image endpoints. The single-model routes `/v1/models/:id` and `/v1beta/models/:id` run transforms over the entire catalog, skip both formatter methods and return the first listable exact match in Gemini format or 404.

## Pipeline stages

Authenticate, acquire the route lease in lazy mode, then select the compiled HTTP pipeline. Within each anchor sort stages by order (default 0), then id in UTF-16 order. Responses traverse the stages in reverse. The same request shares one auth object across anchors through GatewayServices.

| Anchor | Request position and keys | Short circuit |
|---|---|---|
| `before-read-body` | Before reading, with `inbound.http.url`, method, headers and raw byte stream. Can supply `inbound.http.maxBodyBytes` | `inbound.http.response` |
| `after-parse` | After protocol parsing, with headers, payload and normally modelId | `inbound.http.response` |
| `after-routing` | After candidate selection, filtering and affinity unpacking, before failover. Adds candidates | `response` |
| `per-attempt` | Inside failover for each candidate, with candidate, upstream, model, payload and headers | `response` |

The outer two anchors see encoded HTTP responses, including SSE as byte streams. The inner two see operation results. Headers exclude authorization, x-api-key, x-goog-api-key, x-floway-admin-key and x-floway-session. The URL retains query credentials. A nonnegative safe integer byte limit accepts equality. An oversized Content-Length or observed overflow cancels the body and returns 413. Invalid limits, thrown stages and empty routed candidates yield 500 before headers commit. An after-routing error bypasses failover. A returned per-attempt error tries the next candidate. On exhaustion use the earliest Retry-After, falling back to the last failure.

Alpha Search lacks modelId after parsing and reaches the inner anchors only on passthrough. Gemini runs the outermost anchor before action dispatch and compiles the others for both generate and countTokens, which lacks stream. Codex aliases use the same route key. WebSockets and internal subrequests skip plugin stages.

Preflight each affected route in [route key order](../../internal/gateway/plugins/shared/contributions.go), combining candidate stages with other plugins' stages. Where others contribute, also compile the candidate alone. Emit one `CONTRIBUTION_ACTIVATION_FAILED` per failing route. Any compilation failure prevents all stages of that plugin from activating. Successful activation installs the precompiled result. Existing requests retain their snapshot.

## Control routes

All methods on `/api/plugins/:id/ext` and its descendants precede asset routes. Authenticate first (401). Invalid id, absent enabled manifest or missing declaration returns 404 `Plugin control routes not found.` Apply the stored policy before leasing `controlRoutes:[id]`. The default admin policy rejects non-admins with 403 `Admin privileges required` and admin API keys with 403 `Direct admin authentication (session or x-floway-admin-key) is required`. The authenticated policy accepts any authenticated user. A missing active app returns 503 `Plugin "<id>" control routes are unavailable.` Recheck the active policy before dispatch.

Match the subpath after ext, defaulting to `/`, while retaining the full request URL path. Remove all case-sensitive `key` parameters, reserializing only when present. Strip api-key, authorization, cookie, proxy-authorization, set-cookie, x-api-key, x-floway-admin-key, x-floway-session and x-goog-api-key. Forward method, signal and streaming body except for GET and HEAD bodies. Supply no environment bindings. The sole variable is frozen `auth:{user:{id,username,email,isAdmin},authMethod,apiKeyId}` with frozen user and null key id outside API key authentication.

Cache dispatch by app instance. Middleware and custom onError run. An unmatched route returns plain `404 Not Found` even with custom notFound. HEAD uses GET without a response body. Only a host HTTPException maps to its status and `{error:message}`, ignoring attached responses. Other exceptions use 500 internal_error. The lease ends when the Response is produced.

## Dashboard

Web setup receives `pluginId,registerUpstream,registerPanel`. Upstream labels use the localized manifest displayName. A panel-only entry loads on demand. An enabled plugin's declared panel appears between diagnostics and actions. Resolve its localized title or use the Dashboard default. `registerPanel({component,load?})` requires a declaration, one valid React component and an optional function. Invalid or duplicate registrations throw. Missing registration yields a web `SETUP_THROW` diagnostic.

Before navigation completes, call load with `{pluginId,apiBase,fetch,signal}`. The component receives `{pluginId,apiBase,fetch,initialData}`, with undefined initialData when load is absent. Fetch adds session headers and restricts requests to the same origin under `/api/plugins/<encoded id>/ext`. A 401 leaves the session intact. Load errors affect only the panel. Panels do not participate in server activation.
