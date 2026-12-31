# upstreams/core: pipeline stage

The epoch 2 SDK exposes `outbound.http.response` between `sendHttpStage` and the response decoder. It carries `Result<{head, body: Stream<bytes> | null}, HttpTransportFailure>`. Go expands this boundary into internal raw and framed stages during composition. The field names in sections 1, 7 and 8 describe those internal records.

Space, error model, op table and HTTP stages in `upstreams/core/runtime/src/pipeline/`. See `upstreams-core-responses-session.md` for OpenAI Responses session and WebSocket stages, `upstreams-core-http.md` for HTTP transmission and body codecs, and `upstreams-core-scenarios.md` for scenario format.

Dependencies:

- `libs/pipeline`: `defineSpace`, `defineStep`, `defineTerminal`, `createStream`, `carryResources`, `isResource`, `ok`, `err`, `required`, `optional`, `service`, header functions.
- `libs/protocols`: Protocol stream and error decoders, `decodeSSEFrames`, `isEventStreamMediaType`, `splitInclusiveInputTokens`, `openaiResponsesCompactionToEvents`.
- `libs/translate`: `parseDecisionResponse`, `parseRerankResponse`.
- `libs/json`: `readSafeJsonInteger`, `isJsonObject`, `unspillAllLazyText`.
- `upstreams/core/shared`: `requireDecisionTarget`, `requireRerankTarget`.

`concatChunks` concatenates buffered chunks into a byte sequence for section 8.

`stagePorts.json` defines port declarations. Each entry's `name` specifies construction and `result` lists `kind`, stage name, `needs`, `provides`, `consumes` and `shortCircuit`, with specs written as `[[key, "required" | "optional"], …]`. Entries with `with needs` in the name additionally require `p.a` and optionally accept `p.b`.

`createFilterInboundHeadersStage.json`, `attachAnthropicBetaHeaderStage.json`, `createBuildHttpRequestStage.json` records request-side stages. The last argument is the input record and the result is the record received by the next stage. `{"$regexp": [source, flags]}` denotes RegExp. In `createBuildHttpRequestStage`, `build` returns `PUT https://u.example/` with headers `[["only", "this"]]` and body `{keys, headers, action, a, b}`, listing input keys then `headers`, `action`, `p.a`, `p.b` in order, using null for missing values. Argument `throws` means `build` throws `TypeError` with that message.

Every step here invokes `next` exactly once without short-circuiting. Steps neither retry nor record metrics. Vendor authentication stages, session branches and gateway failover handle retries.

## 1. space.ts

`upstreamSpace` declares infrastructure keys:

| Request key | Type |
|---|---|
| `inbound.http.headers` | Client header list |
| `outbound.http.url`, `outbound.http.method` | String, absolute URL |
| `outbound.http.headers` | Header list allowing Secret values |
| `outbound.http.body` | `HttpRequestBody` |
| `outbound.ws.connectionKey` | string |
| `upstream` | `UpstreamSnapshot` |
| `model` | `UpstreamModel` |

| Response key | Type |
|---|---|
| `outbound.http.raw` | `Result<{head, body: Stream<bytes> or null}, HttpTransportFailure>` |
| `outbound.http.framed` | `Result<OutboundHttpFramedResponse, HttpTransportFailure>` |
| `outbound.dialStartedAt` | Monotonic millisecond timestamp. Present after any dial attempt regardless of outcome, absent on pre-dial abort |

`UpstreamServices`:

| Field | Meaning |
|---|---|
| `http.fetcher(upstream)` | Returns `Fetcher` routed according to the upstream's proxy policy |
| `http.capture?` | Outbound exchange recording callback |
| `ws?` | Outbound WebSocket slot, present only for inbound WebSocket |
| `gracefulInterrupt?` | Same |
| `repo` | `UpstreamRuntimeRepo` |
| `responsesSession?` | OpenAI Responses continuation store |
| `fileStore?` | LazyText blob store |

