# libs/protocols: Smaller OpenAI protocols, rerank, and decision

Covers the following under `libs/protocols/src/`: `openai-completions`, `openai-images`, `openai-audio`, `openai-embeddings`, `openai-alpha-search`, `rerank`, `decision`. See `libs-protocols-openai-chat-completions.md` for Chat Completions and `libs-protocols-openai-responses.md` and `libs-protocols-openai-responses-types.md` for Responses. Sections 1 and 2 also apply to those specifications.

## 1. Vector scenario format

Files reside in `internal/protocols/<package>/testdata/vectors/<symbol>.json`. In addition to the markers from `README.md`, these specifications use:

| Marker | Meaning |
|---|---|
| `{"$stream":[...]}` (in `args`) | Async iterable input yielding elements in order |
| `{"$abort":reason}` (in input `$stream`) | Yield nothing. When the consumer requests the next item, first abort this call's signal with the given reason, then proceed to the following item |
| `{"$hang":true}` (in input `$stream`) | The source never yields or ends from here onward. A correct implementation never requests this item |
| `{"signal":{"$signal":{"aborted":bool,"reason":...}}}` | AbortSignal in the options. `aborted:true` means already aborted before the call. `false` allows `$abort` to trigger it |
| `{"$error":{"name","message","cause"?}}` | An Error object used as a value |
| `{"$lazyText":[chunk,...]}` | `LazyText` with a chunk of `{"kind":"inline","text"}` or `{"kind":"blob","blob":ExternalBlobRef}` |
| Top-level `"pulled":n` | Number of elements actually taken from the source throughout the call, excluding markers. Used to detect excess reads on early termination |
| Top-level `"error"` field `"cause"` | Cause of the Error |
| `"native":true` (in error) | V8 generates the message that reaches the client through an error response. Go compares it verbatim. `SyntaxError` text comes from the `jsonx` parse error. For `TypeError`, return an error with that text at the corresponding site. Stream `message` fields referencing this text follow the same rule as `cause` |

Conventions:

- Result object key order matters. Compare in JavaScript own-property order. Results omit properties with undefined values. Explicit undefined in input is written as `{"$undefined":true}` and is equivalent to an absent key (except for array elements of `writeValueToHashStream`).
- For symbols taking an accumulator (`create…Accumulator`), `args[0]` lists the events passed in sequence to `accept`.

## 2. Shared conventions

**Wire numbers.** Every occurrence of the type `num` denotes `MaybeRaw<number>`, either a regular number or a raw token preserving its original text (such as `1.0`). Read with functions from `json-shared` and retain the original token when forwarding.

**Open enums.** Listed strings are known values only. Except for `type` and `role`, accept arbitrary strings without rejecting unknown values. All wire objects allow unknown fields and forward them unchanged.

**Error message extraction.** Each protocol's `…ErrorPayloadMessage` is exactly the `common` function `openaiErrorPayloadMessage(value)`:

| `value` | Result |
|---|---|
| Anything other than a JSON object (null, array, scalar, raw number, LazyText) | null |
| `error` is a nonempty string | That string |
| `error` is empty, missing, null, or another non-object value | null |
| `error` is an object | Prefix plus body. If `type` is a nonempty string, use `<type>: ` as the prefix, otherwise use an empty prefix. Use `message` as the body when it is a string (even empty), otherwise use `JSON.stringify(error)` |

**Shared stream decoding.** All `decode…Stream(frames, options?)` take a sequence of `StreamResult<SseReadableFrame, TTransport>`, process it through `common` using `decodeTargetStreamFrames`, and output `StreamResult<event, ProtocolStreamError>`. All are lazy and do nothing before the first request. Shared behavior:

