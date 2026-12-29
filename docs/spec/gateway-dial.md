# gateway/dial behavior specification

The Go package `internal/gateway/dial` converts an upstream’s proxy fallback list into a `Fetcher` and a `WebSocketDialer`. It tries proxies and direct connections in order, tracks failure backoff per (proxy, upstream) pair and keeps requests replayable.

Contents — [Golden vector format](#golden-vector-format), [Types and dependencies](#types-and-dependencies), [colo-match.ts](#colo-matchts), [fallback.ts](#fallbackts), [transport-error.ts](#transport-errorts), [replayable-request.ts](#replayable-requestts), [fetcher.ts](#fetcherts), [websocket-dialer.ts](#websocket-dialerts), [proxy-catalog.ts](#proxy-catalogts), [per-request.ts](#per-requestts)

## Golden vector format

Additional error fields (`stage`, `cause`, `errors`, etc.) and `{"$thrown"}` follow [libs-proxy.md](libs-proxy.md#golden-vector-format), including its rules for comparing engine-generated text in causes.

| File | Format |
|---|---|
| `entryMatchesColo`, `resolveFallbackPlan`, `InvalidProxyConfigurationError` | Ordinary functions. Results for `InvalidProxyConfigurationError` also include `hasCause` and `failoverEligible` |
| `runUpstreamTransport` | `args[0]` is `{return}` or `{throw: errorKey, value}`. The `args[1].aborted` flag gives signal state. The `sameIdentity` flag indicates the original error was thrown and `isBodySource` indicates the nested body source error was thrown |
| `runTwoPassDial` | The first item `errorCatalogue` maps error keys to errors. Remaining items are scenarios. In `scenario.outcomes`, each ID specifies attempt results. Missing or `ok` means success, `abort+<key>` aborts the signal before throwing and arrays give successive outcomes. The `events` list records the full order of repo calls, `socketDial` acquisition and attempts. Logs appear in `warnings` |
| `createReplayableRequest` | `args` is `[url, init]`. The `prepared` field holds the preparation result. Fields `fetchInitBefore` and `fetchInitAfter` capture `fetchInit()` before and after preparation |
| `createFetcher`, `createWebSocketDialer` | `args` supplies the list, outcomes and request. The `events` list records calls to injected runners. The `options.keys` list contains the keys present in the supplied options |
| `loadProxyCatalog` | Ordinary function with `events` recording repo calls |
| `perRequest` | `symbol` identifies the factory under test, `proxies` supplies the proxies table, `args.step` specifies the action and `events` records repo calls. Platform fetch returns 200 with body `native`. Socket connections always fail |

Request body markers include `$stream` (ReadableStream), `$replayable: contentLength`, `$formData`, `$urlSearchParams`, `$blob`, `$arrayBuffer` and `$headers` (enumerated Headers entries). The markers `$signal` and `$decoders` indicate that the corresponding objects were supplied. Vectors represent multipart boundaries as `BOUNDARY`. The runtime generates random values.

## Types and dependencies

| Type | Fields |
|---|---|
| `ProxyFallbackEntry` | `id` is a proxy ID, `direct_fetch` or `direct_connect`. Optional field `colos?: string[]` |
| `ProxyEntry` | `config: ProxyConfig`, `dialTimeoutMs: number \| null` (null uses the default deadline) |
| `ProxyCatalog` | `proxyById` and `parseErrors`, both maps keyed by ID |
| `FallbackDialConfig` | `repo.proxyBackoffs`, `upstreamId: string \| null`, `fallbackList`, `proxyById`, `runtimeLocation: string \| null`, `socketDial(): SocketDial` (obtained per attempt) |
| `ResolvedFallbackPlan` | `list: string[]`, `hasDirectFetch: boolean` |
| `TwoPassDialHandlers` | `runDirectFetch()`, `runDirectConnect(socketDial)`, `runProxied(entry, socketDial)` |
| `UpstreamDialTarget` | `id`, `proxyFallbackList` |

| Dependency | Symbols |
|---|---|
| `libs/http` | `findHttpBodySourceError`, `isFailoverTransportError`, `HttpTransportError`, `WebSocketUpgradeRejectedError`, `isReplayableBody`, `wsConnectViaFetch` |
| `libs/platform` | `getFetch`, `getWebSocketFetch`, `getHttpContentDecoders`, `getSocketDial`, `normalizeDialHost` (removes paired outer brackets from the host) |
| `libs/proxy` | `parseProxyUri`, `ProxyDialError`, `runProxiedRequest`, `runDirectConnectRequest`, `runProxiedWebSocket`, `runDirectConnectWebSocket` |
| `upstreams/core/shared` | `DIRECT_FETCH_ID` = `direct_fetch`, `DIRECT_CONNECT_ID` = `direct_connect`, `isDirectFallbackId`, `normalizeProxyFallbackList` |
| `gateway/repo` | `getRepo`, `proxies.list`, `proxyBackoffs.listForUpstream`, `recordDialSuccess`, `recordDialFailure` |

`normalizeProxyFallbackList` trims IDs, drops empty IDs and keeps the first occurrence of each ID. Trim and uppercase each colo, drop empty values and duplicates and omit `colos` if the result is empty.

## colo-match.ts

`entryMatchesColo(entry, currentColo)` returns true when `colos` is absent. Otherwise `currentColo` must be non-null and match one entry character for character, including case. An empty array matches no location.

## fallback.ts

`PROXY_DIAL_BACKOFF_POLICY` sets `initialDelaySeconds` = 60 and `maxDelaySeconds` = 3600.

`resolveFallbackPlan(fallbackList, runtimeLocation)` first filters by colo, preserving order and duplicates. Use `[direct_connect]` if the result is empty, including when all entries were filtered out. Compute `hasDirectFetch` solely from the filtered list.

### runTwoPassDial

`runTwoPassDial(config, plan, signal, handlers)` proceeds as follows.

1. If `upstreamId` is non-null and the list contains a proxy ID, call `listForUpstream(upstreamId)` once and propagate failures unchanged. Add proxies whose `expiresAt` strictly exceeds the current Unix time in whole seconds (rounded down) to the skip set. Direct-only lists skip repo access.
2. On the first pass try entries outside the skip set in order.
3. On the second pass try entries skipped on the first pass (the skipped proxies) in order.
4. Return on the first success. If all fail, rethrow a sole error unchanged or throw `AggregateError(errors, "all proxies failed at the dial layer")` with errors in attempt order.

Attempts run serially without racing, waiting or retry intervals. Repeated IDs trigger repeated attempts in the same pass, each recorded separately. Even with an already aborted signal, try the first entry and let the runner determine failure.

### tryEntry

| ID | Action |
|---|---|
| `direct_fetch` | `runDirectFetch()` |
| `direct_connect` | Obtain socketDial and run `runDirectConnect` |
| Missing from `proxyById` | Collect `ProxyDialError("unknown proxy id in fallback list: <id>", config)` and continue without recording backoff |
| Proxy | Obtain socketDial and run `runProxied`. On success with non-null `upstreamId` call `recordDialSuccess(id, upstreamId)` |

Apply the first matching failure rule in order.

| Order | Condition | Action |
|---|---|---|
| 1 | Signal aborted | Rethrow unchanged |
| 2 | The cause or an `AggregateError` member contains `HttpBodySourceError` | Throw that nested error |
| 3 | `WebSocketUpgradeRejectedError` | Rethrow unchanged |
| 4 | Any `direct_fetch` error | Collect and continue |
| 5 | `direct_connect` with `ProxyDialError` at stage `tcp-connect`, `hasDirectFetch` false and the socketDial implementation’s `shouldConnectErrorFallbackToFetch(cause)` true | Immediately run `runDirectFetch` and return. Propagate failure directly without trying further entries |
| 6 | Other `direct_connect` errors of type `ProxyDialError` | Collect and continue |
| 7 | Proxy `ProxyDialError` | Collect and, when `upstreamId` is non-null, call `recordDialFailure(id, upstreamId, "[<stage>] <message>", PROXY_DIAL_BACKOFF_POLICY)`, then continue |
| 8 | Other errors | Rethrow unchanged and terminate the chain |

Rule 7 applies to every stage including `config`. Under rule 8, if a proxy connects and subsequently fails with an error other than `ProxyDialError` (for example, the upstream disconnects before responding or a VLESS WebSocket upgrade is rejected), the chain stops. This avoids resending a request that may already have been processed.

Only Cloudflare implements `shouldConnectErrorFallbackToFetch`. Node’s socketDial lacks it, so rule 5 cannot occur in Go unless the platform provides equivalent functionality.

Repo recording failures leave the request result unchanged. Await completion, then log a warning with the message and error as arguments.

- `failed to clear proxy backoff for <id>/<upstreamId>:`
- `failed to persist proxy backoff for <id>/<upstreamId>:`

### Backoff duration

The repo’s `recordDialFailure` sets `expiresAt = now + min(60 × 2^(n-1), 3600)` seconds after the nth consecutive failure. Delays are 60, 120, 240, 480, 960, 1920 and 3600 seconds, then remain at 3600. Update `lastError` and `lastErrorAt` on each failure. Success deletes the row, resetting the next failure to 60 seconds. Backoff changes attempt order while keeping the proxy available.

## transport-error.ts

`runUpstreamTransport(run, signal?)` executes `run` and returns successful results unchanged. Handle failures in order.

1. If the error contains `HttpBodySourceError`, throw that nested error even if the signal is aborted.
2. Rethrow unchanged if the signal is aborted, the error is a `ProxyDialError` or `WebSocketUpgradeRejectedError`, or `isFailoverTransportError` returns true.
3. Otherwise throw `HttpTransportError` with the original error’s message (its string representation for non-Errors) and the original error as cause.

Only failures of `run` itself are wrapped. Body read errors after return are unaffected. The `isFailoverTransportError` predicate accepts a nonempty `AggregateError` when every member qualifies.

## replayable-request.ts

`createReplayableRequest(url, init)` returns a `ReplayableRequestOwner`. The `ReplayableRequestOwner.constructor` stores url and init and sets `signal` to `init.signal`, treating null as absent.

`ReplayableRequestOwner.prepared` returns `{target, request}`, generated and cached by `buildPreparedRequest` on first use. Success releases the original init body reference by replacing it with null and marks init for rebuilding. Failure leaves init unchanged and caches nothing.

`ReplayableRequestOwner.fetchInit` returns the original init object before preparation. The first call after preparation rebuilds and caches it via `rebuildInitFromPrepared`. Subsequent calls return the same object.

`buildPreparedRequest(url, init)` produces the following fields.

| Field | Value |
|---|---|
| `target.host` | URL hostname without IPv6 brackets |
| `target.port` | Non-default URL port if present, otherwise 443 for `https` and 80 for other schemes |
| `target.tls` | True for scheme `https` |
| `request.method` | `init.method` defaults to `GET`, preserving case |
| `request.path` | WHATWG-normalized and encoded pathname plus search. Drop fragment, userinfo and the `?` of an empty query |
| `request.headers` | Result of `extractHeaders`, possibly with `content-type` appended |
| `request.body` | Absent when there is no body |

Invalid URLs throw `TypeError("Invalid URL")` outside `runUpstreamTransport`. The error remains unwrapped and terminates the chain on proxy or `direct_connect` attempts.

The path percent-encode set includes C0 controls, space, `"`, `#`, `<`, `>`, `?`, `^`, `` ` ``, `{`, `}` and non-ASCII characters. Treat `\` as `/`. Collapse `.` and `..` (including `%2e` forms) and retain repeated slashes. The query set includes C0 controls, space, `"`, `#`, `'`, `<`, `>` and non-ASCII characters. Leave existing `%` unchanged.

`prepareBody(body)` handles the following inputs.

| Input | Body bytes | Implicit content-type |
|---|---|---|
| Null or absent | No body | None |
| `ReplayableBody` | Original object, unread | None |
| String | UTF-8. An empty string is a zero-length body | None |
| `Uint8Array` | Original buffer without copying | None |
| `ArrayBuffer`, `Blob` | All bytes | None. Ignore Blob type |
| `FormData` | Multipart encoding | `multipart/form-data; boundary=…` |
| `URLSearchParams` | Form encoding | `application/x-www-form-urlencoded;charset=UTF-8` |
| Other | Throw `Error("unsupported BodyInit shape for dial request")` | |

Append the implicit content-type at the end only if the caller omitted `content-type`.

`extractHeaders(input)` lowercases names. Preserve ordered pairs including duplicates. Follow property enumeration order for records. For Headers objects sort by name and combine identical names except `set-cookie`.

`cloneHeaderLines(input)` expands inputs the same way while preserving name case.

`rebuildInitFromPrepared(original, prepared)` preserves other init fields. Set `headers` to the result of `cloneHeaderLines` and append content-type if absent from the original headers but present in the prepared request. Set `body` to the original `ReplayableBody` object, a fresh copy of the body bytes or null. After preparation, `direct_fetch` therefore always receives ordered header pairs.

## fetcher.ts

`createFetcher(input)` computes the plan once at construction and returns `(url, init) => Response`. The `input` extends `FallbackDialConfig` with `runProxied`, `runDirectFetch`, `runDirectConnect` and optional `contentDecoders()`.

On each call perform these steps.

1. If the list contains any entry other than `direct_fetch` and the body is a ReadableStream, throw `Error("streaming request bodies are not replayable through direct-connect or proxy transports")`. With only `direct_fetch`, pass streaming bodies unchanged to runtime fetch.
2. Create a replayable request.
3. If `direct_fetch` is not last and another transport exists, prepare immediately so the body remains replayable after fetch consumes it.
4. Run `runTwoPassDial`.

| Handler | Behavior |
|---|---|
| `runDirectFetch` | Call inside `runUpstreamTransport` with the original URL and `fetchInit()`. Before preparation skip URL parsing and use the caller’s original init object |
| `runDirectConnect` | Prepare the request, then call inside `runUpstreamTransport` with options `socketDial`, `signal` and `contentDecoders` |
| `runProxied` | As above, adding `dialTimeoutMs` when non-null |

Proxy failures other than `ProxyDialError` that are wrapped as `HttpTransportError` terminate the chain under `tryEntry` rule 8. The transport marker still permits higher layers to fail over to another upstream.

## websocket-dialer.ts

`parseWebSocketUrl(rawUrl)` accepts only `wss:`, `ws:`, `https:` and `http:`. Otherwise throw `Error("Unsupported WebSocket dial URL protocol: <protocol>")` with the trailing colon included in the protocol. Both `wss` and `https` use TLS. Return the following fields.

- `target` includes host without brackets, port (default 443 or 80), `tls` and `alpn: ["http/1.1"]`
- `path` contains pathname plus search
- `httpUrl` uses scheme `https` or `http`, removes userinfo and fragment and retains non-default ports

`createWebSocketDialer(input)` returns `(url, {headers, subprotocols, signal}?) => WebSocketClientConnection`. Headers default to empty. Pass `subprotocols` only when supplied. URL errors propagate unwrapped before any attempt.

| Handler | Behavior |
|---|---|
| `runDirectFetch` | With native upgrade fetch call `wsConnectViaFetch(fetch, httpUrl, …)`. Otherwise (Node and Go) behave like `runDirectConnect` |
| `runDirectConnect` | `runDirectConnect(target, request, {socketDial, signal})` |
| `runProxied` | `runProxied(config, target, request, {socketDial, signal, dialTimeoutMs?})` |

All three handlers use `runUpstreamTransport`. Without native fetch, socket failures in `direct_fetch` fall under `tryEntry` rule 4 and advance to the next entry.

## proxy-catalog.ts

`loadProxyCatalog(repo, referencedIds)` skips repo access for an empty reference set. Otherwise call `proxies.list()` once and process only referenced rows. Successful URL parses populate `proxyById` with `dialTimeoutMs = dialTimeoutSeconds × 1000`, keeping null unchanged. Failures populate `parseErrors`. Entries are mutually exclusive. IDs missing from the table appear in neither map.

## per-request.ts

`InvalidProxyConfigurationError` extends Error with `name` set to the class name. The `InvalidProxyConfigurationError.constructor` takes `(message, cause?)` and omits the cause property when absent. This error has no transport marker.

All factories use real runners — `runProxiedRequest`, `runDirectConnectRequest`, `getFetch()` and `getWebSocketFetch()` (obtained at fetcher and WebSocket dialer construction respectively, throwing if the platform is uninitialized), and `getSocketDial` and `getHttpContentDecoders` (obtained per attempt).

### createPerRequestFetcher and createValidatedPerRequestFetcher

Both accept `(runtimeLocation, upstreams, repo = getRepo())` and asynchronously return `(upstreamId) => Fetcher`. Both use `createFetcherResolver` and differ in validation.

| | `createPerRequestFetcher`（lazy） | `createValidatedPerRequestFetcher`（eager） |
|---|---|---|
| Scope | Entries matching the current colo | All list entries |
| Invalid proxy URL | Resolution returns a fetcher that throws `Error("upstream <id> references malformed proxy <proxyId>: <reason>")` without a cause when called | Resolution throws `InvalidProxyConfigurationError` with the same message and a `ProxyUriError` cause |
| Missing proxy ID | Handled by `tryEntry` | Resolution throws `InvalidProxyConfigurationError("unknown proxy id in fallback list: <proxyId>")` |

Before returning, the factory calls `proxies.list()` at most once to load proxies referenced across all upstreams, skipping the call if none are referenced. Report the first malformed proxy URL in list order, prioritizing invalid URLs over missing IDs. An unknown `upstreamId` immediately throws `Error("unknown upstream id requested from per-request fetcher: <id>")`. Each resolution creates a new fetcher using the entire list before filtering by colo.

### createDetachedFetcher

`createDetachedFetcher(rawList, runtimeLocation, repo = getRepo())` handles unsaved lists such as tests in edit forms. Apply `normalizeProxyFallbackList` first and check all references regardless of colo. Throw `InvalidProxyConfigurationError` at the first problem in list order.

- `malformed proxy <id>: <reason>` with cause
- `unknown proxy id in fallback list: <id>`

The returned fetcher has a null `upstreamId` and neither reads nor writes backoff.

### createOnDemandDialFactory

`createOnDemandDialFactory({repo, runtimeLocation, sharedProxyCatalog?})` returns `{fetcher, webSocketDialer, sharedProxyCatalog}`. Both `fetcher(upstream)` and `webSocketDialer(upstream)` return clients synchronously with independent caches keyed by `upstream.id`. Repeated requests for an ID return the first client created even if the list has changed.

- If no proxy matches the current colo, construct immediately without accessing `proxies`.
- Otherwise the client calls `ensureProxies` on first use with deduplicated reference IDs and caches the constructed result. Concurrent first calls share one load. On load failure propagate the original error and clear the cache so the next call reloads.
- If any matching proxy has an invalid URL, every call throws `Error("upstream <id> references malformed proxy <proxyId>: <reason>")` without a cause.

`createSharedProxyCatalog(repo)` provides `ensureProxies(ids)`.

- If `ids` is empty return `EMPTY_PROXY_CATALOG`, a pair of empty maps.
- Load only when unresolved IDs exist. Cache successful `proxies.list()` results for the catalog lifetime. Failures are uncached. Concurrent calls share one request.
- Parse each ID only once. Ignore missing IDs and look them up again in cached rows on subsequent requests. Proxies added after loading therefore remain invisible.
- Calls share the returned maps. Later calls continue adding entries, requiring corresponding synchronization in Go.

Pass the same `sharedProxyCatalog` to multiple factories to share one query between the main request and subrequests.