`protocolOpSpaces` declares `payload`, op-specific sibling fields and `response` for each op. Both Anthropic ops also have `anthropicBeta: string[]` and `openaiResponses` additionally has `action: "generate" | "compact"`. Payload always excludes model. `response` is `Result<{head, body}, OperationError>`. See section 3 for body types.

Shared key specs:

| Constant | Contents |
|---|---|
| `UPSTREAM_REQUEST` | `upstream`, `model`, `payload`, all required |
| `UPSTREAM_ANTHROPIC_REQUEST` | Additionally `anthropicBeta` |
| `UPSTREAM_OPENAI_RESPONSES_REQUEST` | Additionally `action` |
| `OPERATION_RESPONSE` | `response` required, `outbound.dialStartedAt` optional |

## 2. error.ts and http.ts

`OutboundHttpFramedResponse`:

| `kind` | Fields | Meaning |
|---|---|---|
| `ok` | `head`, `body` | 2xx. Body is `{kind: "sse", stream}` or `BufferedHttpBody` |
| `error-body` | `head`, `body` | Non-2xx, body always buffered |
| `body-error` | `head`, `error` | Head received, body read failed |

`OperationError`:

| `kind` | Fields | Meaning |
|---|---|---|
| `protocol` | `head`, `error` | Upstream error body matches protocol |
| `raw` | `head`, `body` | Other error body retained unchanged |
| `transport` | `head?`, `error` | Dial failure, read failure or protocol violation. Failures after head receipt include `head` |
| `aborted` | `reason?` | Caller abort |

| Function | Behavior |
|---|---|
| `operationOk(head, body)` | `ok({head, body})`. Declare carry for Resource bodies |
| `isUnauthorizedOperationResponse(res)` | Failure, `kind` is `protocol` or `raw`, and `head.status === 401` |
| `operationErrorFromTransportFailure(failure, head?)` | `aborted` retains only `reason` (omit undefined, keep null), discarding head. `transport` includes supplied head |
| `protocolError(status, error, headers = [])` | `err({kind: "protocol", head: {status, headers}, error})` |
| `rawError(head, body)` | `err({kind: "raw", head, body})` |
| `transportError(error, head?)` | Omit key if head absent |
| `abortedError(signal?, fallbackReason?)` | `err(abortedHttpTransportFailure(signal, fallbackReason))` |

## 3. ops.ts: PROTOCOL_OPS

| op | slug | 2xx SSE | Other 2xx | Error body decoder |
|---|---|---|---|---|
| `openaiChatCompletions` | `openai-chat-completions` | `decodeOpenAIChatCompletionsStream` | None | `decodeOpenAIError` |
| `openaiResponses` | `openai-responses` | `decodeOpenAIResponsesStream` | None (compact handled separately) | `decodeOpenAIResponsesError` |
| `openaiResponsesInputTokens` | `openai-responses-input-tokens` | None | JSON object | `decodeOpenAIResponsesError` |
| `anthropicMessages` | `anthropic-messages` | `decodeAnthropicMessagesStream` | None | `decodeAnthropicError` |
| `anthropicMessagesCountTokens` | `anthropic-messages-count-tokens` | None | JSON object | `decodeAnthropicError` |
| `geminiGenerateContent` | `gemini-generate-content` | `decodeGeminiGenerateContentStream` | None | `decodeGeminiGenerateContentError` |
| `geminiGenerateContentCountTokens` | `gemini-generate-content-count-tokens` | None | JSON object | `decodeGeminiGenerateContentError` |
| `openaiCompletions` | `openai-completions` | `decodeOpenAICompletionsStream` | JSON object | `decodeOpenAIError` |
| `openaiEmbeddings` | `openai-embeddings` | None | JSON object | `decodeOpenAIError` |
| `openaiImagesGenerations` | `openai-images-generations` | `decodeOpenAIImagesStream` | JSON object | `decodeOpenAIError` |
| `openaiImagesEdits` | `openai-images-edits` | Same | JSON object | `decodeOpenAIError` |
| `openaiAudioSpeech` | `openai-audio-speech` | `decodeSpeechStream` | Binary audio stream | `decodeOpenAIError` |
| `openaiAudioTranscriptions` | `openai-audio-transcriptions` | `decodeOpenAIAudioTranscriptionsStream` | Original body | `decodeOpenAIError` |
| `rerank` | `rerank` | None | `decodeRerankScalar` | None |
| `decision` | `decision` | None | `decodeDecisionScalar` | None |
| `alphaSearch` | `alpha-search` | None | Original body | `decodeOpenAIError` |