1. If the signal is already aborted at startup, yield `{ok:false,error:{kind:"aborted",reason}}` and terminate without reading the source.
2. On `ok:false`, yield an aborted error if the signal is already aborted, otherwise yield `{kind:"transport",error}`. Then terminate.
3. Skip `sse-raw` frames (payloads without SSE framing).
4. Strip leading and trailing whitespace from `data` using JavaScript `trim`. Skip empty results and treat `[DONE]` as done.
5. Parse with `parseJSONWithRawNumbers`. On failure yield aborted if the signal is already aborted, otherwise yield `{kind:"parse",message,raw,cause}` with `raw` set to the trimmed text. `message` is `Malformed upstream <protocol> SSE JSON<ctx>: <data>`. If parsing succeeds but the value is not an object, the last segment is `expected JSON object` and `cause` is absent. `<ctx>` is ` for event "<name>"` when the event has a name and empty otherwise.
6. Aborting alone leaves frames flowing. Yield normal frames arriving after an abort as usual. Abort takes effect only at the error points above and each protocol's EOF checks.
7. When `signal.reason` is undefined, aborted errors omit the `reason` key.

The stream always ends after an error item. Any early termination (error, terminal event, done, or consumer stop) closes the source iterator and prevents further reads. Yield a terminal event to the consumer before checking whether it is terminal.

Protocol differences:

| Decoder | `<protocol>` | Normal termination | On `[DONE]` | EOF |
|---|---|---|---|---|
| Completions | `OpenAI Completions` | Error event | Normal end | Error |
| Images | `OpenAI Images` | completed or error event | Treat as EOF | Error |
| Audio | `OpenAI Audio Transcriptions` | done event or error payload | Treat as EOF | Error |
| Chat Completions | `OpenAI Chat Completions` | Error event | Normal end | Depends on finish_reason |
| Responses | `OpenAI Responses` | Terminal event | Normal end | Normal end |

For an EOF error, check the signal first. Yield aborted if already aborted, otherwise yield `{kind:"incomplete",message}`.

**String concatenation.** JavaScript concatenates UTF-16 strings. A lone high surrogate at the end of one fragment and a lone low surrogate at the start of the next form one complete character. Go stores strings as WTF-8, so byte concatenation would leave two three-byte surrogates. Every concatenation must combine a surrogate pair at the boundary into a four-byte encoding.

**SSE serialization.** In `…ProtocolFrameToSSEFrame`, for `JSON.stringify`, omit spaces, preserve raw number tokens, encode lone surrogates as lowercase `\udXXX` escapes, leave `<`, `>`, `&`, U+2028, and U+2029 unescaped, and omit properties with undefined values.

Protocols using `event.type` as the event name (Responses, Images, Anthropic Messages) leave its type unchecked:

| `type` | Frame `event` | Serialized line |
|---|---|---|
| Nonempty string | That string | `event: <type>` |
| `5`, `true`, `{"a":1}`, `[1,2]`, `[]` | Original value | `event: 5`, `event: true`, `event: [object Object]`, `event: 1,2`, `event: ` |
| `""`, null, `0`, `false` | Original value | None |
| Raw number such as `1.0` | Original value | Serialization throws `TypeError` with message `Cannot convert object to primitive value` |
| Missing | Key absent | None |

## 3. openai-completions

### index.ts types

| Type | Fields |
|---|---|
| `OpenAICompletionsPayload` | Fully open object. The HTTP boundary removes `model` and the upstream restores it during serialization |
| `OpenAICompletionsStreamEvent` | `id` string, `object` `"text_completion"`, `created` num, `model` string, `choices[]`, `usage?`, `system_fingerprint?` string, `service_tier?` string\|null |
| streaming choice | `index` num, `text?` string, `finish_reason?` string\|null, `logprobs?` arbitrary. Some vLLM forks include a placeholder choice containing only `index` in the final usage chunk |
| `OpenAICompletionsUsage` | `prompt_tokens`, `completion_tokens`, `total_tokens` num, `prompt_tokens_details?:{cached_tokens? num}` |
| `OpenAICompletionsErrorPayload` | `message?`, `type?` string, `code?` string\|num\|null, `param?` string\|null, `provider_specific_fields?` object, open to other fields |
| `OpenAICompletionsErrorEvent` | `{error: ErrorPayload \| string}` |
| `OpenAICompletionsStreamEventEx` | StreamEvent or ErrorEvent |
| `OpenAICompletionsChoice` | `index` num, `text` string, `finish_reason` string\|null, `logprobs?` |
| `OpenAICompletionsResult` | Same as StreamEvent with `choices` set to `OpenAICompletionsChoice[]` |

