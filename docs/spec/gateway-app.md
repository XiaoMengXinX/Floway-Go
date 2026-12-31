# gateway/app

`createApp` assembles the application. The deployment layer supplies runtime bindings, the environment, storage, and the loader. See [gateway-plugins.md](gateway-plugins.md) for the plugin package format, [gateway-plugins-manager.md](gateway-plugins-manager.md) for loading and eviction, and [gateway-plugins-extension.md](gateway-plugins-extension.md) for calls after registration.

## Vectors

`internal/gateway/app/testdata/vectors` follows the common format. In the default scenario of `createApp.json`, `routes` lists every `[method,path]` in registration order. Consecutive repetitions of a path indicate multiple middleware functions or handlers. In other scenarios, `matches` indicates equality with this list. `limit/webLimit` gives the server and web capacities, `host` compares function references, and `fresh` compares apps from two builds. `BUILTIN_UPSTREAM_REGISTRATIONS.json` lists each registration's catalogMode, pipelines keys, top-level function keys, and whether the runtime references are identical. For `HOST_SERVER_IMPORT.json`, see the [host specification](gateway-plugins-host.md).

`routes.json` dispatches a Request without a body to `http://app.test` using `[method,path,headers]`. The mock `session` call corresponds to `sessions.getByIdAndTouch`. It returns null for invalid, userId 1 for admin, and 2 otherwise. The `user` call corresponds to `users.getById`. Only 1 is an admin. The `lookup` call corresponds to `apiKeys.findByRawKey` and throws `Error("fixture lookup failed")`. Results include calls in order, status, Headers in iteration order, and body text, with the stack recorded as `<stack>`.

Each `UpstreamPluginDriver.*` file runs independently. The usage and matching arguments are an ordered `{id,manifest}[]`, the array returned by listMeta, and optional requirements. The usage case builds a Map from the ordered entries. `count` counts listMeta calls. `shared` checks whether the first entry for p and the second for q share the same valid reference. validateUpdate takes both arguments directly. The last section describes setup scenarios.

## upstreams/index.ts

Module evaluation builds `BUILTIN_UPSTREAM_REGISTRATIONS` and passes each original `runtime` reference to the process-wide `upstreamRegistry.register` in the order below, which determines the built-in list. ESM evaluates a given module only once. Registration exceptions stop initialization immediately.

| kind | control-plane export | catalogMode |
|---|---|---|
| copilot | copilotControlPlaneRegistration | remote |
| custom | customControlPlaneRegistration | hybrid |
| azure | azureControlPlaneRegistration | local-manual |
| vertex | vertexControlPlaneRegistration | local-manual |
| chatgpt | chatgptControlPlaneRegistration | remote |
| claude-code | claudeCodeControlPlaneRegistration | remote |
| kimi-code | kimiCodeControlPlaneRegistration | remote |
| ollama | ollamaControlPlaneRegistration | hybrid |

## plugins/host-modules.ts

`HOST_SERVER_MODULES` follows `HOST_SERVER_MODULE_SPECIFIERS` order and calls `freezeHostModules` once, using each original specifier as the key and its full ESM namespace as the value. `HOST_SERVER_IMPORT = createHostImport(HOST_SERVER_MODULES)` has signature `(specifier:string) → readonly record`. All managers in the process share these shallowly frozen modules. Exported objects, constructors, registries, and other values retain their identities. Compatibility checks and lookup are separate steps.

## app.ts, index.ts, app-type.ts

`createApp(options?: CreateAppOptions)` runs synchronously. The optional `options?.pluginManagerOptions` has type `PluginManagerOptions`. Callers can set `hostCompatTable`, `activationMode`, `maxActiveServerPlugins`, and `maxCachedWebAssetPlugins`. See the manager for defaults.