The table is frozen. Invoke stream decoders in two steps. Pass `{req, head}` with the complete request record, including `model` and `payload`, to obtain a function, then pass `(frames, signal)`. Perform step one before Stream creation. Subsequent closures must release payload. Chat completions reads `readSafeJsonInteger(payload.n) ?? 1` as `expectedChoices` in step one. Other decoders use only `signal`.

| Internal function | Behavior |
|---|---|
| `decodeJsonObject` | `decodeJsonObjectFromBufferedBody`. Convert failure to `transport` with head |
| `passthroughBufferedBody` | `ok(body)`, preserving identity |
| `contractTransportError(head, body, message, cause?)` | `transport` with head, error `UpstreamContractError(message)`, `contentType` from header and `bodySnippet` from `formatBufferedBodySnippet(body)`. Omit undefined cause |
| `decodeDecisionScalar` | First `requireDecisionTarget(model)`, throwing on missing target instead of returning an error. Non-json body: `Decision response body must be valid JSON`. Non-object: `Decision response body must be an object`. Then call `parseDecisionResponse(target.protocol, value)`. If `usage.inputTokens` exists use `splitInclusiveInputTokens` to validate `inputTokens`, `cachedTokens`, `cacheWriteTokens`. Wrap errors from both using their messages and original error as cause |
| `decodeRerankScalar` | First `requireRerankTarget(model)`, also throwing. Non-json body: `Rerank response body must be valid JSON`. Then call `parseRerankResponse` and wrap errors as above |

`decodeProtocolErrorBody(op, head, body)`: Invoke the op's error body decoder. Missing decoder or null result yields `rawError(head, body)`, otherwise `protocolError(head.status, decoded.error, head.headers)`. Ignore inferred status. `head` always retains original HTTP response values.

## 4. createFilterInboundHeadersStage(options)

| Item | Contents |
|---|---|
| name | `options.name`, default `upstream:filter-inbound-headers` |
| request needs / consumes | `inbound.http.headers` / same key |
| request provides | `outbound.http.headers` |

Elements of `options.allow` are strings or RegExp. Match strings by exact lowercase equality and run RegExp against lowercase names. Retain matching entries in order with duplicates, original casing and Secrets unchanged. Overwrite existing request `outbound.http.headers`.

## 5. attachAnthropicBetaHeaderStage

Name `upstream:attach-anthropic-beta-header`. Needs `anthropicBeta` and `outbound.http.headers`, provides `outbound.http.headers`, consumes nothing.

- `anthropicBeta` length above zero (including `[""]`): `setHeader(headers, "anthropic-beta", anthropicBeta.join(","))`. Preserve duplicates and whitespace.
- Empty: Delete all `anthropic-beta` entries including client-supplied ones.

## 6. createBuildHttpRequestStage(op, options)

| Item | Contents |
|---|---|
| name | `options.name`, default `upstream:{slug}:build-http-request` |
| request needs | Required `upstream`, `model`, `payload`, optional `outbound.http.headers`. `openaiResponses` additionally requires `action`. Then merge `options.needs` |
| request consumes | `options.consumes`, defaults to empty |
| request provides | `outbound.http.url`, `outbound.http.method`, `outbound.http.headers`, `outbound.http.body` |