### stream.ts

| Symbol | Behavior |
|---|---|
| `openaiCompletionsErrorPayloadMessage(value)` | Error message extraction from section 2 |
| `isOpenAICompletionsErrorEvent(event)` | True if the preceding result is non-null. An event containing both `choices` and `error` therefore qualifies as an error, but an empty `error` string does not |
| `decodeOpenAICompletionsStream(frames, {signal?})` | Yield events individually and stop after yielding an error event. `[DONE]` ends normally (even after abort). The EOF error message is `OpenAI Completions stream ended without a [DONE] sentinel.` even after receiving `finish_reason` |

### reassemble.ts

`reassembleOpenAICompletionsEvents(chunks)` folds a chunk sequence into one `OpenAICompletionsResult`, consuming until the source ends. For each chunk in order:

1. For an error event, throw `Error` with message `Upstream OpenAI Completions SSE error: <error message>`.
2. Update the envelope:

| Field | Rule | Initial value |
|---|---|---|
| `id`, `model` | First truthy value | `""` |
| `created` | First value satisfying `isNonZeroCreated`, preserving the raw token | `0` |
| `system_fingerprint` | First present value, including null | None |
| `service_tier` | Last present value, including null | None |
| `usage` | Last truthy value, replacing the whole field | None |

3. Skip `choices` unless it is an array. Otherwise obtain each choice index with `requireNonNegativeSafeJsonInteger(index, "Completions choice index")`, throwing `RangeError` with message `Completions choice index must be a non-negative safe integer: <value>` for invalid indices. Append `text` when present (null appends the literal `null` and a raw number throws `TypeError`, even with a single chunk). Overwrite `finish_reason` when truthy. Merge `logprobs` when present using `accumulateLogprobs`. Even a placeholder choice containing only `index` creates an entry.

Result key order: `id, object, created, model, choices`, followed by `usage, system_fingerprint, service_tier` as needed. Sort choices by ascending numeric index. Each contains `index` (regular number), `text`, `finish_reason` (default null), and `logprobs` only if encountered. Discard unknown chunk and choice fields.

| Local symbol | Behavior |
|---|---|
| `LOGPROB_ARRAY_KEYS` | `tokens`, `token_logprobs`, `top_logprobs`, `text_offset` |
| `accumulateLogprobs(current, incoming)` | If `incoming` is null, return `current` unless `current` is also nullish, in which case return `incoming`. A non-object `incoming` replaces the value directly. Otherwise shallow-merge, letting later values win while retaining first key positions, then handle the four array keys. For an old array, append a new array or retain the old array if the new value is not an array. For an old non-array and a new array, copy the new array. Treat non-object `current` as an empty object |
| `isNonZeroCreated(value)` | `readFiniteJsonNumber` returns a defined, nonzero value. Strings, null, `0.0`, and overflowing tokens all yield false |

### to-sse.ts

`openaiCompletionsProtocolFrameToSSEFrame(frame)`: Return `{type:"sse",data:"[DONE]"}` for done frames and `{type:"sse",data:JSON.stringify(event)}` for event frames. Both omit the `event` name.

Dependencies: `common` supplies `decodeTargetStreamFrames`, `abortedProtocolStreamError`, `streamOk`, `streamErr`, `openaiErrorPayloadMessage`, `sseFrame`. `json-shared` supplies `isJsonObject`, `readFiniteJsonNumber`, `requireNonNegativeSafeJsonInteger`.

## 4. openai-images

### index.ts types

