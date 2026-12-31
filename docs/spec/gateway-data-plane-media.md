# gateway/data-plane audio and image routes

Covers `gateway/data-plane/src/pipelines/audio` and `pipelines/image`. The scenario format and shared behavior in sections 2 and 3 also apply to completions, decision, embeddings, rerank and alpha-search in [gateway-data-plane-misc.md](gateway-data-plane-misc.md).

Contents — [1. Packages and dependencies](#1-packages-and-dependencies), [2. Vector format](#2-vector-format), [3. Shared behavior of non-chat routes](#3-shared-behavior-of-non-chat-routes), [4. Audio Transcriptions](#4-audio-transcriptions), [5. image/common](#5-imagecommon), [6. OpenAI Images pipeline](#6-openai-images-pipeline), [7. OpenAI Images request parsing](#7-openai-images-request-parsing), [8. OpenAI Images stages](#8-openai-images-stages), [9. OpenAI Images lib](#9-openai-images-lib), [10. Platform behavior](#10-platform-behavior), [11. Audio Speech](#11-audio-speech)

## 1. Packages and dependencies

| Go package | Contents |
|---|---|
| `internal/gateway/dataplane/audio` | `pipelines/audio` |
| `internal/gateway/dataplane/imagecommon` | `image/common/{target.ts,lib/translation.ts}`, `image/openai-images/{target.ts,lib/edit-images.ts,lib/usage.ts}` |
| `internal/gateway/dataplane/image` | `edits`, `generations` and `stages` in `image/openai-images` |

`imagecommon` depends only on `common`. In the baseline, the Images routes import `geminiGenerateContentTarget` and the Gemini routes import `openaiImages*Target`, `executeImageResponseTranslation`, `imageTargetPicker` and `prepareOpenAIImagesEditsUploadFromInline`, creating a circular dependency between the directories. With `imagecommon`, the Gemini package can avoid importing `image`. The top-level `dataplane` passes `geminiGenerateContentTarget` to the Images route constructor, following the wiring in section 1 of [gateway-data-plane-chat-scenarios.md](gateway-data-plane-chat-scenarios.md).

Required symbols

- [gateway-data-plane-common.md](gateway-data-plane-common.md) — `createDispatchUpstreamStage`, `createEarlyStreamStage`, `createRecordMeteringStage`, `createResolveCandidatesStage`, `createEncodeProtocolResponseStage`, `applyTranslationDumpStage`, `runFailoverStage`, `encodeHttpStage`, `collectOperationStreamResponse`, `translatedResponseEdge`, `bridgeTranslatedStream`, `translateUpstreamError`, `createExternalImageFetcher`, `unspillLazyImageBytes`, `sniffImageMimeFromPrefix`, `editSupportedMime`, `editFileExt`, `toOwnedBytes`, `defineHttpRoute`, `jsonErrorHttpResponse`, `localApiError`, `openai-errors.ts` (remaining exports), `tokenUsage`, `usageEntryFromTokenUsage`, `requestOnlyUsageEntry`, `requestOnlyUsageMeasurement`.
- Sections 4 and 5 of [libs-protocols-misc.md](libs-protocols-misc.md) supply the Images and Audio wire types, `isOpenAIImages*Event`, `createOpenAIImagesEventAccumulator`, `openaiImagesProtocolFrameToSSEFrame` and `isOpenAIAudioTranscriptionDoneEvent`.
- [libs-protocols-common.md](libs-protocols-common.md) — `openaiErrorBody`, `openaiErrorPayloadMessage`, `isJsonMediaType`, `isMultipartFormDataMediaType`, `isImageMediaType`, `mediaTypeEssence`, `isBase64ImageDataUrl`, `parseBase64ImageDataUrl`, `isLazyUploadedFile`, `eventFrame`, `sseFrame`.
- [libs-translate-images.md](libs-translate-images.md) supplies `parseOpenAIImagesEditsForGeminiGenerateContent`, both `routeOpenAIImages*ViaGeminiGenerateContent` functions and `CanonicalInlineImage`.
- [libs-json.md](libs-json.md) supplies `isJsonObject`, `readFiniteJsonNumber`, `readSafeJsonInteger`, `isRawNumber` and the base64 and `LazyText` functions.
- [libs-pricing.md](libs-pricing.md) supplies `parseDecimalString`. `upstreams/core` supplies `operationOk`, `abortedError`, `protocolError`, `PROTOCOL_OPS` and `protocolOpSpaces`. `upstreams/core/shared` supplies `IMAGE_ENDPOINT_KEYS` and `modelSupportsImageOutput`.

## 2. Vector format

Files live in `internal/gateway/dataplane/{audio,completions,decision,embeddings,image,rerank,search}/testdata/vectors/`. Tests for `imagecommon` read files from the `image` directory.

`scenario-*.json` files contain route scenarios. Other files contain function vectors in the [README](README.md) format. Marker objects follow the README and section 1 of [upstreams-core-scenarios.md](upstreams-core-scenarios.md).

### 2.1 Route scenarios

Scenarios compile the actual route pipeline and run it from `inbound.http.*` through outbound HTTP with the real metering, dump and failover implementations.

| Field | Default | Meaning |
|---|---|---|
| `name` | required | Unique within the file |
| `route` | required | Key in `httpRoutes`. `sub:<key>` selects a pipeline in `subRequests` |
| `upstreams` | `[]` | `[{id, kind?, models}]`, stored in the repo in order. `kind` defaults to `custom`, which supports every op. Here `ollama` is a kind with no pipelines |
| `upstreamIds` | null | Upstreams allowed by the API key |
| `settings` | All defaults | The value of `earlyStreamResponse` applies to all protocols |
| `files`, `resources`, `compressError`, `webSearch` | None | See 2.3 |
| `dump` | true | Provide a real `DumpAccumulator` |
| `request` | required | `{headers?, body}` with `body` of type `InboundHttpRequestBody`. Headers default to `[["content-type", "application/json"]]`. For `sub:` scenarios use `{headers?, modelId?, payload}` with headers defaulting to `[]` |
| `exchanges` | `[]` | Outbound HTTP replies consumed in order, with exactly as many replies as requests |
| `abort` | None | `"start"` means the external signal has already aborted before execution |
| `abortAfterItem` | None | Abort after reading item N |
| `consume` | Read to completion | Stop after N items. `0` leaves the stream unopened |
| `trace` | false | Record `expect.trace` |

`models[]` contains partial `UpstreamModel` records. The remaining fields default to `wire-<id>` for `upstreamModelId`, `{}` for `limits`, `{bindToUpstream: true}` for `opaqueBlobCompatibilityScope` and the defaults in section 7 of [gateway-data-plane-chat-scenarios.md](gateway-data-plane-chat-scenarios.md) for `options`.

All external aborts use `Error("client gone")` as the reason. The virtual clock starts at `1800000000000` and advances only on `{"sleep": ms}`. Due timers fire in order. `performance.now()` stays synchronized with this clock. Go can use `testing/synctest`.

Each test upstream op has four stages. The first records the incoming request, followed by `createDecodeProtocolResponseStage(op)`, `readHttpResponseStage` and `sendHttpStage`. It sends `POST https://<id>.example/<op>` with fixed request content excluded from comparison.

`exchanges[]`

| Field | Meaning |
|---|---|
| `sleep` | Wait before replying |
| `abort: true` | The external signal aborts during dialing |
| `error` | Dial failure, `{type?, message}`. `type` can be `transport` or `bodySource`. Omitting it produces a plain `Error` |
| `status`, `headers`, `body` | Reply. `body` is null or a list of reads containing strings, byte markers, `{error}`, `{abort: true}` or `{sleep}` |

Execution order is `host.run` → wait for the response → open the stream and read one item at a time → `cancel(call)` → `close()` → wait for background tasks → `dump.writeCaptured`.

`expect`

| Field | Meaning |
|---|---|
| `status`, `headers` | Response head |
| `body` | Serialized buffered response. Valid UTF-8 becomes a string, other bytes become `{"$bytes"}` and null indicates an absent body |
| `frames` | SSE stream items. Successful items contain text from `serializeSseFrame` and stream errors use `{"$err": …}` |
| `thrown` | Error thrown by the pipeline. Unless the signal has aborted, `status`, `headers` and `body` come from the route's `renderHostError({kind: "panic", error})`. This excludes headers added by the host. See section 4 of [gateway-data-plane-hosts.md](gateway-data-plane-hosts.md) |
| `keys`, `dialStartedAt` | For `sub:` scenarios, the response record keys and a flag. `dialStartedAt` is true when `outbound.dialStartedAt` exists |
| `head`, `value`, `items` | Successful `sub:` results use `value` for scalar responses and `items` for streams |
| `error` | Failure result for `sub:` scenarios (`OperationError`) |
| `dispatches` | Requests received by the test upstream in order, each shaped as `{upstreamId, op, model, headers, payload}` |
| `usage` | Arguments to `repo.usage.record` |
| `performance` | `[methodName, arguments]` for `recordNeutral`, `recordZeroOutputError` or `recordSample` |
| `webSearch` | See 2.3 |
| `resources` | URLs received by `externalResourceFetcher` |
| `trace` | See 2.2 |
| `logs` | `{level, stage, message, error?}` from the stage logger |
| `console` | `[level, arguments…]` written directly to stderr |
| `dump` | Record written to the store. If the signal aborts before header commitment, the host skips archival and omits this field. It contains `model`, `upstreamId`, `inputTokens`, `outputTokens`, `ttftMs`, `error` and `targetApi`. `frames` holds downstream protocol frame events with `"done"` for a done frame. `upstream` shows the upstream view before translation |

Normalize the 32 hex digits after `cmpl-` to `<hex32>`. The value is identical throughout a scenario. Represent `stack` as `<stack>` and `stackEntries` as `["<stack>"]`.

Comparison rules

- Compare `body` and `frames` byte for byte. Also compare key order in `dispatches[].payload` because it determines the outbound request text.
- Compare other objects by value, treating keys with value `$undefined` as absent.
- Background tasks write `usage` and `performance`. Each sequence preserves its own order with no ordering constraint between them.

### 2.2 trace

Events include `["request", i]`, `["eof", i]` (end of body), `["cancelBody", i]`, `["item", n]`, `["abort"]` and `["compressToWebp", byteCount, targetSizeOrNull]`.

The relative order of `request`, `item` and `abort` is contractual. Body reads look ahead by one, so ignore the position of `eof` relative to `item`. After a terminal event the remaining body may reach EOF or be canceled. If a scenario records `cancelBody` after `abort`, the upstream body must be canceled.

### 2.3 Shared environment

The API key ID is `key_pipeline_test`, the runtime location is `LOCAL` and the user is an admin.

- `files` maps file store keys to bytes.
- `resources` maps URLs to `{status?, headers?, body?}`, `{throw}` or `{abort: true}`. Other URLs return 404.
- `imageProcessor.compressToWebp(bytes, target)` returns the UTF-8 bytes of `webp<byteCount>`. Setting `compressError` makes it fail with that message.
- `webSearch` stores `config` in the repo, leaving the record absent if omitted. `configError` makes the read fail. `backend` provides an available backend named `tavily`. `search` selects results by query and `fetchPage` supplies page results. `{throw}` throws and `{abort: true}` aborts during execution. Without `backend`, resolve the real backend from the config. In `expect.webSearch`, `sessions` contains the arguments to `createSession` (with `signal` represented by a presence flag), `calls` contains `[method, request]` entries omitting `signal`, and `usage` contains the arguments to `webSearchUsage.record`.

### 2.4 Function vectors with an environment

For `prepareOpenAIImagesEditsUploadFromInline` and `resolveOpenAIImagesEditsSourcesToInline`, `args` omits services and signal. Sibling fields `files`, `resources`, `compressError` and `abort` supply the environment. `requests` lists requested URLs and `trace` follows 2.2.

For `openaiImagesUsageOptions` and each `*.createStreamAccumulator`, arguments include an event list and the status for `finish`. The test calls `observe` on each event and then calls `finish`.

`imageTargetPicker` takes `(nativeTarget, targets, model)` and returns `{canServe, pick}`. If `pick` throws, its result is `{"$error"}`. Entries named after constants record their values.

The arguments to `executeImageResponseTranslation` describe a synthetic trip and target response.

| Field | Meaning |
|---|---|
| `scalar.frames` | Return value of `scalarToFrames` |
| `items` | Target stream. `{err}` represents a stream error and `"abort"` aborts the external signal at this point |
| `error` | The target's `OperationError` |
| `mode: "throw"` | `events` throws `Error("translator bug")` after receiving the first frame |
| `consume`, `abortAfter` | Stop or abort after reading N items |

The synthetic `events` converts event `x` to `tx`. Upon receiving done it yields event `eof`, done and event `late` in order. The synthetic `error` increments the status by one and wraps bodies containing `known`, returning `undefined` for other bodies. The target head is `{status: 201, headers: [["x-up", "1"]]}`. In the result, `error` holds the failure response, `items` the items read and `thrown` any error thrown while reading. `trace` contains `["frame", receivedFrame]` and `["closed"]` (target stream released).

## 3. Shared behavior of non-chat routes

`scenario-shared*.json` records the behavior in this section under the same conditions for each route. The corresponding alpha-search scenarios live in its own file.

### 3.1 Request parsing

All parse stages consume `inbound.http.url`, `inbound.http.method` and `inbound.http.body` and preserve the remaining keys. `inbound.http.headers` reaches the upstream pipeline unchanged. The upstream header filter stage decides what to forward (for the alpha-search exception see section 6 of misc).

On parse failure, call `dump?.error("gateway")` and return `inbound.http.response` with status 400 without calling `next`. `requestedModel` has yet to run, so `model` in the dump is null.

With destructuring like `const {model, ...rest} = body`, `rest` is a new object that preserves key order, value references, raw numbers and own `__proto__` keys. The original body stays unchanged.

### 3.2 Candidate selection

When no candidate is available, `createResolveCandidatesStage` returns 404 or 400 according to `sawModel`. A `kind` mismatch or rejection of all matches by `supports` yields 400. Both lack of permission and absence yield 404.

### 3.3 Response head

| body | header |
|---|---|
| `json` (success or error) | After filtering, keep `content-type` if it is a JSON type. Otherwise replace the **first** `content-type` in place with `application/json` and remove duplicates. Append it if absent |
| `text`, `bytes`, `none` | Filter only |
| `sse` | `sseResponseHeaders` |

Always use the upstream status, including 2xx codes such as 201 and 206. When collecting upstream `text/event-stream` into JSON, change `content-type` to `application/json` in place.

Errors from `protocolError` and `wrapNonJson` first remove all `content-type` headers, so `application/json` appears last. Return JSON error bodies that violate the protocol unchanged, preserving the position of `content-type`.

### 3.4 Failures and failover

| Upstream result | Try next candidate? | Response if all fail |
|---|---|---|
| Non-2xx | Yes | Selected error's status, filtered headers and body |
| Kind does not support the op | Yes | 400, gateway error |
| Dial failure (e.g. `HttpTransportError`) | Yes | Throw the original error, 502 |
| Body read failure on non-2xx | Yes | Throw the original error |
| Read failure, decode failure or content type mismatch after 2xx | No | Throw immediately. `UpstreamContractError` and transport errors yield 502, others 500 |
| Fetcher throws a non-transport error | No | 500 |
| Stage throws (usage validation, translation, rendering) | No | 500, or 502 for `UpstreamContractError` |
| External abort | No | 499 without headers or body |
| In-band error event | No | HTTP head already fixed. See individual routes |

`runFailoverStage` uses `Retry-After` to choose among multiple errors.

### 3.5 Metering

Every `operation` here and in misc falls outside `chat`. Performance recording therefore uses `recordNeutral` for success and `recordZeroOutputError` for failure regardless of output tokens. `ttftMs` is always null.

| Case | `usage` | `performance` |
|---|---|---|
| Non-streaming 2xx | `extractFromResult` | neutral |
| Non-streaming 2xx, `extractFromResult` throws | None | None |
| Failure response | None except audio 2xx read failures | zeroOutputError |
| Fetcher throws while dialing | None | None |
| Call aborted | None | None |
| Stream ends normally | accumulator, `completedNormally` | neutral, or zeroOutputError after any in-band error event |
| Stream ends with an error item | accumulator | zeroOutputError |
| Stream aborted or consumer stops early | accumulator, `aborted` | None |
| Stream never opened | None | None |
| Accumulator `finish` throws on normal completion | None | neutral, then the error enters the stream |

If usage is unavailable, still write a request-only record with `requests: 1` and `metrics: []`. An abort after the consumer receives the terminal event counts as normal completion. Record each attempt independently and sum tokens across all attempts in the dump.

### 3.6 Dump

Sources of `error`

| Case | Value |
|---|---|
| Gateway-generated 400 or 404 | `{kind: "gateway"}` |
| Upstream non-2xx | `{kind: "upstream"}` |
| Exception | `{kind: "failed", reason: message}` |
| In-band error event | `{kind: "failed", reason: "Upstream SSE reported an error"}` |
| Stream error item | `{kind: "failed", reason: error.message}` |
| Client disconnects before header commitment | Host returns 499 and skips archival |
| Client disconnects during streaming | null |

### 3.7 SSE output

All three SSE routes share the same handler structure. `onEvent` calls `dump?.frame(eventFrame(event))` first, then `dump?.failed("Upstream SSE reported an error")` for error events, then emits the frame. `onError` emits `encodeOpenAISseFailure(error, dump)`.

When a stream ends with an error item, the client receives one `data: {"error": {"type": "internal_error", "message", "provider_specific_fields": {name, stack, cause?}}}` before the connection closes. A producer exception (panic) emits the same output and also logs an error with the route's `panicLogMessage` as its message. An abort emits no frame and ends the stream with an `aborted` error item.

Send `: keepalive` after 15 seconds of inactivity. Status stays fixed once headers are committed.

## 4. Audio Transcriptions

`POST /v1/audio/transcriptions` uses op `openaiAudioTranscriptions`.

### 4.1 index.ts

`openaiAudioTranscriptionsRoute` uses `renderOpenAIHostError` for `renderHostError`, pipeline name `gateway:openai-audio-transcriptions` and both `gatewaySpace` and the op's own space. Stages run from outermost to innermost.

| stage | Configuration |
|---|---|
| `parseOpenAIAudioTranscriptionsHttpStage` | |
| `encodeHttpStage` | |
| `encodeOpenAIAudioTranscriptionsResponseStage` | |
| `createEarlyStreamStage` | `toErrorEvent` uses `operationErrorToOpenAIErrorEvent(error)` as the payload and returns `{frame: sseFrame(JSON.stringify(payload)), event: payload}` |
| `createResolveCandidatesStage` | `kind: "transcription"`. `supports` checks for the presence of `endpoints.openaiAudioTranscriptions` |
| `runFailoverStage` | |
| `createRecordMeteringStage` | `operation: "audio_transcription"`. `isInBandError` evaluates `openaiErrorPayloadMessage(item.event) !== null`. `usage: openaiAudioTranscriptionsUsageOptions` |
| `createDispatchUpstreamStage` | `openaiUnsupportedUpstreamError("openaiAudioTranscriptions")` |

`SOURCE_API` is `/audio/transcriptions`. Error messages follow.

| Case | Status | message |
|---|---|---|
| Missing model | 404 | `Model <id> is not available on any configured upstream.` |
| Unsupported | 400 | `Model <id> does not support the /audio/transcriptions endpoint.` |

`localApiError` produces both errors without a `code`.

### 4.2 stages/parse-http.ts

`parseOpenAIAudioTranscriptionsHttpStage` has name `gateway:openai-audio-transcriptions:parse-http`. It needs the four `inbound.http.*` keys and provides `modelId`, `payload` and `stream`. Checks run in order and use `openaiErrorBody(message)` as the error body.

| Condition | message |
|---|---|
| First `content-type` absent or differs from `multipart/form-data` (case-insensitive) | `OpenAI Audio Transcriptions request body must use multipart/form-data.` |
| `body.kind` differs from `multipart` | `OpenAI Audio Transcriptions request body must be valid multipart/form-data.` |
| The **first** part named `model` is absent, a file or an empty string | `OpenAI Audio Transcriptions request body must include a model field.` |
| No part named `file` exists or any such part is text | `OpenAI Audio Transcriptions request body must include a file upload.` |

Part names are case-sensitive. The result has these fields.

- `modelId` takes the first `model` value.
- `payload` is `{entries: body.parts}` with the same array. Keep eager and lazy uploads in place, including duplicate entries. The upstream serializer handles `model` and forwards the original lazy file references.
- `stream` is true if a text part named `stream` has exactly the value `true`. `True`, `1` and ` true` do not qualify. This flag controls only early streaming.

### 4.3 stages/encode-protocol-response.ts

`encodeOpenAIAudioTranscriptionsResponseStage` has name `gateway:openai-audio-transcriptions:encode-protocol-response`.

- `wrapNonJson` is `wrapNonJsonApiError`.
- `encodeScalar` returns `BufferedHttpBody` unchanged, preserving text, srt, bytes and empty bodies. Invalid JSON returns as text with its JSON content type.
- `sseStatus` is 200 even for upstream SSE statuses such as 206.
- `panicLogMessage` is `Mid-stream panic while encoding OpenAI Audio Transcriptions SSE`.
- `onEvent` emits the item's original `frame` with the event name and multiline data intact, excluding comments, `id` and `retry`. Normal completion adds no frame.

The stream ends after a done event or an error payload. See `decodeOpenAIAudioTranscriptionsStream`. An event with only `{"type":"error","message"}` and no `error` field is an ordinary event.

### 4.4 lib/usage.ts

`openaiAudioTranscriptionUsageMeasurement(body)` returns `UsageMeasurement` or throws a plain `Error`. Apply these rules in order.

1. If the body is not a JSON object, use request-only.
2. If the own key `usage` is absent, use request-only when the own key `duration` is also absent. Otherwise use `audioDurationMeasurement(body.duration, "duration")`.
3. If `usage` is not a JSON object (including null), throw `Audio transcription usage must be an object`.
4. If `usage.type` is `duration`, use `audioDurationMeasurement(usage.seconds, "duration usage.seconds")`.
5. If `usage.type` differs from `tokens`, use request-only.
6. Read `input_tokens`, `output_tokens` and `total_tokens` in order.
7. If total differs from input plus output, throw `Audio transcription token usage.total_tokens must equal input_tokens plus output_tokens`.
8. If `input_token_details` is absent, set `input_tokens` to input. If present but not an object, throw `Audio transcription token usage.input_token_details must be an object`. Otherwise read `text_tokens` and `audio_tokens` in order when present (field name `input_token_details.<name>`). If their sum exceeds input, throw `Audio transcription token usage.input_token_details must not exceed input_tokens`. Set `input_tokens` to input minus audio and include `input_audio_tokens` when `audio_tokens` exists.
9. Return quantities with keys in order `input_tokens`, `input_audio_tokens`?, `output_tokens`. Preserve zeros.

| Function | Behavior |
|---|---|
| `audioDurationMeasurement(seconds, label)` | Throw `Audio transcription <label> must be a finite non-negative number` for a non-finite, nonnumeric or negative value. Return `{quantities: {input_audio_seconds}}`. Use the original text for raw numbers and `String(number)` otherwise, then apply `parseDecimalString`. `-0` yields `0` |
| `requireNonNegativeAudioTokenCount(value, field)` | Use `readSafeJsonInteger`. Throw `Audio transcription token usage.<field> must be a non-negative safe integer` on failure or a negative value |
| `measureOpenAIAudioTranscriptionUsage(value, sourceApi)` | Call the functions above. On exception, log via `console.warn` and return request-only |

The two warn arguments are `audio-transcription: invalid usage in 2xx upstream response for /audio/transcriptions; usage row will be request-only` and the error message.

`openaiAudioTranscriptionsUsageOptions` uses the following rules. This file also sets `SOURCE_API` to `/audio/transcriptions`.

- `extractFromError(error, ctx)` returns one request-only entry when `error.kind` is `transport`, `ctx.head` is non-null and status is 200 through 299. Otherwise it returns an empty list. Thus a read failure after 2xx or an empty SSE body counts as one request.
- `extractFromResult(body, ctx)` returns request-only without reading the body if the response `content-type` is absent or non-JSON, even if the content is JSON. For a JSON type with `body.kind` other than `json`, warn with `audio-transcription: failed to parse 2xx upstream body for /audio/transcriptions; usage row will be request-only` and `expected JSON body, received <kind>` and return request-only. Otherwise return `{identity, ...measurement}`.
- `createStreamAccumulator(ctx)` recomputes the measurement in `observe` on each done event, replacing the previous value. `finish` returns the measurement if available. Otherwise it returns request-only if `completedNormally` is true or if neither abort nor panic occurred, and an empty list in all other cases.

## 5. image/common

`common/index.ts` and `openai-images/index.ts` contain only re-exports.

### 5.1 target.ts

| Constant | Value |
|---|---|
| `IMAGE_GENERATION_TARGET_PREFERENCE` | `openaiImagesGenerations`, `geminiGenerateContent` |
| `IMAGE_EDIT_TARGET_PREFERENCE` | `openaiImagesEdits`, `geminiGenerateContent` |
| `PURE_IMAGE_ENDPOINTS` (local) | Set of `IMAGE_ENDPOINT_KEYS` |

`modelSupportsImageTarget(model, target, nativeTarget)` (local)

1. Return false if `model.endpoints[target]` is absent.
2. Return true for an image-only endpoint without checking modality.
3. Return true if target equals nativeTarget.
4. Otherwise use `modelSupportsImageOutput(model)`.

`imageTargetPicker(nativeTarget, targets)` considers nativeTarget first, then the remaining entries in `targets`. `canServe(model)` indicates whether a supported target exists. `pick(model)` returns the first one or throws `Error("imageTargetPicker.pick called on a model the picker rejects — filter via canServe first")` if none exists.

### 5.2 lib/translation.ts

Both functions run synchronously and return `{response, upstreamTranslation}`.

`executeImageStreamTranslation(scope, options)`

- On target failure use `translateUpstreamError(error, {targetApi, translateError: trip.error})` without fallback. Untranslatable error bodies therefore remain `raw`.
- On success set `response` to `operationOk(head, bridgeTranslatedStream(…))` using `trip.events`, `unwrapTargetEvent` and `wrapSourceEvent`. Keep the head unchanged and set `upstreamTranslation` to `{targetApi}`.

Use `executeImageResponseTranslation(scope, options)` when the target may return a scalar.

1. Handle target failure as above.
2. Pass a streaming body to `executeImageStreamTranslation`.
3. If `scalarToFrames(body)` is null, set `response` to `renderEmptyScalarError(head)` and `upstreamTranslation` to `{targetApi}`. This check runs before returning so failover can continue.
4. Otherwise return a lazy stream. Feed frames to `trip.events` in order and yield each output event via `wrapSourceEvent`. Stop when `events` yields done without reading later events. If the signal has aborted, end silently without an error item. Errors thrown by `events` propagate out of the stream. An unopened stream never calls `trip.events`. This path does not record `dump.upstreamFrame`.

## 6. OpenAI Images pipeline

| Route | Paths | op |
|---|---|---|
| Generations | `POST /v1/images/generations`, `/images/generations`, `/azure-api.codex/images/generations` | `openaiImagesGenerations` |
| Edits | `POST /v1/images/edits`, `/images/edits`, `/azure-api.codex/images/edits` | `openaiImagesEdits` |

### 6.1 generations/index.ts and edits/index.ts

`openaiImagesGenerationsRoute` and `openaiImagesEditsRoute` use pipeline names `gateway:openai-images-generations` and `gateway:openai-images-edits` respectively. `renderHostError` is `renderOpenAIHostError`. Stages are parse, `encodeHttpStage`, `createEncodeOpenAIImagesResponseStage(op)` and core. There is no early stream stage, so the corresponding client setting has no effect.

`openaiImagesGenerationsCore` and `openaiImagesEditsCore` append `:core` to the route name and use request `GATEWAY_CORE_REQUEST` and response `GATEWAY_CORE_RESPONSE`. `openaiImagesGenerationsSubRequestPipeline` and `openaiImagesEditsSubRequestPipeline` expose the cores themselves for direct use by the hosted image tool. Stages run from outermost to innermost.

| stage | Configuration |
|---|---|
| `createCollectOpenAIImagesStreamStage` | `payload.stream === true` for generations and `editWantsStream(payload.parameters.stream)` for edits |
| `createResolveCandidatesStage` | `kind: "generation"`. `supports` uses the corresponding picker's `canServe` |
| `applyTranslationDumpStage` | |
| `runFailoverStage` | |
| route-target | `self` uses the corresponding `openaiImages*Target`, with `geminiGenerateContentTarget` for the other route |

`editWantsStream(stream)` (local) accepts `true` or a string equal to `true` after trimming and lowercasing.

| Case | Status | message | `code` |
|---|---|---|---|
| Missing model | 404 | `Model <id> is not available on any configured upstream.` | `model_not_found` |
| Unsupported | 400 | `Model <id> does not support the /images/generations endpoint.` or `… /images/edits endpoint.` | `model_not_supported` |

Target selection depends only on the model. Native Images takes precedence when both endpoints exist. Failover can cross target types.

### 6.2 target.ts

`IMAGE_TARGET_REQUEST` (local) combines `GATEWAY_TARGET_REQUEST` with optional `candidate` so it can share a branch with a chat target requiring `candidate`.

`openaiImagesGenerationsTarget` and `openaiImagesEditsTarget` have names `gateway:openai-images-generations:target` and `gateway:openai-images-edits:target` respectively. Both consist of `createRecordMeteringStage` and `createDispatchUpstreamStage`. Their `operation` values are `image_generation` and `image_edit` respectively. `isInBandError` is `isOpenAIImagesErrorEvent(item.event)`, `usage` is `openaiImagesUsageOptions` and the unsupported error is `openaiUnsupportedUpstreamError(op)`.

For Gemini, `geminiGenerateContentTarget` records usage according to [gateway-data-plane-gemini.md](gateway-data-plane-gemini.md). `operation` is `image_edit` with an input image and `image_generation` otherwise.

## 7. OpenAI Images request parsing

### 7.1 generations/stages/parse-http.ts

`parseOpenAIImagesGenerationsHttpStage` has name `gateway:openai-images-generations:parse-http` and skips content type checks.

| Condition | message |
|---|---|
| `body.kind` differs from `json` | `OpenAI Images Generations request body must be valid JSON.` |
| Expected a JSON object | `OpenAI Images Generations request body must be an object.` |
| `model` is absent, empty or not a string | `OpenAI Images Generations request body must include a model string.` |

Provides `modelId` and `payload` with `model` removed. Other fields are unchecked.

### 7.2 edits/stages/parse-http.ts

`parseOpenAIImagesEditsHttpStage` has name `gateway:openai-images-edits:parse-http`. Use the first `content-type`. JSON types (including `+json`) use `parseJsonOpenAIImagesEdit`, `multipart/form-data` uses `parseMultipartOpenAIImagesEdit` and missing or other types yield `OpenAI Images Edits request body must use application/json or multipart/form-data.`

### 7.3 edits/lib/parse-http.ts

Return `{type: "ok", model, request}` or `{type: "invalid", message}`. The messages below omit the prefix `OpenAI Images Edits `.

`parseJsonOpenAIImagesEdit(rawBody)` checks in order.

| Condition | message |
|---|---|
| Kind differs from `json` | `request body must be valid JSON.` |
| Expected a JSON object | `request body must be an object.` |
| `model` is absent, empty or not a string | `request body must include a model string.` |
| `images` is not an array | `request body must include an images array.` |
| Invalid item | Item message with path `OpenAI Images Edits images[<i>]` |
| `mask` present (including null) and invalid | Path `OpenAI Images Edits mask` |

An empty `images` is valid. `parameters` contains the remaining fields.

`openaiImageEditSource(value, path)` (local) returns a source or error text.

| Condition | Result |
|---|---|
| Null, non-object or array | `<path> must be an object.` |
| `TextValue` `image_url` with `file_id` absent | `{type: "inline", reference}` if `isBase64ImageDataUrl` is true, otherwise `{type: "reference", reference}` |
| String `file_id` with `image_url` absent | `{type: "reference", reference}` |
| Other cases, including null in the other field | `<path> must contain exactly one string field: image_url or file_id.` |

`reference` is the input object itself, including extra fields. Empty strings are valid. For lazy URLs, classify a recognized base64 data URL with an image MIME essence from the inline header as inline. Other lazy URLs are references.

`parseMultipartOpenAIImagesEdit(rawBody)`

1. If kind differs from `multipart`, return `request body must be valid multipart/form-data.`
2. If the first part named `model` is absent, a file or an empty string, return `request body must include a model field.`
3. Process parts in order.

| Name | Handling |
|---|---|
| `model` | Skip all occurrences |
| `image`, `image[]` | Text yields `<name> fields must be files.` For files append `{type: "upload", file}` |
| `mask` | Text yields `mask field must be a file.`. The last file wins |
| Other | Files yield `<name> field must be text.` Write text to `parameters` |

Duplicate parameters retain the first key position and last value. Discard parameters named `__proto__`.

`request` is `{images, mask?, parameters}`. Omit the `mask` key when absent.

## 8. OpenAI Images stages

### 8.1 stages/encode-protocol-response.ts

`createEncodeOpenAIImagesResponseStage(op)` has name `gateway:<slug>:encode-protocol-response`, `wrapNonJson` set to `wrapNonJsonApiError` and `panicLogMessage` set to `Mid-stream panic while encoding OpenAI Images SSE`. `onEvent` emits the item's `frame`. Normal completion adds no `[DONE]`. SSE preserves the upstream status.

### 8.2 stages/collect-stream.ts

`createCollectOpenAIImagesStreamStage(op, wantsStream)` has name `gateway:<slug>:collect-stream`. It needs `payload` and `response` without consuming them and provides `response`.

Compute `wantsStream` from `payload` before calling `next`. Return the downstream record unchanged if the client requests streaming, the response fails or the body is non-streaming. Otherwise collect it with `collectOperationStreamResponse`.

The client's `stream` can therefore differ from the actual upstream format. A streaming request with an upstream JSON response yields JSON. A non-streaming request with upstream SSE collects it into JSON. The upstream always receives the original client payload value.

`createOpenAIImagesStreamCollector(head, dump)` (local)

- `push` records the first error event and ignores all subsequent events. Pass earlier non-error events to `createOpenAIImagesEventAccumulator`.
- `finish`
  - For an error event, call `dump?.failed(Error(message, {cause: event}))` with message `openaiErrorPayloadMessage(event)` or `Image upstream stream reported an error.` if null. Return `inBandErrorToProtocolError(event, head)`.
  - If there is no completed event, set the message to `Image upstream stream ended without a completed image.`, call `dump?.failed(Error(message))` and return `protocolError(502, openaiErrorBody(message, "server_error"), head.headers)`.
  - Otherwise return the result. A completed event without image data still succeeds with `{"created":0,"data":[]}`.

`inBandErrorToProtocolError(event, head)` (local) uses status `openaiErrorHttpStatus(event.error)` and body `{error: event.error}` when `event.error` is an object, otherwise 502 and `openaiErrorBody(message, "server_error", {code: "bad_gateway"})`. Both carry the upstream `head.headers`.

Stream errors (transport failure, invalid JSON or premature termination) become 502 and `openaiInternalErrorPayload(error)` via `renderStreamError`, **without** upstream headers. Collection runs outside failover, so these failures skip further candidates. Streaming rules govern usage.

| Collection result | Status | Example body |
|---|---|---|
| `{"type":"error","error":{"type":"rate_limit_error",…}}` | 429 | `{"error":{…original object}}` |
| `{"error":"plain"}` | 502 | `{"error":{"message":"plain","type":"server_error","code":"bad_gateway"}}` |
| `{"type":"error","message":"flat"}` | 502 | Fixed message text |
| End without a completed event | 502 | `internal_error`, `Image backend stream ended without a completed image.` |

### 8.3 stages/route-target.ts

`openaiImagesGenerationsTargetPicker` and `openaiImagesEditsTargetPicker` construct `imageTargetPicker` with their respective native ops and preferences.

| Function | Behavior |
|---|---|
| `renderOpenAIInputError(failure)` (local) | `localApiError(400, message, {param?, code?})`, omitting the corresponding key for each absent option |
| `wrapOpenAIImagesEvent(event)` (local) | `{event, frame: openaiImagesProtocolFrameToSSEFrame(eventFrame(event))}` |
| `dispatchImageTripViaGemini(scope, sourceApi, trip, callTarget)` (local) | Call the target and merge its result record with the result of `executeImageStreamTranslation`, setting `targetApi` to `geminiGenerateContent` |

`routeOpenAIImagesGenerationsTargetStage` has name `gateway:openai-images-generations:route-target` and needs `model` and `payload`.

1. If `pick(model)` selects the native op, call `self` with the original request.
2. If `routeOpenAIImagesGenerationsViaGeminiGenerateContent(payload)` yields an input error, return `renderOpenAIInputError` without calling the target.
3. Call the Gemini target with the translated `payload`.

`routeOpenAIImagesEditsTargetStage` has name `gateway:openai-images-edits:route-target`. For Gemini, follow these steps.

1. Run `parseOpenAIImagesEditsForGeminiGenerateContent(payload)`. Return input errors immediately without downloading images.
2. Run `resolveOpenAIImagesEditsSourcesToInline(payload.images, services, signal)`. For `aborted` return `abortedError(signal)`. Input errors yield 400.
3. Run `routeOpenAIImagesEditsViaGeminiGenerateContent(parsed.value, images)`. Input errors yield 400.
4. Call the Gemini target.

These 400 responses count as failed attempts, so failover tries the next candidate. They occur before the target and produce no usage or performance records. A Gemini candidate can reject a request with `n > 1` and a native candidate can then complete it. Each attempt downloads the images again.

The client sees the following results from a Gemini upstream.

| Upstream | Client |
|---|---|
| Success | Completed event with `created_at` set to the gateway's current Unix time in seconds. For streaming requests, collect the entire upstream stream before emitting output |
| Google error body | OpenAI error with the same status. `provider_specific_fields` contains `code` and `status` |
| Other error bodies | Original status, unchanged JSON, text processed by `wrapNonJsonApiError` |
| In-band error, refusal or missing image | 200 and an error event for streaming requests, otherwise the corresponding HTTP error |
| End without a terminal event | Stream error, `Gemini generateContent stream ended without a terminal event.` |
| `TypeError` thrown by translation code | 500 with original V8 text |
| Unsupported upstream kind | 400, `Upstream kind '<kind>' does not support operation 'geminiGenerateContent'.`, `provider_specific_fields: {code: 400, status: "INVALID_ARGUMENT"}` |

In the dump, `targetApi` is `geminiGenerateContent` and `upstream` contains the content before translation. On dial failure the response throws and `targetApi` is absent.

## 9. OpenAI Images lib

### 9.1 lib/usage.ts

`tokenUsageFromOpenAIImagesBody(body)` (local) returns `TokenUsage` or null. Null produces a request-only record.

1. Return null if the body or `body.usage` is not a JSON object.
2. Return null if either `input_tokens` or `output_tokens` is present but not a finite number, or if both are absent.
3. Set input to `splitModalityCounts("input", "input_image", inputTotal, input_tokens_details)` and output to `splitModalityCounts("output", "output_image", outputTotal, output_tokens_details)`. Return null if either is null.
4. Apply `tokenUsage({...input, ...output})`, retaining only values greater than zero.

`splitModalityCounts(textKey, imageKey, total, details)` (local)

| Condition | Result |
|---|---|
| Total absent | `{}` without checking details |
| Details absent | `{textKey: total}` |
| Details not a JSON object (including null) | null |
| `text_tokens` or `image_tokens` present but not a finite number (including null) | null |
| Both absent | `{textKey: total}` |
| Otherwise | `{textKey: text or 0, imageKey: image or 0}` |

The sum of the details is never checked against the total. When details exist the total is unused. `tokenUsage` discards negative numbers.

In `openaiImagesUsageOptions`, `extractFromResult(result, ctx)` returns one `usageEntryFromTokenUsage`. `createStreamAccumulator` uses `createOpenAIImagesStreamUsageAccumulator` (local). `observe` recomputes on each completed event, replacing the previous result. `finish` ignores status and returns one entry if it saw a completed event, otherwise an empty list. Streams without a completed event therefore produce no usage record.

### 9.2 prepareOpenAIImagesEditsUploadFromInline(raw, index, services)

The Gemini route uses this function to convert `CanonicalInlineImage` to an Edits upload. It returns `{type: "ok", file}` or `TranslateInputError`.

Detect MIME from the first 12 bytes and use `raw.mimeType` if detection fails. If `editSupportedMime` accepts it, preserve the bytes, set `mediaType` to the normalized value and use the name `image_<index>.<png, jpg or webp>`. Otherwise transcode with `compressToWebp(bytes, null)`, use name `image_<index>.webp` and set `mediaType` to `image/webp`. Match declared MIME literally. `IMAGE/PNG` is unsupported. Empty bytes use the declared MIME.

| `raw.data` | Handling |
|---|---|
| string | `prepareEagerUploadedImage` (local) applies `decodeBase64InputBytes` and then the rules above |
| `LazyText` with a value for `strictBinaryLazyBase64DecodedByteLength` | Read up to 12 decoded bytes with `readLazyBase64PrefixBytes`. For supported MIME return `{name, mediaType, lazyBase64, byteLength}` without reading the rest. Otherwise call `unspillLazyImageBytes` and transcode |
| Other `LazyText` | Apply `unspillLazyText` and handle as a string |

- `inputError(message, options?)` (local) yields `{type: "input-error", message, ...options}`.
- On failure, `decodeBase64InputBytes(base64)` and `transcodeInputImageToWebp(bytes, index, imageProcessor)` (local) return `Failed to decode input image: <original message>` with `param` set to `contents` and `code` to `invalid_value`. For base64 errors the original message comes from `decodeForgivingBase64`. See the vectors.
- Missing files and file store errors propagate directly as 500. Transcoding uses the bytes returned by the store.

### 9.3 resolveOpenAIImagesEditsSourcesToInline(sources, services, signal)

Convert Edits sources to `CanonicalInlineImage` one at a time and return `{type: "ok", images}`, `{type: "aborted"}` or `TranslateInputError`. Processing is strictly serial and returns on the first error. Each call creates one `createExternalImageFetcher` and downloads each distinct URL only once.

Return `aborted` if the signal has aborted at the start of any item. An empty list always succeeds. Every error sets `code` to `invalid_value`. Let P denote `images[<i>]`.

| source | Handling |
|---|---|
| `upload`, eager | Use detected MIME or the declared image essence. If neither exists, return `P has unsupported image MIME type '<declared value>'.` with param P. Data is standard base64 |
| `upload`, lazy | For a declared image use its essence directly **without reading content**. Otherwise sniff the prefix. If neither works, use the error above. Data is the original `LazyText` |
| `inline` | `resolveInlineDataUrlSource` |
| `reference` with `file_id` | `Translated image targets do not support 'file_id' image references.` with param `P.file_id` |
| `reference`, `image_url` | See below |

Eager processing prefers detection and lazy processing prefers the declaration, so incorrectly declared files can yield different results.

For `image_url` on `reference` use param `P.image_url`.

1. For `LazyText` use the result of `matchLazyDataUrl` if available.
2. Materialize the text. If the trimmed text starts with `data:` (case-insensitive), apply `parseDataUrlText` to the original untrimmed text. A data URL with leading spaces therefore fails.
3. Pass other values to the fetcher. If it throws or fails and the signal has aborted, return `aborted`. Rethrow exceptions unchanged if the signal has not aborted.
4. On failure return `Failed to fetch P reference URL: <detail>.`

   | `type` | detail |
   |---|---|
   | `http-error` | `HTTP <status>` |
   | `too-large` | `exceeded <limitBytes> byte limit` |
   | `transport-error` | Error message, or `String(value)` for a non-Error |
   | Other | The type itself, `invalid-url`, `invalid-redirect`, `empty-body` or `timeout` |

5. On success use detected MIME or the image essence of the response `content-type`. If neither exists, return `Fetched P reference URL did not contain a supported image.`. Data is standard base64.

| Local function | Behavior |
|---|---|
| `parseDataUrlText(text, index)` | Apply `parseBase64ImageDataUrl`. On null return `P image_url is not a valid base64 image data URL.` with param `P.image_url`. Skip validation of base64 content |
| `matchLazyDataUrl(value, index)` | Return null if `matchInlineDataUrlPrefix` is null. For a non-image MIME essence return `P has unsupported non-image MIME type '<original MIME>'.` with param `P.image_url`. Otherwise data is `rest` without reading the blob |
| `resolveInlineDataUrlSource(imageUrl, index, fileStore)` | Use `parseDataUrlText` for strings. For `LazyText` try `matchLazyDataUrl` first. On null, materialize and use `parseDataUrlText` |

A `text/plain` data URL yields different messages on the lazy and string paths.

## 10. Platform behavior

| Behavior | Location |
|---|---|
| `String(number)`, e.g. `1e-7` and `1e+21`, followed by `parseDecimalString` | Audio usage |
| JavaScript semantics of `trim()` and `toLowerCase()` | Checks for `editWantsStream` and `data:` |
| Assigning a string to `__proto__` on a plain object has no effect | Multipart `parameters` |
| Own-property key order with array index keys first | Request payload, `parameters` |
| V8 text for `TypeError` and `SyntaxError` | Translation panics and invalid JSON in streams |
| Close propagation in `AsyncGenerator` | Release of translated streams and upstream bodies |
| Multiple arguments to `console.warn` joined with spaces | Audio usage warnings |


## 11. Audio Speech

`POST /v1/audio/speech` and `POST /audio/speech` require a JSON object with a nonempty string `model` and a string `input`. An empty input is valid. The gateway retains other fields and replaces the public model ID with the upstream model ID. Candidates must advertise the `openaiAudioSpeech` endpoint.

The request uses early SSE only if `stream_format` is exactly `"sse"` and the client settings enable it. Otherwise the upstream content type determines framing. Successful byte responses preserve the upstream head subject to normal header filtering and stream unchanged without buffering. A read failure after commitment aborts the response. An SSE response preserves frames; an in-band error or `speech.audio.done` ends the stream without waiting for connection close. EOF or a conventional `[DONE]` marker without a terminal speech event is incomplete.

A completed binary response records one request. A completed SSE response also records input and output token usage when its done event provides nonnegative safe integers and their sum matches the declared total. Invalid usage is ignored; it does not invalidate the successful audio response.