Execution: Construct `{upstream, model, payload, headers, action?}` and if `headers` is absent use `[]`. Copy each key from `options.needs` only if owned by the request. Invoke `options.build(input)` synchronously. Write returned `url`, `method`, `headers`, `body` into a new record then delete keys in `consumes`. Propagate errors from `build` directly.

Returned `headers` replaces the previous value entirely. The stage adds no headers.

## 7. sendHttpStage

Terminal with name `upstream:send-http`.

| Item | Contents |
|---|---|
| request | `outbound.http.url`, `.method`, `.headers`, `.body`, `upstream`, all required |
| response | Required `outbound.http.raw`, optional `outbound.dialStartedAt` |
| services | `http.fetcher(upstream)`, `http.capture`, `fileStore` |

If the signal has already aborted, return an aborted transport failure before selecting a fetcher. Arm optional attempt retention immediately before calling `sendHttp`. Disarm before returning a failure result. For a non-2xx head, disarm after finishing the recorder for a missing body, or when the body stream ends or is disposed unopened. This lets the decoder read the error body after a disconnect. Statuses 200 through 299 stay armed for outer cleanup.

Use `scope.signal` to invoke `sendHttp` (see `upstreams-core-http.md` section 4):

| `sendHttp` result | Response |
|---|---|
| Throws | Propagate, indicating configuration error, local body source failure or bug |
| `ok: false` | `raw = err(failure)`, including `dialStartedAt` if present |
| `body === null` | Immediately `recorder.finish()`, `raw = ok({head, body: null})` |
| Body present | `raw = ok({head, body: Stream})`, declare carry |

All statuses yield `ok`. `head.headers` comes from `headersFromWebHeaders` with lowercase sorted names and separate `set-cookie` entries.

### Body stream

Yield `ok(chunk)` per nonempty chunk, performing `recorder.recordChunk(chunk)` before yielding. Invoke exactly one of the recorder's `finish`, `cancel`, `fail` exactly once.

| Event | Yield | Recorder | Upstream body |
|---|---|---|---|
| Signal aborted on open | `err(aborted, reason)` | `cancel(reason)` | cancel(reason) without waiting |
| Normal EOF | End | `finish()` | None |
| Abort while reading | `err(aborted, reason)` | `cancel(reason)` | cancel(reason) on abort, awaiting completion before end |
| Read failure | `err({kind: "transport", error})` | `fail(original error)` | cancel, ignoring failure |
| drain | End | `cancel(reason)` | cancel |
| Released unopened | None | `cancel(reason)` | cancel(reason) |

- On read failure check signal first. Classify as `aborted` if aborted. Wrap non-Error read failures in `HttpTransportError(value)`.
- Abort ends pending reads as EOF. Check signal to distinguish this from normal EOF.
- For unopened streams use `scope.signal.reason` as reason, undefined if scope has not aborted.

## 8. readHttpResponseStage

Step with name `upstream:read-http-response`. Response only: needs and consumes `outbound.http.raw`, provides `outbound.http.framed`, preserving other keys unchanged.

Check in order, with `is2xx` equal to `200 <= status < 300` and content type from first `content-type`:

| Condition | `framed` |
|---|---|
| `raw` is err | `err(same failure)` |
| Null body | `ok` or `error-body` with body `{kind: "none"}` |
| 2xx and `isEventStreamMediaType(contentType)` | `ok({kind: "ok", head, body: {kind: "sse", stream}})` |
| Other 2xx with a raw decoder | Transfer the byte stream to the decoder unopened |
| Other 2xx for an SSE-only operation | Read a bounded diagnostic prefix |
| Otherwise | Read the entire body and use `parseBufferedHttpBody(bytes, contentType)`. For 2xx return `ok`, otherwise `error-body` |

- Always buffer non-2xx SSE, yielding `text`.
- On an err item stop reading immediately and return `ok({kind: "body-error", head, error})` regardless of status.
- Read up to 3,076 bytes for a streaming operation’s unexpected media type. Buffer scalar, compact and HTTP error responses in full. Ignore empty chunks.
- The SSE stream takes custody of the body via `moveResources` and produces frames through `decodeSSEFrames`. Forward any upstream body err item as the final item. Return from the stage immediately upon receipt of headers, before waiting for frames.

