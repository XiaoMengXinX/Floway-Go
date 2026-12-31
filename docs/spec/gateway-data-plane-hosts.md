# gateway/data-plane hosts, routes, compiled pipelines and models

This specification covers `gateway/data-plane/src/index.ts`, `routes.ts`, `hosts/{http,websocket,lib/multipart,lib/inbound-offload}.ts`, `models/{http,gemini,pi-catalog,omp-catalog}.ts` and `pipelines/compiled.ts`. See [gateway-data-plane-common.md](gateway-data-plane-common.md) for shared spaces, services, stages and chat/common, and [gateway-data-plane-codex.md](gateway-data-plane-codex.md) for codex. Each route pipeline (chat, image, audio, embeddings, completions, rerank, decision and search) has its own specification. The mounting and execution framework references only the route objects they export.

The vectors in `internal/gateway/dataplane/hosts/testdata/vectors/{multipart,http}.json` (24/20 cases) cover `parseMultipartBytes`, `parseHttpRequestBody`, `stripFlowayAuthHeaders`, `webHeaderPairs` and `renderBufferedInboundHttpResponse`. The vectors in `internal/gateway/dataplane/models/testdata/vectors/{user-agents,pi-catalog,omp-catalog}.json` contain 41/25/30 cases. Implement the host event loops (Hono, WebSocket upgrade, fetch/ReadableStream) as described here. They have no scenario vectors.

## 1. `index.ts`

This module only re-exports symbols. From `./pipelines/compiled.ts` it exports `getCompiledUpstreamBranch`, `rebuildCompiledDataPlane`, `validateUpstreamPipelineForDataPlane` and type `CompiledUpstreamBranch`. From `./routes.ts` it exports `mountDataPlane` and types `DataPlaneWithUpstreamKind` and `MountDataPlaneOptions`.

## 2. `routes.ts`

`geminiGenerateContentHostError` (local) = `renderGeminiHostError(() => 500)` (all panics produce `INTERNAL`/500 with `google.rpc.DebugInfo` and `google.protobuf.Struct` details, see common §6.4).

`mountDataPlane(app: Hono<{Variables: AuthVars}>, options?: {withUpstreamKind?})`
1. Call `getCompiledDataPlane()` immediately. Eager compilation at mount time makes invalid pipeline graphs throw at startup. Each handler subsequently reads `getCompiledDataPlane()` dynamically so atomic replacement by `rebuildCompiledDataPlane()` takes effect on mounted routes.
2. `mountRoute(route, resolveRenderHostError, handler)` constructs `auth = createDataPlaneAuthMiddleware(resolveRenderHostError)` once and calls `app.on(route.method, path, auth, handler)` for each path in `route.paths`.
3. `mountPipelineHttp(route, routeKey)` uses `resolveRenderHostError = () => getCompiledDataPlane().httpRoutes[routeKey].renderHostError`. The handler reads `compiledRoute = getCompiledDataPlane().httpRoutes[routeKey]` and calls `servePipelineHttp(c, withUpstreamKind === undefined ? compiledRoute : {...compiledRoute, withUpstreamKind})`.
4. `openaiHostError = () => renderOpenAIHostError` (constant renderer).
5. `modelsHostError = c => isGeminiClient(c.req.raw.headers) ? geminiGenerateContentHostError : renderOpenAIHostError`.
6. `openaiResponsesWebSocketHandler = c => servePipelineWebSocket(c, {entry: getCompiledDataPlane().openaiResponsesWebSocket, ...(withUpstreamKind ? {withUpstreamKind} : {})})`.
7. Mount in the order below. Route methods and paths come from `PUBLIC_DATA_PLANE_ROUTES` (see the gateway-contracts specification).

| Order | `PUBLIC_DATA_PLANE_ROUTES` key | Type | Target |
|---|---|---|---|
| 1 | `alphaSearch` | pipeline http | `httpRoutes.alphaSearch` |
| 2 | `openaiChatCompletions` | pipeline http | `httpRoutes.openaiChatCompletions` |
| 3 | `openaiResponses` | pipeline http | `httpRoutes.openaiResponses` |
| 4 | `openaiResponsesCompact` | pipeline http | `httpRoutes.openaiResponsesCompact` |
| 5 | `openaiResponsesInputTokens` | pipeline http | `httpRoutes.openaiResponsesInputTokens` |
| 6 | `anthropicMessages` | pipeline http | `httpRoutes.anthropicMessages` |
| 7 | `anthropicMessagesCountTokens` | pipeline http | `httpRoutes.anthropicMessagesCountTokens` |
| 8 | `openaiResponsesWebSocket` | ws host (renderer `renderOpenAIHostError`) | `openaiResponsesWebSocket` entry |
| 9 | `geminiGenerateContentAction` | pipeline http | `httpRoutes.geminiGenerateContent` |
| 10 | `codexAlphaSearch` | pipeline http | `httpRoutes.alphaSearch` |
| 11 | `codexOpenAIResponses` | pipeline http | `httpRoutes.openaiResponses` |
| 12 | `codexOpenAIResponsesCompact` | pipeline http | `httpRoutes.openaiResponsesCompact` |
| 13 | `codexOpenAIResponsesWebSocket` | ws host (`renderOpenAIHostError`) | Same entry as above |
| 14 | `codexOpenAIImagesGenerations` | pipeline http | `httpRoutes.openaiImagesGenerations` |
| 15 | `codexOpenAIImagesEdits` | pipeline http | `httpRoutes.openaiImagesEdits` |
| 16 | `codexModels` | `serveModels` (renderer `renderOpenAIHostError`) | — |
| 17 | `models` | `serveModels` (renderer `modelsHostError`) | — |
| 18 | `geminiModel` | `serveGeminiModelInfo` (renderer `geminiGenerateContentHostError`) | — |
| 19 | `openaiEmbeddings` | pipeline http | `httpRoutes.openaiEmbeddings` |
| 20 | `openaiCompletions` | pipeline http | `httpRoutes.openaiCompletions` |
| 21 | `openaiImagesGenerations` | pipeline http | `httpRoutes.openaiImagesGenerations` |
| 22 | `openaiImagesEdits` | pipeline http | `httpRoutes.openaiImagesEdits` |
| 23 | `openaiAudioSpeech` | pipeline http | `httpRoutes.openaiAudioSpeech` |
| 24 | `openaiAudioTranscriptions` | pipeline http | `httpRoutes.openaiAudioTranscriptions` |
| 25 | `cohereV1Rerank` | pipeline http | `httpRoutes.cohereV1Rerank` |
| 26 | `cohereV2Rerank` | pipeline http | `httpRoutes.cohereV2Rerank` |
| 27 | `jinaV1Rerank` | pipeline http | `httpRoutes.jinaV1Rerank` |
| 28 | `voyageV1Rerank` | pipeline http | `httpRoutes.voyageV1Rerank` |
| 29 | `typesafeSystemOne` | pipeline http | `httpRoutes.typesafeSystemOne` |
| 30 | `openAiDecisions` | pipeline http | `httpRoutes.openAiDecisions` |
| 31 | `geminiDecisions` | pipeline http | `httpRoutes.geminiDecisions` |

