# gateway/data-plane common components

This document covers spaces, services, common libraries and stages, metering, early streaming and affinity/codec in `gateway/data-plane`, plus shared targets and libraries in `pipelines/chat/common`. See [gateway-data-plane-hosts.md](gateway-data-plane-hosts.md) for HTTP/WebSocket hosts, routes, compiled and models, and [gateway-data-plane-codex.md](gateway-data-plane-codex.md) for codex. Separate documents cover `upstreams/core`, `libs/http`, `libs/platform`, `libs/pipeline`, `libs/translate`, `libs/protocols`, `gateway/contracts`, `gateway/access-control`, `gateway/repo`, `gateway/dial` and `gateway/web-search`. Only their symbol names appear here.

## 1. Go package structure

In the reference dependency graph, `pipelines/compiled.ts` imports every route pipeline, while `stages/dispatch-upstream.ts` calls the `compiled.ts` export `getCompiledUpstreamBranch` at runtime. Route pipelines in turn depend on `common` and `chat/common`. The Go packages separate these dependencies as follows.

| Go package | Reference files | Dependencies and responsibilities |
|---|---|---|
| `internal/gateway/dataplane/shared` | `internal-error.ts`, `metering/performance.ts`, `metering/usage.ts` | `gateway/contracts`, `gateway/repo`, `libs/json`, `libs/pricing` |
| `internal/gateway/dataplane/common` | `space.ts`, `services.ts`, `lib/async-queue`, `errors`, `external-image-fetcher`, `gemini-errors`, `http-response`, `http-route`, `image-bytes`, `keepalive`, `metering`, `openai-errors`, `outbound-websocket`, `sse-stream`, `translate-error`, `translate-stream`, `stages/*` | `shared`, `upstreams/core`, `gateway/{contracts,dial,repo,web-search}`, `libs/*`. Must never import route packages |
| `internal/gateway/dataplane/chatcommon` | `pipelines/chat/common/{target.ts,lib/*,stages/*}` | `common`, `gateway/contracts`, `libs/*` |
| `internal/gateway/dataplane/models` | `models/{http,gemini,pi-catalog,omp-catalog}.ts` | `gateway/contracts`, `gateway/catalog`, `common` (types only) |
| `internal/gateway/dataplane/codex` | `codex/{catalog,models,synthesize,synthesized-base-instructions}.ts` + `catalog/bundled.json` | `gateway/catalog`, `upstreams/core/shared` and leaf packages containing pure helpers such as `parsePersistentEffort` |
| `internal/gateway/dataplane/hosts` | `hosts/*` | HTTP, multipart and WebSocket adapters for the shared pipeline host |
| `internal/gateway/dataplane` (top level) | `index.ts`, `routes.ts`, `pipelines/compiled.ts` | Route pipeline packages, `hosts`, `common`, `chatcommon`, `models`, `codex` |

The reference uses `setDynamicUpstreamBranchResolver` to dispatch to `getCompiledUpstreamBranch` without a static dependency on the compiled routes. In Go, [dataplane initialization](../../internal/gateway/dataplane/branches.go) registers `GetCompiledUpstreamBranch` through `common.SetDynamicUpstreamBranchResolver`. The [dispatch stage](../../internal/gateway/dataplane/common/stage_dispatch_upstream.go) reads the resolver at runtime. A missing resolver is an initialization error. A nil branch means the upstream does not support the operation.

The Codex and OpenAI Responses packages both import `internal/gateway/upstreammeta` for shared helpers such as `ReadChatGPTSupportsDisabledReasoning`.

`codex/catalog/bundled.json` has been copied verbatim to `internal/gateway/dataplane/codex/catalog/bundled.json`. The Go package reads it with `//go:embed catalog/bundled.json`. Preserve the contents exactly.

## 2. Golden vector conventions

Vector files under `internal/gateway/dataplane/<subdir>/testdata/vectors/*.json` contain arrays of `{name, symbol, args, result}` or `{name, symbol, args, error}` entries and use the encoding markers from the [README](README.md). Coverage by file follows.

| File | Count | Description |
|---|---|---|
| `common/errors.json` | 53 | Pure functions in `errors.ts` and rendering of `panicHttpStatus` |
| `common/http-response.json` | 14 | `http-response.ts` |
| `common/openai-errors.json` | 40 | `openai-errors.ts` |
| `common/gemini-errors.json` | 17 | `gemini-errors.ts` |
| `common/image-bytes.json` | 31 | `image-bytes.ts` |
| `common/async-queue.json` | 13 | `async-queue.ts` |
| `common/internal-error.json` | 11 | `internal-error.ts` |
| `common/translate-error.json` | 20 | `translate-error.ts` |
| `common/external-image-fetcher.json` | 21 | `external-image-fetcher.ts` (result is `{results, requests}`, fetcher uses an in-memory mock with no network access) |
| `common/metering.json` | 55 | `lib/metering.ts` and `shared/metering/usage.ts` |
| `common/performance.json` | 12 | `persistPerformanceSample` (`hour` uses `<hour>` as a placeholder) |
| `models/user-agents.json` | 41 | `isGeminiClient`, `isPiUserAgent`, `isOmpUserAgent` |
| `models/pi-catalog.json` | 25 | `toPiCatalog` |
| `models/omp-catalog.json` | 30 | `toOmpModel`, `toOmpCatalog` |
| `codex/catalog.json` | 54 | `meetsCodexMinimum`, `supportsBundledPersistent`, `isCodexUserAgent`, `bundledModelBySlug`, `bundledPersistentProfile`, `synthesizedBaseInstructions` |
| `codex/synthesize.json` | 47 | `synthesizeCatalogEntry` (strings longer than 200 characters collapse to `{"$longText":{length,sha256,head}}`) |
| `codex/assemble.json` | 11 | `assembleCodexCatalog` |
| `chatcommon/alias-rules.json` | 136 | Four `applyRulesTo*` |
| `chatcommon/base64url-json.json` | 35 | `encodeBase64UrlJson`, `decodeBase64UrlJson` |
| `chatcommon/first-output-token.json` | 90 | Four `is*FirstOutputToken` |
| `chatcommon/misc.json` | 51 | `opaque-blob-affinity.ts` and `shouldSerializeStreamItems` |
| `chatcommon/affinity.json` | 57 | Pure affinity functions and `AffinityCodec` round-trip |
| `hosts/multipart.json` | 24 | `parseMultipartBytes` (ordered parts and syntax errors) |
| `hosts/http.json` | 20 | `parseHttpRequestBody`, `stripFlowayAuthHeaders`, `webHeaderPairs`, `renderBufferedInboundHttpResponse` |

All 908 vectors reside in `internal/gateway/dataplane/{common,chatcommon,codex,hosts,models}/testdata/vectors/`. For `AffinityCodec` vectors, the reference implementation generates `wrapped` with a random 12-byte IV, so byte-for-byte reproduction is impossible. Verify that Go `unwrap` yields the vector's `unwrapped`/`wrongDomain`/`wrongSecret` results and that the reference and Go implementations can decode the output of Go `wrap` using `unwrap`. Panic rendering vectors use a placeholder for `stack`, namely `<stack>`. Go skips comparison of the actual stack text. The sidecar codec reuses `internal/translate/roundtrip/testdata/vectors/sidecarCodec.json` (57 vectors, see §10.1).

## 3. Spaces in `space.ts`

Source file `pipelines/common/space.ts`. `gatewaySpace = defineSpace<GatewayRequest, GatewayResponse, GatewayServices>()` and `gatewayWebSocketSpace = defineSpace<InboundWebSocketRequest, InboundWebSocketResponse, GatewayWebSocketServices>()`. All keys are plain strings. The pipeline's `compose` declares key usage through the following const objects.