| Type | Fields |
|---|---|
| `OpenAIImagesGenerationsPayload` | `prompt` string, optional `n`, `output_compression`, `partial_images` num, `size`, `quality`, `user` string, `output_format` png/jpeg/webp, `background` transparent/opaque/auto, `moderation` low/auto, `response_format` url/b64_json, `stream` bool, open |
| `OpenAIImageEditReference<T = string>` | For JSON edits T may be TextValue. Exactly one of `{image_url: T}` or `{file_id: string}`, open |
| `OpenAIImage` | `b64_json?`, `url?`, `revised_prompt?` string, open |
| `OpenAIImagesUsage` | `total_tokens`, `input_tokens`, `output_tokens` num, `input_tokens_details`, `output_tokens_details?`, open |
| `OpenAIImagesUsageTokensDetails` | `text_tokens`, `image_tokens` num, open |
| `OpenAIImagesResult` | `created` num, `data?` `OpenAIImage[]`, `background?`, `output_format?`, `size?`, `quality?` string, `usage?`, open |
| `…UsageEx`, `…UsageTokensDetailsEx`, `…ResultEx` | Corresponding structures with all usage fields optional |
| `OpenAIImagesStreamEvent` | `type?` string, open |
| `OpenAIImagesStreamItem` | `{frame: SseFrame, event}`, retaining the original SSE frame for verbatim forwarding |

### index.ts functions

| Symbol | Condition |
|---|---|
| `isOpenAIImagesPartialImageEvent(event)` | JSON object whose `type` is a string ending in `.partial_image` |
| `isOpenAIImagesCompletedEvent(event)` | Same as above with suffix `.completed`. Suffix matching covers both `image_generation.*` and `image_edit.*` |
| `isOpenAIImagesErrorEvent(event)` | JSON object where `type` is `error` or error message extraction yields a non-null value |

`decodeOpenAIImagesStream(frames, {signal?})`: Yield `{frame, event}`. Stop after yielding an error or completed event. Treat `[DONE]` like EOF. Yield aborted if already aborted, otherwise incomplete with message `Image backend stream ended without a completed image.`. The SSE event name stays out of the event.

### to-result.ts

`createOpenAIImagesEventAccumulator()` returns `{accept(event), result()}`.

- `accept` handles only completed events. If `created_at` is a JSON number (including raw numbers and NaN), update `created`. For a nonempty string `b64_json`, append to `data` the object `{b64_json}`. Overwrite `background`, `output_format`, `size`, `quality` when strings (even empty). Replace `usage` entirely when it is a JSON object. Ignore type mismatches and discard other fields such as `revised_prompt`.
- `result` returns null without a completed event. Otherwise return `created` (default 0), `data` (possibly an empty array), then `background, output_format, size, quality, usage` as needed. `data` is the internal array itself, so subsequent `accept` calls affect previously returned results.

`collectOpenAIImagesProtocolEventsToResult(frames)`: Skip done frames and keep reading until the source ends. An error event throws `Error` with the extracted message or `Image stream reported an error.` if extraction yields null (flat forms such as `{type:"error",message}` fall into this category and `message` is unused). Error events after completed also throw. Without completed, throw `Image stream ended without a completed event.`.

### to-sse.ts

`openaiImagesProtocolFrameToSSEFrame(frame)`: Return null for done frames (Images streams have no `[DONE]`). Return `sseFrame(JSON.stringify(event), event.type)` for event frames. If `type` is missing, omit the `event` key. For an empty string keep an empty `event`. See section 2 for other types.

### edits-request.ts

Request model:

| Type | Structure |
|---|---|
| `OpenAIImagesEditsSource` | `{type:"upload", file: UploadedFile}`, `{type:"inline", reference}` (`reference.image_url` is a data URL), or `{type:"reference", reference}` |
| `OpenAIImagesEditsRequest` | `images: Source[]`, `mask?: Source`, `parameters` containing an object of remaining parameters |

`UploadedFile` is either eager `{name, mediaType, bytes}` or lazy `{name, mediaType, lazyBase64, byteLength}`.

`serializeOpenAIImagesEditsRequest(request, model)`: Return `{kind:"multipart",parts}` when multipart is possible. Otherwise return `{kind:"json",value}` with `value` produced by `serializeOpenAIImagesEditsJsonPayload`.

`buildMultipartParts(request, model)` returns null (switch to JSON) unless all conditions hold:

1. Every image and mask is an upload or an inline source whose `reference` contains only the `image_url` key.
2. Every value in `parameters` is a plain string, JSON number, or bool. Null, undefined, arrays, objects, and LazyText are invalid.
3. Every image and mask can be converted to a file using `toUploadedFile`.