The Codex compatibility namespace (`codex*` routes) mounts the same pipeline objects again under the Codex provider base path, with identical behavior.

## 3. `pipelines/compiled.ts`

`PREFLIGHT_REQUEST_SPECS` (local) is `Record<ProtocolOp, ...>` with values of type `GATEWAY_TARGET_REQUEST` (`inbound.http.headers`, `upstream`, `model` and `payload` are all required). `openaiResponses` also includes `action: required`, and `anthropicMessages` and `anthropicMessagesCountTokens` also include `anthropicBeta: required`. The other 13 operations use the base spec.

- `validateUpstreamPipelineForDataPlane(op, pipeline)` first compiles `compile(pipeline)` independently, then compiles a minimal gateway wrapper, `compose({name: 'gateway:' + slug + ':preflight', spaces: [gatewaySpace, protocolOpSpaces[op]], request: PREFLIGHT_REQUEST_SPECS[op], response: OPERATION_RESPONSE, stages: [pipeline]})`. This checks internal soundness and boundary compatibility without modifying `upstreamRegistry`. Either compilation can throw a compile error.
- HTTP route compilation applies the registered plugin stages at their anchors and preserves the route error renderer, raw-body mode and spill schema.
- `compileAllDataPlanePipelines()` (local) returns `CompiledDataPlane` with the following entries.
  - `subRequests: {decision, openaiChatCompletions, alphaSearch, openaiImagesEdits, openaiImagesGenerations}` (each with `compile(xSubRequestPipeline)`).
  - `openaiResponsesWebSocketTurn: compile(openaiResponsesWebSocketTurnPipeline)`.
  - `openaiResponsesWebSocket: compile(openaiResponsesWebSocketPipeline)`.
  - `httpRoutes` (21 entries, all `CompiledGatewayHttpRoute`) includes `alphaSearch`, `openaiChatCompletions`, `openaiResponses`, `openaiResponsesCompact`, `openaiResponsesInputTokens`, `anthropicMessages`, `anthropicMessagesCountTokens`, `geminiGenerateContent`, `openaiEmbeddings`, `openaiCompletions`, `openaiImagesGenerations`, `openaiImagesEdits`, `openaiAudioSpeech`, `openaiAudioTranscriptions`, `cohereV1Rerank`, `cohereV2Rerank`, `jinaV1Rerank`, `voyageV1Rerank`, `typesafeSystemOne`, `openAiDecisions` and `geminiDecisions`.
  - Each route package exports its route object (e.g. `openaiChatCompletionsRoute`, see the individual route specifications).
- The dynamic upstream branch request specs are `STANDARD_UPSTREAM_BRANCH_REQUEST = {...UPSTREAM_REQUEST, 'inbound.http.headers': required}`, `OPENAI_RESPONSES_UPSTREAM_BRANCH_REQUEST = {...UPSTREAM_OPENAI_RESPONSES_REQUEST, 'inbound.http.headers': required}` and `ANTHROPIC_UPSTREAM_BRANCH_REQUEST = {...UPSTREAM_ANTHROPIC_REQUEST, 'inbound.http.headers': required}`. The three `UPSTREAM_*_REQUEST` come from `upstreams/core` and include `upstream`, `model` and `payload`. The corresponding `STANDARD_REQUEST_KEYS`, `OPENAI_RESPONSES_REQUEST_KEYS` and `ANTHROPIC_REQUEST_KEYS` are arrays of key names obtained by applying `Object.freeze(Object.keys(...))` to each spec. Keys follow spec property order, starting with `upstream, model, payload` followed by `inbound.http.headers` and any protocol-specific keys. See the spec definitions in `upstreams/core` for the exact lists.
- `UPSTREAM_BRANCH_SPECS_BY_OP` (local) has one `{pipeline, requestKeys}` for each of the 16 operations. The following list maps each operation to its name and spec.
  - `openaiChatCompletions` maps to `gateway:openai-chat-completions:upstream-branch`, STANDARD.
  - `openaiResponses` maps to `gateway:openai-responses:upstream-branch`, OPENAI_RESPONSES.
  - `openaiResponsesInputTokens` maps to `gateway:openai-responses-input-tokens:upstream-branch`, STANDARD.
  - `anthropicMessages` maps to `gateway:anthropic-messages:upstream-branch`, ANTHROPIC.
  - `anthropicMessagesCountTokens` maps to `gateway:anthropic-messages-count-tokens:upstream-branch`, ANTHROPIC.
  - `geminiGenerateContent` maps to `gateway:gemini-generate-content:upstream-branch`, STANDARD.
  - `geminiGenerateContentCountTokens` maps to `gateway:gemini-generate-content-count-tokens:upstream-branch`, STANDARD.
  - `openaiCompletions` maps to `gateway:openai-completions:upstream-branch`, STANDARD.
  - `openaiEmbeddings` maps to `gateway:openai-embeddings:upstream-branch`, STANDARD.
  - `openaiImagesGenerations` maps to `gateway:openai-images-generations:upstream-branch`, STANDARD.
  - `openaiImagesEdits` maps to `gateway:openai-images-edits:upstream-branch`, STANDARD.
  - `openaiAudioSpeech` maps to `gateway:openai-audio-speech:upstream-branch`, STANDARD.
  - `openaiAudioTranscriptions` maps to `gateway:openai-audio-transcriptions:upstream-branch`, STANDARD.
  - `rerank` maps to `gateway:rerank:upstream-branch`, STANDARD.
  - `decision` maps to `gateway:decision:upstream-branch`, STANDARD.
  - `alphaSearch` maps to `gateway:alpha-search:upstream-branch`, STANDARD.
  Each pipeline = `compose({name, spaces: [upstreamSpace, protocolOpSpaces[op]], request: <corresponding branch spec>, response: OPERATION_RESPONSE, stages: [createUpstreamBranchDispatchStage(op)]})`. `requestKeys` lists the keys of the corresponding spec (see above).
- `compiledBranchVersion = -1` and `compiledBranchesByOp = new Map()` (local) cache lazily compiled branches.
- `getCompiledUpstreamBranch(op, kind)` returns `undefined` if `upstreamRegistry.find(kind)?.pipelines[op] === undefined`, without checking or clearing the cache. Run `version = upstreamRegistry.getVersion()`. If `compiledBranchVersion !== version`, clear `compiledBranchesByOp` and record the new version. Look up the branch by operation. On a miss, run `{pipeline: compile(spec.pipeline), requestKeys: spec.requestKeys}` and cache the result. Return the branch.
- At the end of module initialization, call `setDynamicUpstreamBranchResolver(getCompiledUpstreamBranch)` to register the resolver with `dispatch-upstream` (common §7.3).
- `cached = null`. `getCompiledDataPlane()` uses `cached ??= compileAllDataPlanePipelines()` (lazy singleton, concurrent first calls may each compile independently, use `sync.Once`/Mutex in Go). `rebuildCompiledDataPlane()` compiles all of `next = compileAllDataPlanePipelines()` first, then atomically replaces `cached = next` and returns on success. If compilation throws, the previous snapshot stays active. `resetCompiledDataPlaneForTesting()` runs `cached = null`, clears `compiledBranchesByOp` and runs `compiledBranchVersion = -1`, keeping the registered resolver.