## 9. createDecodeProtocolResponseStage(op, options?)

For ops other than `openaiResponses`. Name `options.name`, default `upstream:{slug}:decode-protocol-response`. Request needs `model`, `payload`. Response needs and consumes `outbound.http.framed`, provides `response`. `options.stream` may replace the op's stream decoder with the same signature.

`decodeFramedResponseOutcome(op, framed)` handles failures first:

| `framed` | `response` |
|---|---|
| err | `operationErrorFromTransportFailure(error)` without head |
| `body-error` | Same, `transport` with head and `aborted` without |
| `error-body` | `decodeProtocolErrorBody` |
| `ok` | Continue |

Then check body in priority order:

| Body | Condition | `response` |
|---|---|---|
| sse | Stream decoder present | `operationOk(head, Stream)` |
| sse or null with SSE content type | No stream decoder | Discard the stream if present and return contract error A |
| none | SSE content type with stream decoder | Contract error B |
| Non-sse | Raw decoder present | Await `rawStream({scope, req, head, body})` and use its result |
| Non-sse | No scalar decoder | Contract error C |
| Non-sse | Scalar decoder present | Decoder result, `operationOk(head, value)` on success |

Select the decoder by response media type regardless of payload `stream`. A `rawStream` override receives the complete request and either an unopened byte stream or null. It owns the stream and must consume, discard or transfer it. Its successful result supplies the operation body under the original head. HTTP errors bypass both callbacks.

Speech has independent defaults for `stream` and `rawStream`. The raw decoder emits one audio item per nonempty chunk. A null body produces an empty stream. An upstream failure becomes a transport stream error carrying the original HTTP failure, unless the producer signal is already aborted.

All contract errors are `transport` with head and error `UpstreamContractError`. Take `status`, `contentType` (null if absent) and `headers` from head:

| | message | `bodySnippet` |
|---|---|---|
| A | `Upstream returned {status} text/event-stream for non-SSE operation "{op}"` | `<event-stream>` |
| B (`emptyEventStreamContractError`) | `Upstream returned {status} text/event-stream with empty body` | `<empty>` |
| C (`unexpectedNonSseStreamContractError`) | `Upstream returned {status} with content-type "{contentType or unknown}" instead of text/event-stream for streaming operation "{op}". Body: {snippet}` | snippet |

`{op}` is the op name, distinct from the slug.

`decodeFramedSseStream`: Complete decoder step one before creating Stream. Stream takes custody of the SSE stream. The producer opens it, forwards decoder output item by item and finally discards the reader. The decoder receives the producer signal. Protocol error events remain `ok` items. Transport errors, parse errors and premature termination yield `err` items. See individual protocol specs.

`decodeStreamOnlyResponse` combines cases B, C and SSE for the next section.

## 10. createDecodeOpenAIResponsesStage(options?)

In addition to the preceding ports, request requires `action` and the stage uses services. Failure handling is identical.

When `action` is `generate`, execute `decodeStreamOnlyResponse` with op name `openaiResponses`.

When `action` is `compact`:

1. For SSE content type, discard any stream and return the contract error with message `Upstream returned {status} text/event-stream for OpenAI Responses compaction` and `bodySnippet` set to `<event-stream>`.
2. With `options.compact`, invoke with `(body, {req: {model, payload}, head})` after expanding payload via `unspillAllLazyText(payload, fileStore)`.
3. Otherwise `decodeDefaultCompactionResult`: `decodeJsonObjectFromBufferedBody`, with failures yielding `transport` with head. This path never reads LazyText.
4. On success expand compaction result via `openaiResponsesCompactionToEvents` and yield `ok(event)` individually as a Stream. If already aborted, end directly without yielding err.

Thus both actions share the same `response` type. Compact's `previous_response_id` and similar events bypass session processing.