Part order: Start with parameters in JavaScript key order. Keep strings unchanged, use `jsonNumberText` for numbers (original raw text, `-0` becomes `0`, `1e21` becomes `1e+21`, NaN becomes `NaN`), and use `true`/`false` for booleans. Then emit one part per image with field name `image` for exactly one image and `image[]` otherwise, followed by `mask` and finally `model`. The mask does not affect the image field name. Keep duplicate `model` and `mask` entries in parameters.

`toUploadedFile(source, index)`:

| Source | Result |
|---|---|
| upload | Original file, same reference |
| reference | null |
| inline, string | `parseBase64ImageDataUrl` extracts mimeType and base64, then `decodeForgivingBase64` decodes it (ignoring ASCII whitespace and allowing missing padding). Either failure yields null. Result: `{name, mediaType, bytes}` |
| inline, LazyText | `matchInlineDataUrlPrefix` extracts the prefix. The result of `mediaTypeEssence` must be an image type and `strictBinaryLazyBase64DecodedByteLength(rest)` must be non-null. Return `{name, mediaType, lazyBase64: rest, byteLength}` without reading the blob |

`name` is `image-<index>`. Each image uses its own index and the mask uses the number of images. `mediaType` is the lowercase essence without parameters.

`serializeOpenAIImagesEditsJsonPayload(request, model)`: Start with a shallow copy of parameters. Write `images`, `mask` (only if present), then `model`. Overwrite matching parameters in their original key positions. Treat undefined parameters as absent.

`jsonReference(source)`: For inline and reference sources, return the original `reference` object. For eager uploads return `{image_url:"data:<mediaType>;base64,<standard base64 with padding>"}` with `mediaType` included verbatim (including parameters). For lazy uploads return LazyText concatenated with `lazy` without reading the blob.

Dependencies: `common` supplies `isImageMediaType`, `isLazyUploadedFile`, `mediaTypeEssence`, `parseBase64ImageDataUrl`. `json-shared` supplies `decodeForgivingBase64`, `encodeBase64`, `isJsonNumber`, `jsonNumberText`, `isLazyText`, `lazy`, `matchInlineDataUrlPrefix`, `strictBinaryLazyBase64DecodedByteLength`, `isJsonObject`.

## 5. openai-audio

| Type | Structure |
|---|---|
| `OpenAIAudioTranscriptionStreamEvent` | `type` string, open |
| `OpenAIAudioTranscriptionDoneEvent` | `type` `transcript.text.done`, `text` string |
| `OpenAIAudioTranscriptionStreamItem` | `{frame: SseFrame, event}` where the event can also be an OpenAI error body |
| `OpenAIAudioTranscriptionFormEntry` | `{name, value: string \| UploadedFile}` |
| `OpenAIAudioTranscriptionRequest` | `{entries: FormEntry[]}`, preserving order and allowing duplicate names. Data is immutable and reusable across retries |

`isOpenAIAudioTranscriptionDoneEvent(event)`: JSON object whose `type` is exactly `transcript.text.done` and whose `text` is a string (possibly empty).

`decodeOpenAIAudioTranscriptionsStream(frames, {signal?})`: Yield `{frame, event}`. Stop after yielding an event with a non-null extracted error message or a done event. Treat `[DONE]` like EOF. Yield aborted if already aborted, otherwise incomplete with message `OpenAI Transcriptions stream ended without a transcript.text.done event.`. A done event missing `text` is nonterminal.

request.ts:

| Symbol | Behavior |
|---|---|
| `buildOpenAIAudioTranscriptionBody(request, modelField)` | Return `{kind:"multipart",parts}`. Drop every entry whose `name` equals `model` exactly (case-sensitive, including file values). Keep remaining entries unchanged in order, preserving references and extra fields. When `modelField` is `{type:"replace",value}`, append `{name:"model",value}` at the end. For `{type:"omit"}`, append nothing |
| `serializeModelFieldOpenAIAudioTranscriptionRequest(request, model)` | replace form for upstreams carrying the model in the form |
| `serializeModelPathOpenAIAudioTranscriptionRequest(request)` | omit form for upstreams carrying the model in the URL |