## 4. `hosts/http.ts`

The host reads and parses the request during pipeline launch. The streaming and buffered parsers produce the same `InboundHttpRequestBody`. A missing stream yields `none` without opening a writer. A stream with zero bytes also yields `none`, including for multipart requests.

- Select [multipart](gateway-multipart.md) by the `multipart/form-data` essence independently of the route schema. Other media types use JSON. An invalid boundary skips settings and parsing while capture continues.
- For both formats, open the optional request writer with the original Content-Type or an empty string. Skip empty chunks. Count raw bytes and await each write before feeding the parser. Capture each chunk once, including chunks replayed for parsing. Finish capture with total wire bytes before finalizing the parser. Always release the reader lock.
- For inline JSON, decode strict UTF-8 incrementally and flush at EOF. Continue capturing after decoding errors. Handle the UTF-8 BOM, trim ECMAScript whitespace and parse one complete JSON value with raw numbers preserved. Scalars, arrays and null are valid. Invalid UTF-8, whitespace alone and syntax errors yield `invalid-json`.
- A read failure aborts parsing, discards any pack and yields `none` even after syntax errors. Collapse whitespace in the error message, trim it and, above 500 UTF-16 code units, keep the first 497 followed by `…`. Fail the active writer with the cause and message. Dump sink errors remain local to capture.