1. Each call uses `createUpstreamControlPlaneRegistry(BUILTIN_UPSTREAM_REGISTRATIONS)` to create an independent control-plane registry. It passes this registry to the upstream driver and supplies all six [contribution drivers](#contribution-drivers) to a fresh `PluginManager` in the order below. It shallow-copies the manager options and assigns `hostImport: HOST_SERVER_IMPORT` last, overriding any same-named option from a JS caller.
2. `createControlPlaneApp` creates a Hono instance. `controlPlaneOnError` handles errors. Public scripts under `/api/setup/:token/...` precede logging and CORS. The global logger, cors, and control-plane routes follow in that order. `GET /api/health`, `GET /favicon.ico`, `POST /auth/login`, OIDC and passkey sign-in routes, `GET /api/bootstrap`, and public plugin SDK routes precede the middleware for `/api/*` and `/auth/*` (`controlPlaneAuthMiddleware`). Authenticated plugin [control routes](gateway-plugins-extension.md#control-routes) precede plugin assets and the admin subtree. Dynamic upstream actions precede `/api/upstreams/:id`. The admin subtree checks `/api/*` after regular user routes. See [gateway-control-plane.md](gateway-control-plane.md).
3. Call `mountDataPlane` on the same app. Attach the models catalog registry. In lazy mode, HTTP pipelines lease `pipelineStages` by route before selecting the compiled snapshot. Upstream dispatch can nest a kind lease inside that lease. Model endpoints lease `modelsCatalog:["*"]`. Resolve repo and file store from request bindings. At mount time, `getCompiledDataPlane()` ensures compilation succeeds and throws synchronously on failure. For each path in each `PUBLIC_DATA_PLANE_ROUTES` entry, mount protocol authentication before the handler. HTTP pipelines and the Responses WebSocket retrieve the current compiled result at request time and forward the upstream kind callback when present. The WebSocket skips the stage lease. Dedicated handlers serve model lists and Gemini model information directly. The routes list defines exact paths, aliases, and order. See [gateway-data-plane-hosts.md](gateway-data-plane-hosts.md) for protocols.
4. Finally, append `controlPlaneAuthMiddleware` and a handler returning `c.notFound()` for all methods and paths. Hono proceeds in registration order only when the preceding middleware calls next. Expose the new app and manager and make the job driver available to maintenance. Construction makes no DB queries. The deployment layer decides when to load plugins. `index.ts` exports createApp and its options type. `ControlPlaneAppType` is the control-plane RPC type for the built-in tuple above. `app-type.ts` also provides `UpstreamModelsFailureResponse` and exports the tuple's `DashboardUpstreamRecordForUpstreams` under the alias `UpstreamRecord`.

Matching distinguishes trailing slashes and methods. HEAD preserves GET status and headers, releases the response stream and sends no body. Usually cors answers OPTIONS first with 204. Unknown paths without credentials return 401 `{"error":"Unauthorized"}`. Passing the final authentication check yields 404 `404 Not Found`. Authenticated requests to unknown `/auth/*` paths can query the session and user twice. Unknown `/api/*` paths also pass through the admin check first, so regular users receive 403 `{"error":"Admin privileges required"}`. A method mismatch on the data plane can also reach final control-plane authentication. Exceptions follow `internalErrorResponse` or HTTPException rules. See [gateway-runtime.md](gateway-runtime.md).

### Startup callers and configuration

The app itself reads no environment variables. The Node entry point supplies dependencies in the following order. Any uncaught exception stops subsequent steps.

- Install `initBackgroundSchedulerResolver` (asynchronous failures log `[background]` and the original error) and `initWebSocketUpgradeResolver(upgradeNodeWebSocket)`. `bootstrapNodePlatform` initializes the process.env getter, runtime kind `node`, timingSafeEqual, external resource fetcher, fetch with decoders, and HTTP encoders in order. Read `FLOWAY_FILES_DIR` with default `./data/files` and `FLOWAY_DB_PATH` with default `./data/floway.db`, then initialize FsFileStore, socket dial, SQLite, the image cache, image processor, FileDumpStore, and EventTargetChannelBroker.
- `getEnvOptional` applies defaults only to nullish values. `PORT` defaults to `8788` before JS Number conversion. An empty string becomes 0 and invalid strings can yield NaN. `RUNTIME_LOCATION` defaults to `LOCAL` and also uses LOCAL if empty after uppercasing. `HOST` defaults to `127.0.0.1`. If `NODE_ENV` strictly equals `production` and `ADMIN_KEY` is missing or empty, print `FATAL: NODE_ENV=production requires ADMIN_KEY. Passwordless admin login is only allowed on dev instances.` and exit with code 1. No trimming occurs here.
- Await `applyMigrations(db)`, construct `SqlRepo(db,fileStore)`, and call `initRepo`. `initGatewayRuntimeBindingsResolver` always returns the same `{repo,fileStore,imageProcessor,externalResourceFetcher,dumpStore,dumpBroker,pluginSdkAssets}`. `FLOWAY_WEB_DIST_DIR` defaults to `web/app/dist/client/` relative to the deployment module. `FLOWAY_PLUGIN_SDK_DIR` defaults to `api/plugins/sdk` under that directory. Both use nullish defaults.
- Create a dedicated cache with prefix `floway-plugins-` in the system temporary directory. Clean it up on exit. On SIGINT/SIGTERM, clean up and resend the original signal to this process. Only after `initPluginServerLoader(createNodePluginServerLoader(dir))`, call `createApp()` and await `pluginManager.loadAllEnabled(repo,fileStore)`. Then use `createNodeFetchHandler` to wrap app.fetch, use `startScheduledMaintenance` to register `runScheduledMaintenance`, call `createNodeHttpServer`, and listen. Background maintenance errors use prefix `[scheduled-maintenance background]`. The listening log reads `Floway listening on http://localhost:<actual port>`.
- Workers first initialize the static platform, Sval loader, waitUntil scheduler, WebSocket resolver, and per-Request bindings resolver. They create one `lazy` app with server capacity 3 and web capacity 16. Each request tries the SPA first, then creates its own platform and repo and sets bindings. Missing bindings throw `Missing Cloudflare per-request runtime bindings`. In this mode a lease triggers loading.

## Contribution drivers

The manager attaches setup methods and collects diagnostics in table order. A supplied requirements object matches nothing for an absent key or empty list. An omitted object uses the last column. Only plugins declaring the relevant contribution qualify.

| Driver | Explicit lease requirements | Omitted requirements |
|---|---|---|
| upstreams | Any requested kind, including built-in overrides | Kinds of all stored upstreams |
| customModelMetadata | Provider plugin ids | Providers referenced by custom upstreams with model fetching enabled |
| modelsCatalog | List containing `*`. Other nonempty lists throw `Unsupported modelsCatalog lease requirement: <values joined by comma and space>` | All |
| pipelineStages | Any matching route or an unrestricted stage | All |
| scheduledJobs | Any requested job id | None |
| controlRoutes | Plugin ids | None |

Only upstreams and custom metadata contribute usage references. For each custom upstream referencing a declaring plugin in `config.metadataProviders`, report type `customModelMetadata`, contribution id equal to plugin id, and resource id and name from the upstream. Removing a referenced provider fails with `Cannot update plugin: custom model metadata contribution is still in use.`. The jobs driver manages [job history](gateway-scheduled.md#plugin-jobs) on update and uninstall. See [extensions](gateway-plugins-extension.md) for registration and dispatch.

## plugins/upstream-driver.ts

`UpstreamPluginDriver.constructor(controlPlaneRegistry)` retains the supplied registry reference. `type` is always `upstreams`. The runtime uses the global `upstreamRegistry`. The driver follows JS Map/Set insertion order. Object.entries enumerates only own enumerable string keys. The following functions are synchronous unless marked async. Uncaught exceptions propagate to the caller.

### Matching and reference checks

- `UpstreamPluginDriver.inspectUsage(manifests: Map<id,PluginManifest>, repo) → Promise<Map<id,PluginUsageRef[]>>` initializes an empty array for each Map key. In manifest declaration order, map each kind for which `upstreamRegistry.isBuiltin(kind)` is false to all plugins declaring it. Return immediately if there are none. Otherwise call `repo.upstreams.listMeta()` exactly once. In result order, append each matching resource's `{contributionType:"upstream",contributionId:kind,resourceId:id,resourceName:name}` to every declaring plugin's array, sharing one ref per resource. The resource's enabled flag, current owner, and actual activation outcome have no effect. Built-in kinds can fall back to their original registration and therefore do not block uninstall.
- `UpstreamPluginDriver.validateUpdate(nextManifest,usage)` retains usage entries whose type strictly equals `upstream` and whose kind is absent from the new declaration set. Return `{ok:true}` if empty, otherwise `{ok:false,error,inUse:filtered original entries}`. The error is `Update removes upstream kind(s) still in use: <kinds>`, with kinds deduplicated in first-seen order and joined by `, `.
- `UpstreamPluginDriver.resolveMatchingPluginIds(records:{id,manifest}[],repo,requirements?) → Promise<string[]>` reads only `requirements.upstreams` when requirements are supplied. Return [] immediately for a missing key or empty array, otherwise build a Set. Only when requirements is undefined, call listMeta once and collect all kinds, returning [] for an empty table. In records order, append record.id once if any declaration matches. Include built-in kinds and preserve duplicate records. All three functions treat missing `contributions.upstreams` as an empty array.

### Staged registration

`UpstreamPluginDriver.createSetupSession(pluginId,manifest)` creates a separate registration array on each call. `attachContext(ctx)` directly assigns `ctx.registerUpstream(registration)`, which appends the original reference and returns undefined on every call. `preflight()` and `activate()` each run `stagePluginUpstreams` once. Mutations to the original objects and subsequent additions are visible on the next run. Calls do not drain the queue. Both return `{hasDeclaredContributions,hasActiveContributions,hasErrors,overlayChanged,diagnostics}`, indicating respectively whether the declaration count exceeds zero, the healthy count exceeds zero, any severity is error, the overlay changed, and the ordered diagnostics array.

preflight leaves the registries untouched and sets overlayChanged=false. activate calls `setPluginOverlay(pluginId,...)` on the runtime registry with the healthy runtimes and then on the control-plane registry with the healthy registrations themselves. Both calls run and either returning true indicates a change. An empty array clears the previous overlay. `UpstreamPluginDriver.deactivate(pluginId) → boolean` calls `clearPluginOverlay` on both in the same order and returns their logical OR. `UpstreamPluginDriver.commitChanges() → void` calls `rebuildCompiledDataPlane` and replaces the current snapshot only after full compilation succeeds. Failures propagate. See [upstreams-core-shared.md](upstreams-core-shared.md) for overlay reference comparisons, versioning, and notifications.

`stagePluginUpstreams(pluginId,manifest,registrations)` builds declaredKinds and an initially empty seenKinds. It runs `stageSingleRegistration(pluginId,rawReg,declaredKinds,seenKinds) → {diagnostics,registration?}` for each submission in order, collecting diagnostics and healthy registrations in sequence. Finally it appends a missing-registration diagnostic for each unseen declaration in manifest order. It returns `{declaredCount,diagnostics,healthyRegistrations}`. Every diagnostic starts with `side:"server",severity:"error"` followed by `code,message,detail`.

| Order | Failure condition and SETUP_THROW message | detail |
|---|---|---|
| 1 | `Upstream registration "<k>" does not implement the required control-plane/runtime contract.` | Original rawReg?.kind if a string, including the empty string, otherwise `<unknown>` |
| 2 | `Plugin "<id>" registered upstream kind "<k>" which is not declared in manifest.json contributions.upstreams.` | k |
| 3 | `Plugin "<id>" registered duplicate upstream kind "<k>".` | k |
| 4 | `Upstream kind "<k>" is already registered by active plugin "<owner>".` | If `upstreamRegistry.getPluginOwner(k)` is non-null and differs from this id, detail is the owner |
| Last | `Plugin "<id>" declared upstream "<k>" in manifest.json but did not register it during setup().` | k |

The first four checks short-circuit on failure. Mark the kind as seen immediately after passing 3. Before 4, reject an override of an unknown built-in with `CONTRIBUTION_ACTIVATION_FAILED`, detail k and message `Upstream "<k>" declared overridesBuiltin: true, but Floway has no built-in upstream with that kind.` A successful override replaces the entire runtime at its built-in position. Deactivation restores the original reference. A previous claimant that failed to activate needs a fresh activation. A shape failure can therefore also produce a missing-registration diagnostic. Owner conflicts, blueprint failures, and failure of all pipelines already count as seen. The following rules cover these checks and subsequent validation.

1. Check 1 uses `isValidRegistrationShape(value) → boolean`. In order, require `isRecord` (a non-null, non-array object), a nonempty string kind, a runtime record with a strictly identical kind, a string runtime.catalogMode in the `VALID_CATALOG_MODES` set `remote, local-manual, hybrid`, a pipelines record, a getModels function, a defaultOptions record, and a constructible top-level createBodyFields record. Then require normalizeConfig, serializeRedacted, serializeFull, and serializeBlueprint to be functions in that order. `isConstructibleCreateBodyFields(kind,fields)` builds z.object with `kind:z.literal(kind)` followed by the spread fields, which can override the same key. It immediately calls `safeParse({})` to trigger lazy Zod compilation. Any nonthrowing result counts as true, including validation failure. Exceptions during construction, spreading, or parsing yield false.
2. `validateBlueprintSmoke(reg) → diagnostic|null` synchronously calls `serializeBlueprint(createUpstreamBlueprintBase(reg.runtime.defaultOptions))` with reg as this. The result must be a non-null object with a strictly identical kind. Failure produces `serializeBlueprint() must return an object with kind="<k>"`. Any exception becomes SETUP_THROW `Upstream "<k>" serializeBlueprint() failed: <detail>` and stops processing this entry. Here and below, `upstreamErrorMessage` extracts Error.message or String(thrown).
3. `validateUpstreamPipelines(kind,pipelines)` iterates in Object.entries order, skipping undefined and counting all other values, including null, in declaredOpCount. If `Object.hasOwn(PROTOCOL_OPS,op)` is false, append `CONTRIBUTION_ACTIVATION_FAILED` with message `Upstream "<k>" declared unknown protocol op "<op>".` and op as detail. For each remaining entry, `validateUpstreamPipelineForDataPlane(op,pipeline)` compiles the pipeline itself and then a gateway preflight composition containing only that pipeline to verify available request keys and the response. Failure uses the same code with `Upstream "<k>" pipeline "<op>" failed compilation: <detail>`. Success retains the original pipeline reference. Return `{healthyPipelines,declaredOpCount,healthyOpCount,diagnostics}`. Stop only if the declared count is positive and the healthy count is zero. An empty map is valid.
4. Shallow-copy runtime, replacing pipelines with the healthy map. Extract the original createRoutes and shallow-copy the remaining own enumerable top-level fields. Whenever createRoutes is defined, `validateUpstreamRoutes(kind,createRoutes) → diagnostic|null` synchronously calls `createRoutes(SMOKE_ROUTE_DEPS)` without a receiver. It checks only that the result's `fetch` is a function, otherwise throwing `createRoutes() must return a Hono instance`. On exception, append `CONTRIBUTION_ACTIVATION_FAILED` with `Upstream "<k>" control-plane routes failed initialization: <detail>`. Only on success, restore the original createRoutes function at the end of the new registration, retaining the healthy runtime and other fields. The route instance created here is discarded.
5. `SMOKE_ROUTE_DEPS` exposes `fullUpstreamActionError`, `listPluginsWithContribution` and `saveUpstream` in order. Each returns a rejected Promise with `Route smoke test must not invoke <method> during setup`. The synchronous check does not await these Promises.

### Constructing setup vectors

These isolated driver fixtures bypass manifest parsing. Each case starts with an independent plugin p, kind x, and manifest declaration [x]. The registration has a runtime of the same kind, local-manual, empty defaultOptions and pipelines, getModels resolving to [], `createBodyFields.config=z.string()`, the three required no-op functions, serializeBlueprint returning `{kind}`, and createRoutes returning an empty Hono instance. Attach and register first. Record before after preflight and during after activate, then commit and compare snapshot references. Call deactivate twice consecutively before recording after. The state tuple contains runtime owner, control-plane owner, runtime.has, and control-plane.has. shape checks runtime identity across both sides, fresh top-level and runtime objects, and shared fields. log records in order whether blueprint received the correct this and default options references, whether routes received undefined as this, and the deps keys. errors collects deps rejections in call order.

| mode | Changes to baseline input |
|---|---|
| valid, remote, hybrid, override | Unchanged, corresponding catalogMode for remote and hybrid, built-in custom for override |
| nothing, duplicate, bad-then-good, undeclared, missing | Empty declarations and registrations, same entry twice, prepend an object containing only kind, declare only y, declare x and y |
| conflict, replace | q already owns runtime x, or p already has x on both sides and submits zero registrations this time |
| empty-kind, null, runtime, kind, catalog | Empty top-level kind, null registration, null runtime, runtime.kind=y, catalogMode=other |
| pipelines, defaults, fields, schema | Replace the corresponding field with an array, or set config to 42 for schema |
| getModels, normalizeConfig, serializeRedacted, serializeFull, serializeBlueprint | Delete the corresponding function |
| blueprint-null, blueprint-kind, blueprint-throws | Return null, return kind wrong, throw the string oops |
| route-throws, route-null, route-object, route-deps | Throw Error("bad routes"), return null, return an object with only a fetch method, call the fixture dependencies in sequence and collect rejections |
| unknown, undefined, mixed | Own key toString points to azure's openaiEmbeddings, other is undefined, or set other to an empty object, openaiEmbeddings to the azure value, and rerank to null in order |
| bad-edge | openaiEmbeddings uses a pipeline named edge requiring extra in addition to UPSTREAM_REQUEST, with OPERATION_RESPONSE and a single terminal last requiring extra and producing required response and optional outbound.dialStartedAt |
| late, mutation | Register only after preflight, or change runtime.kind to y after preflight |