`InboundHttpRequestBody` is local to the gateway. Its cases are `none`, `json` with any parsed value, `multipart` with ordered parts, `invalid-json` and `invalid-multipart`. The invalid cases carry only their tag. The host passes every case to the selected route, which applies its path and media type checks and renders body errors in its own protocol with status 400 and a gateway dump error. See [HTTP ingress](gateway-data-plane-hosts.md#4-hostshttpts) and [multipart file representations](gateway-multipart.md#file-representation-and-lifetime).

| Constant | Keys (all `required`) |
|---|---|
| `INBOUND_HTTP_REQUEST` | `inbound.http.url: string`, `inbound.http.method: string`, `inbound.http.headers: HttpHeaders`, `inbound.http.body: InboundHttpRequestBody` |
| `INBOUND_HTTP_RESPONSE` | `inbound.http.response: InboundHttpResponseValue` (`{head: HttpResponseHead, body: HttpResponseBody<SseWritableFrame, AbortedFailure>}`, kind is `json`/`text`/`bytes`/`none`/`sse`) |
| `INBOUND_WS_REQUEST` | `inbound.http.url`, `inbound.http.headers`, `inbound.ws.messages: Stream<WebSocketMessage>` |
| `INBOUND_WS_RESPONSE` | `inbound.ws.response: {headers: HttpHeaders, messages: Stream<WebSocketMessage>}` |
| `GATEWAY_CORE_REQUEST` | `inbound.http.headers`, `modelId`, `payload` |
| `GATEWAY_CORE_RESPONSE` | `response: Result<OperationOk<unknown>, OperationError<unknown>>` (i.e. `GatewayCoreOutput<Op>` takes the `OperationResponse<Op>` field named `response`) |
| `GATEWAY_TARGET_REQUEST` | `inbound.http.headers`, `upstream: UpstreamSnapshot`, `model: UpstreamModel`, `payload` |

`GatewayRequest` also includes `stream: boolean`, `modelId: string`, `candidates: readonly GatewayModelCandidate[]`, `candidate: GatewayModelCandidate`, `upstream` and `model`. `GatewayResponse` (populated incrementally in `stream` mode) also includes `inbound.response` (`Result<OperationOk<unknown>, OperationError<unknown>>`), `inbound.http.framed: {head: HttpResponseHead, body: BufferedHttpBody | {kind:'sse', stream: Stream<SseWritableFrame, AbortedFailure>, keepAliveFrame?: SseWritableFrame}}`, `inbound.http.earlyStreamCommitted: boolean`, `outbound.dialStartedAt: number` (metering only) and `upstreamTranslation: UpstreamTranslationMeta`. `UpstreamTranslationMeta = {targetApi: DumpTargetApi, errorEnvelope?: {status: number, headers: ReadonlyArray<readonly [string,string]>, body: Uint8Array | null}}`. `UsageEntry = {identity: MeteredModelIdentity, quantities: UsageQuantities, serviceTier?: string | null}`.

`translatedResponseEdge<SourceOp, TargetOp>()` returns the contract fragment for cross-protocol translation branches, `needs: {response: required<ProtocolOperationResult<TargetOp>>()}` and `provides: {response: required<ProtocolOperationResult<SourceOp>>(), upstreamTranslation: optional<UpstreamTranslationMeta>()}`. Each translation branch uses it to declare its requirements and outputs.

## 4. Services in `services.ts`

- `responsesContentHasherFor(auth)` — Cache by `GatewayAuth` object identity (WeakMap, or in Go a sync.Map keyed by `*GatewayAuth` or a lazy field on auth). The cached `createOpenAIResponsesContentHasher(auth.apiKey.serverSecret)` instance is shared by the parent request and its children. `GatewayAuth = {user: User, apiKey: ApiKey, upstreamIds: readonly string[] | null, clientSettings: ResolvedClientSettings}`.
- `createScopedResponsesSessionStore(backend, apiKeyId, getPrefixHasher)` (local) wraps `UpstreamResponsesStateBackend`. The `prefixHasher` getter calls `getPrefixHasher()` on every access. Forward `lookupLongestPrefix(upstreamId, candidateHashesDesc, nowMs)` with `apiKeyId` appended. For `upsert(record)` write `{...record, apiKeyId}`. Forward `deleteAncestors(upstreamId, prefixHash)` unchanged.
- `createGatewayServices(options)` — Construct `GatewayServices`.
  - Options include `clientSignal`, `onClientDisconnectRetained?`, `onAfterDrain?`, `auth`, `startedAt`, `runtimeLocation`, `bindings: GatewayRuntimeBindings`, `dump: DumpAccumulator | null`, `httpCapture?`, `sharedProxyCatalog?`, `outboundWebSocket?: {service, evictMismatched}`, `gracefulInterrupt?`, `externalResourceFetcher?`, `localWebSearch?` and `withUpstreamKind?`.
  - `runtimeRepo = createUpstreamRuntimeRepo(bindings.repo)`. `capture = options.httpCapture ?? dump?.httpCapture`. `dialFactory = createOnDemandDialFactory({repo: bindings.repo, runtimeLocation, sharedProxyCatalog?})`. `externalResourceFetcher = options.externalResourceFetcher ?? bindings.externalResourceFetcher`. `localWebSearch = options.localWebSearch ?? createLocalWebSearchService({repo: bindings.repo})`.
  - `http` — If `capture === undefined`, use `{fetcher}`, otherwise `{fetcher, capture}`, where `fetcher(upstream) = dialFactory.fetcher(upstream)`.
  - `repo` is `UpstreamRuntimeRepo`. `responsesSession` uses `bindings.repo.upstreamResponsesState`, `auth.apiKey.id` and `() => responsesContentHasherFor(auth).incrementalHasher`.
  - When given `outboundWebSocket`, expose `ws` and `evictMismatchedOutboundWebSocket`. When given `gracefulInterrupt`, expose it. Pass `withUpstreamKind` through unchanged.
  - For HTTP requests, `onAfterDrain(task)` registers cleanup with the parent request. Child requests use the same queue. After background work and dump finalization, run callbacks in reverse registration order, including cleanup of any inbound file packs.
  - `subRequestServices()` recursively calls `createGatewayServices` with the same `auth`, `startedAt: Date.now()` (child request start time), the same `runtimeLocation`/`bindings`, `dump: null` (children skip writing the parent dump but still log outbound exchanges in its archive via `httpCapture`), `httpCapture: capture` if present, `sharedProxyCatalog: dialFactory.sharedProxyCatalog`, the same `externalResourceFetcher` and `localWebSearch`, and the same `withUpstreamKind` if present. Children share `clientSignal` and have independent attempt state. They omit `onClientDisconnectRetained`, `outboundWebSocket` and `gracefulInterrupt`.
- Additional fields on `GatewayServices extends UpstreamServices` include `clientSignal`, `onClientDisconnectRetained?`, `onAfterDrain?`, `auth`, `startedAt`, `runtimeLocation`, `gatewayRepo: Repo`, `fileStore`, `imageProcessor`, `dump: DumpAccumulator | null`, `evictMismatchedOutboundWebSocket?`, `externalResourceFetcher: ExternalResourceFetcher`, `localWebSearch: LocalWebSearchService`, `withUpstreamKind?` and `subRequestServices()`.
- `GatewayWebSocketServices` exposes the connection signal, `reauthenticate()` and `beginJsonTurn({host, auth, message, spillSchema, startedAt, gracefulInterrupt})`. Reauthentication returns `{ok:true, auth}` or `{ok:false, failure: AuthFailure}`. A successful begin supplies the parsed value, fresh `GatewayServices`, a lazy `hasExpiredBlobs` check and synchronous `finish`. A parse rejection supplies `ok: false` and the cause. See [WebSocket ingress](gateway-data-plane-hosts.md#json-turns).

## 5. shared

### 5.1 `shared/internal-error.ts`

`InternalDebugError = {type:'internal_error', name: string, message: string, stack?: string, cause?: unknown}`.

- `internalDebugErrorFields({name, stack, cause})` — Return `{name, ...(stack !== undefined ? {stack} : {}), cause}`. The `cause` key always exists (possibly `undefined`, in which case JSON serialization omits it).
- `serializeCause(cause)` (local) returns non-`Error` values unchanged. Recursively convert `Error` to `{name, message, stack, cause: serializeCause(cause.cause)}`, retaining all four keys with only `undefined` eligible for omission.
- `toInternalDebugError(error)` — First convert non-`Error` values to `new Error(String(error))` (name `Error`). Return `{type:'internal_error', name, message, ...(stack !== undefined ? {stack} : {}), cause: serializeCause(known.cause)}`.

### 5.2 `shared/metering/performance.ts`

`persistPerformanceSample(repo, input)`, `input = {metrics: PerformanceMetricsContext, failed: boolean, ttftMs: number | null, firstOutputTokenAt: number | null, outputTokens: number, requestFinishedAt: number}`.

1. When `outputTokens < 0`, synchronously throw `Error("recordPerformance: negative outputTokens=<n>")` (template `recordPerformance: negative outputTokens=${outputTokens}`). NaN bypasses this check.
2. `dims = {...metrics, hour: currentHour()}`.
3. If `metrics.operation !== 'chat' || ttftMs === null || firstOutputTokenAt === null || (failed && outputTokens === 0)`, test `failed`. If truthy, call `repo.performance.recordZeroOutputError(dims)`, otherwise `repo.performance.recordNeutral(dims)`. Return that Promise.
4. Otherwise `success = !failed`. For `outputTokens < 2` use `recordSample({...dims, ttftMs, success})`. For `outputTokens >= 2` compute `tpotUs = Math.round((requestFinishedAt - firstOutputTokenAt) * 1000 / (outputTokens - 1))` and call `recordSample({...dims, ttftMs, tpotUs, success})`. `Math.round` follows JS semantics (.5 rounds toward positive infinity). If `recordPerformance` throws, the Promise rejects.

### 5.3 `shared/metering/usage.ts`

`TOKEN_USAGE_KEYS` (local)= `['input','input_cache_read','input_cache_write','input_cache_write_1h','input_image','output','output_image']`.

- `tokenUsage(counts)` — In `TOKEN_USAGE_KEYS` order, compute `value = counts[key] ?? 0` and include only keys where `value > 0`. When `counts.tier != null` (neither `undefined` nor `null`), include `tier`. Return a fresh object, dropping zero, negative and NaN values.
- `openAICacheTokensFromUsage(usage)` — If `!isJsonObject(usage)`, return `{cacheRead:0, cacheWrite:0}`. `details = isJsonObject(usage.prompt_tokens_details) ? usage.prompt_tokens_details : undefined`. `cacheRead = firstNumber([details?.cached_tokens, usage.prompt_cache_hit_tokens, usage.cached_tokens])` and `cacheWrite = firstNumber([details?.cache_creation_input_tokens, details?.cache_write_tokens])`. Local helper `firstNumber` takes the first candidate accepted by `readFiniteJsonNumber`, defaulting to 0. As defined in `libs/json`, `readFiniteJsonNumber` accepts only finite numbers and excludes numeric strings.
- `cachedTokenConventionFromTotals({inputTokens, outputTokens, totalTokens, cacheRead, cacheWrite})` — `cached = cacheRead + cacheWrite`. If `totalTokens === undefined || cached === 0`, return `null`. `inclusive = inputTokens + outputTokens === totalTokens`. `exclusive = inputTokens + cached + outputTokens === totalTokens`. If both match, return `null`. Otherwise return `'inclusive'` or `'exclusive'`.
- `foldsExclusiveCacheTokens(declaredExclusive, counts, identity)`
  - `verdict = cachedTokenConventionFromTotals(counts)`, `cached = cacheRead + cacheWrite`, `figures = `${identity}: input=${inputTokens} cached=${cached} output=${outputTokens} total=${totalTokens ?? 'absent'}``.
  - `declaredExclusive && verdict === 'inclusive'` — Throw `RangeError` using template `usageCachedTokensAccounting is set to exclusive, but total_tokens says this upstream already counts the cache buckets inside the input total; folding would over-charge input by ${cached} tokens — set usageCachedTokensAccounting to auto for ${figures}`.
  - `declaredExclusive || verdict === 'exclusive'` returns `true`.
  - `cached > inputTokens` — Throw `RangeError` using template `cache counts exceed the input total and total_tokens does not say the cache buckets are reported outside it; if they are, set usageCachedTokensAccounting to exclusive for ${figures}`.
  - Otherwise return `false`.
- `requestOnlyUsageMeasurement()` — Return a fresh object `{quantities:{}}`.
- `tokenUsageMeasurement(usage: TokenUsage | null)` — `{tier, ...tokens} = usage ?? {}`. Return `{quantities: tokenUsageQuantities(tokens), ...(tier !== undefined ? {serviceTier: tier} : {})}`.
- `pricingContextFromUsage(measurement)` (local) — `inputTokens = sumInputTokenQuantities(measurement.quantities)`. Return `{...(serviceTier !== undefined ? {serviceTier} : {}), ...(inputTokens !== null ? {inputTokens} : {})}`.
- `recordUsage(keyId, modelIdentity, measurement, repo = getRepo())` (async) — `priced = priceRequest(modelIdentity.pricing, pricingContextFromUsage(measurement))`. `metrics = usageMetrics(measurement.quantities, priced.rates)`. Run `repo.usage.record({keyId, model: modelIdentity.model, upstream: modelIdentity.upstream, hour: currentHour(), pricingSelector: priced.selector, requests: 1, metrics})` and `repo.apiKeys.setLastUsedAt(keyId, new Date().toISOString())` concurrently and await both.
- `tokenUsageFromBillableUsage(billable)` — If `billable === undefined`, return `null`. Otherwise use `tokenUsage` to construct `{input, ...(inputImage !== undefined ? {input_image} : {}), input_cache_read: cacheRead, input_cache_write: cacheWrite, input_cache_write_1h: cacheWrite1h, output, ...(outputImage !== undefined ? {output_image} : {}), ...(tier !== undefined ? {tier} : {})}`. Field sources are `BillableUsage = {input, inputImage?, cacheRead, cacheWrite, cacheWrite1h, output, outputImage?, tier?}`.

## 6. `pipelines/common/lib`

### 6.1 `errors.ts`

Types include `HostError = {kind:'panic', error: unknown} | {kind:'authorization_failed', failure: AuthFailure}`, `HostErrorRenderer = (HostError) => InboundHttpResponse` and `HttpOperationError = Extract<OperationError, {kind:'protocol'|'raw'}>`. This file re-exports `protocolError`.

- `panicHttpStatus(error)` — If `isFailoverTransportError(error) || error instanceof UpstreamContractError`, use `502`, otherwise `500`. For transport errors, `isFailoverTransportError` (`libs/http`) includes `AggregateError` when all its child errors are failover transport errors. Body source errors do not qualify.
- `bufferedBodyText(body)` — `json` → `typeof value === 'string' ? value : JSON.stringify(value)`, `text` → `text`, `bytes` → nonfatal UTF-8 decoding (replace invalid sequences with U+FFFD), `none` → `''`.
- `BLOCKED_RESPONSE_HEADERS` (local) is the lowercase set `connection`, `keep-alive`, `proxy-authenticate`, `proxy-authorization`, `te`, `trailer`, `transfer-encoding`, `upgrade`, `content-length`, `content-encoding`, `set-cookie`, `set-cookie2`.
- `filterResponseHeaders(headers, {stripContentType?} = {})` — Drop headers in the set above case-insensitively. If `stripContentType === true`, also drop `content-type`. Use `filterHeaders` to preserve the order and original casing of the remaining headers.
- `renderOperationErrorResponse(error, {wrapNonJson})` — Return `{head, body}`.
  - `transport` — Rethrow `error.error` (the original Error object).
  - `aborted` — `{head:{status:499, headers:[]}, body:{kind:'none'}}`.
  - `protocol` — `{head:{status, headers: deleteHeader(rawHeaders, 'content-type')}, body:{kind:'json', value: error.error}}`.
  - If `raw` and `error.body.kind === 'json'`, use `{head: error.head, body: error.body}` unchanged.
  - For other `raw` bodies, `text = bufferedBodyText(error.body)` and `{head:{status, headers: deleteHeader(rawHeaders,'content-type')}, body:{kind:'json', value: wrapNonJson(text, status)}}`.
- `isAbortedOperationStreamError(error)` — `error.kind === 'aborted'` or (`error.kind === 'transport'` and `error.error.kind === 'aborted'`).
- `abortedOperationStreamReason(error)` — For `aborted` with `reason !== undefined` return `reason`. For `transport` with inner `aborted` and inner `reason !== undefined` return the inner reason. Otherwise return `undefined`.
- `operationStreamErrorToError(error)`
  - `aborted` — `reason instanceof Error ? reason : new DOMException('Stream aborted', 'AbortError')` (in Go use the corresponding error type with text `Stream aborted` and name `AbortError`).
  - `transport` — Handle inner `aborted` as above. Otherwise return `error.error.error` (original Error).
  - `parse` — Use `new Error(error.message, {cause: error.cause})` when `cause instanceof Error`, otherwise `new Error(error.message)`.
  - `incomplete` — `new Error(error.message)`.

### 6.2 `http-response.ts`

- `toOwnedBytes(bytes)` — If `bytes.buffer` is an `ArrayBuffer`, return a view sharing the underlying memory, `new Uint8Array(buffer, byteOffset, byteLength)`. For `SharedArrayBuffer`, copy into a fresh `ArrayBuffer`. In Go, retain the `[]byte` or copy it accordingly. Callers observe identical byte contents.
- `serializeBufferedHttpResponseBody(body)` — `none` → `null`, `json` → UTF-8 bytes of `encodeJsonBody(value)`, `text` → UTF-8 bytes, `bytes` → original bytes.
- `inboundHttpResponseValue(head, body)` — For `body.kind === 'sse'` use `carryResources({head, body}, body.stream)` to transfer ownership of stream resources to the return value. For other kinds return a fresh object `{head, body}`.
- `jsonErrorHttpResponse(status, body, headers = [])` — Return `{'inbound.http.response': {head: {status, headers: setHeader(filterResponseHeaders(headers, {stripContentType:true}), 'content-type', 'application/json')}, body: {kind:'json', value: body}}}`.
- `sseResponseHeaders(head)` — `setHeader(setHeader(filterResponseHeaders(head.headers, {stripContentType:true}), 'content-type', 'text/event-stream; charset=utf-8'), 'cache-control', 'no-cache')`. Filter first (including removal of content-type), then set content-type and finally cache-control (`setHeader` replaces case-insensitively or appends according to `libs/pipeline` semantics).
- `jsonResponseHeaders(head)` — `filtered = filterResponseHeaders(head.headers)`. If `content-type` exists and `isJsonMediaType` is true, return `filtered`. Otherwise return `setHeader(filtered, "content-type", "application/json")`. Replace the first `content-type` in place, remove duplicates and append at the end if absent.

### 6.3 `openai-errors.ts`

- `openaiInternalErrorPayload(error)` — `debug = toInternalDebugError(error)`. Return `{error: {type: debug.type, message: debug.message, provider_specific_fields: internalDebugErrorFields(debug)}}`. `type` is always `'internal_error'`. `provider_specific_fields` contains `name`, optional `stack` and the `cause` key (`cause` is always present and may be `undefined`).
- `renderOpenAIHostError` — `panic`→`jsonErrorHttpResponse(panicHttpStatus(error.error), openaiInternalErrorPayload(error.error))`. `authorization_failed`→`jsonErrorHttpResponse(failure.status, openaiErrorBody(failure.message, 'authentication_error', {code: failure.reason}))`.
- `localApiError(status, message, extra?)` — `protocolError(status, openaiErrorBody(message, 'invalid_request_error', extra))`.
- `openaiUnsupportedUpstreamError(op)` — Return the function `(upstreamKind) => protocolError(400, openaiErrorBody(`Upstream kind '${upstreamKind}' does not support operation '${op}'.`, 'invalid_request_error', {code:'model_not_supported'}))`.
- `wrapNonJsonApiError(text, status)` — `trimmed = text.trim()`. Return `{error:{message: trimmed.length > 0 ? trimmed : `Upstream returned HTTP ${status}`, type:'api_error'}}`.
- `encodeOpenAISseFailure(error, dump)` — `payload = openaiInternalErrorPayload(error)`. `dump?.frame(eventFrame(payload))`. Return `sseFrame(JSON.stringify(payload))` (see `libs/protocols/common` for frame formats `sseFrame`/`eventFrame`, with no `event:` name, `data: <json>\n\n`).
- `operationErrorToOpenAIErrorEvent(error: HttpOperationError)` — Render via `renderOperationErrorResponse(error, {wrapNonJson: wrapNonJsonApiError})`. If the rendered body is json and `isJsonObject(value) && isJsonObject(value.error)`, return that value (original object). Otherwise return `wrapNonJsonApiError(bufferedBodyText(rendered.body), rendered.head.status)`. For `raw` with a non-json body, rendering has already wrapped the body using `wrapNonJsonApiError` to produce `{error:{message, type}}`. Its `error` is a json object, so return it directly.
- `OPENAI_ERROR_HTTP_STATUS` (local) contains the mappings `invalid_request_error:400`, `invalid_prompt:400`, `content_policy_violation:400`, `moderation_blocked:400`, `authentication_error:401`, `invalid_api_key:401`, `permission_error:403`, `not_found_error:404`, `conflict_error:409`, `unprocessable_entity_error:422`, `rate_limit_error:429`, `rate_limit_exceeded:429`, `insufficient_quota:429`, `server_error:500`, `internal_error:500`, `api_error:500`, `bad_gateway:502`, `overloaded_error:503`.
- `openaiErrorHttpStatus(payload)` — `details = isJsonObject(payload.provider_specific_fields) ? payload.provider_specific_fields : undefined`. `providerCode = readSafeJsonInteger(details?.code)`. Return it if it is an integer in `400..=599`. Otherwise check `[payload.code, payload.type, details?.code, details?.type]` in order and return the corresponding status for the first string in the mapping above. Finally return `502`.

### 6.4 `gemini-errors.ts`

- `gatewayErrorStatus(status)` (local) — `googleRpcStatusForHttpStatus(status) ?? 'INTERNAL'`.
- `geminiRpcErrorPayload(status, message, extension?)` — `code = googleRpcHttpStatusCode(status)`. Return `{error:{code, message, status: gatewayErrorStatus(code), ...(extension === undefined ? {} : {details:[{'@type':'type.googleapis.com/google.protobuf.Struct', value: extension}]})}}`. Compute `status` using the mapped `code`.
- `internalGeminiRpcErrorPayload(status, error: InternalDebugError)` — `code = googleRpcHttpStatusCode(status)`. `{stack, ...fields} = internalDebugErrorFields(error)`. Return `{error:{code, message: error.message, status: gatewayErrorStatus(code), details: [...(stack === undefined ? [] : [{'@type':'type.googleapis.com/google.rpc.DebugInfo', stackEntries: stack.split('\n')}]), {'@type':'type.googleapis.com/google.protobuf.Struct', value: {type: error.type, ...fields}}]}}`. `fields` contains `name` and `cause`.
- `renderGeminiHostError(panicStatus)` — Return a renderer. For `panic` → `payload = internalGeminiRpcErrorPayload(panicStatus(error.error), toInternalDebugError(error.error))` use HTTP status `payload.error.code` and the payload as the body. For `authorization_failed` → `payload = geminiRpcErrorPayload(failure.status, failure.message)` use HTTP status `payload.error.code`.

### 6.5 `image-bytes.ts`

`EditMime = 'image/png' | 'image/jpeg' | 'image/webp'`.`EDIT_MIME_ALIASES` (local) — `'image/jpg'→'image/jpeg'`, `'image/pjpeg'→'image/jpeg'`, `'image/x-png'→'image/png'`.

- `IMAGE_HEADER_SNIFF_BYTES = 12`.
- `editSupportedMime(mime)` — Normalize via the alias table first (exact lowercase match). Return the normalized value if it is one of the three `EditMime` values, otherwise `null`.
- `editFileExt(mime)` — `image/jpeg→'jpg'`, `image/webp→'webp'`, otherwise (png) `→'png'`.
- `sniffImageMimeFromPrefix(bytes)` — Check in order. PNG 8-byte prefix `89 50 4E 47 0D 0A 1A 0A` (requires `length >= 8`) → `'image/png'`. JPEG `FF D8 FF` (`length >= 3`) → `'image/jpeg'`. First six bytes ASCII `GIF87a` or `GIF89a` (`length >= 6`) → `'image/gif'`. First four bytes `RIFF` and bytes 8..12 equal `WEBP` (`length >= 12`) → `'image/webp'`. Otherwise `null`. AVIF/BMP/HEIC are unsupported.
- `singleBinaryBlob(lazy)` — If `lazy.chunks.length !== 1`, return `null`. If the sole chunk is `kind:'blob'` and `blob.encoding === 'base64-binary'`, return its `ExternalBlobRef`, otherwise `null`.
- Use `readLazyBase64PrefixBytes` from [JSON](libs-json.md) for image signatures. A single binary blob uses a range starting at offset zero with length `min(12, rawByteLength)`. Composite values use a budget of 16 base64 characters.
- For transcoding, `unspillLazyImageBytes` reads the complete image with `readLazyBase64Bytes` and gives the processor owned bytes. Propagate `LazyTextBlobError` for missing or failed reads.

### 6.6 `async-queue.ts`

`createAsyncMessageQueue<T>()` returns `{push(value): boolean, close(): void, abort(): void, fail(error): void, shift(): Promise<IteratorResult<T, undefined>>}`. Internal state comprises `buffered: T[]`, `closed`, `failed`, `failureError` and a single `waiter` (`{resolve, reject}`).

- `push` — If `closed || failed`, return `false`. If a waiter exists, resolve it directly with `{done:false, value}` and return `true`. Otherwise enqueue and return `true`.
- `close` — Do nothing if already closed. Set `closed`. If a waiter exists and `buffered` is empty, resolve with `{done:true, undefined}`. Buffered values leave the waiter unresolved (normally a waiter before close implies an empty buffer).
- `abort` — Clear the buffer, set `closed` and resolve any waiter with `{done:true, undefined}`. Do not reject, mark failed or store an error.
- `fail(error)` — Do nothing if already failed. Set `failed` and `failureError`, set `closed`, clear the buffer and reject any waiter with reject(error).
- `shift` — If buffered, dequeue and resolve immediately, even when failed or closed. Otherwise reject with `failureError` if failed, resolve with `{done:true, undefined}` if closed, or suspend as the waiter. Only one consumer can wait at once. Another `shift` overwrites the previous waiter.

### 6.7 `external-image-fetcher.ts`

Local constants are `MAX_REDIRECTS = 5`, `DEFAULT_MAX_IMAGE_BYTES = 50 * 1024 * 1024`, `DEFAULT_FETCH_TIMEOUT_MS = 30_000` and `REDIRECT_STATUSES = {301,302,303,307,308}`.

Type `ExternalImageFetchResult` comprises `{type:'success', finalUrl: URL, status: number, mediaType: string | null, data: Uint8Array}`, `{type:'invalid-url'}`, `{type:'invalid-redirect', status: number, reason:'missing-location'|'invalid-location'|'too-many-redirects'}`, `{type:'http-error', status}`, `{type:'too-large', limitBytes}`, `{type:'empty-body'}`, `{type:'timeout'}` and `{type:'transport-error', error}`. `ExternalImageFetcher = (url: string, signal?: AbortSignal) => Promise<Result>`. `ExternalImageFetcherOptions = {maxBytes?, timeoutMs?}`.

- `parseExternalUrl(value, base?)` (local) — If `new URL(value[, base])` fails, return `null`. For schemes other than `http:`/`https:` return `null`. If `username` or `password` is nonempty return `null`. Clear `hash` and return the URL.
- `contentLengthExceedsLimit(response, maxBytes)` — Without `content-length` return `false`. If `Number(raw)` is finite and `> maxBytes`, return `true`.
- `readBoundedBody(response, maxBytes)` (local) — If `content-length` exceeds the limit, cancel the body and return `too-large`. `response.body === null` → `empty-body`. Read chunk by chunk. When the cumulative count satisfies `> maxBytes`, cancel the reader and return `too-large`. At EOF return `empty-body` for zero total length, otherwise concatenate and return `success`.
- `fetchExternalImage(initialUrl, resourceFetcher, maxBytes, timeoutMs, downstreamSignal?)` (local) — `timeoutSignal = AbortSignal.timeout(timeoutMs)`. `signal = downstreamSignal ? AbortSignal.any([downstreamSignal, timeoutSignal]) : timeoutSignal`. Loop over `redirectCount = 0,1,...`. First `downstreamSignal?.throwIfAborted()`, then `response = await resourceFetcher(url, signal)`.
  - Non-redirect status — If `!response.ok`, cancel the body and return `http-error{status}`. Otherwise `readBoundedBody`. Propagate failures and return `success{finalUrl: url, status, mediaType: response.headers.get('content-type') (possibly null), data}` on success.
  - Redirect status — Cancel the body. If `redirectCount >= 5`, return `invalid-redirect{status, reason:'too-many-redirects'}` (follow at most five redirects and report the sixth). Missing `location` header → `missing-location`. If `parseExternalUrl(location, url)` is `null` → `invalid-location`. Otherwise continue.
  - catch — First `downstreamSignal?.throwIfAborted()` (downstream cancellation throws its AbortReason). `timeoutSignal.aborted` → `{type:'timeout'}`. Otherwise `{type:'transport-error', error}`.
- `createExternalImageFetcher(resourceFetcher?, options?)` — `maxBytes` defaults to 50 MiB and `timeoutMs` defaults to 30000. Return `(value, signal)` with the following behavior.
  - Call `signal?.throwIfAborted()` synchronously (if downstream has already canceled, return a rejected Promise with reason `signal.reason`).
  - If `parseExternalUrl(value)` is `null`, resolve with `{type:'invalid-url'}`.
  - Cache in-flight Promises by `url.href` across calls and signals. On a hit return the same Promise directly, even for a different caller signal.
  - Otherwise `activeFetcher = resourceFetcher ?? getExternalResourceFetcher()` (`libs/platform` is the global fetcher) and start `fetchExternalImage`. If the Promise rejects (only on downstream cancellation), remove the cache entry if it still points to that Promise, then rethrow. Resolved results remain cached until instance destruction. Successful results are never evicted.

### 6.8 `keepalive.ts`

`DOWNSTREAM_KEEP_ALIVE_INTERVAL_MS = 15_000`. Type `StreamStepOrKeepAlive = {kind:'step', step: IteratorResult<Result<TEvent, TError>>} | {kind:'keepalive'} | {kind:'aborted'}`.

- `createStreamKeepAliveWaiter(signal, intervalMs = 15000)` — Return `{wait(pending): Promise<StreamStepOrKeepAlive>, dispose(): void}`. Reuse one abort listener and one rolling timer throughout the stream lifetime.
  - If `signal.aborted` is false at creation, register a one-shot `abort` listener. `onAbort` clears the timer and resolves the current wait with `{kind:'aborted'}`.
  - `wait(pending)`
    1. `signal.aborted` → clear the timer and resolve with `{kind:'aborted'}`.
    2. If `pending` is identical to the last attached Promise and a buffered result exists, clear the attachment state, execute `lastActivityAt = Date.now()` and return the buffered result (return `{kind:'step', step}` on success or reject with the original error).
    3. `lastActivityAt = Date.now()`. If there is no timer, schedule `setTimeout(onTimer, intervalMs)`.
    4. Return a new Promise. If `pending !== attachedPending`, attach it. On success while still waiting, clear the attachment, update `lastActivityAt` and resolve with a step. Otherwise buffer the result. Similarly, reject or buffer the failure on error. If `pending` is already attached without a result, replace only the active resolve/reject callbacks (the next `wait` can wait on the same pending Promise again).
  - `onTimer` — Set the timer to null. Return if disposed, signal.aborted or no waiter exists. Compute `remaining = lastActivityAt + intervalMs - Date.now()`. If `remaining > 0`, reschedule using remaining. Otherwise resolve the current wait with `{kind:'keepalive'}`. After keepalive the timer is null. The next `wait` restarts it.
  - `dispose` — Idempotently clear the timer, remove the abort listener and clear all internal references.
  - Each successful step or new wait resets the idle baseline to the current time. After `intervalMs` without a step, return one keepalive.

### 6.9 `sse-stream.ts`

`DEFAULT_KEEP_ALIVE_FRAME` (local) = `sseCommentFrame('keepalive')`, i.e. `{type:'sse-comment', comment:'keepalive'}`, emitted via `serializeSseFrame` as `: keepalive\n\n`. `SseStreamHandlers<TEvent> = {panicLogMessage: string, onEvent(event, producer): readonly SseWritableFrame[], onEof?(producer): readonly SseWritableFrame[], onError(error, producer): readonly SseWritableFrame[]}`.

- `frameSseStream(scope, stream, createHandlers)` — Return `Stream<SseWritableFrame, AbortedFailure>`. The new stream uses `moveResources` to take ownership of the resources of `stream`. Immediately after opening the reader, the producer calls `createHandlers(producer)`. Iterate over `reader` as follows.
  - For each item check `signal.aborted` first. If canceled, yield `err({kind:'aborted', reason: signal.reason})` and stop.
  - `!item.ok` — If `isAbortedOperationStreamError`, obtain `abortedOperationStreamReason`. For `undefined` yield `{kind:'aborted'}`, otherwise `{kind:'aborted', reason}`, then stop (skip `dump.failed` and `onError` here). Otherwise `streamError = operationStreamErrorToError(item.error)`, then `producer.services.dump?.failed(streamError)`. Yield each frame from `handlers.onError(streamError, producer)` as ok and stop.
  - For successful items yield each frame from `handlers.onEvent(value, producer)` in order.
  - After normal loop completion, if `onEof` exists and `!signal.aborted`, yield the frames from `onEof(producer)`.
  - catch (synchronous exceptions from `onEvent`/`onEof` etc. during downstream consumption) — Unless canceled, log `producer.log.error(handlers.panicLogMessage, panic)`, call `dump?.failed(panic)`, yield frames from `onError(panic, producer)` and return. If canceled, rethrow.
  - finally — `reader.discard()`.
- `withSseKeepAlive(scope, stream, keepAliveFrame = DEFAULT_KEEP_ALIVE_FRAME, options = {})` — Return a frame stream with the same error type, `moveResources: [stream]`. Use `createStreamKeepAliveWaiter(producer.signal)`.
  - `flushOnStart === true` — Check for abort first (if canceled yield `{kind:'aborted', reason: signal.reason}` and return), otherwise immediately yield keepAliveFrame.
  - Loop over `pending ??= reader.next()` and `raced = await keepAlive.wait(pending)`. For `keepalive`, yield keepAliveFrame unless canceled and continue. For `aborted`, attach a catch to `pending` to swallow errors, set it to null, yield `{kind:'aborted', reason: signal.reason}` and return. For `step` set `pending = null`. If `step.done`, return. Otherwise yield `step.value` and return if `!step.value.ok` (terminal Err).
  - finally — `keepAlive.dispose()`, `reader.discard()`.

### 6.10 `translate-error.ts`

`translateUpstreamError(upstreamError, options)` — `options = {targetApi: DumpTargetApi, translateError: TranslateTrip['error'], fallbackErrorBody?: (status, message) => TSourceError, fallbackEmptyMessage?}`. Return `{response: Err<OperationError<TSourceError>>, upstreamTranslation}`.

1. If `kind` is `transport` or `aborted`, use `{response: err(upstreamError), upstreamTranslation: {targetApi}}` (skip errorEnvelope capture).
2. Otherwise (`protocol` or `raw`), `{status, headers: rawHeaders} = upstreamError.head`. `upstreamTranslation = {targetApi, errorEnvelope: {status, headers: headersToPlainEntries(rawHeaders), body: kind==='protocol' ? encodeJsonBody(error) : serializeBufferedHttpResponseBody(body)}}` (body may be `null` when the raw body is `none`).
3. Extract the json body. For `protocol` use `error.error`. For `raw` with a json body use `body.value`. Otherwise use `undefined`. If present, call `rewritten = translateError(status, jsonBody)`. For a result other than `undefined` produce `protocolError(rewritten.status, rewritten.body, rawHeaders)` (preserve original headers).
4. If no rewrite occurred and `fallbackErrorBody` was supplied, `text = raw ? (body.kind==='text' ? body.text.trim() : formatBufferedBodySnippet(body)) : JSON.stringify(error)`. Return `protocolError(status, fallbackErrorBody(status, text || (fallbackEmptyMessage ?? 'Upstream request failed.')), rawHeaders)`. For a `raw` json body, if `translateError` returns undefined, use `formatBufferedBodySnippet` instead of `text.trim()`.
5. Otherwise pass `raw` → `err(upstreamError)` through unchanged (including the original body), or map `protocol` → `rawError(upstreamError.head, {kind:'json', value: upstreamError.error})`.

### 6.11 `translate-stream.ts`

`bridgeTranslatedStream(scope, targetStream, {translateEvents, unwrapTargetEvent, wrapSourceEvent})` returns `Stream<TSourceItem, OperationStreamError>` with `moveResources: [targetStream]`.

- Internal `targetFrames` async generator — Iterate over the target reader. On `!item.ok` record `sourceErr = item.error` and stop without emitting done. On cancellation (`producer.signal.aborted`) stop silently. Otherwise `frame = eventFrame(unwrapTargetEvent(item.value))`, `dump?.upstreamFrame(frame)` and yield frame. After normal loop completion set `targetDrained = true`. Stop if canceled. Otherwise `done = doneFrame()`, `dump?.upstreamFrame(done)` and yield done.
- Main loop `for await (frame of translateEvents(targetFrames))` — If `sourceErr !== null`, break (source stream errors take precedence over EOF-triggered translation failures). Return if canceled. If `frame.type === 'done'`, break. Otherwise yield `ok(wrapSourceEvent(frame.event))`.
- After the loop, on `sourceErr !== null` yield `err(sourceErr)` and return. Return if canceled. Otherwise drain the remaining target via `while (!targetDrained && !signal.aborted && !(await reader.next()).done) {}` so target metering settles normally.
- catch(error) — On `sourceErr !== null` yield `err(sourceErr)` and return. Return if canceled. Otherwise rethrow error.
- finally — `reader.discard()`. Only opening the successful stream (above `runFailoverStage`) records `dump.upstreamFrame`. `doneFrame()` takes no arguments.

### 6.12 `http-route.ts`

Types `GatewayHttpRoute = {pipeline: Pipeline<InboundHttpRequest, InboundHttpResponse, GatewayServices>, renderHostError: HostErrorRenderer}` and `CompiledGatewayHttpRoute = {entry: CompiledPipeline<...>, renderHostError}`. `defineHttpRoute(pipeline, renderHostError)` packages the inputs unchanged into a fresh object.

### 6.13 `outbound-websocket.ts`

Type `OutboundWebSocketDispatchTarget = {upstreamId: string, upstreamVersion: number, op: ProtocolOp}`. `headersToWireLines(headers)` (local) uses `headers.map(([name, value]) => [name, unwrapSecret(value)])` (unwrap Secret values). `closeConnection(connection, reason?)` (local) — If `reason instanceof Error`, use `await connection.abort(reason)`, otherwise `await connection.close(1000, typeof reason === 'string' ? reason : '')`.

`createOutboundWebSocketSlot({webSocketDialer, now = Date.now})` manages one outbound slot per inbound WebSocket connection, with one active generation and any retained sockets draining independently. Internal state comprises `cooldownUntilByKey: Map<string, number>`, `active: {upstreamId, upstreamVersion, op, connectionKey, generation, connection, state: object | null} | null`, `nextGeneration = 1` and `closed = false`. Return `{service, evictMismatched, retainActive, closeAll}`.

- `dropActive(reason?)` — Do nothing without an active entry. Clear active, then `await closeConnection(current.connection, reason)`.
- `dropIfGeneration(generation, reason?)` — Do nothing if active is empty or generation differs. Otherwise proceed as above.
- `makeHandle(entry, reused)` — Return the connection, reuse flag and a discard function. Discard closes a retained entry directly. Otherwise it drops only the matching active generation.
- Methods on `service: UpstreamWebSocketService`
  - `peekState(connectionKey)` — If active is empty, the key differs, `!connection.isOpen` or `state === null`, return `null`. Otherwise return `state`.
  - `activeGeneration(connectionKey)` — If active is empty, the key differs or `!connection.isOpen`, return `null`. Otherwise `generation`.
  - `isHttpFallbackCoolingDown(connectionKey)` — If no record exists, return `false`. If `now() >= until`, delete the record and return `false`. Otherwise `true`.
  - `markHttpFallbackCooldown(connectionKey, durationMs)` — If `closed`, do nothing. Write `now() + durationMs`.
  - `acquire(input)` (async) — If `closed`, throw `Error('Inbound WebSocket connection is closed')`. If active exists and `active.connectionKey === input.connectionKey && active.connection.isOpen`, return `makeHandle(active, true)` (reuse without dialing). Otherwise `await dropActive('switching outbound websocket')` and recheck `closed` (same error). `dialer = options.webSocketDialer(input.upstream)`. `connection = await dialer(input.url, {headers: headersToWireLines(input.headers), signal: input.signal})`. If `closed` during dialing, `await closeConnection(connection, 'inbound websocket closed during dial')` and throw the same error. Otherwise `await dropActive('superseded outbound websocket')` (in a concurrent dial race, discard the earlier active entry superseded by the later completion). `generation = nextGeneration++`. Create the entry and set it as active. When the `connection.closed` Promise settles, clear active if its generation still matches. Return `makeHandle(entry, false)`.
  - `setState(generation, state)` — Do nothing on generation mismatch. Otherwise write `state`.
  - `clearState(connectionKey)` — Do nothing on key mismatch. Otherwise `state = null`.
  - `discardActive(connectionKey, reason?)` — Do nothing on mismatch. Otherwise `dropActive(reason)`.
- `evictMismatched(target)` — If active exists and any of `upstreamId`, `upstreamVersion` or `op` differs from the target, `await dropActive('switching upstream')`.
- `retainActive()` — Synchronously detach the active generation and return its close function, or return null for an empty slot. The handle and close function together close the retained socket at most once. When the detached turn finishes first, the socket closes with code 1000 and reason `detached outbound websocket drain finished`. Later acquisitions and `closeAll()` operate independently of that generation.
- `closeAll()` — `closed = true`. Clear the cooldown table. `await dropActive('inbound websocket closed')`. After closing, `acquire` throws `'Inbound WebSocket connection is closed'`.

## 7. `pipelines/common/stages`

All stages use `defineStep`/`defineBranch` with dependencies as specified in `libs/pipeline.md`. Contracts and behavior are listed by `name` below. `request.needs`/`response.needs` refer to Space keys read or written. `consumes` removes a key from the request passed downstream or the response returned from downstream. `provides` writes a new key. `shortCircuit` returns directly without calling downstream when its condition holds.

### 7.1 `applyTranslationDumpStage` (`gateway:apply-translation-dump`)

- services: `GatewayServices`. Response needs `upstreamTranslation: optional<UpstreamTranslationMeta>`, consumes `['upstreamTranslation']`.
- Behavior — `res = await scope.next(req)`. Destructure `upstreamTranslation` and return the remaining keys unchanged. If `upstreamTranslation !== undefined`, run `dump?.setUpstreamTargetApi(upstreamTranslation.targetApi)`. If `errorEnvelope !== undefined`, also run `dump?.upstreamApiError(errorEnvelope)`. Place this above `runFailoverStage` so only the winning attempt's metadata reaches the dump. Exceptions propagate directly without a catch.

### 7.2 `collectStream` / `collectOperationStreamResponse` / `createCollectStreamStage`

Type `StreamCollector<TEvent, TResult, TError = OperationError<unknown>> = {push(event: TEvent): void, finish(): Result<TResult, TError>}`.

- `collectStream(scope: Pick<Scope,'open'>, stream, collector, onStreamError)` — `reader = scope.open(stream)`. During iteration, if `!item.ok`, execute `reader.discard()` and return `err(onStreamError(item.error))`. Otherwise `collector.push(value)`. On normal completion return `collector.finish()` (its Result unchanged). If `push`/`finish` throws (stream panic), execute `reader.discard()` and rethrow without converting to Err.
- `collectOperationStreamResponse(scope, response, {createCollector, renderStreamError})` — Pass `!response.ok` through unchanged. Otherwise `{head, body}`. Collect the stream using `createCollector(head, scope.services.dump)`. For `onStreamError(streamError)`, if `isAbortedOperationStreamError(streamError) || scope.signal.aborted` return `{kind:'aborted'}` (skip dump.failed). Otherwise `cause = operationStreamErrorToError(streamError)`, `dump?.failed(cause)` and return `renderStreamError(cause).error`. On collection failure return that Err. On success return `operationOk(head, collected.value)`.
- `createCollectStreamStage(op, {name?, createCollector, renderStreamError})` — `name` defaults to `gateway:${PROTOCOL_OPS[op].slug}:collect-stream`. The request needs `stream: required<boolean>` and consumes `stream`. The response needs `response: required<ProtocolOperationResult<Op>>`, consumes `response` and provides `inbound.response: required<InboundProtocolResponse>`.
  - `res = await scope.next(nextReq)` (remove `stream` from the request). If `wantsStream` is true, pass `inbound.response = response` through unchanged (streaming). Otherwise `inbound.response = await collectOperationStreamResponse(...)` (collect the upstream stream into a scalar for non-streaming requests).

### 7.3 `dispatch-upstream.ts`

Types include `UpstreamBranchRequest<Op> = {upstream, model, 'inbound.http.headers'} & ProtocolOpMap[Op]['request']`, `CompiledUpstreamBranch<Op> = {pipeline: CompiledPipeline<UpstreamBranchRequest<Op>, OperationResponse<Op>, UpstreamServices>, requestKeys: readonly string[]}`, `DynamicUpstreamBranchResolver = <Op>(op, kind: string) => CompiledUpstreamBranch<Op> | undefined`, `UpstreamDispatchTestHandler<Op>` and `UpstreamDispatchTestOverrides = ReadonlyMap<string, Partial<{[Op]: Handler<Op>}>>` (keyed by upstream kind).

- `setDispatchUpstreamOverridesForTesting(overrides)` — Set the module-level `testOverrides` and return the previous value. In Go restrict this to tests (e.g. `export_test.go` or an internal setter).
- `setDynamicUpstreamBranchResolver(resolver)` — Set the module-level `dynamicBranchResolver` and return `undefined` (void).
- `buildUpstreamTargetsForOp(op)` (local) — Get `upstreamRegistry.list()`. If empty, throw `Error('upstreamRegistry is empty when composing dispatch-upstream for "<op>"')`. For each registration, if `registration.pipelines[op]` exists, write `targets[registration.kind]`. Unknown kinds have no mapping and execute returns unsupported.
- `createUpstreamBranchDispatchStage(op)` — Single-op dynamic branch for lazy activation by compiled.ts. `name: gateway:${slug}:upstream-branch-dispatch`, services `UpstreamServices`. All request keys are required (`upstream`, `model`, `payload`, `inbound.http.headers`). shortCircuit returns `response: required<ProtocolOperationResult<Op>>` and `outbound.dialStartedAt: optional<number>` directly without a downstream call. Branch `to: dynamic(...)`. During execute, `target = scope.to[req.upstream.kind]`. If `undefined`, throw `Error('Compiled upstream branch missing kind "<kind>" for "<op>"')`. Otherwise `await target(req)` and return its result (including `response` and optional `outbound.dialStartedAt`). `buildUpstreamTargetsForOp(op)` builds the branch targets.
- `projectBranchRequest(rawReq, requestKeys)` (local) — Create a fresh object copying only keys in `requestKeys` for which `Object.hasOwn(rawReq, key)` is true (including own keys with value `undefined`).
- `createDispatchUpstreamStage(op, {unsupportedUpstreamError})` — `name: gateway:${slug}:dispatch-upstream`, services `GatewayServices`. Request and shortCircuit as above (branch `to: dynamic`, targets `buildUpstreamTargetsForOp(op)`). Execute has three modes.
  1. `testOverrides !== null` — Get `handler = testOverrides.get(req.upstream.kind)?.[op]`. Without a handler return `{response: unsupportedUpstreamError(req.upstream.kind)}`. Otherwise first `await services.evictMismatchedOutboundWebSocket?.({upstreamId: upstream.id, upstreamVersion: upstream.version, op})`, then `res = await handler(req, scope)`. If `res.response` is Err, `dump?.markUpstreamAttemptError(upstream.id)`. Return `res`.
  2. `services.withUpstreamKind === undefined` — `target = scope.to[req.upstream.kind]`. If absent return unsupported. Otherwise call evictMismatched followed by `res = await target(req)`. On Err call markUpstreamAttemptError. Return `res`.
  3. With `withUpstreamKind` defined, inside the `withUpstreamKind(upstream.kind, async () => ...)` callback, if `dynamicBranchResolver === null` throw `Error('Dynamic upstream branch resolver not initialized')`. If `branch = resolver(op, kind)` is `undefined` return unsupported without eviction. Otherwise call evictMismatched first, then `call = scope.run(branch.pipeline, projectBranchRequest(req, branch.requestKeys), scope.services)` (child pipeline execution, see libs-pipeline for `scope.run` semantics). If `await call` throws, `scope.cancel(call)` and rethrow. On `!res.response.ok` call markUpstreamAttemptError, execute `scope.cancel(call)` and return `res`. Given `innerBody = res.response.value.body`, for a non-stream execute `scope.cancel(call)` and return `res`. For a stream wrap with `createStream(scope, producer => ... , {moveCalls: [call]})`. The producer opens `innerBody` and forwards each item (`yield item` including Err). In finally execute `producer.cancel(call)` then `reader.discard()`. Next `wrappedResponse = carryResources(ok({...res.response.value, body: wrappedStream}), wrappedStream)` (the outer `response` is `Ok<OperationOk>` and wrappedStream owns the resources). Preserve `outbound.dialStartedAt` only if the inner result included it, and return `response: wrappedResponse` (already a `Result` as declared by shortCircuit).
  - In every mode, return any Err from `unsupportedUpstreamError(kind)` directly as shortCircuit `response`. Skip dump writes and eviction.

### 7.4 `createResolveCandidatesStage(options)`

`options = {name? (default 'gateway:resolve-candidates'), kind: ModelKind, supports?: (candidate) => boolean, missingModelError: (modelId) => Err, unsupportedModelError: (modelId) => Err}`. Services `GatewayServices`. The request needs `modelId: required<string>`, consumes `modelId` and provides `candidates: required<readonly GatewayModelCandidate[]>`. shortCircuit returns `response: required<Result<never, OperationError<TError>>>`.

During execute, destructure `modelId` and retain other request keys. `dump?.requestedModel(modelId)`. Call `enumerateModelCandidates({subject: auth.user, upstreamIds: auth.upstreamIds, randomizeUpstreams: auth.clientSettings.randomizeUpstreams.value, model: modelId, kind: options.kind, repo: gatewayRepo})` (`@floway-dev/gateway-catalog`, with randomization determined by catalog using this repo). `viable = supports ? candidates.filter(supports) : candidates`. If `viable.length === 0`, execute `dump?.error('gateway')`. If `sawModel` is true return `unsupportedModelError(modelId)`, otherwise `missingModelError(modelId)` (both shortCircuit responses). In the remaining case execute `scope.next({...rest, candidates: viable})` and return the downstream result unchanged.

### Attempt retention

`createRetainOnClientDisconnectStage` reads the selected model and upstream. It wraps target metering and dispatch, or dispatch alone for Alpha Search passthrough. Only `model.options.onClientDisconnect === 'complete'` supplies an independent signal and a local `attemptRetention` service to that subtree. Failover, collection, translation and tools remain on the foreground signal.

When an armed attempt qualifies for retention, mark the dump with `clientDisconnected: true` and invoke `onClientDisconnectRetained` synchronously. Run any returned close function once during attempt cleanup. If a pending retained call ends in a transport failure, select its upstream in the dump before recording the failure. See [attempt lifetime](gateway-disconnect.md#attempt-lifetime) for cancellation, pending calls, stream disposal and timeout handling.

### 7.5 `createRecordMeteringStage(op, options)`

At the upstream attempt boundary, this stage handles metering, TTFT and performance together. `name` defaults to `gateway:${slug}:record-metering`. Services `GatewayServices`. The request requires `upstream`, `model` and `payload`, plus `options.needs` (ExtraNeeds). The response needs `response: required<ProtocolOperationResult<Op>>` and `outbound.dialStartedAt: optional<number>`, consumes `outbound.dialStartedAt` and provides `response: required<ProtocolOperationResult<Op>>`.

Options include `operation: PerformanceOperation | (req) => PerformanceOperation`, `needs?`, `measureStreamingTiming?(req) => boolean` (streaming protocols only), `isFirstOutputToken?(event) => boolean`, `isInBandError?(event) => boolean` and `usage?: MeteringUsageOptions<Op>` (`createStreamAccumulator(ctx: MeteringStreamUsageContext)`, `extractFromResult(result: ProtocolScalarResponse<Op>, ctx: MeteringUsageContext<Op>)`, `extractFromError(error, ctx: MeteringUsageContext<Op, HttpResponseHead|null>)`).

During execute, `res = await scope.next(req)` (req unchanged with all required keys). Destructure `'outbound.dialStartedAt': dialStartedAt` and remove it from the result. Return the remaining keys, possibly replacing `response`. `operation = typeof options.operation === 'function' ? options.operation(req) : options.operation`. `metrics = performanceMetricsContext(upstream, model, operation, scope.services)`.
- `!response.ok` — `errorHead = response.error.kind === 'aborted' ? null : (response.error.head ?? null)`. Context `{upstream, model, identity: meteredIdentity(upstream, model), payload, head: errorHead}`. `entries = extractFromError ? extractFromError(response.error, context) : []` (synchronous, exceptions become stage panics). `recordScalarMetering(scope, {metrics, response, entries, finishedAt: performance.now()})`. Return `rest` (preserve the error response).
- Success with non-stream body — Same context except `head` is the success head. `entries = extractFromResult ? extractFromResult(body, context) : []` (synchronous, exceptions such as RangeError from `foldsExclusiveCacheTokens` propagate as stage panics here). `recordScalarMetering(...)`. Return `rest`.
- Success with stream body — Construct `streamContext = {upstream, model, identity, head}` (excluding `payload`). `recordTiming = measureStreamingTiming === undefined || measureStreamingTiming(req)`. `accumulator = createStreamAccumulator ? createStreamAccumulator(streamContext) : null` (created synchronously, exceptions become panics). `wrappedStream = wrapMeteredStream(scope, stream, {metrics, dialStartedAt: recordTiming ? (dialStartedAt ?? null) : null, isFirstOutputToken: recordTiming ? isFirstOutputToken : undefined, isInBandError, accumulator})`. Return `{...rest, response: operationOk(head, wrappedStream)}`.

### 7.6 `createStampResponseIdStage(op, options)`

At egress stamp each non-error frame or scalar response with a single Floway response id. `name` defaults to `gateway:${slug}:stamp-response-id`. Options include `name?`, `generateId: () => string`, `stampEvent(event, id) => event` and `stampScalar?(scalar, id) => scalar` (available only if the op has a scalar response type). The response needs `response: required<ProtocolOperationResult<Op>>` and provides `response` (same type).

During execute (synchronous trampoline), `res = await scope.next(req)`. On `!res.response.ok` return unchanged (skip id generation and stamping for errors). On success run `id = generateId()` exactly once per successful response. For a stream body use `wrapStampedStream(scope, body, id, stampEvent)`. The new stream uses `moveResources:[body]`. Its producer calls `stampEvent(value, id)` for each successful item. If the returned reference matches the input, yield the original item, otherwise yield a new `ok(stamped)`. Yield Err unchanged and return. In finally execute `reader.discard()`. Return `operationOk(head, stamped)`. For a non-stream body, if `stampScalar === undefined` throw `Error("<stageName>: expected stream response")`. Otherwise return `operationOk(head, stampScalar(body, id))`. `wrapStampedStream` is a local helper.

### 7.7 `encode-protocol-response.ts`

`resolveErrorRenderer(options)` (local) — If supplied, return `renderError`. Otherwise return `error => renderOperationErrorResponse(error, {wrapNonJson: options.wrapNonJson})`.

Options (`EncodeProtocolResponseStageOptions`) include `name`, `needs?` (extra request needs), `consumes?` (keys removed from the downstream request, a subset of `needs`), `encodeScalar?(value) => BufferedHttpBody` (default `{kind:'json', value}`), `okHeaders?(headers) => HttpHeaders` (transform successful response headers, default identity), `sseStatus?` (defaults to the successful `head.status`), `keepAliveFrame?: SseWritableFrame | (clientSettings) => SseWritableFrame | undefined`, `createSseHandlers?(neededInput, producer) => SseStreamHandlers<TEvent>` and either `renderError` or `wrapNonJson`.

- `EMPTY_NEEDED_INPUT` (local) is a frozen empty object. Share the same reference when there are no needs.
- `createRequestSplitter(needKeys, consumes)` (local) returns `(reqRecord) => {neededInput, nextReq}`. If `needKeys` is empty, use `neededInput = EMPTY_NEEDED_INPUT` and `nextReq = reqRecord` (same object). Otherwise `neededInput` copies only need keys satisfying `Object.hasOwn(reqRecord,key)`. If `consumes` is empty, `nextReq = reqRecord`. Otherwise make a shallow copy and then `delete nextReq[key]`.
- `buildProtocolResponseEncoder(options)` (local) resolves `splitRequest` and `renderError` in advance. `encodeResult(response, neededInput, scope)` behaves as follows.
  - `!response.ok` → `renderError(response.error)` (`RenderedHttpError`, i.e. `{head, body: BufferedHttpBody}`, transport errors throw here).
  - Success — `headers = okHeaders ? okHeaders(head.headers) : head.headers`. For a stream body, if `createSseHandlers` is absent throw `Error('<name>: expected scalar response')`. Otherwise `sseStream = frameSseStream(scope, body, producer => createSseHandlers(neededInput, producer))`. If `keepAliveFrame` is a function evaluate it with `scope.services.auth.clientSettings`. Return `carryResources({head: {status: sseStatus ?? head.status, headers}, body: {kind:'sse', stream: sseStream, ...(keepAliveFrame === undefined ? {} : {keepAliveFrame})}}, sseStream)`. For a non-stream body, `body = encodeScalar ? encodeScalar(value) : {kind:'json', value}` and return `{head:{status: head.status, headers}, body}` (no attached resources).
- `createEncodeProtocolResponseStage(options)` — Step `name: options.name`, services `GatewayServices`. Request needs/consumes come from options. The response needs `response: required<DirectResponseSlot<TEvent,TScalar>>` (i.e. `Result<OperationOk<Stream<TEvent,OperationStreamError>|TScalar>, OperationError>`), consumes `response` and provides `inbound.http.framed: required<InboundHttpFramedValue>`. During execute first run `splitRequest(req)` synchronously, then `scope.next(nextReq)`, strip `response` from the result and execute `inbound.http.framed = encodeResult(response, neededInput, scope)`.
- `createEncodeInboundProtocolResponseStage(options)` — As above with `inbound.response: required<InboundProtocolResponse>` as the response needs/consumes key.

### 7.8 `encodeHttpStage` (`gateway:encode-http`)

No services declared. The response needs `inbound.http.framed: required<InboundHttpFramedValue>` and `inbound.http.earlyStreamCommitted: optional<boolean>`, consumes both and provides `inbound.http.response: required<InboundHttpResponseValue>`.

During execute, `res = await scope.next(req)`. Destructure `framed` and `earlyStreamCommitted`, retaining the remaining keys. `{head, body} = framed`.
- `body.kind === 'sse'` — `sseHeaders = sseResponseHeaders(head)`. If `earlyStreamCommitted === true`, use `headers = setHeader(sseHeaders, 'x-accel-buffering', 'no')`, otherwise `headers = sseHeaders`. Response `inboundHttpResponseValue({status: head.status, headers}, {kind:'sse', stream: withSseKeepAlive(scope, body.stream, body.keepAliveFrame, {flushOnStart: earlyStreamCommitted === true})})`. When `body.keepAliveFrame` is `undefined`, `withSseKeepAlive` uses the default `: keepalive` frame. The `withSseKeepAlive` parameter `scope` is this stage's scope.
- `body.kind === 'json'` — Use headers `jsonResponseHeaders(head)`.
- Other kinds (`text`/`bytes`/`none`) use headers `filterResponseHeaders(head.headers)`.

The status is always `head.status`.

### 7.9 `runFailoverStage` (`gateway:run-failover`)

Services `GatewayServices`. The request needs `candidates: required<readonly GatewayModelCandidate[]>`, provides `candidate: required<GatewayModelCandidate>`, `upstream: required<UpstreamSnapshot>` and `model: required<UpstreamModel>`, and consumes `candidates`. The response needs `response: required<Result<OperationOk<unknown>, OperationError<unknown>>>` (error or success, with the first OK winning). shortCircuit returns `response: required<Result<never, OperationError<never>>>` when all attempts fail or cancellation occurs.

`retryTimeForHead(head)` (local) reads the `retry-after` header (`getHeader`, potentially multiple values per pipeline semantics). If missing return `null`. `value = raw.trim()`. For an empty string return `null`. `now = Date.now()`. If it matches `/^\d+(?:\.\d+)?$/` (delta-seconds allowing decimals), compute `time = now + Number(value) * 1000`. Accept only if `Number.isFinite(time)`, otherwise return `null`. For other formats try `parseHttpDate(value).getTime()` (the `http-dates` library throws on parse failure and supports HTTP dates such as RFC 9110 IMF-fixdate). Return `Math.max(now, t)` or, on parse exception, `null`.

During execute, `{candidates, ...rest} = req`. `dump = services.dump`. State comprises `selected: {call, res, upstreamErrorId} | null = null` and `earliestRetryTime: number | null = null`. Try candidates in order.
1. If `scope.signal.aborted` at loop entry, handle any `selected` with `scope.cancel(selected.call)` and clear it. Return shortCircuit `{response: abortedError(scope.signal)}`.
2. `dump?.beginFailoverAttempt()`. `call = scope.next({...rest, candidate, upstream: candidate.upstream, model: candidate.model})`. `res = await call`. `upstreamErrorId = dump?.consumeFailoverAttemptUpstreamError() ?? null`.
3. If `res.response.ok`, handle any `selected` with `scope.cancel(selected.call)` and clear it. `dump?.setUpstream(candidate.upstream.id)`. Immediately return `res` (success response).
4. `error = res.response.error`. If `error.kind === 'aborted' || scope.signal.aborted`, cancel `selected` if present, execute `scope.cancel(call)` and return `{response: error.kind === 'aborted' ? err(error) : abortedError(scope.signal)}`.
5. If `error.kind === 'transport' && error.head !== undefined && 200 <= error.head.status < 300` (midstream transport failure after receiving 2xx headers), execute `scope.cancel(call)` and rethrow `error.error` (outermost error rendered by the host according to `panicHttpStatus`). If `selected` exists, this branch throws directly and the outer catch cancels `selected`.
6. `time = error.kind === 'transport' ? null : retryTimeForHead(error.head)`. If `selected` exists, `earliestRetryTime !== null` and (`time === null || time >= earliestRetryTime`), execute `scope.cancel(call)` and continue to the next candidate, retaining the selection. A selection without Retry-After has `earliestRetryTime===null`, which fails the required `earliestRetryTime !== null` check. Thus when a selection exists with `earliestRetryTime === null`, the current failure replaces it. Keep the old failure and cancel the new attempt only when the selected failure has a usable earliestRetryTime and the new failure has no earlier retry time. Otherwise replace selected (first `scope.cancel(selected.call)`), then `selected = {call, res, upstreamErrorId}` and `earliestRetryTime = time`.
7. Once candidates run out, if `selected === null` throw `Error('Invariant broken: failover stage "gateway:run-failover" exhausted candidates with neither success nor failure')` (reachable only when `candidates` is empty). `winner = selected`. `selected = null`.
   - If `winner.res.response.error.kind === 'transport'`, execute `scope.cancel(winner.call)` and throw `winner.res.response.error.error` (outermost transport error propagates to the host).
   - Otherwise (protocol/raw error or aborted result from an already aborted scope), if `winner.upstreamErrorId !== null` use `dump?.error('upstream', winner.upstreamErrorId)`, otherwise `dump?.error('gateway')`. Return `winner.res` as shortCircuit.
8. Outer catch — If `selected !== null`, first `scope.cancel(selected.call)`, clear the selection and rethrow.

`upstreamErrorId` is the id that `dispatch-upstream` marks for the failed upstream in the current dump attempt (`markUpstreamAttemptError` writes it, `consumeFailoverAttemptUpstreamError` reads and clears it). A nonempty id attributes failure to the upstream, otherwise to a local gateway stage.

### 7.10 `early-stream.ts`

`EARLY_STREAM_GRACE_PERIOD_MS = 5_000` sets the grace period before committing early HTTP 200 SSE. Local validation failures or fast upstream responses completing within 5s pass through the original HTTP status and headers, including 4xx/5xx and Retry-After. Commit 200 SSE early only when TTFB exceeds the grace period. `EarlyStreamStageOptions<TEvent> = {toErrorEvent: (error: HttpOperationError) => TEvent}`.

- `waitForCallOrTimeout(settledCall, signal, timeoutMs)` (local) — On `signal.aborted` resolve immediately with `{kind:'aborted'}`. Otherwise race signal abort → `aborted`, `setTimeout(timeoutMs)` → `timeout` and settlement of `settledCall` → `{kind:'settled', outcome}`. The first event wins. Clear the timer and remove the listener.
- `waitForCallOrAbort(settledCall, signal)` (local) — Same race without timeout, returning `{kind:'settled', outcome}` or `{kind:'aborted'}`.
- `abortedOperationError(signal)` (local) — `signal.reason === undefined ? {kind:'aborted'} : {kind:'aborted', reason: signal.reason}`. Similarly `abortedStreamError(signal)` produces `OperationStreamError`.
- `createEarlyStreamRunner(protocol, options)` (local) returns `async (call, scope, extractResponse) => outcome`. `settledCall = call.then(ok, err)`. `grace = await waitForCallOrTimeout(settledCall, scope.signal, 5000)`.
  - `grace.kind === 'aborted'` — `scope.cancel(call)`. Return `{kind:'aborted', response: err(abortedOperationError(scope.signal))}`.
  - `grace.kind === 'settled'` — If `!outcome.ok`, rethrow `outcome.error` (downstream stage exception/cancellation). Otherwise return `{kind:'passthrough', value: outcome.value}`.
  - `timeout` — Construct early stream `createStream(scope, producer => async gen, {moveCalls: [call]})`. The generator proceeds as follows.
    1. `signal.aborted`→yield `err(abortedStreamError(signal))`, return.
    2. `waited = await waitForCallOrAbort(settledCall, signal)`. Handle aborted as above.
    3. `!outcome.ok` — If `signal.aborted`, yield aborted and return. Otherwise throw `outcome.error` (the downstream error becomes a stream producer exception and propagates through the upstream pipeline as a panic/Stream Error).
    4. `result = extractResponse(outcome.value)`. If `!result.ok`, execute `opError = result.error`. If `opError.kind === 'aborted' || signal.aborted`, yield `err(opError.reason === undefined ? {kind:'aborted'} : {kind:'aborted', reason: opError.reason})` for an aborted opError, otherwise yield `err(abortedStreamError(signal))`, then return. If `opError.kind === 'transport'`, yield `err({kind:'transport', error:{kind:'transport', error: opError.error}})` and return. Otherwise (`protocol`/`raw`) yield `ok(options.toErrorEvent(opError))` and return (render the HTTP error as an in-protocol SSE error event).
    5. `{body} = result.value`. For a non-stream throw `Error('Expected streaming response after early-stream commit for <protocol>')`.
    6. Open the `body` reader, execute `yield item` per item and return immediately on `!item.ok`. In finally execute `reader.discard()`.
    7. Outer finally — `producer.cancel(call)`.
    Return `{kind:'committed', response: carryResources(ok({head:{status:200, headers:[]}, body:stream}), stream)}`.
- `createEarlyStreamStage(protocol, options)` — Step name `gateway:${slug}:early-stream`, services `GatewayServices`. The request needs `stream: required<boolean>` and consumes `stream`. The response needs `response: required<ProtocolOperationResult<Op>>`, consumes `response` and provides `response` and `'inbound.http.earlyStreamCommitted': optional<boolean>`. shortCircuit uses the same two provided keys.
  - During synchronous execute, `{stream: wantsStream, ...nextReq} = req`. `call = scope.next(nextReq)`. If `!wantsStream || !services.auth.clientSettings.earlyStreamResponse.byProtocol[protocol].value`, directly return `call` (passthrough). Otherwise `finishExecute(call, scope)`. `outcome = await run(call, scope, res => res.response)`. For passthrough return `outcome.value` unchanged (retain the original response and omit earlyStreamCommitted). For aborted return `{response: outcome.response}`. For committed return `{response: outcome.response, 'inbound.http.earlyStreamCommitted': true}`.
- `createInboundEarlyStreamStage(protocol, options)` — As above, reading `inbound.response` (the request passes `stream` downstream unchanged without consuming it. Response needs/consumes/provides and shortCircuit use `inbound.response: required<InboundProtocolResponse>` and optional `inbound.http.earlyStreamCommitted`). During execute, `call = scope.next(req)` (request unchanged). Same switch condition as above, `req.stream && clientSettings.earlyStreamResponse.byProtocol[protocol].value`.

### 7.11 `websocket-session.ts`

`wsTextMessage(text) = {kind:'text', text}`. `webSocketMessageBytes(message)` maps text to UTF-8 bytes and binary to `message.bytes`. `webSocketMessageText(message)` maps text to `message.text` and binary to nonfatal UTF-8 decoding. `WebSocketSessionContext = {scope: StageScope<GatewayWebSocketServices>, url: string, headers: HttpHeaders, emit(message) => boolean, close(): void}`.

`createWebSocketSessionStage({name, headers?, createSession})` — `defineTerminal`, services `GatewayWebSocketServices`. All request needs are required (`inbound.http.url: string`, `inbound.http.headers: HttpHeaders`, `inbound.ws.messages: Stream<WebSocketMessage>`). Response `inbound.ws.response: required<InboundWebSocketResponseValue>`.

During execute, construct `outboundStream = createStream(scope, producer => async gen, {moveResources: [inboundMessages]})`, then `headers = options.headers ?? []`. Return `{'inbound.ws.response': carryResources({headers, messages: outboundStream}, outboundStream)}` (the stream owns the resources of the outer `inbound.ws.response` value). Move the request's `inbound.ws.messages` stream itself into outboundStream without consuming it.

The outboundStream producer proceeds as follows.
- Open `inboundReader = producer.open(inboundMessages)`. Create `outbound = createAsyncMessageQueue<WebSocketMessage>()`. State comprises `closePromise`, `hasPumpError`, `inboundEnded` and `outboundClosed`.
- Call `handler = options.createSession({scope: producer, url, headers, emit: message => !producer.signal.aborted && outbound.push(message), close: () => outbound.close()})` immediately (exceptions become stream producer failures).
- `runCloseOnce()` — On the first call execute `closePromise = Promise.resolve().then(() => handler.onClose?.())`, then reuse the same Promise.
- Listen once for abort on `producer.signal` and execute `outbound.abort()`.
- `inboundPump` (background async) — Loop over `while (!outboundClosed && !producer.signal.aborted)`. `step = await inboundReader.next()`. If `step.done || outboundClosed || signal.aborted`, break. Otherwise `await handler.onMessage(step.value.value)` (serially, one message at a time. An onMessage exception interrupts the pump). In catch(error), if `!outboundClosed` execute `hasPumpError = true; outbound.fail(error)`. In finally execute `await runCloseOnce()` (if closeError is thrown and `!hasPumpError && !outboundClosed`, likewise `hasPumpError = true; outbound.fail(closeError)`). Lastly `inboundEnded = true; outbound.close()`.
- Main loop — `next = await outbound.shift()`. If `next.done || producer.signal.aborted`, break. Otherwise `yield ok(next.value)`.
- finally — `outboundClosed = true`. Remove the abort listener. `outbound.abort()`. `inboundReader.discard()`. `await runCloseOnce().catch(() => {})`. If `inboundEnded`, execute `await inboundPump.catch(() => {})`.
- There is no error channel. A pump error only rejects `outbound.shift()`, causing the outboundStream producer to throw and terminate. On normal close `onClose` completes before the outbound stream ends (EOF).

## 8. `lib/metering.ts`

Types include `StreamUsageCompletionStatus = {completedNormally: boolean, aborted: boolean, panicked: boolean}`, `StreamUsageAccumulator<TEvent> = {observe(event): void, finish(status): readonly UsageEntry[]}`, `MeteringUsageContext<Op, THead = HttpResponseHead> = {upstream, model, identity, payload, head: THead}`, `MeteringStreamUsageContext<THead = HttpResponseHead> = {upstream, model, identity, head: THead}` (excludes payload) and `MeteringUsageOptions<Op> = {createStreamAccumulator?(ctx: MeteringStreamUsageContext) => StreamUsageAccumulator, extractFromResult?(result: ProtocolScalarResponse<Op>, ctx: MeteringUsageContext<Op>) => readonly UsageEntry[], extractFromError?(error: ProtocolOperationError<Op>, ctx: MeteringUsageContext<Op, HttpResponseHead|null>) => readonly UsageEntry[]}` (conditional type constraints omit `createStreamAccumulator` for protocols without stream event types and `extractFromResult` for protocols without scalar response types).

- `meteredIdentity(upstream, model)` — `{model: model.id, upstream: upstream.id, pricing: model.pricing ?? null}`.
- `performanceMetricsContext(upstream, model, operation, services)` — `{keyId: services.auth.apiKey.id, model: model.id, upstream: upstream.id, operation, runtimeLocation: services.runtimeLocation}`.
- `usageEntryFromTokenUsage(identity, usage)` — `{identity, ...tokenUsageMeasurement(usage)}`.
- `requestOnlyUsageEntry(identity)` — `{identity, quantities: {}}`.
- `sumOutputTokens(entries)` (local) — For all `quantities.output_tokens !== undefined` entries sum `Number(raw)` (missing counts as 0).
- `emitUsageEntries(scope: Pick<StageScope<GatewayServices>,'services'|'detach'>, entries)` — Do nothing for `entries.length === 0`. If `dump !== null`, execute `last = entries.at(-1)`, `merged = mergeUsageQuantities(entries.map(e => e.quantities))` (`gateway/contracts`) and `dump.success(last.identity, Object.keys(merged).length > 0 ? merged : null)` (synchronous). Then `scope.detach(async services => { for (const entry of entries) await recordUsage(keyId, entry.identity, {quantities: entry.quantities, ...(entry.serviceTier !== undefined ? {serviceTier: entry.serviceTier} : {})}, services.gatewayRepo); })`. Capture `keyId = scope.services.auth.apiKey.id` at invocation.
- `recordScalarMetering(scope: Pick<StageScope,'services'|'signal'|'detach'>, {metrics, response, entries, finishedAt})` — First `emitUsageEntries(scope, entries)`.
  - `!response.ok` — If `response.error.kind === 'aborted' || scope.signal.aborted`, return (skip performance writes and leave TTFT unchanged). Otherwise `dump?.setTtftMs(null)` and use `scope.detach` to call `persistPerformanceSample(services.gatewayRepo, {metrics, failed: true, ttftMs: null, firstOutputTokenAt: null, outputTokens: 0, requestFinishedAt: finishedAt})`.
  - Success — `dump?.setTtftMs(null)`. `outputTokens = sumOutputTokens(entries)`. Use `scope.detach` to call `persistPerformanceSample(..., {metrics, failed: false, ttftMs: null, firstOutputTokenAt: null, outputTokens, requestFinishedAt: finishedAt})`.
- `wrapMeteredStream(scope, stream, {metrics, dialStartedAt, isFirstOutputToken?, isInBandError?, accumulator})` — Return a stream of the same type with `moveResources: [stream]` and `upstreamCallStartedAt = dialStartedAt` (nullable). The closure captures only scalars, metrics and the accumulator, excluding the request payload.
  - Consume the reader item by item. `!item.ok` → `aborted = isAbortedOperationStreamError(item.error) || producer.signal.aborted`. **First** execute `settle({completedNormally:false, aborted, panicked:false, recordPerformance: !aborted, failed: true})` synchronously, then `yield item` and return.
  - Successful item — If `firstOutputTokenAt === null && isFirstOutputToken?.(value)`, execute `firstOutputTokenAt = performance.now()`, `ttftMs = upstreamCallStartedAt !== null ? Math.round(firstOutputTokenAt - upstreamCallStartedAt) : null` and `producer.services.dump?.setTtftMs(ttftMs)` (first time only). If `isInBandError?.(value)`, record `sawInBandError = true`. If the attempt controller already reports foreground cancellation when this event arrives, also record `Upstream SSE reported an error` in the dump. `accumulator?.observe(value)` (synchronous exceptions become stream producer failures and trigger settlement in catch/finally). `yield item`.
  - Normal EOF — Run `settle({completedNormally:true, aborted:false, panicked:false, recordPerformance:true, failed: sawInBandError})` (settle as normal completion even if `producer.signal.aborted` was set concurrently at EOF). `settle` runs synchronously before `yield`.
  - catch(error) — `panicked = true`. Rethrow.
  - finally — `reader.discard()`. If still unsettled (early exit after cancellation or an error before settlement), `aborted = producer.signal.aborted`. `settle({completedNormally:false, aborted, panicked, recordPerformance: !aborted, failed: true})`.
  - `settle(outcome)` is idempotent via the settled flag. If `accumulator !== null`, call `finish({completedNormally, aborted, panicked})` for entries. If `finish` throws, record `hasUsageFinishError/usageFinishError` and leave entries at `[]`. Then `emitUsageEntries(producer, entries)`. If `firstOutputTokenAt === null`, execute `dump?.setTtftMs(null)` (clear TTFT for streams without a first token and leave recorded values unchanged). If `!outcome.panicked && outcome.recordPerformance`, compute `finishedAt = performance.now()` and use `producer.detach` to call `persistPerformanceSample(..., {metrics, failed: outcome.failed, ttftMs, firstOutputTokenAt, outputTokens: sumOutputTokens(entries), requestFinishedAt: finishedAt})`. If `hasUsageFinishError && !outcome.panicked`, throw `usageFinishError` (a synchronous producer exception on EOF. On Err, settlement precedes yield Err, so the accumulator.finish exception takes precedence and propagates before Err can be yielded).

## 9. `pipelines/chat/common`

`index.ts` only re-exports the symbols listed above (affinity, alias-rules, codecs, first-output-token, opaque-blob-affinity, lowering-stream, `SidecarDomain` from sidecar-codec, stream-compatibility, translate, translated-count-tokens, four stages and target).

### 9.1 `target.ts`

`ChatTargetApi = 'anthropicMessages' | 'geminiGenerateContent' | 'openaiResponses' | 'openaiChatCompletions'`.
- `chatTargetPicker(preference: readonly T[])` — Return `{canServe(endpoints: ModelEndpoints) => boolean, pick(endpoints) => T}`. `find` scans in `preference` order and returns the first key with a truthy `endpoints[key]`, otherwise `null`. `canServe = find !== null`. For `pick`, if `find` is null throw `Error('chatTargetPicker.pick called on a candidate the picker rejects — filter via canServe first')`, otherwise return the key.
- `CHAT_TARGET_REQUEST = {...GATEWAY_TARGET_REQUEST, candidate: required}`.
- `CHAT_ANTHROPIC_TARGET_REQUEST = {...CHAT_TARGET_REQUEST, anthropicBeta: required}`.
- `CHAT_OPENAI_RESPONSES_TARGET_REQUEST = {...CHAT_TARGET_REQUEST, action: required}`.

### 9.2 `alias-rules.ts`

`AliasRules = {reasoning?: {effort?, budget_tokens?, adaptive?, summary?}, verbosity?, serviceTier?}`. All four functions apply immutable overlays. When no rule changes anything, return the original body reference. Otherwise shallow-copy the modified paths and retain references to unchanged subtrees. `hasReasoning(rules)` (local) = `rules.reasoning !== undefined`.

- `applyRulesToOpenAIChatCompletions(body, rules)` — `effort = rules.reasoning?.effort`. `{verbosity, serviceTier}`. If all three are `undefined`, return `body`. Otherwise return `{...body, ...(effort !== undefined ? {reasoning_effort: effort} : {}), ...(verbosity !== undefined ? {verbosity} : {}), ...(serviceTier !== undefined ? {service_tier: serviceTier} : {})}`. A rule field set to `undefined` leaves the corresponding existing body field intact.
- `applyRulesToOpenAIResponses(body, rules)` — `effort = reasoning?.effort`, `summary = reasoning?.summary`, `verbosity` and `serviceTier`. If all four are `undefined`, return `body`. Otherwise return `{...body, ...(effort !== undefined || summary !== undefined ? {reasoning: {...body.reasoning, ...(effort !== undefined ? {effort} : {}), ...(summary !== undefined ? {summary} : {})}} : {}), ...(verbosity !== undefined ? {text: {...body.text, verbosity}} : {}), ...(serviceTier !== undefined ? {service_tier: serviceTier} : {})}`.
- `mapSummaryToAnthropicMessagesDisplay(summary)` (local) — `concise`/`detailed` → `'summarized'`, `omitted` → `'omitted'`, `auto` → `undefined`. Return any other string unchanged (cast to display).
- `applyRulesToAnthropicMessages(body, rules)` — Apply immutable updates in this order (`next` starts as `body`).
  1. If `hasReasoning(rules)`, take `{effort, budget_tokens, adaptive, summary}`.
     - `effort !== undefined` — If `effort.toLowerCase() === 'none'`, remove the key from `next.output_config` named `effort` (`restOutputConfig`) and remove `output_config` from the body (`restBody`). `next = {...restBody, thinking: {type: 'disabled'}, ...(Object.keys(restOutputConfig).length > 0 ? {output_config: restOutputConfig} : {})}`. Otherwise `next = {...next, output_config: {...next.output_config, effort}}`.
     - `display = summary !== undefined ? mapSummaryToAnthropicMessagesDisplay(summary) : undefined`. `displayPart = display !== undefined ? {display} : {}`.
     - `adaptive === true` — `priorThinking = next.thinking?.type === 'enabled' ? (next.thinking.display === undefined ? {} : {display: next.thinking.display}) : next.thinking`. `next = {...next, thinking: {...priorThinking, type: 'adaptive', ...displayPart}}` (discard the original `budget_tokens` and merge non-enabled thinking unchanged. When `next.thinking` is `undefined`, spreading contributes nothing).
     - Otherwise if `budget_tokens !== undefined`, execute `next = {...next, thinking: {...next.thinking, type: 'enabled', budget_tokens, ...displayPart}}`.
     - Otherwise if `display !== undefined && (next.thinking?.type === 'enabled' || next.thinking?.type === 'adaptive')`, execute `next = {...next, thinking: {...next.thinking, ...displayPart}}`.
  2. If `rules.serviceTier !== undefined`, test `isFastServiceTier(rules.serviceTier)`. If true remove `service_tier` and set `speed: 'fast'`, otherwise remove `speed` and set `service_tier: rules.serviceTier`.
  - Return `next`. If `effort === 'none'` is followed by `adaptive/budget_tokens`, subsequent merges use the already replaced `thinking: {type:'disabled'}`.
- `GEMINI_GENERATE_CONTENT_THINKING_LEVELS` (local)Map — `minimal→MINIMAL`, `low→LOW`, `medium→MEDIUM`, `high→HIGH`, `xhigh→XHIGH`.
- `applyRulesToGeminiGenerateContent(body, rules)`
  1. If `hasReasoning(rules)`, execute `{effort, budget_tokens}`, `existingThinking = next.generationConfig?.thinkingConfig ?? {}` and `thinkingConfig = {...existingThinking}`.
     - `effort !== undefined` — Remove `thinkingBudget` (`withoutBudget`). If `effort.toLowerCase() === 'none'`, also remove `thinkingLevel` and execute `thinkingConfig = {...withoutLevel, thinkingBudget: 0}`. Otherwise `thinkingConfig = {...withoutBudget, thinkingLevel: LEVELS.get(effort.toLowerCase()) ?? effort}` (write unrecognized effort unchanged).
     - `budget_tokens !== undefined` — Remove `thinkingLevel` and execute `thinkingConfig = {...withoutLevel, thinkingBudget: budget_tokens}` (applied after effort, overriding its thinkingLevel. Both may come from one rule and budget takes precedence).
     - `next = {...next, generationConfig: {...next.generationConfig, thinkingConfig}}`.
  2. If `rules.serviceTier !== undefined`, execute `next = {...next, serviceTier: isFastServiceTier(rules.serviceTier) ? FAST_SERVICE_TIER : rules.serviceTier}` (`FAST_SERVICE_TIER` comes from `@floway-dev/protocols/common` with value `priority`).
  - Return `next`.

### 9.3 `base64url-json.ts`

`encodeBase64UrlJson(payload)` uses `encodeBase64url(UTF8(JSON.stringify(payload)))` (unpadded base64url. `JSON.stringify(undefined)` returns `undefined`, and encoding empty UTF-8 bytes yields `''`). For `decodeBase64UrlJson(value)`, if `decodeForgivingBase64url(value)` throws return `null`. Otherwise decode UTF-8 and parse with `parseJSONWithRawNumbers`. On parse exception return `null`. On success return the parsed value (retain raw numbers as RawNumber). Valid JSON `null` parses as `null`.

### 9.4 `codecs.ts`

`sidecarCodecFactoryFor(auth)` — Use a WeakMap keyed by `GatewayAuth` object identity to cache `createSidecarCodecFactory(auth.apiKey.serverSecret)`. `affinityCodecFor(auth)` caches `new AffinityCodec(auth.apiKey.serverSecret)`. The parent request and `subRequestServices()` share the same auth object and thus the codec and decode cache. In Go attach cache fields to `GatewayAuth` (`sync.Once`/Mutex) for equivalent behavior.

### 9.5 `first-output-token.ts`

`nonEmptyString(v)` (local) = `typeof v === 'string' && v.length > 0`. Four functions identify stream events representing the first output token for TTFT and early-stream decisions. Unknown types follow the default rules.

- `ANTHROPIC_OUTPUT_BLOCK_TYPES` (local) maps `content_block_start.content_block.type` to whether it counts as output.
  - `text` uses the special rule `nonEmptyString(block.text)`.
  - `tool_use`/`server_tool_use`/`mcp_tool_use` use the special rule `nonEmptyString(block.name)`.
  - Always `true` for `thinking`, `redacted_thinking`, `web_search_tool_result`, `web_fetch_tool_result`, `advisor_tool_result`, `code_execution_tool_result`, `bash_code_execution_tool_result`, `text_editor_code_execution_tool_result`, `tool_search_tool_result`, `mcp_tool_result`.
  - Always `false` for `container_upload`, `mcp_tool_listing`, `fallback`, `compaction`.
  - Absent from the table (including inherited property names such as `toString`) — `Object.hasOwn` is false → `false`.
- `hasAnthropicDeltaOutput(delta)` (local) — `text_delta` → `nonEmptyString(delta.text)`, `thinking_delta` → `nonEmptyString(delta.thinking)`, `input_json_delta` → `nonEmptyString(delta.partial_json)`, `citations_delta` → `delta.citation !== undefined`, `signature_delta`, `compaction_delta` and all others → `false`.
- `isAnthropicMessagesFirstOutputToken(event)` — For `content_block_start` use the table above. For `content_block_delta` use `hasAnthropicDeltaOutput`. Other `type` → `false`.
- `hasGeminiGenerateContentPartOutput(part)` (local) — `nonEmptyString(part.text) || (part.functionCall !== undefined && nonEmptyString(part.functionCall.name)) || part.inlineData !== undefined || part.executableCode !== undefined`.
- `isGeminiGenerateContentFirstOutputToken(event)` — If the event lacks the `candidates` property return `false`. Otherwise `(event.candidates ?? []).some(c => (c.content?.parts ?? []).some(hasGeminiGenerateContentPartOutput))` (treat null/undefined `candidates` as an empty array).
- `hasResponsesText(part)` (local) — Non-object or null → `false`. `('text' in part && nonEmptyString(part.text)) || ('refusal' in part && nonEmptyString(part.refusal))`.
- `RESPONSES_OUTPUT_ITEM_TYPES` (local) maps `type` to whether it counts as output. Use `true` for `message`, `reasoning`, `function_call`, `custom_tool_call`, `mcp_call`, `mcp_approval_request`, `web_search_call`, `file_search_call`, `computer_call`, `tool_search_call`, `program`, `agent_message`, `multi_agent_call`, `code_interpreter_call`, `local_shell_call`, `shell_call`, `apply_patch_call`, `image_generation_call`, `tool_search_output`, `program_output`, `multi_agent_call_output`, `shell_call_output`. Use `false` for `function_call_output`, `custom_tool_call_output`, `computer_call_output`, `local_shell_call_output`, `apply_patch_call_output`, `additional_tools`, `mcp_approval_response`, `mcp_list_tools`, `compaction`, `compaction_summary`, `context_compaction`. Unknown `type` returns the `added` argument (default true for `output_item.added`, false for `output_item.done`).
- `isResponsesOutputItem(item, added)` (local) — `item == null` → `false`. Return the table value on a hit, otherwise `added`.
- `isOpenAIResponsesFirstOutputToken(event)` dispatches on `event.type` as follows.
  - `response.output_item.added` / `response.output_item.done`→`isResponsesOutputItem(event.item, type === 'response.output_item.added')`.
  - `response.shell_call_output_content.delta`→`nonEmptyString(event.delta.stdout) || nonEmptyString(event.delta.stderr)`.
  - `response.shell_call_output_content.done`→`true`.
  - `response.completed` / `response.incomplete` / `response.failed`→`event.response.output.some(item => isResponsesOutputItem(item, false))`.
  - `response.content_part.added` / `response.content_part.done` / `response.reasoning_summary_part.added` / `response.reasoning_summary_part.done`→`hasResponsesText(event.part)`.
  - `response.output_text.done` / `response.reasoning.done` / `response.reasoning_text.done` / `response.reasoning_summary_text.done`→`nonEmptyString(event.text)`.
  - `response.refusal.done`→`nonEmptyString(event.refusal)`.
  - `response.function_call_arguments.done` / `response.mcp_call_arguments.done`→`nonEmptyString(event.arguments)`.
  - `response.custom_tool_call_input.done`→`nonEmptyString(event.input)`.
  - `response.code_interpreter_call_code.done`→`nonEmptyString(event.code)`.
  - `response.shell_call_command.added` / `response.shell_call_command.done`→`nonEmptyString(event.command)`.
  - `response.apply_patch_call_operation_diff.done`→`nonEmptyString(event.diff)`.
  - Default to `'delta' in event && event.type.startsWith('response.') && event.type.endsWith('.delta') && nonEmptyString(event.delta)`.
- `hasToolCallOutput(call)` (local) — `nonEmptyString(call.function?.name) || nonEmptyString(call.function?.arguments) || nonEmptyString(call.custom?.name) || nonEmptyString(call.custom?.input)`.
- `hasReasoningDetailsOutput(details)` (local) requires `Array.isArray(details)` and the presence of `(type==='reasoning.text' && nonEmptyString(text)) || (type==='reasoning.summary' && nonEmptyString(summary))`.
- `hasReasoningItemsOutput(items)` (local) requires `Array.isArray(items)` and the presence of `item.type === 'reasoning' && item.summary?.some(part => nonEmptyString(part.text)) === true`.
- `isOpenAIChatCompletionsFirstOutputToken(event)` — If `choices` is absent or `choices` is not an array → `false`. Otherwise check whether any choice has `delta` and satisfies any of `nonEmptyString(delta.content)`, `refusal`, `reasoning`, `reasoning_content`, `reasoning_text`, `audio?.data`, `audio?.transcript`, `delta.function_call !== undefined && hasToolCallOutput({function: delta.function_call})`, `delta.tool_calls?.some(hasToolCallOutput) === true`, `hasReasoningDetailsOutput(delta.reasoning_details)` or `hasReasoningItemsOutput(delta.reasoning_items)`.

### 9.6 `lowering-stream.ts`

`restoreLoweredStream(scope, stream, restorer)` returns `Stream<Event, OperationStreamError>` with `moveResources: [stream]`. `restorer` comes from the `@floway-dev/translate/lowering` member `LoweringStreamRestorer<Event>` (`push(event) => Event[]`, `flush() => Event[]`). The producer iterates over the reader. On `!item.ok` pass through unchanged via `yield item` and return. Expand each successful item using `restorer.push(item.value)`. In order, yield the original item when the returned event is the same reference as the input, otherwise yield `ok(event)`. After normal loop completion execute `for (const event of restorer.flush()) yield ok(event)`. In finally execute `reader.discard()`. Exceptions from `push`/`flush` propagate as producer failures.

### 9.7 `opaque-blob-affinity.ts`

`OPAQUE_BLOB_AFFINITY` (local) is `Symbol('floway.opaqueBlobAffinity')`. Object spread copies this enumerable Symbol property. JSON serialization and string-key enumeration exclude it. `OpaqueBlobAffinity = {originalValue?: string, syntheticItem?: true, compatibility: OpaqueBlobCompatibilityIdentity}`. Slots have type `Readonly<Record<string, OpaqueBlobAffinity | undefined>>`.

- `hasOpaqueBlobAffinity(value)` — Check for the symbol key along the prototype chain (`in`).
- `readOpaqueBlobAffinitySlots(value)` — Return the slots under this symbol or `undefined`.
- `withOpaqueBlobAffinity(value, slots)` — Return a fresh shallow copy of `{...value, [SYM]: slots}` (leave the original unchanged and copy its ordinary enumerable keys).
- `stripOpaqueBlobAffinity(value)` — If the symbol property is absent (`in` is false), return the original reference. Otherwise use object rest destructuring to remove the symbol key and return a fresh object with only ordinary enumerable keys, preserving the remaining keys and references.

### 9.8 `stream-compatibility.ts`

`shouldSerializeStreamItems(mode: StreamItemSerialization, protocol: 'anthropicMessages'|'openaiResponses', userAgent: string | null)`
- `mode === 'always'`→`true`.
- `protocol !== 'anthropicMessages' || userAgent === null`→`false`.
- Otherwise return the regex test `/(?:^|\s)ai-sdk-anthropic\/4\.0\.71(?:\s|$)/.test(userAgent) || /(?:^|\s)Anthropic\/JS 0\.131\.0(?:\s|$)/.test(userAgent)` (exact whitespace-delimited token matches for these two versions. Values of `mode` other than `always`, such as `auto`, reach this check).

`serializeStreamItems(scope, source, describe, isError, mapOut?)` (local) returns `Stream<T, OperationStreamError>` with `moveResources: [source]`. `ItemEvent = {index: number, kind: 'start'|'delta'|'end'}`. The algorithm serializes items so only one stream item is open at a time.
- State comprises `current: number | undefined`, `buffered: T[]`, `sequence = 0` and `terminated = false`. For `emit(event)`, if `mapOut` exists use `mapped = mapOut(event, sequence)`, otherwise the original event. `sequence++`. Return `ok(mapped)`.
- Iterate over the reader.
  - `!item.ok` — `buffered = []`. If `!terminated`, execute `yield item`. Return.
  - When `terminated`, skip subsequent successful items (continue).
  - Initialize the work stack with `[{events: [item.value], pos: 0}]`. Process the top batch depth-first.
    - `next = batch.events[batch.pos++]`.
    - `isError(next)` — Clear `buffered`, execute `terminated = true` and `yield emit(next)`, then break out of the inner loop (continue consuming but discard subsequent items).
    - `described = describe(next)`.
    - If `current !== undefined && ((described !== undefined && described.index !== current) || (described === undefined && buffered.length > 0))`, execute `buffered.push(next)` and continue (buffer interleaved items).
    - If `described?.kind === 'start'`, execute `current = described.index`. `yield emit(next)`.
    - If `described?.kind === 'end'`, execute `current = undefined`. If `buffered.length > 0`, push `buffered` as a new batch and set `buffered = []` (emit this end before processing buffered items).
- After iteration, if `producer.signal.aborted` return without reporting an unclosed item or emitting the buffer.
- If `!terminated && buffered.length > 0`, throw `Error('Cannot serialize an interleaved stream whose active item never closed')`.
- finally — `reader.discard()`.
- Without `current`, emit items satisfying `described === undefined` directly. Buffer only when an item is open or the buffer already contains items. When replaying the buffer after `end`, if the first buffered item is a `start` for another index, `current` is already undefined, so emit directly and open a new item.
- `serializeAnthropicMessagesStream(scope, source)` — For `describe`, `content_block_start`/`content_block_delta`/`content_block_stop` with a value for `readSafeJsonInteger(event.index)` → `{index, kind: 'start'|'delta'|'end'}`. Otherwise `undefined`. `isError = event.type === 'error'`. No `mapOut`.
- `serializeOpenAIResponsesStream(scope, source)` — For `describe`, if the event lacks the `output_index` property or `readSafeJsonInteger(output_index)` is `undefined` → `undefined`. Otherwise `{index, kind: type === 'response.output_item.added' ? 'start' : type === 'response.output_item.done' ? 'end' : 'delta'}`. `isError = event.type === 'error' || event.type === 'response.failed'`. For `mapOut(event, sequence)`, if `readSafeJsonInteger(event.sequence_number) === sequence` return the original event, otherwise return `{...event, sequence_number: sequence}`. Thus the output stream renumbers `sequence_number` as 0, 1, 2, … (including `isError` events renumbered via `emit`).

### 9.9 `translate.ts`

`executePairwiseTranslation<SourceOp extends ChatTargetApi, TargetOp extends ChatTargetApi, TargetRes extends GatewayCoreOutput<TargetOp>>(options)` — `options = {sourceApi, targetApi, model: UpstreamModel, payload, scope: StageScope<GatewayServices>, translate(payload, TranslateOptions) => Promise<TranslateTrip | TranslateInputError>, renderInputError(error) => Err<OperationError<ProtocolError<SourceOp>>>, callTarget(targetPayload) => Promise<TargetRes>}`.

- `translateOptions = {sidecarCodec: sidecarCodecFactoryFor(services.auth).codecFor(SidecarDomain.TranslatedAssistantTurn), fileStore: services.fileStore, fallbackModel: model.id, ...(model.limits.max_output_tokens !== undefined ? {fallbackMaxOutputTokens: model.limits.max_output_tokens} : {})}`.
- `trip = await translate(payload, translateOptions)`. On `trip.type === 'input-error'` return `{response: renderInputError(trip)}` without calling the target.
- `targetRes = await callTarget(trip.target)`.
- Success — `targetStream = targetRes.response.value.body` (stream). `translatedStream = bridgeTranslatedStream(scope, targetStream, {translateEvents: trip.events, unwrapTargetEvent: e => e, wrapSourceEvent: e => e})`. Return `{...targetRes, upstreamTranslation: {targetApi}, response: operationOk(head, translatedStream)}`.
- Failure — Return `{...targetRes, ...translateUpstreamError<ProtocolError<SourceOp>>(targetRes.response.error, {targetApi, translateError: trip.error})}` (no `fallbackErrorBody`, so the default `fallbackEmptyMessage: 'Upstream request failed.'` has no effect. Pass transport/aborted through unchanged and handle protocol/raw per §6.10). The returned object's `upstreamTranslation` comes from `translateUpstreamError`.

### 9.10 `translated-count-tokens.ts`

`extractTargetTokenCount(targetApi, body)` (local) — `geminiGenerateContent`→`readSafeJsonInteger(body.totalTokens)`. `anthropicMessages`→`readSafeJsonInteger(body.input_tokens) ?? readSafeJsonInteger(body.total_tokens)`.

`reshapeTranslatedCountTokens(target, options)` — `target = {response: Result<OperationOk<TValue>, OperationError>, upstreamTranslation?}`. `options = {targetApi: 'anthropicMessages'|'geminiGenerateContent', translateError: TranslateTrip['error'], fallbackErrorBody?(status, message), invalidResponseError(message) => TSourceError, encodeCount(count) => TSourceValue}`. Return `{response: Result<OperationOk<TSourceValue>, OperationError<TSourceError>>, upstreamTranslation?}`.
1. On `!target.response.ok` return `translateUpstreamError(target.response.error, {targetApi, translateError, ...(fallbackErrorBody? {fallbackErrorBody} : {}), fallbackEmptyMessage: 'Upstream token counting request failed.'})` (preserve its `upstreamTranslation`).
2. Success — `count = extractTargetTokenCount(targetApi, body)`. `count === undefined` → `{response: protocolError(502, invalidResponseError('Invalid upstream token counting response.'), head.headers), upstreamTranslation: {targetApi}}` (preserve upstream headers).
3. Otherwise `{response: operationOk(head, encodeCount(count)), upstreamTranslation: {targetApi}}`.

### 9.11 `affinity.ts`

Types include `AffinityTarget = {upstreamId: string, modelId: string, rules?: AliasRules}`, `AffinityIdentity extends AffinityTarget {opaqueBlobCompatibilityIdentity: OpaqueBlobCompatibilityIdentity}`, `AffinityEgressOptions = {codec: Pick<AffinityCodec,'wrap'>, affinity: AffinityIdentity}`, `DecodedAffinityBlob = {kind: 'foreign', value: string} | ({kind: 'owned', value?: string} & AffinityData)`, `AffinityData = {version: 2, origin?: OpaqueValueOrigin ('raw'|'base64'|'base64url'), syntheticItem?: true, affinity: AffinityTarget, opaqueBlobCompatibilityIdentity}`, `AffinityUnwrapResult<TPayload> = {payload, analysis}`, `AffinityCandidateAnalysis = {requiredTargets: readonly AffinityIdentity[], evaluateCandidate(candidate) => CandidateAffinityRanking}`, `CandidateAffinityRanking = {kind:'rejected'} | {kind:'accepted', degrades: boolean, preferred?: boolean}`, `OptionalAffinityBlobProjection = {kind:'preserve', value: string, preferred: boolean} | {kind:'remove', incompatible: boolean, degrades: boolean, preferred: boolean}` and `OpaqueBlobIngressAction = {kind:'preserve', value} | {kind:'remove', incompatible: boolean}`.

Constants are `IV_BYTES = 12`, `AFFINITY_DATA_KEYS = {'version','origin','syntheticItem','affinity','opaqueBlobCompatibilityIdentity'}`, `AFFINITY_TARGET_KEYS = {'upstreamId','modelId','rules'}` and `COMPATIBILITY_IDENTITY_KEYS = {'upstreamId','key'}`.

Compatibility identity `materializeOpaqueBlobCompatibilityIdentity(scope, upstreamId, upstreamModelId)` (`upstreams/core`) = `{...(scope.bindToUpstream ? {upstreamId} : {}), key: scope.key ?? upstreamModelId}`. For `sameCompatibilityIdentity(a, b)` use `a.upstreamId === b.upstreamId && a.key === b.key` (if both lack `upstreamId`, `undefined===undefined` is true. If only one has it, they differ).

Pure functions
- `targetCompatibilityIdentity(upstream, model)` — `materializeOpaqueBlobCompatibilityIdentity(model.opaqueBlobCompatibilityScope, upstream.id, model.upstreamModelId)`.
- `affinityIdentity(upstream, model, rules?)` — `{upstreamId: upstream.id, modelId: model.id, ...(rules !== undefined ? {rules} : {}), opaqueBlobCompatibilityIdentity: targetCompatibilityIdentity(upstream, model)}`.
- `toOpaqueBlobAffinity(decoded: owned)` — `{...(decoded.value !== undefined ? {originalValue: decoded.value} : {}), ...(decoded.syntheticItem === true ? {syntheticItem: true} : {}), compatibility: decoded.opaqueBlobCompatibilityIdentity}`.
- `affinityIdentityOf(decoded: owned)` — `{...decoded.affinity, opaqueBlobCompatibilityIdentity: decoded.opaqueBlobCompatibilityIdentity}`.
- `ACCEPT_ALL_AFFINITY_ANALYSIS = {requiredTargets: [], evaluateCandidate: () => ({kind:'accepted', degrades:false, preferred:true})}`.
- `candidateSatisfiesAffinityIdentity(candidate, target: AffinityIdentity)` — `sameCompatibilityIdentity(targetCompatibilityIdentity(candidate.upstream, candidate.model), target.opaqueBlobCompatibilityIdentity)`.
- `candidateMatchesExactTarget(candidate, affinity)` (local) — `candidate.upstream.id === affinity.upstreamId && candidate.model.id === affinity.modelId && isEqual(candidate.rules ?? {}, affinity.rules ?? {})` (deep equality. Direct candidates with absent rules and empty-object rules are equivalent).
- `candidateMatchesPhysicalTarget(candidate, affinity)` (local) compares only `upstream.id` and `model.id`, ignoring rules.
- `projectOpaqueBlobForTarget(affinity: OpaqueBlobAffinity, target: OpaqueBlobCompatibilityIdentity)` — `compatible = sameCompatibilityIdentity(target, affinity.compatibility)`. `!compatible || affinity.originalValue === undefined` → `{kind:'remove', incompatible: !compatible}`. Otherwise `{kind:'preserve', value: affinity.originalValue}`.
- `projectOptionalAffinityBlob(decoded, candidate)` — `foreign` → `{kind:'preserve', value: decoded.value, preferred: true}`. For owned, `target = {...decoded.affinity, opaqueBlobCompatibilityIdentity: decoded.opaqueBlobCompatibilityIdentity}`, `compatible = candidateSatisfiesAffinityIdentity(candidate, target)`, `preferred = compatible && candidateMatchesExactTarget(candidate, decoded.affinity)`, `!compatible || decoded.value === undefined` → `{kind:'remove', incompatible: !compatible, degrades: decoded.value !== undefined, preferred: decoded.value === undefined || preferred}` (for an empty value with remove and incompatibility, `preferred` remains true). Otherwise `{kind:'preserve', value: decoded.value, preferred}`.
- `isIncompatibleAffinityProjection(p)` — `p.kind === 'remove' && p.incompatible`.
- `incompatibleReasoningParts(parts, projections: ReadonlyMap<number, projection>, isReasoning)` — Return a `ReadonlySet<number>`. If there are no incompatible projections (`isIncompatibleAffinityProjection`), return an empty set. Otherwise iterate over indices in `parts`, considering only those with truthy `isReasoning(part)`. Set `projection = projections.get(index)`. Add the index when `projection === undefined || isIncompatibleAffinityProjection(projection)` (unannotated reasoning parts inherit assistant turn affinity and are discarded. Explicit preserve protects them).
- `projectRequiredAffinityBlob(decoded, candidate)` — `foreign` → `{kind:'preserve', value, preferred: true}`. For owned, use `target` as above. `!candidateSatisfiesAffinityIdentity(candidate, target)` → `{kind:'reject', requiredTarget: target}`. `preferred = candidateMatchesPhysicalTarget(candidate, decoded.affinity)` (ignore rules). `decoded.value === undefined` → `{kind:'remove', incompatible: false, degrades: false, preferred}`. Otherwise `{kind:'preserve', value: decoded.value, preferred}`.
- `defineAffinityAnalysis(requiredTargets, evaluate)` — Deduplicate by `sameCompatibilityIdentity`, retaining the first occurrence, to obtain `uniqueRequiredTargets`. Return `{requiredTargets: uniqueRequiredTargets, evaluateCandidate(candidate)}`. Cache evaluations in a WeakMap keyed by `candidate` object identity. On a miss compute `candidateEvaluation = evaluate(candidate)` and `satisfiesRequirements = uniqueRequiredTargets.every(t => candidateSatisfiesAffinityIdentity(candidate, t))`. If `(candidateEvaluation.kind === 'accepted') !== satisfiesRequirements` throw `Error('Affinity candidate evaluation disagrees with the request requirement analysis')` without caching this result. Cache and return `rejected` unchanged. For accepted normalize `preferred: candidateEvaluation.preferred !== false` (default true), then cache and return the new object.
- `selectAffinityCandidates(candidates, affinity)` — `requiredTargets.length > 1` → `{kind:'routing-unavailable', message: "Client-carried state requires multiple incompatible targets: '<upstreamId>/<modelId>', ..."}` (format targets as `'<upstreamId>/<modelId>'` joined by `', '`). Run `evaluateCandidate` in order and collect accepted candidates. If `requiredTargets.length === 1 && accepted.length === 0` → `{kind:'routing-unavailable', message: "Client-carried state requires unavailable target '<upstreamId>/<modelId>'."}`. Group by `degrades` → degrading, otherwise `preferred` → preferred, otherwise compatible. If `preferred.length === 0 && compatible.length === 0` return `accepted` in original order. Otherwise return `[...preferred, ...compatible, ...degrading]` (preserve original candidate order within each group). The returned candidate array may be empty.

`AffinityCodec`
- `constructor(serverSecret: string)` — Synchronously validate `serverSecret` as 64 lowercase hex digits (`deriveServerSecretSubkey(serverSecret,'affinity')`, see `gateway/repo`. Invalid input synchronously throws `TypeError('<field> must be exactly 64 lowercase hexadecimal characters')` with `field` set to `serverSecret`). Derive a 32-byte subkey and import it as an AES-GCM 256 CryptoKey (ready asynchronously). Both `wrap`/`unwrap` must await the key.
- `authenticatedCarrierData(domain, originalBytes)` (local) — `domainBytes = UTF8(domain)`. If `domainBytes.length > 65535` throw `RangeError('Affinity carrier domain exceeds the 2-byte length marker')`. Return `uint16be(domainBytes.length) || domainBytes || originalBytes`.
- `wrap(value: string | undefined, identity: AffinityIdentity, domain: string, options: {syntheticItem?: true} = {})` (async) — If `options.syntheticItem === true && value !== undefined` throw `TypeError('A synthetic affinity item cannot carry an original value')`. `original = value === undefined ? undefined : decodeOpaqueValue(value)` (`upstreams/core`, parse opaque value origin/bytes). `originalBytes = original?.bytes ?? empty bytes`. `data = {version: 2, ...(original ? {origin: original.origin} : {}), ...(syntheticItem ? {syntheticItem: true} : {}), affinity: identity without opaqueBlobCompatibilityIdentity, opaqueBlobCompatibilityIdentity: identity.opaqueBlobCompatibilityIdentity}` (exclude the plaintext bytes of `value` from data. The value bytes serve only as the original carrier prefix). Generate a random 12-byte IV (`crypto.getRandomValues`). Encrypt plaintext `UTF8(JSON.stringify(data))` with AES-GCM using AAD `authenticatedCarrierData(domain, originalBytes)`. `encrypted = iv || ciphertext` (ciphertext includes the 16-byte tag). If `encrypted.length > 65535` throw `RangeError('Encrypted affinity data exceeds the 2-byte length marker')`. Return `appendOpaqueTrailer(original, encrypted)` (opaque value encoding with trailer `uint16be(len)||encrypted` appended after the original value encoding, see `upstreams/core`).
- `unwrap(value: string, domain: string)` (async) — `framed = splitOpaqueTrailer(value, IV_BYTES + 16)` (`splitOpaqueTrailer(value, minimumTrailerBytes)` requires canonical base64 or canonical unpadded base64url. Decoded length must be ≥ 2 + minimumTrailerBytes (28). The final two bytes give big-endian trailerLength, which must be ≥ minimumTrailerBytes with decoded.length-2-trailerLength ≥ 0. Return `{original: decoded[0..originalLength), trailer: decoded[originalLength..len-2)}`). `null` → `{kind:'foreign', value}`. `encrypted = framed.trailer`. `original = framed.original` (original carrier bytes). AAD = `authenticatedCarrierData(domain, original)`. Decrypt with `iv = encrypted[0..12)` and `ciphertext = encrypted[12..)`. Any exception (tag mismatch, fatal UTF-8 decoding failure, JSON parse failure) → `{kind:'foreign', value}`. Failed validation by `parseAffinityData(parsed)` (local) returns `null` → `{kind:'foreign', value}`.
  - `parseAffinityData(value)` — Require a plain record (neither null nor array, `isRecord`), `value.version === 2` and `hasOnlyKeys(value, AFFINITY_DATA_KEYS)`. Require `value.affinity` to be a record satisfying `hasOnlyKeys(affinity, AFFINITY_TARGET_KEYS)`. If present, `origin` must be `'raw'|'base64'|'base64url'`. If present, `syntheticItem` must be `true`, and when `true`, `origin` must be `undefined`. Require `affinity.upstreamId` and `affinity.modelId` to be strings. If present, `affinity.rules` must be a record (non-array). Require `opaqueBlobCompatibilityIdentity` to be a record satisfying `hasOnlyKeys(..., COMPATIBILITY_IDENTITY_KEYS)`, with `key` a nonempty string and `upstreamId` a string if present. On success return the reconstructed object (allowed keys only, treat `rules` as an arbitrary record and preserve `key`).
  - After successful decryption and validation, if `data.origin === undefined`, then `original.length === 0` → return `{kind:'owned', ...data}` (no value), otherwise `{kind:'foreign', value}` (carrier bytes with no declared origin count as foreign). If `origin` is present return `{kind:'owned', value: encodeOpaqueValue(original, data.origin), ...data}` (`encodeOpaqueValue` re-encodes the carrier bytes).

### 9.12 chat/common stages

- `createEnforceStreamCompletenessStage(op, {name?, missingTerminalMessage, createTracker})` — `name` defaults to `gateway:${slug}:enforce-stream-completeness`. No services. The response needs `response: required<ProtocolOperationResult<Op>>` and provides `response` (same key). `StreamCompletenessTracker<TEvent> = {observe(event): void, isComplete(): boolean}`. Install inside the target below metering for protocols signaling completion with an in-stream terminal event or wire error event (Anthropic Messages, Gemini GenerateContent, OpenAI Responses). During execute, `res = await scope.next(req)`. On `!res.response.ok` or a non-stream body return unchanged. For the stream wrapper (`moveResources:[stream]`), iterate over the reader. On `!item.ok` yield unchanged and return. For successful items first `tracker.observe(value)` then `yield item`. After EOF if `!tracker.isComplete()`, check `producer.signal.aborted`. If aborted yield `{kind:'aborted'}` when `signal.reason === undefined`, or `{kind:'aborted', reason: signal.reason}` otherwise. If not aborted yield `{kind:'incomplete', message: missingTerminalMessage}`. In finally execute `reader.discard()`. Return `{...res, response: operationOk(head, wrappedStream)}`. Exceptions from `observer` become producer failures.
- `createProjectAffinityIngressStage(op, {name?, project})` — `name` defaults to `gateway:${slug}:project-affinity-ingress`. No services. The request needs `upstream: required<UpstreamSnapshot>`, `model: required<UpstreamModel>` and `payload: required<payload>` and provides `payload` (same key). Run in each failover attempt immediately after `run-failover` selects the candidate. Read the affinity annotations stamped on carrier objects by `unwrap-affinity` and restore or strip blobs based on target compatibility without mutating shared retry input. During execute, `target = targetCompatibilityIdentity(req.upstream, req.model)`. `payload = project(req.payload, target)`. If `payload === req.payload` use `scope.next(req)`, otherwise `scope.next({...req, payload})`.
- `createSerializeStreamItemsStage(op: 'anthropicMessages'|'openaiResponses')` — `name: gateway:${slug}:serialize-stream-items`. Services `GatewayServices`. The request needs `'inbound.http.headers': required<HttpHeaders>` without consuming it. The response needs `response: required<ProtocolOperationResult<Op>>` and provides `response`. During execute (synchronous trampoline), `userAgent = getHeader(inbound headers, 'user-agent') ?? null`. `mode = services.auth.clientSettings.streamItemSerialization.value`. `call = scope.next(req)`. If `!shouldSerializeStreamItems(mode, op, userAgent)` return `call` directly. Otherwise use `finishSerializeStreamItems(call, scope, op)` (local). `res = await call`. Return `!res.response.ok` unchanged. On success pass the body to `serializeAnthropicMessagesStream(scope, body)` or `serializeOpenAIResponsesStream(scope, body)` and return `{...res, response: operationOk(head, serialized)}` (skip the stream check because the body for this op is a stream).
- `createUnwrapAffinityStage(op, {name?, unwrap, routingUnavailableError})` — `name` defaults to `gateway:${slug}:unwrap-affinity`. Services `GatewayServices`. The request needs `candidates: required<readonly GatewayModelCandidate[]>` and `payload: required<payload>` and provides `candidates` and `payload` (same keys). shortCircuit returns `response: required<ProtocolOperationResult<Op>>`. Decode the client-carried opaque affinity blob once per request. During execute, `unwrapped = await unwrap(req.payload, scope)` (scope supplies both `signal` and `services`). `candidates = selectAffinityCandidates(req.candidates, unwrapped.analysis)`. If the result is `{kind:'routing-unavailable', message}` (has the `kind` property), execute `dump?.error('gateway')` and return shortCircuit `{response: routingUnavailableError(message)}`. Otherwise `scope.next({...req, candidates, payload: unwrapped.payload})`. Leave per-attempt payload projection to `project-affinity-ingress`.

## 10. Sidecar codec (`chat/common/lib/sidecar-codec.ts`)

See [libs-translate-round-trip.md §2](libs-translate-round-trip.md) for the full byte format (Transport, Payload envelope, CBOR rules and hash). This section adds the codec contract. Golden vectors reside in `internal/translate/roundtrip/testdata/vectors/sidecarCodec.json` (57 entries, symbols `sidecarCodec`/`sidecarCodec.decode`).

### 10.1 `SidecarDomain` and factory

`enum SidecarDomain { TranslatedAssistantTurn = 0, OpenAIResponsesHostedToolCall = 1, GeminiGenerateContentHostedToolCall = 2 }` (CBOR integers 0/1/2). `createSidecarCodecFactory(serverSecret)` imports an HMAC-SHA256 key from `deriveServerSecretSubkey(serverSecret, 'sidecar')` (`serverSecret` must contain 64 lowercase hex digits, otherwise construction synchronously throws `TypeError`). Return `{codecFor(domain) => SidecarCodec}`. The factory maintains a `decodeCache: Map<string, Promise<AuthenticatedSidecar | undefined>>`. Repeated decodes of the same encoded string share results across domains, but each successful result can be claimed only once (see 10.4).

### 10.2 Encoding with `codec.encode(payload)` (async)

1. On `payload === undefined` throw `TypeError('Sidecar payload must not be undefined')`.
2. `data = encodeCBORValue({domain, payload})` (object key order is `domain` followed by `payload`. Objects always use the `b9` two-byte count header).
3. `signature = HMAC-SHA256(key, data)` (32 bytes).
4. Return `base64(signature || data)` using the standard alphabet with padding.

`encodeCBORValue(value)` first recursively converts values with `mapCBORValue(value, transform)`, leaving object keys unchanged.
- `SidecarTaggedValue(tag, value)` → `new Tag(tag, value)` (stop recursion here and pass Tag content unchanged to cbor-x for encoding).
- `isRawNumber(item)` (raw JSON number) → `new Tag(item.rawJSON, 65539)` (content is the original numeric text string).
- `typeof item === 'string' && item.length >= 22` — First try `decodeCanonicalBase64(item)`. A non-null result gives `Tag(bytes, 22)`. Otherwise try `decodeCanonicalBase64url(item)`. A non-null result gives `Tag(bytes, 21)`. Measure length in UTF-16 code units. Canonical encoding requires re-encoding to reproduce the original string.
- Recursively map each array element. For ordinary non-null objects recurse over own enumerable keys (`Object.fromEntries`, preserving key order). Leave other values unchanged.
- Treat results of `transform` of type `Tag`/`SidecarTaggedValue`/`Uint8Array`/RawNumber as leaves and return them without recursion.
- Encode with cbor-x `Encoder({useRecords: false, tagUint8Array: false})`. Follow the exact byte rules in libs-translate-round-trip §2.4. Integers 0..2^32−1 use the shortest major type 0 encoding (−0 encodes as `00`), and −2^32..−1 use the shortest major type 1 encoding. Other numbers (including integers >2^32, NaN and ±Infinity) use `fb` and big-endian float64. Strings without lone surrogates use UTF-8 major type 3. Strings containing lone surrogates use tag 273 (`d9 01 11`) followed by WTF-8 bytes. Bytes use untagged major type 2. Arrays have definite length (holes/undefined elements encode as `f7`). Objects always use `b9` plus a two-byte big-endian key count (empty object `b9 00 00`, over 65535 keys use `ba` plus four bytes). Keys are strings in own-property order. Properties with value `undefined` still emit `f7`. Encode null/undefined/true/false as `f6/f7/f5/f4`. Tags use the shortest major type 6 encoding (21=`d5`, 22=`d6`, 65536=`da 00 01 00 00`, 65539=`da 00 01 00 03`). For example, with secret `11` repeated 32 times and payload bytes `01 02 03`, the result is `data = b9 0002 66 646f6d61696e 00 67 7061796c6f6164 43 010203`.

### 10.3 `codec.decode(encoded)` (async) and `restoreCBORValue`

`decodeEnvelope(encoded)` (closure inside the factory)
1. If `decodeForgivingBase64(encoded)` (`libs/json`, forgiving base64 handling whitespace, URL-safe characters, etc.) throws, return `undefined`.
2. `signature = buffer[0..32)`, `data = buffer[32..)`. If `crypto.subtle.verify('HMAC', key, signature, data)` is false (including a truncated signature when the entire buffer is shorter than 32 bytes), return `undefined`.
3. `decodeCBOR(data)` (cbor-x decode, propagate exceptions on malformed data).
4. If not `isJsonObject(envelope)`, throw `TypeError('Authenticated sidecar envelope is invalid')`.
5. `hasValidDomain(envelope)` requires `typeof domain === 'number' && Number.isInteger(domain)`. Otherwise throw `TypeError('Authenticated sidecar domain is invalid')`.
6. Return the envelope object.

The `codec.decode(encoded)` loop shares the factory's decodeCache across all async steps.
- `pending = decodeCache.get(encoded)`. If absent execute `pending = decodeEnvelope(encoded)` and store it.
- `envelope = await pending`. If `envelope?.domain !== domain` return `undefined` (outside this domain. Retain the cache entry for callers in other domains, including cached `undefined`).
- If `decodeCache.get(encoded) !== pending` (another concurrent caller claimed and deleted the entry), continue (decode again, cache and retry).
- Delete the cache entry (`decodeCache.delete(encoded)`).
- If `!Object.hasOwn(envelope, 'payload')` throw `TypeError('Authenticated sidecar payload is missing')`. If `envelope.payload === undefined` throw `TypeError('Authenticated sidecar payload must not be undefined')`.
- Return `restoreCBORValue(envelope.payload)`.

`restoreCBORValue(value)` recursively modifies arrays and objects in place.
- For `Tag` with `tag === 65539`, if content is not a string throw `TypeError('Raw JSON sidecar tag requires a string')`. Otherwise `rawJsonNumber(content)`.
- For `Tag` with `tag === 22`, if content is not `Uint8Array` throw `TypeError('Base64 sidecar tag requires bytes')`. Otherwise `encodeBase64(bytes)` (standard padded encoding).
- For `Tag` with `tag === 21`, if content is not `Uint8Array` throw `TypeError('Base64URL sidecar tag requires bytes')`. Otherwise `encodeBase64url(bytes)` (unpadded).
- `Tag` and `tag >= 65536` → `new SidecarTaggedValue(tag, content)`.
- Return other `Tag`, `Uint8Array` and RawNumber values unchanged (follow cbor-x behavior, including possible restoration of tag 273 to a string and handling of integer tags).
- Replace each array element and each own enumerable property of ordinary objects in place with the restored value. cbor-x decodes all `b9` map keys as strings, converting even integer keys to strings. Follow the cbor-x decoded result. Vectors use string keys. Return the restored value.

### 10.4 Concurrency and ownership

`decode` transfers ownership of the `envelope` object to the first caller with a matching domain. Remove it from the cache on success. Later decodes of the same encoded string verify the signature and decode again, including throwing the same error again for invalid content. Calls with a different `domain` leave the cache entry intact. Among concurrent callers in the same domain, one claims and restores the result. The others restart the loop when `decodeCache.get(encoded) !== pending`. Go can emulate this with a mutex-protected map<string, *decodeResult> and the same claim semantics. Observable results are deterministic. Each successful caller receives an independently restored result for the same encoded string. Invalid content throws the corresponding TypeError every time. Foreign or other-domain inputs return undefined.

## 11. JavaScript platform dependencies

| Behavior | Used in | Go implementation requirements |
|---|---|---|
| `JSON.stringify` produces compact output in property insertion order, omits `undefined` and function properties, converts `undefined` in arrays to `null` and throws `TypeError` for bigint | base64url-json, errors (payload text), affinity data, sidecar digest | Encode in field insertion order (Go structs in declaration order, ordered maps for dynamic objects) |
| `JSON.stringify(-0)` yields `"0"` and `NaN`/`±Infinity` yield `null` | All JSON output | Match Go `encoding/json`, emitting integral floats as `1` instead of `1.0` |
| `String.prototype.trim()` strips Unicode whitespace (including `\uFEFF`) | `wrapNonJsonApiError`, translate-error text, retry-after | Go `strings.TrimSpace` excludes `\uFEFF`, which must be included |
| `TextDecoder` defaults to nonfatal decoding (U+FFFD replacement) | `bufferedBodyText`, SSE, image, render | Go `strings.ToValidUTF8` must follow WHATWG decoder replacement rules (one U+FFFD per maximal invalid subsequence) |
| `TextDecoder('utf-8',{fatal:true})` | `AffinityCodec.unwrap` | Treat Go `utf8.Valid` failure as foreign |
| `encodeBase64`/`encodeBase64url` standard and unpadded encodings, `decodeForgivingBase64` | sidecar, affinity, image | Follow the existing `libs/json` specification |
| `crypto.subtle` AES-GCM (12-byte IV, 16-byte tag, AAD) | `AffinityCodec` | Go `crypto/cipher.NewGCM` with identical parameters and ciphertext||tag order |
| `crypto.getRandomValues` | `AffinityCodec.wrap` | `crypto/rand` |
| Constant-time HMAC-SHA256 verification | sidecar | `hmac.Equal` |
| `Math.round` (.5 toward +∞) and `performance.now()` (monotonic floating-point milliseconds) | performance, metering, early-stream | `math.Round`, monotonic clock (`time.Since(start)` milliseconds) |
| `Number(raw)`, `Number.isFinite`, `/^\d+(?:\.\d+)?$/` | retry-after, content-length | Go `strconv.ParseFloat` (`Number('')` is 0 but raw is nonempty here. `Number(' 5 ')` is 5) |
| `toLowerCase()` (Unicode) | effort in alias-rules | Go `strings.ToLower` |
| `Array.prototype.at(-1)`, `Object.hasOwn` (exclude the prototype chain, e.g. `toString` does not count as a table key) | Various | Go map lookup suffices |
| `Error.stack` is a V8-formatted string | internal-error | Go can only provide debug stack text. Vectors use `<stack>` as a stack placeholder |
| `DOMException('Stream aborted','AbortError')` | `operationStreamErrorToError` | Custom Go error with `Error()` returning `Stream aborted` |
| `instanceof Error` and `AggregateError` checks | `panicHttpStatus`, `serializeCause` | Check error types. Treat AggregateError as failover transport when all its child errors are failover transport errors |
| `instanceof Tag`/cbor-x Tag semantics | sidecar | See §10 |
| `WeakMap` caches by object identity | codecs, services, affinity analysis | Use pointer identity or fields on the object |
| `setTimeout`/`AbortSignal.timeout`/`AbortSignal.any` | keepalive, external-image-fetcher, early-stream | `context.WithTimeout`/combined signals, preserving cancellation reasons |
| `fetch`/`Response`/`ReadableStream` | external-image-fetcher (via the `ExternalResourceFetcher` interface) | Delegate to the `libs/platform` interface and implement only the semantics in this section |

## 12. Symbol index

This section lists all parity symbols covered by this document, grouped by source file. See the corresponding sections for detailed contracts. Local symbols are module-internal functions and constants.

- `pipelines/chat/common/lib/affinity.ts` — Exported symbols include `ACCEPT_ALL_AFFINITY_ANALYSIS`, `ACCEPT_ALL_AFFINITY_ANALYSIS.evaluateCandidate`, `toOpaqueBlobAffinity`, `affinityIdentityOf`, `AffinityCodec`, `AffinityCodec.constructor`, `AffinityCodec.wrap`, `AffinityCodec.unwrap`, `targetCompatibilityIdentity`, `affinityIdentity`, `candidateSatisfiesAffinityIdentity`, `projectOpaqueBlobForTarget`, `projectOptionalAffinityBlob`, `isIncompatibleAffinityProjection`, `incompatibleReasoningParts`, `projectRequiredAffinityBlob`, `defineAffinityAnalysis`, `selectAffinityCandidates`. Local symbols include `IV_BYTES`, `textEncoder`, `fatalTextDecoder`, `isRecord`, `hasOnlyKeys`, `AFFINITY_DATA_KEYS`, `AFFINITY_TARGET_KEYS`, `COMPATIBILITY_IDENTITY_KEYS`, `parseAffinityData`, `ownedBuffer`, `authenticatedCarrierData`, `sameCompatibilityIdentity`, `candidateMatchesExactTarget`, `candidateMatchesPhysicalTarget`
- `pipelines/chat/common/lib/alias-rules.ts` — Exported symbols include `applyRulesToOpenAIChatCompletions`, `applyRulesToOpenAIResponses`, `applyRulesToAnthropicMessages`, `applyRulesToGeminiGenerateContent`. Local symbols include `hasReasoning`, `mapSummaryToAnthropicMessagesDisplay`, `GEMINI_GENERATE_CONTENT_THINKING_LEVELS`
- `pipelines/chat/common/lib/base64url-json.ts` — Exported symbols include `encodeBase64UrlJson`, `decodeBase64UrlJson`. Local symbols include `base64UrlToBytes`
- `pipelines/chat/common/lib/codecs.ts` — Exported symbols include `sidecarCodecFactoryFor`, `affinityCodecFor`. Local symbols include `sidecarCodecFactoryCache`, `affinityCodecCache`
- `pipelines/chat/common/lib/first-output-token.ts` — Exported symbols include `isAnthropicMessagesFirstOutputToken`, `isGeminiGenerateContentFirstOutputToken`, `isOpenAIResponsesFirstOutputToken`, `isOpenAIChatCompletionsFirstOutputToken`. Local symbols include `nonEmptyString`, `ANTHROPIC_OUTPUT_BLOCK_TYPES`, `hasAnthropicDeltaOutput`, `hasGeminiGenerateContentPartOutput`, `hasResponsesText`, `RESPONSES_OUTPUT_ITEM_TYPES`, `isResponsesOutputItem`, `hasToolCallOutput`, `hasReasoningDetailsOutput`, `hasReasoningItemsOutput`
- `pipelines/chat/common/lib/lowering-stream.ts` — Exported symbols include `restoreLoweredStream`
- `pipelines/chat/common/lib/opaque-blob-affinity.ts` — Exported symbols include `hasOpaqueBlobAffinity`, `readOpaqueBlobAffinitySlots`, `withOpaqueBlobAffinity`, `stripOpaqueBlobAffinity`. Local symbols include `OPAQUE_BLOB_AFFINITY`
- `pipelines/chat/common/lib/sidecar-codec.ts` — Exported symbols include `SidecarDomain`, `encodeCBORValue`, `createSidecarCodecFactory`. Local symbols include `SIGNATURE_LENGTH`, `APPLICATION_TAG_MIN`, `RAW_JSON_TAG`, `encoder`, `mapCBORValue`, `restoreCBORValue`, `hasValidDomain`
- `pipelines/chat/common/lib/stream-compatibility.ts` — Exported symbols include `shouldSerializeStreamItems`, `serializeAnthropicMessagesStream`, `serializeOpenAIResponsesStream`. Local symbols include `serializeStreamItems`
- `pipelines/chat/common/lib/translate.ts` — Exported symbols include `executePairwiseTranslation`
- `pipelines/chat/common/lib/translated-count-tokens.ts` — Exported symbols include `reshapeTranslatedCountTokens`. Local symbols include `extractTargetTokenCount`
- `pipelines/chat/common/stages/enforce-stream-completeness.ts` — Exported symbols include `createEnforceStreamCompletenessStage`
- `pipelines/chat/common/stages/project-affinity-ingress.ts` — Exported symbols include `createProjectAffinityIngressStage`
- `pipelines/chat/common/stages/serialize-stream-items.ts` — Exported symbols include `createSerializeStreamItemsStage`. Local symbols include `finishSerializeStreamItems`
- `pipelines/chat/common/stages/unwrap-affinity.ts` — Exported symbols include `createUnwrapAffinityStage`
- `pipelines/chat/common/target.ts` — Exported symbols include `chatTargetPicker`, `CHAT_TARGET_REQUEST`, `CHAT_ANTHROPIC_TARGET_REQUEST`, `CHAT_OPENAI_RESPONSES_TARGET_REQUEST`
- `pipelines/common/lib/async-queue.ts` — Exported symbols include `createAsyncMessageQueue`
- `pipelines/common/lib/errors.ts` — Exported symbols include `panicHttpStatus`, `bufferedBodyText`, `filterResponseHeaders`, `renderOperationErrorResponse`, `isAbortedOperationStreamError`, `abortedOperationStreamReason`, `operationStreamErrorToError`. Local symbols include `forgivingUtf8Decoder`, `BLOCKED_RESPONSE_HEADERS`
- `pipelines/common/lib/external-image-fetcher.ts` — Exported symbols include `createExternalImageFetcher`. Local symbols include `MAX_REDIRECTS`, `DEFAULT_MAX_IMAGE_BYTES`, `DEFAULT_FETCH_TIMEOUT_MS`, `REDIRECT_STATUSES`, `parseExternalUrl`, `contentLengthExceedsLimit`, `readBoundedBody`, `fetchExternalImage`
- `pipelines/common/lib/gemini-errors.ts` — Exported symbols include `geminiRpcErrorPayload`, `internalGeminiRpcErrorPayload`, `renderGeminiHostError`. Local symbols include `gatewayErrorStatus`
- `pipelines/common/lib/http-response.ts` — Exported symbols include `toOwnedBytes`, `serializeBufferedHttpResponseBody`, `inboundHttpResponseValue`, `jsonErrorHttpResponse`, `sseResponseHeaders`, `jsonResponseHeaders`. Local symbols include `textEncoder`
- `pipelines/common/lib/http-route.ts` — Exported symbols include `defineHttpRoute`
- `pipelines/common/lib/image-bytes.ts` — Exported symbols include `IMAGE_HEADER_SNIFF_BYTES`, `editSupportedMime`, `editFileExt`, `sniffImageMimeFromPrefix`, `singleBinaryBlob`. Local symbols include `EDIT_MIME_ALIASES`
- `pipelines/common/lib/keepalive.ts` — Exported symbols include `DOWNSTREAM_KEEP_ALIVE_INTERVAL_MS`, `createStreamKeepAliveWaiter`
- `pipelines/common/lib/metering.ts` — Exported symbols include `meteredIdentity`, `performanceMetricsContext`, `usageEntryFromTokenUsage`, `requestOnlyUsageEntry`, `emitUsageEntries`, `recordScalarMetering`, `wrapMeteredStream`. Local symbols include `sumOutputTokens`
- `pipelines/common/lib/openai-errors.ts` — Exported symbols include `openaiInternalErrorPayload`, `renderOpenAIHostError`, `localApiError`, `openaiUnsupportedUpstreamError`, `wrapNonJsonApiError`, `encodeOpenAISseFailure`, `operationErrorToOpenAIErrorEvent`, `openaiErrorHttpStatus`. Local symbols include `OPENAI_ERROR_HTTP_STATUS`
- `pipelines/common/lib/outbound-websocket.ts` — Exported symbols include `createOutboundWebSocketSlot`. Local symbols include `headersToWireLines`, `closeConnection`
- `pipelines/common/lib/sse-stream.ts` — Exported symbols include `frameSseStream`, `withSseKeepAlive`. Local symbols include `DEFAULT_KEEP_ALIVE_FRAME`
- `pipelines/common/lib/translate-error.ts` — Exported symbols include `translateUpstreamError`
- `pipelines/common/lib/translate-stream.ts` — Exported symbols include `bridgeTranslatedStream`
- `pipelines/common/services.ts` — Exported symbols include `responsesContentHasherFor`, `createGatewayServices`. Local symbols include `responsesContentHasherCache`, `createScopedResponsesSessionStore`
- `pipelines/common/space.ts` — Exported symbols include `gatewaySpace`, `gatewayWebSocketSpace`, `INBOUND_HTTP_REQUEST`, `INBOUND_HTTP_RESPONSE`, `INBOUND_WS_REQUEST`, `INBOUND_WS_RESPONSE`, `GATEWAY_CORE_REQUEST`, `GATEWAY_CORE_RESPONSE`, `GATEWAY_TARGET_REQUEST`, `translatedResponseEdge`
- `pipelines/common/stages/apply-translation-dump.ts` — Exported symbols include `applyTranslationDumpStage`
- `pipelines/common/stages/collect-stream.ts` — Exported symbols include `collectStream`, `collectOperationStreamResponse`, `createCollectStreamStage`
- `pipelines/common/stages/dispatch-upstream.ts` — Exported symbols include `setDispatchUpstreamOverridesForTesting`, `setDynamicUpstreamBranchResolver`, `createUpstreamBranchDispatchStage`, `createDispatchUpstreamStage`. Local symbols include `testOverrides`, `dynamicBranchResolver`, `buildUpstreamTargetsForOp`, `projectBranchRequest`
- `pipelines/common/stages/early-stream.ts` — Exported symbols include `EARLY_STREAM_GRACE_PERIOD_MS`, `createEarlyStreamStage`, `createInboundEarlyStreamStage`. Local symbols include `waitForCallOrTimeout`, `waitForCallOrAbort`, `abortedOperationError`, `abortedStreamError`, `createEarlyStreamRunner`
- `pipelines/common/stages/encode-http.ts` — Exported symbols include `encodeHttpStage`
- `pipelines/common/stages/encode-protocol-response.ts` — Exported symbols include `createEncodeProtocolResponseStage`, `createEncodeInboundProtocolResponseStage`. Local symbols include `resolveErrorRenderer`, `EMPTY_NEEDED_INPUT`, `createRequestSplitter`, `buildProtocolResponseEncoder`
- `pipelines/common/stages/retain-on-client-disconnect.ts` — Exports `createRetainOnClientDisconnectStage` and `setClientDisconnectDrainTimeoutMsForTesting`
- `pipelines/common/stages/record-metering.ts` — Exported symbols include `createRecordMeteringStage`
- `pipelines/common/stages/resolve-candidates.ts` — Exported symbols include `createResolveCandidatesStage`
- `pipelines/common/stages/run-failover.ts` — Exported symbols include `runFailoverStage`. Local symbols include `retryTimeForHead`, `RUN_FAILOVER_STAGE_NAME`
- `pipelines/common/stages/stamp-response-id.ts` — Exported symbols include `createStampResponseIdStage`. Local symbols include `wrapStampedStream`
- `pipelines/common/stages/websocket-session.ts` — Exported symbols include `wsTextMessage`, `webSocketMessageBytes`, `webSocketMessageText`, `createWebSocketSessionStage`. Local symbols include `UTF8_ENCODER`, `UTF8_DECODER`
- `shared/internal-error.ts` — Exported symbols include `internalDebugErrorFields`, `toInternalDebugError`. Local symbols include `serializeCause`
- `shared/metering/performance.ts` — Exported symbols include `persistPerformanceSample`
- `shared/metering/usage.ts` — Exported symbols include `tokenUsage`, `openAICacheTokensFromUsage`, `cachedTokenConventionFromTotals`, `foldsExclusiveCacheTokens`, `requestOnlyUsageMeasurement`, `tokenUsageMeasurement`, `recordUsage`, `tokenUsageFromBillableUsage`. Local symbols include `TOKEN_USAGE_KEYS`, `firstNumber`, `pricingContextFromUsage`