- `FLOWAY_AUTH_HEADERS` (local) defines `['authorization', 'x-api-key', 'x-goog-api-key', 'x-floway-admin-key', 'x-floway-session']`. `FLOWAY_AUTH_HEADER_SET` is its lowercase Set.
- `stripFlowayAuthHeaders(headers)` applies `filterHeaders(headers, name => !SET.has(name.toLowerCase()))`, removing the five headers above case-insensitively and preserving the order and casing of other headers, including duplicate non-auth headers.
- `webHeaderPairs(headers: Headers)` uses `headers.forEach((value, name) => pairs.push([name, value]))`. Web Headers iteration lowercases names and joins multiple values with `", "`.
- `allowsBody(status)` (local) uses `status !== 204 && status !== 205 && status !== 304 && (status < 100 || status >= 200)`. Statuses 1xx and 204/205/304 disallow response bodies.
- `renderBufferedInboundHttpResponse(response: InboundHttpResponse)` takes `{'inbound.http.response': {head, body}}`. For `body.kind === 'sse'`, throw `Error('renderHostError must return a buffered InboundHttpResponse')`. Run `headers = headersToPlainEntries(head.headers)` and `allowedBytes = allowsBody(head.status) ? serializeBufferedHttpResponseBody(body) : null`. Return `new Response(allowedBytes, {status: head.status, headers: new Headers(headers)})` (a `null` body produces a bodyless response).
- `createDataPlaneAuthMiddleware(resolveRenderHostError)` returns Hono middleware `async (c, next)`. Run `try { failure = await authenticateDataPlaneRequest(c) } catch (error) { return renderBufferedInboundHttpResponse(resolveRenderHostError(c)({kind:'panic', error})); }`. For `failure !== null` return `return renderBufferedInboundHttpResponse(resolveRenderHostError(c)({kind:'authorization_failed', failure}))`, otherwise run `await next()` and return its Response. The `authenticateDataPlaneRequest` specification is covered by `gateway/runtime`.
- `concatChunks(chunks, totalBytes)` (local) returns a new empty array for a total of zero, the original chunk reference for a single chunk, or a concatenated copy otherwise.
- Schedule cleanup via `waitUntil` whenever a dump or pack exists. Build snapshots synchronously only for active dumps. Drain all host work including cancellation, releases and detached reads first. Then write or discard the dump and discard the pack in that operation’s `finally`. Log dump errors, propagating write failures and swallowing discard failures. This ordering also applies to pack-only requests.
- `launchInboundHttpCall` reads, captures and parses the body in a short-lived scope. Start the pipeline with the full URL including query, method, filtered headers and parsed body. Pass the same accumulator to the reader and gateway services.
- `servePipelineHttp(c, {entry, renderHostError, withUpstreamKind?})` (async, returns Response)
  1. Record the start time and resolve authentication, runtime bindings, scheduler and location.
  2. For non-null API key dump retention, create a dump accumulator before reading with method, path, original header pairs, null initial bytes and start time. Otherwise leave it null.
  3. Bind `withUpstreamKind` to the runtime bindings. Construct services inside launch after body selection.
  4. Use one client signal for inbound cancellation and response body cancellation. Pass it to the host and gateway services. Completing a request normally leaves this signal untriggered. The main HTTP request supplies `onClientDisconnectRetained` to record retention.
  5. If reading, service construction or startup throws, discard any acquired pack and dump locally and rethrow. Race the launched call against client cancellation. On exception or pre-header cancellation, cancel any acquired call and close the host. Drain the call before deciding whether cleanup is pending, including when the dump is disabled.
     - If the client leaves before headers, including when the call throws, return an empty 499. For a [retained attempt](gateway-disconnect.md#host-completion), schedule a 499 snapshot with empty headers and bytes, zero payload bytes, `rawCaptured: false`, `streamed: false` and `streamError: null`. Otherwise schedule dump discard after drain.
     - On exception while connected, run `panicRes = renderHostError({kind:'panic', error})`. If its body is sse, throw `Error('renderHostError must return a buffered InboundHttpResponse')`. Run `panicHeaders = headersToPlainEntries(panicHead.headers)`. If `error instanceof UpstreamContractError && error.headers !== undefined`, append `headersToPlainEntries(filterResponseHeaders(error.headers, {stripContentType: true}))` to panicHeaders. Run `allowedBytes = allowsBody(panicHead.status) ? serializeBufferedHttpResponseBody(panicBody) : null`. If launch returned a dump, run `dump.failed(error)`, `capturedBytes = allowedBytes ?? emptyBytes` and schedule cleanup with `{status: panicHead.status, headers: panicHeaders, rawCaptured: true, streamed: false, bytes: capturedBytes, payloadBytes: capturedBytes.byteLength, streamError: null}`. Return `new Response(allowedBytes, {status: panicHead.status, headers: new Headers(panicHeaders)})`.
  6. For a normal response, run `{head: {status, headers}, body} = res['inbound.http.response']`, `wireLines = headersToPlainEntries(headers)` and `responseHeaders = new Headers(wireLines)`.
     - For buffered bodies, run `host.cancel(call); host.close()` and `allowedBytes = allowsBody(status) ? serializeBufferedHttpResponseBody(body) : null`. If `dump !== null`, commit the snapshot `{status, headers: wireLines, rawCaptured: true, streamed: false, bytes: allowedBytes ?? emptyBytes, payloadBytes: bytes.byteLength, streamError: null}`. Return `new Response(allowedBytes, {status, headers: responseHeaders})`.
     - For streamed bodies with `!allowsBody(status)`, run `host.cancel(call); host.close()`, commit `{status, headers: wireLines, rawCaptured: true, streamed: false, bytes: emptyBytes, payloadBytes: 0, streamError: null}` to the dump and return `new Response(null, {status, headers: responseHeaders})`.
     - For byte streams, forward each chunk as received. An aborted result closes the response normally and records `Stream aborted`. A thrown producer error fails the stream.
     - For SSE when the status permits a body, run `reader = host.open(body.stream)` and accumulate `capturedChunks`, `totalBytes`, `streamError` and `tornDown`.
       - `teardown()` is idempotent. First run `host.cancel(call)` to trigger the retention decision, then `reader.discard()` and `host.close()`. On retention, clear the client cancellation error. If `dump !== null`, run `bytes = concatChunks(capturedChunks, totalBytes)`, clear the array and submit `{status, headers: wireLines, rawCaptured: true, streamed: true, encoding: "utf8", bytes, payloadBytes: totalBytes, streamError}` for cleanup.
       - `new ReadableStream({pull, cancel}, {highWaterMark: 0})` taps a single stream without teeing it. Inbound cancellation closes output immediately with `Stream aborted` as the default stream error. Ignore late pull results after teardown. In `pull(controller)`, loop over `step = await reader.next()`. `step.done` → `teardown(); controller.close(); return`. `!item.ok` → `streamError = 'Stream aborted'; teardown(); controller.close(); return` (a stream Err ends the response without sending an error frame to the client). Otherwise run `chunk = UTF8(serializeSseFrame(item.value))`. If `chunk.byteLength === 0`, continue. Capture each full frame before handing it to the transport. A failed or partial write keeps that frame in the dump, marks the stream incomplete and cancels the client signal. A disconnect uses the request's disconnect reason and records `Stream aborted`. Other write failures retain the write error.
       - If `pull` catches an exception, run `streamError = error instanceof Error ? error.message : String(error)`. If `!tornDown && !clientSignal.aborted`, run `dump?.failed(error)`. Then run `teardown(); controller.error(error)`.
       - `cancel(reason)` signals client cancellation with the supplied reason and runs `streamError ??= reason instanceof Error ? reason.message : reason !== undefined ? String(reason) : 'Client cancelled response stream'`, `teardown()`.
       - Return `new Response(readable, {status, headers: responseHeaders})`.

### Large request fields

Compile and mount the optional [spill schema](libs-protocols-common.md#spill-schemas) through upstream wrappers and Codex aliases. Messages and count_tokens share Anthropic’s schema. Responses and compact share the Responses payload schema. Gemini generate, stream and countTokens accept Generate Content paths both at root and beneath `generateContentRequest`. Chat Completions and JSON Images Edits use their respective schemas. Other routes parse JSON inline. Responses WebSocket turns share the payload schema and spill parser.

After authentication, select independently of dump capture. JSON without a schema skips settings. For schema-backed JSON and multipart with a valid boundary, trim Content-Length using JS rules and accept only ASCII decimal digits representing a safe integer. At 4194304 bytes or above read site settings once before consuming the body, even if fewer bytes arrive. Otherwise buffer nonempty chunks until actual size reaches 4194304 bytes. At that point read settings once and replay all buffered chunks in order including the crossing chunk, releasing each in turn. Earlier EOF uses inline parsing without a settings read.

Use the stored boolean or, for null or absent settings, enable only on Cloudflare. For JSON with offload enabled, feed raw bytes to the [stream parser](libs-json.md#streaming-json-parser) with the request signal, route schema, 131072 decoded UTF-8 bytes per eligible string and a fresh Responses text hasher per blob. For both formats, finish parsing and commit before pipeline launch. Only when a physical pack exists, substitute the [PackFileStore](libs-platform.md#packfilestore) for this request’s service store. On feed, finish or commit failure abort and discard. On syntax errors, consume and capture the remaining bytes and return the format’s invalid tag. Other processing failures propagate.

JSON and multipart share the [inbound pack layout and collection deadlines](gateway-multipart.md#file-representation-and-lifetime). Stage the physical key once before writing. Sample time after hashing and retain it on successful staging. To discard, close with the optional cause, then claim the physical key if allocated using a fresh UUID token and current time. Delete only on successful claim and acknowledge only after deletion. Log and swallow failures with `[inbound-offload] staged discard failed:`.

## 5. `hosts/lib/multipart.ts`

`parseMultipartBytes` returns ordered parts or null on `MultipartParseError`. It shares the [delimiter and header grammar](gateway-multipart.md#delimiters-and-headers) with `createMultipartStreamParser`. A closing delimiter alone yields an empty list. EOF before the closing delimiter aborts the parser with `Multipart body ended before closing boundary`. Check cancellation on feed and finish, including empty chunks and epilogue. Release buffered state, abort the active writer and propagate the cancellation reason.

Each part carries `name`, optional explicit `contentType` and `value`. Text values are strings. Files carry `name` (empty when omitted), `mediaType` and either eager `bytes` or `byteLength` and `lazyBase64`. See [file classification and storage](gateway-multipart.md#file-representation-and-lifetime).

## 6. `hosts/websocket.ts`

`servePipelineWebSocket(c, {entry, withUpstreamKind?})` (async, returns Response) is a protocol-independent WebSocket host. Each upgrade invokes `host.run(...)` once and returns handshake headers and an outbound message stream.

1. `c.req.header('upgrade')?.toLowerCase() !== 'websocket'`→`Response.json({error: 'Expected Upgrade: websocket'}, {status: 426})`.
2. `upgradeResolver = webSocketUpgradeResolver()` (`gateway/runtime`). For null, throw `Error('WebSocket upgrade resolver not initialized')`.
3. Capture `authenticatedRawKey = apiKeyFromContext(c).key`, `bindings`, `runtimeLocation`, `rawUpgradeHeaders = webHeaderPairs(c.req.raw.headers)`, `inboundHeaders = stripFlowayAuthHeaders(headersFromWebHeaders(c.req.raw.headers))`, `upgradeUrl = c.req.url` and `upgradePath = c.req.path`.
4. Connection state includes `connectionAbortController = new AbortController()`, `inboundChannel = createAsyncMessageQueue<WebSocketMessage>()`, `closed = false`, `serverCloseCode = 1000`, `serverCloseReason = undefined` and `activeSocket = null`. The `socketReady` Promise resolves when the first socket binds.
5. Connection-scoped services include `connectionProxyCatalog = createOnDemandDialFactory({repo, runtimeLocation}).sharedProxyCatalog`, `connectionOutboundWebSocket = createOutboundWebSocketSlot({webSocketDialer: upstream => createOnDemandDialFactory({repo, runtimeLocation, sharedProxyCatalog: connectionProxyCatalog}).webSocketDialer(upstream)})` (rebuild the dial factory on each dial to match the reloaded upstream snapshot) and one `ConnectionInboundPackPool`.
6. Create a host scope with the connection signal and a no-op `waitUntil`. Register one root `waitUntil` at upgrade. Await session closure, `host.drainBackground()` and all post-turn tasks, then `discardAll()` in final cleanup.
7. `bindSocket(socket)` sets the socket and resolves socketReady only if `activeSocket === null`. `closeConnection()` is idempotent. Run `closed = true`, `inboundChannel.close()`, `connectionAbortController.abort()` and propagate cancellation to the active turn before calling `connectionOutboundWebSocket.closeAll()`, then resolve socketReady to `null`.
8. `wsServices: GatewayWebSocketServices`
   - `reauthenticate()` runs `resolveAuthenticatedApiKey(bindings.repo, authenticatedRawKey)`. Return the resulting `{ok:false, failure}` on failure or `{ok:true, auth: {user, apiKey, upstreamIds: apiKey.upstreamIds, clientSettings}}` on success.
   - `beginJsonTurn` handles [JSON turns](#json-turns).
   - Each Responses turn has its own host and client signal. Its retention callback takes the current outbound socket synchronously. Each turn uses fresh gateway services with the shared proxy catalog, outbound slot, connection file store, turn auth, start time, dump, interrupt control and optional `withUpstreamKind`. The default repository-backed search service shares backend selection and page cache across rounds of one turn. Each `response.create` sees current settings and fetches pages anew, including continuations with `store: false`.
9. `inboundStream = createStream(host, producer => async gen)` loops over `while (!signal.aborted)`. Run `step = await inboundChannel.shift()`. Return on `step.done` or abort. Yield `ok(step.value)`. There is no `moveResources`.
10. `wsCall = host.run(entry, {'inbound.http.url': upgradeUrl, 'inbound.http.headers': inboundHeaders, 'inbound.ws.messages': inboundStream}, wsServices)`. If `await wsCall` throws, run `closeConnection(); host.cancel(wsCall); host.close(); sessionClosedResolve(); throw error;` (propagate the error to the enclosing framework).
11. On success, run `{headers: upgradeHeaders, messages: outboundMessages} = wsResponse['inbound.ws.response']` and `plainUpgradeHeaders = headersToPlainEntries(upgradeHeaders)`.
12. `outboundPump` (background async) runs `outReader = host.open(outboundMessages)`. In `for await (item of outReader)`, break on `closed`. Run `socket = activeSocket ?? await socketReady`. If `closed || socket?.readyState !== 1`, run `closeConnection(); break`. Run `socket.send(text ? item.value.text : toOwnedBytes(item.value.bytes))`. If send throws, run `closeConnection(); break`. On normal loop exit with `!closed`, run `serverCloseCode = 1000; serverCloseReason = undefined; currentSocket()?.close?.(1000)`. In catch(error), if `!closed && !connectionAbortController.signal.aborted`, run `console.error('[ws-pipeline]', error)`, `serverCloseCode = 1011; serverCloseReason = 'Internal server error'` and `currentSocket()?.close?.(1011, 'Internal server error')`. In finally, run `closeConnection(); host.cancel(wsCall); outReader?.discard(); host.close(); sessionClosedResolve();`.
13. In `WebSocketHandlers`, `onOpen(_e, socket)` → `bindSocket(socket)`. If already closed, run `socket.close?.(serverCloseCode, serverCloseReason)`. `onMessage(event, socket)` → `bindSocket(socket)`. Ignore if already closed. Run `inboundChannel.push(toWebSocketMessage(event.data))` (`libs/http` converts string/ArrayBuffer/Blob and similar values to `WebSocketMessage`). Both `onClose` and `onError` trigger `closeConnection()`.
14. `return await upgradeResolver(c, events, plainUpgradeHeaders)`. On exception run `closeConnection()` and rethrow.

### JSON turns

Create a [dump](gateway-dump.md#dumpaccumulator) when `dumpRetentionSeconds !== null` using method `WS`, upgrade path, raw header pairs, start time and repository, store and broker bindings. Check schema presence first, then the inclusive 4194304-byte message threshold including JSON syntax. Only when both qualify read current site settings, using the [HTTP defaults](#large-request-fields). Then open the optional `application/json` writer.

- `webSocketMessageUtf8ReachesThreshold` uses binary byte length. Text qualifies at the threshold in UTF-16 units and fails when three times that length is strictly below it. Otherwise count UTF-8 bytes until reached, four per surrogate pair and three per unmatched surrogate.
- `webSocketMessageUtf8Chunks` defaults to 65536 bytes. On iteration require a safe integer of at least four or throw `RangeError("chunkBytes must be a safe integer >= 4 (got <value>)")`. Empty messages yield nothing. Yield contiguous binary views including the tail. For text, fill bounded scratch space with complete UTF-8 characters, backing off a high surrogate at a nonfinal boundary. Yield independent copies using TextEncoder replacement semantics.
- Inline, parse `webSocketMessageText` with raw numbers first. Only for capture, write original chunks in order and finish with actual bytes, preserving binary encoding.
- With offload enabled, use the shared schema parser, authenticated hasher and connection signal. Only eligible strings reaching 131072 decoded UTF-8 bytes spill. Await each parser feed before writing its chunk. Mark capture finished before awaiting writer finish with total bytes. Finish parsing, commit and register only a physical pack.
- On failure, await parser abort, pack discard, unfinished writer failure with original cause and its message or string, then dump discard. Log discard errors with `[dump] staged discard failed:`. Return inline parse exceptions and streaming `JsonStreamParseError` as parse rejections without a finish callback. Propagate other failures. Dump construction, settings lookup, writer creation and service construction lie outside this cleanup.

### Connection pack lifetime

Expose the pool over ordinary storage even on inline turns. Recognize `inbound-packs/v1/virtual/<id>/` with any suffix, including an empty ID. Without the slash after the ID, delegate to ordinary storage. Virtual `get` and `getStream` preserve ranges and read from the owner regardless of age or retirement, returning null for unknown owners. Other ordinary operations pass through.

- Reject virtual writes with `ConnectionInboundPackPool: virtual pack keys are read-only (<key>)`. Validate an entire delete batch before forwarding. The first virtual key raises `ConnectionInboundPackPool: virtual pack keys cannot be deleted individually (<key>)`.
- Registration requires a physical key and staging time or throws `ConnectionInboundPackPool: cannot register uncommitted pack (<id>)`. Size includes retiring owners. Skip both admission and retirement scans at size zero. Otherwise `hasExpiredPack` flags any unknown, retiring or expired virtual owner at admission. Expiry starts at `stagedAt + 10800000` ms inclusive. Ignore ordinary keys. Use metadata alone, without extending lifetime or rechecking during streaming.
- On `finish`, synchronously keep whole packs referenced by local items. Mark other owners once in registration order. Later references cannot reverse retirement. Track the turn’s background drain even when it has no dump or new retirements.
- Drain only this turn’s host before archiving. See [turn delivery and interruption](gateway-disconnect.md#host-completion) for status selection. If status is absent and the turn retained an attempt, use 499. With a defined status call `dump.writeCaptured({status, headers: [], rawCaptured: false, streamed: true, bytes: emptyBytes, payloadBytes: dump.sentPayloadBytes, streamError: null})`. Otherwise discard the dump. Log failures with `[dump] archive write failed:` or `[dump] staged discard failed:` and proceed to pack cleanup.
- Before deleting retired packs, also wait for every earlier turn still draining at retirement. Connection cleanup waits for all turn finalizers. `discardPacks` synchronously removes each owner and retirement marker before starting concurrent discards. An unknown or repeated ID throws `ConnectionInboundPackPool: unknown pack id (<id>)`. Earlier removals stand and no discards have started. `discardAll` clears both collections before concurrent cleanup.

## 7. `models/*` model discovery endpoints

### 7.1 `models/http.ts`

`toClaudeCodeCatalog(response: PublicModelsResponse)` (local) uses `CREATED_AT_UNKNOWN = '1970-01-01T00:00:00Z'`. Each entry has `id = max_context_window_tokens !== undefined && >= 1_000_000 ? id + '[1m]' : id`, `type: 'model'`, `display_name`, `created_at: model.created_at ?? CREATED_AT_UNKNOWN`, `max_input_tokens: max_context_window_tokens ?? null`, `max_tokens: max_output_tokens ?? null` and `capabilities: null`. Return `{data, first_id: data[0]?.id ?? null, has_more: false, last_id: data[data.length-1]?.id ?? null}` (both `first_id` and `last_id` are null for an empty catalog).

`isClaudeCodeUserAgent(ua)` (local) uses `ua?.startsWith('claude-code/') ?? false`. The inference UA `claude-cli/*` does not match.

`toTypeSafeCatalog(response)` (local) returns `{models: response.data.map(m => ({name: m.id, description: m.display_name, release_date: m.created_at?.slice(0, 10) ?? '1970-01-01'}))}`.

`isTypeSafeUserAgent(ua)` (local) returns `ua?.startsWith('typesafe-sdk/') ?? false`.

`GEMINI_CLIENT_PATTERN` (local) uses `/(?:^|\s)(?:google-genai-sdk|genai-js|genai-py)\//`. `isGeminiClient(headers: Headers)` tests the string `(user-agent ?? '') + ' ' + (x-goog-api-client ?? '')` (the token must start either telemetry header or follow whitespace). Inference uses the same pattern to select the Gemini error envelope.

`serveModels(c: AuthedContext)` (async) handles all model list paths including `/v1beta/models`. The path does not affect selection.
1. Load the caller's model listing and run registered `modelsCatalog` hooks. A plugin formatter can supply the response directly. A catalog load failure takes precedence over invalid Pi or Omp query parameters.
2. Gemini clients receive the Gemini projection. Codex clients receive the Codex catalog with the caller's auto-approval settings.
3. For Pi and Omp, normalize the optional `endpoint` and validate `provider` (default `floway`). Invalid providers return HTTP 400 with `{error: {message: 'Invalid provider identifier', type: 'invalid_request_error'}}`.
4. Build the public catalog from the transformed entries for the remaining formatters.
5. For `isPiUserAgent(userAgent)`, run `endpoint = new URL(c.req.url)`, `endpoint.search = ''`, `endpoint.pathname = endpoint.pathname.replace(/\/(?:v1\/)?models$/, '/v1')` and `baseUrl = configuredEndpoint !== undefined ? configuredEndpoint + '/v1' : endpoint.toString().replace(/\/$/, '')`. Return `encodedJsonResponse(headers, toPiCatalog(publicCatalog.data, baseUrl, provider))`.
6. For `isOmpUserAgent(userAgent)`, run `url = new URL(c.req.url)` and `root = url.pathname.replace(/\/(?:v1\/)?models$/, '')`. Return `encodedJsonResponse(headers, toOmpCatalog(publicCatalog, configuredEndpoint ?? (url.origin + root), provider))`.
7. `isTypeSafeUserAgent(userAgent)`→`toTypeSafeCatalog(publicCatalog)`.
8. Default to `isClaudeCodeUserAgent(userAgent) ? toClaudeCodeCatalog(publicCatalog) : publicCatalog` (shared OpenAI/Anthropic superset).
9. In catch, `InvalidAgentSetupEndpointError` → `Response.json({error: {message: e.message, type: 'invalid_request_error'}}, {status: 400})`. Recheck `isPiUserAgent(c.req.header('user-agent')) || isOmpUserAgent(...)`. If true, return `Response.json({error: toInternalDebugError(e)}, {status: 502})`, otherwise `Response.json({error: {message: e instanceof Error ? e.message : String(e), type: 'api_error'}}, {status: 502})`.

### 7.2 `models/gemini.ts`

`GeminiModel` fields are `name`, `baseModelId?`, `version?`, `displayName?`, `description?`, `supportedGenerationMethods?: ('generateContent'|'streamGenerateContent'|'countTokens')[]`, `inputTokenLimit?`, `outputTokenLimit?`, `temperature?`, `maxTemperature?`, `topP?`, `topK?` and `pricing?`.

- `toGeminiModel(model)` (local) runs `inputTokenLimit = limits.max_prompt_tokens ?? limits.max_context_window_tokens` and `outputTokenLimit = limits.max_output_tokens`. Return `{name: 'models/' + model.id, baseModelId: model.id, displayName: model.display_name ?? model.id, supportedGenerationMethods: hasChatEndpoint(endpoints) ? ['generateContent','streamGenerateContent','countTokens'] : ['generateContent','streamGenerateContent'], ...(inputTokenLimit !== undefined ? {inputTokenLimit} : {}), ...(outputTokenLimit !== undefined ? {outputTokenLimit} : {}), temperature: 1, topP: 0.95, topK: 40, ...(model.pricing ? {pricing: model.pricing} : {})}` (field order determines JSON output order, omitting `version`/`description`/`maxTemperature`).
- `geminiError(status, message)` (local) uses `Response.json({error: {code: status, message, status: googleRpcStatusForHttpStatus(status)}}, {status})` (`googleRpcStatusForHttpStatus` comes from `libs/protocols/common`. When absent here it is undefined and JSON still omits it).
- `geminiModelLoadError(error)` (local) returns `geminiError(502, error instanceof Error ? error.message : String(error))`.
- `isGeminiListedModel(model)` (local) returns `model.kind === 'generation' && (hasChatEndpoint(endpoints) || hasImageEndpoint(endpoints))`.
- `loadGeminiModels(entries)` filters the catalog entries by `isGeminiListedModel` and maps them with `toGeminiModel`.
- `serveGeminiModels(c)` returns `encodedJsonResponse(headers, {models: await loadGeminiModels(userFromContext(c), effectiveUpstreamIdsFromContext(c), gatewayRuntimeBindingsFromContext(c).repo)})` in try and `geminiModelLoadError(error)` in catch.
- `serveGeminiModelInfo(c)` runs `rawModelId = c.req.param('modelId')`. Empty/falsy yields `geminiError(404, 'Model not found: ')`. Run `modelId = rawModelId.replace(/^models\//, '')`. After loading the list, find the first entry satisfying `baseModelId === modelId || name === 'models/' + modelId`. If absent, return `geminiError(404, 'Model not found: ' + modelId)`. On success return `encodedJsonResponse(headers, model)`. In catch return `geminiModelLoadError`.

### 7.3 `models/pi-catalog.ts`

See the source type for the fields of `PiModel`, given by `id, name, provider, api: 'openai-responses'|'anthropic-messages', baseUrl, reasoning: boolean, thinkingLevelMap: PiThinkingLevelMap, thinkingBudgets?, effortOverrides?, payloadRemovals?, input, contextWindow, maxTokens, cost: {input, output, cacheRead, cacheWrite, tiers?: [{input, output, cacheRead, cacheWrite, inputTokensAbove}]}, compat?: {forceAdaptiveThinking: true}`. `PI_DEFAULT_CONTEXT_WINDOW = 128000` and `PI_DEFAULT_MAX_TOKENS = 16384` (local).

- `ratePerMillion(value)` (local) uses `value === undefined ? 0 : decimalStringToNumber(multiplyDecimalStrings(value, '1000000'))` (`libs/pricing` decimal string multiplication).
- `piCostRates(rates)` (local) uses `{input: ratePerMillion(rates.input_tokens), output: ratePerMillion(rates.output_tokens), cacheRead: ratePerMillion(rates.input_cache_read_tokens), cacheWrite: ratePerMillion(rates.input_cache_write_tokens)}` (missing prices default to 0).
- `piCost(model)` (local) maps `model.pricing === undefined` to `piCostRates({})`. `base = entries.find(entry => Object.keys(entry.selector ?? {}).length === 0)` is always present by specification. The source uses `base!` and throws TypeError if absent. For `tiers`, process each entry where `selector` has exactly one key and `typeof selector.inputTokens === 'object'` holds. Apply `{...piCostRates(entry.rates), inputTokensAbove: selector.inputTokens.value - (selector.inputTokens.operator === 'gte' ? 1 : 0)}` (subtract 1 from `gte` for a strict greater-than threshold matching Pi's `inputTokensAbove` semantics). Sort by `inputTokensAbove` ascending (`toSorted`, stable). Return `{...piCostRates(base.rates), ...(tiers.length > 0 ? {tiers} : {})}`.
- `piReasoning(modelId, reasoning, maxTokens)` (local) runs `supported = reasoning?.effort?.supported ?? []`, `hasBudget = reasoning?.budget_tokens !== undefined`, `enabled = supported.length > 0 || hasBudget || reasoning?.adaptive === true` and `mapped = piThinkingLevelMap(reasoning, modelId)` (`gateway-agent-setup-shared`). For `!mapped.supported` throw `Error(mapped.message)`. Run `thinkingLevelMap = mapped.map`, `budgets = hasBudget ? {minimal: 1024, low: 2048, medium: 8192, high: 16384} : undefined`, `budgetFloor = Math.max(1024, reasoning?.budget_tokens?.min ?? 1024)` and `budgetCeiling = Math.min(reasoning?.budget_tokens?.max ?? maxTokens, maxTokens - 1024)`. For `hasBudget && budgetCeiling < budgetFloor` throw `Error('Pi cannot fit the declared reasoning budget and answer tokens for model ' + modelId)`. For `thinkingBudgets` (when a budget exists), apply `clamp(tokens, budgetFloor, budgetCeiling)` to the four presets (i.e. `Math.min(budgetCeiling, Math.max(budgetFloor, tokens))`, key order `minimal, low, medium, high`). Return `{reasoning: enabled, thinkingLevelMap, ...(thinkingBudgets ? {thinkingBudgets} : {}), ...(hasBudget && supported.length > 0 && reasoning?.adaptive !== true ? {effortOverrides: Object.fromEntries(Object.entries(thinkingLevelMap).flatMap(([level, effort]) => level === 'off' || effort === null ? [] : [[level, effort]]))} : {}), ...(reasoning?.adaptive === true && supported.length === 0 ? {payloadRemovals: [['output_config', 'effort']]} : {}), ...(reasoning?.adaptive === true ? {compat: {forceAdaptiveThinking: true}} : {})}`.
- `toPiCatalog(models, baseUrl, provider)` filters by `modelSupportsTextChat(model) && (model.generation?.modalities?.input.some(m => m !== 'audio') ?? true)`. Each entry contains `id: model.id`, `name: model.display_name || model.id` (empty display_name falls back to id), `provider`, `api = (budget_tokens !== undefined || adaptive === true) ? 'anthropic-messages' : 'openai-responses'`, `baseUrl = sameCondition ? baseUrl.replace(/\/v1$/, '') : baseUrl`, the spread of `piReasoning(model.id, model.generation?.reasoning, model.limits.max_output_tokens ?? 16384)`, then `input: generation?.modalities?.input.filter(m => m !== 'audio') ?? ['text']`, `contextWindow: limits.max_context_window_tokens ?? 128000`, `maxTokens: limits.max_output_tokens ?? 16384` and `cost: piCost(model)`. Return `{models}`.
- `isPiUserAgent(ua)` uses `/^pi(?:\/| \()/.test(ua ?? '')` (`pi/…` or `pi (…)`).

### 7.4 `models/omp-catalog.ts`

`OMP_EFFORTS = ['minimal','low','medium','high','xhigh','max']` (local, in slot order). The types are `OmpThinking = {mode: 'effort'|'budget'|'anthropic-adaptive'|'anthropic-budget-effort', efforts: readonly OmpEffort[], defaultLevel?: OmpEffort, effortMap?: Partial<Record<OmpEffort,string>>, requiresEffort: boolean}` and `OmpModel = {id, name, baseUrl?, api: 'floway:<provider>'|'openai-embeddings'|'openai-images', kind: 'chat'|'embedding'|'image', reasoning, thinking?, input, contextWindow, maxTokens, cost: {input, output, cacheRead, cacheWrite}, compat: {supportsReasoningEffort, supportsDeveloperRole: true, supportsStore: false, supportsImageDetailOriginal?, reasoningEffortMap?}}`.

- `isOmpUserAgent(ua)` returns `ua?.startsWith('omp/') === true`.
- `thinkingFor(reasoning)` (local) maps `reasoning === undefined` to `undefined`. Set up `hasBudget`, `isAdaptive` and `declared = reasoning.effort`. For `slots: Map<OmpEffort,string>`, proceed as follows.
  - `declared !== undefined` uses `wireEfforts = [...new Set(declared.supported)]` (preserve first occurrence order). For `wireEfforts.length > 6` throw `Error('OMP supports at most six selectable reasoning efforts.')`. First assign efforts whose names match slot names to `slots.set(effort, effort)` in `OMP_EFFORTS` order (same slot and wire names). Then, if `wireEfforts.includes(declared.default)` holds and the default has not appeared as any slot value and `slots` lacks `'medium'`, apply `slots.set('medium', declared.default)` (the medium slot carries a nonstandard default). Assign each remaining unseen wire effort to the first available slot in `OMP_EFFORTS` order (`slots.set(slot, wireEffort)`). Unknown wire efforts can also receive slots. `effortMap` records the `slot !== wire` mapping. Keys follow slot insertion order, starting with matching names in OMP_EFFORTS order, then the medium default, then remaining slots in OMP_EFFORTS order.
  - `efforts = declared === undefined ? (isAdaptive ? ['high'] : hasBudget ? OMP_EFFORTS : []) : OMP_EFFORTS.filter(e => slots.has(e))`. If empty, return `undefined`.
  - `defaultLevel = declared === undefined ? undefined : efforts.find(e => slots.get(e) === declared.default)`.
  - `effortMap = Object.fromEntries([...slots].filter(([slot, wire]) => slot !== wire))` (omit an empty object).
  - `mode = isAdaptive ? 'anthropic-adaptive' : hasBudget ? (reasoning.effort === undefined ? 'budget' : 'anthropic-budget-effort') : 'effort'`.
  - Return `{mode, efforts, ...(defaultLevel ? {defaultLevel} : {}), ...(effortMap is nonempty ? {effortMap} : {}), requiresEffort: reasoning.can_disable !== true}`.
- `ompKindFor(model)` (local) maps `kind === 'embedding'` to `'embedding'`, `kind !== 'generation'` to `null`, `modelSupportsTextChat(model)` to `'chat'` and `modelSupportsImageOutput(model) && (hasImageEndpoint(endpoints) || endpoints.geminiGenerateContent !== undefined)` to `'image'`, otherwise `null`.
- `toOmpModel(model, provider)` runs `ompKind = ompKindFor(model)`. Null yields null. Run `input = model.generation?.modalities?.input.filter(m => m !== 'audio') ?? ['text']`. An empty array yields null. Run `reasoning = ompKind === 'chat' ? model.generation?.reasoning : undefined`. Wrap errors thrown by `thinkingFor` as `Error('Cannot adapt OMP model ' + JSON.stringify(model.id) + ': ' + message, {cause})` and rethrow. For `baseRates` use `model.pricing === undefined ? {} : model.pricing.entries.find(e => e.selector === undefined || Object.keys(e.selector).length === 0)!.rates`. Parse `rate(metric)` as above, multiplying by 1e6. Return `{id, name: model.display_name, kind: ompKind, api: embedding→'openai-embeddings' / image→'openai-images' / otherwise 'floway:' + provider, reasoning: thinking !== undefined, ...(thinking ? {thinking} : {}), input, contextWindow: limits.max_context_window_tokens ?? 128000, maxTokens: limits.max_output_tokens ?? 16384, cost: {input: rate('input_tokens'), output: rate('output_tokens'), cacheRead: rate('input_cache_read_tokens'), cacheWrite: rate('input_cache_write_tokens')}, compat: {supportsReasoningEffort: reasoning?.effort !== undefined, supportsDeveloperRole: true, supportsStore: false, ...(generation?.image_detail_original !== undefined ? {supportsImageDetailOriginal: generation.image_detail_original} : {}), ...(thinking?.effortMap !== undefined ? {reasoningEffortMap: thinking.effortMap} : {})}}` (`name` retains the original value of `display_name`, which JSON omits if undefined).
- `BUDGET_PRESETS: Record<OmpEffort, number> = {minimal: 1024, low: 4096, medium: 8192, high: 16384, xhigh: 32768, max: 32768}`, `OUTPUT_BUDGET_BUFFER = 4000` (local).
- `toOmpCatalog(response: PublicModelsResponse, gatewayUrl, provider)` iterates over `response.data`. Run `projected = toOmpModel(model, provider)`, skip null and push the result otherwise. If `projected.kind !== 'chat'`, continue. Run `reasoning = model.generation?.reasoning`, `payloadRemovals[model.id] = reasoning?.adaptive === true && reasoning.effort === undefined ? [['output_config','effort']] : []`, `wireApis[model.id] = (budget_tokens !== undefined || adaptive === true) ? 'anthropic-messages' : 'openai-responses'`, `projected.baseUrl = wireApis === 'anthropic-messages' ? gatewayUrl : gatewayUrl + '/v1'`, `budget = reasoning?.budget_tokens` and `budgetMaximum = Math.min(budget?.max ?? Infinity, projected.maxTokens - 4000)`. If `budget !== undefined && (budgetMaximum < 1024 || (budget.min !== undefined && budget.min > budgetMaximum))`, throw `Error('Cannot adapt OMP model ' + JSON.stringify(model.id) + ': reasoning budget does not fit its output limit.')`. Run `streamOptions[model.id] = budget === undefined ? {} : {thinkingBudgets: Object.fromEntries(OMP_EFFORTS.map(e => [e, Math.min(budgetMaximum, Math.max(budget.min ?? 0, BUDGET_PRESETS[e]))]))}` (keys follow `OMP_EFFORTS` order). Return `{api: 'floway:' + provider, models, wireApis, streamOptions, payloadRemovals}`. `wireApis`/`streamOptions`/`payloadRemovals` are prototype-free objects containing only chat model keys in response order. Non-chat models have no such keys.

## 8. Symbol index

Parity symbols covered by this file, grouped by source file

- `hosts/http.ts` — exports `stripFlowayAuthHeaders`, `webHeaderPairs`, `renderBufferedInboundHttpResponse`, `createDataPlaneAuthMiddleware`, `servePipelineHttp`. Body handling uses `readAndParseInboundHttpBody`, `createJsonBodyFormat` and `createMultipartBodyFormat`.
- `hosts/lib/multipart.ts` — exports `MultipartParseError`, `extractMultipartBoundary`, `createMultipartStreamParser`, `parseMultipartBytes`
- `hosts/websocket.ts` — exports `servePipelineWebSocket` and the `ForTesting` aliases for both UTF-8 helpers
- `hosts/lib/inbound-offload.ts` — `InboundOffloadSession`, `isInboundOffloadEnabled`, `createInboundJsonSpillParser`, `createInboundMultipartStreamParser`, `ConnectionInboundPackPool`
- `models/gemini.ts` — exports `serveGeminiModels`, `serveGeminiModelInfo`, locals `toGeminiModel`, `geminiError`, `geminiModelLoadError`, `isGeminiListedModel`, `loadGeminiModels`
- `models/http.ts` — exports `isGeminiClient`, `serveModels`, locals `toClaudeCodeCatalog`, `isClaudeCodeUserAgent`, `toTypeSafeCatalog`, `isTypeSafeUserAgent`, `GEMINI_CLIENT_PATTERN`
- `models/omp-catalog.ts` — exports `isOmpUserAgent`, `toOmpModel`, `toOmpCatalog`, locals `OMP_EFFORTS`, `thinkingFor`, `ompKindFor`, `BUDGET_PRESETS`, `OUTPUT_BUDGET_BUFFER`
- `models/pi-catalog.ts` — exports `toPiCatalog`, `isPiUserAgent`, locals `PI_DEFAULT_CONTEXT_WINDOW`, `PI_DEFAULT_MAX_TOKENS`, `ratePerMillion`, `piCostRates`, `piCost`, `piReasoning`
- `pipelines/compiled.ts` — exports `validateUpstreamPipelineForDataPlane`, `getCompiledUpstreamBranch`, `getCompiledDataPlane`, `rebuildCompiledDataPlane`, `resetCompiledDataPlaneForTesting`, locals `PREFLIGHT_REQUEST_SPECS`, `compileHttpRoute`, `compileAllDataPlanePipelines`, `STANDARD_UPSTREAM_BRANCH_REQUEST`, `OPENAI_RESPONSES_UPSTREAM_BRANCH_REQUEST`, `ANTHROPIC_UPSTREAM_BRANCH_REQUEST`, `STANDARD_REQUEST_KEYS`, `OPENAI_RESPONSES_REQUEST_KEYS`, `ANTHROPIC_REQUEST_KEYS`, `UPSTREAM_BRANCH_SPECS_BY_OP`, `compiledBranchVersion`, `compiledBranchesByOp`, `cached`
- `routes.ts` — exports `mountDataPlane`, locals `geminiGenerateContentHostError`