Dependencies: `common` supplies `decodeTargetStreamFrames`, `openaiErrorPayloadMessage`. `json-shared` supplies `isJsonObject`.

## 6. openai-embeddings

Types only.

| Type | Fields |
|---|---|
| `OpenAIEmbeddingsPayload` | `input?` arbitrary, open |
| `OpenAIEmbedding` | `object` `embedding`, `index` num, `embedding` num[] or string (base64), open |
| `OpenAIEmbeddingsUsage` | `prompt_tokens`, `total_tokens` num, open |
| `OpenAIEmbeddingsResult` | `object` `list`, `data[]`, `model` string, `usage`, open |
| `OpenAIEmbeddingsResultEx` | Same as above with optional `usage` |

## 7. openai-alpha-search

Open wire format for `POST /v1/alpha/search`.

| Symbol | Value or behavior |
|---|---|
| `OPENAI_ALPHA_SEARCH_CONTEXT_SIZES` | `["low","medium","high"]` |
| `CONTEXT_SIZE_SET` | Set of the preceding values |
| `isOpenAIAlphaSearchContextSize(value)` | String in the set, case-sensitive |
| `OPENAI_ALPHA_SEARCH_RESPONSE_LENGTHS` | `["short","medium","long"]` |
| `RESPONSE_LENGTH_SET` | Set of the preceding values |
| `isOpenAIAlphaSearchResponseLength(value)` | String in the set |

| Type | Fields (all optional, all objects open) |
|---|---|
| `OpenAIAlphaSearchPayload` | `id` string, `commands` object, `settings` |
| `OpenAIAlphaSearchSettings` | `filters`, `user_location`, `search_context_size`, `image_settings`, `allowed_callers` array of direct/shell/code_interpreter, `external_web_access` bool or cached/indexed/live |
| `OpenAIAlphaSearchFilters` | `allowed_domains`, `blocked_domains` string[] |
| `OpenAIAlphaSearchUserLocation` | `type` `approximate`, `city`, `region`, `country`, `timezone` string |
| `OpenAIAlphaSearchImageSettings` | `max_results` num, `caption` bool |

## 8. rerank

`RERANK_PROTOCOLS` follows this order, with `DEFAULT_RERANK_PATHS` providing the corresponding paths:

| Protocol | Default path |
|---|---|
| `cohere-v1` | `/v1/rerank` |
| `cohere-v2` | `/v2/rerank` |
| `jina-v1` | `/v1/rerank` |
| `voyage-v1` | `/v1/rerank` |
| `dashscope-compatible` | `/compatible-api/v1/reranks` |
| `dashscope-native` | `/api/v1/services/rerank/text-rerank/text-rerank` |

`RerankSourceProtocol` comprises the first four entries, the dialects available to clients. The two dashscope protocols are upstream-only.

error.ts contains only types, all open. The `Ex` versions add a `provider_specific_fields?` object:

| Type | Fields |
|---|---|
| `CohereErrorBody` | `message` string, `id?` string |
| `JinaErrorBody` | `detail` string, `code?`, `request_id?` string\|null, `errors?` `JinaFieldError[]`\|null |
| `JinaFieldError` | `field`, `message`, `type` string, `input?` arbitrary |
| `VoyageErrorBody` | `detail` string |

`RerankErrorBody` is the union of the three `Ex` types.

## 9. decision

`DECISION_PROTOCOLS` follows this order, with `DEFAULT_DECISION_PATHS` providing the corresponding paths:

| Protocol | Default path | Request form |
|---|---|---|
| `typesafe-systemone` | `/v1/systemone` | `state` plus a question map |
| `openai-decisions` | `/v1/decisions` | `input` plus a `predicate`/`choice`/`score` question array |
| `gemini-decisions` | `/v1beta/decisions` | `input` plus a `noul`/`choice`/`score` question map |

Each model supports exactly one dialect. Azure OpenAI places decisions under `/openai/v1`, requiring a path override in configuration.
