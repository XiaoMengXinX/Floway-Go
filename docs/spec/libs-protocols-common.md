# libs/protocols/src/common behavior specification

The Go package is `internal/protocols/common`. This specification covers SSE framing, stream decoding, media types, error envelopes, usage breakdowns, unknown field accumulation and shared types. The `anthropic-messages` and `gemini-generate-content` specifications reference the types and functions defined here.

## Dependencies

| Source | Symbols | Purpose |
|---|---|---|
| `libs/json/shared` | `isJsonObject`, `parseJSONWithRawNumbers`, `readSafeJsonInteger`, `matchInlineDataUrlPrefix` and types `MaybeRaw`, `RawJsonNumber`, `LazyText`, `TextValue` | JSON object checks, lossless numbers and large text |
| `eventsource-parser` 4.1.3 with the repository patch | `createParser` | SSE grammar with bare JSON added by the patch. The full grammar below lets Go avoid this dependency |
| `content-type` 3.1.1 | `parse`, `format` | Media types. Full rules below |

`isJsonObject(v)` is true when `v` is a non-null object other than an Array, `LazyText` or raw JSON number. `readSafeJsonInteger(v)` accepts a Number or raw number token whose mathematical value is exactly a safe integer (absolute value at most 9007199254740991). It normalizes `-0` to `0` and rejects strings, booleans, null and `undefined`. For example, tokens `503.0` and `5.03e2` yield 503, while `503.5`, `1e400` and `9007199254740991.4` fail.

## Vector format

See `docs/spec/README.md` for the basic format. `anthropicmessages` and `geminigeneratecontent` share these extensions.

| Marker or field | Meaning |
|---|---|
| `{"$json": "..."}` | Wire value preserving key order and original number text. Compare key order and serialized text. Write empty objects and arrays directly |
| `{"$error": {name, message, cause?}}` without `$stream` or `$body` on the same object | An Error value. Also compare `cause` when present |
| `{"$stream": [...], "$error"?: {...}}` | In arguments, an asynchronous input sequence. `$error` means the source throws after all elements. In results, the elements yielded and any subsequent exception |
| `{"$abort": reason}` in input | Yield nothing. Abort the signal argument with this reason before supplying the next element. For `{"$undefined": true}` use the platform default reason |
| `{"$hang": true}` in input | The source blocks forever here. Reaching this point means the implementation read one step too far |
| `{"$signal": {"aborted": bool, "reason"?}}` | Initial `AbortSignal` state. The default reason is an Error with `name: "AbortError"` and `message: "This operation was aborted"` |
| `{"$lazyText": [chunk]}` | `LazyText` with chunks of `{kind: "inline", text}` or `{kind: "blob", blob}` |
| `{"$body": [...], "$error"?, "$cancelError"?}` | Byte body containing `$bytes` or the controls above. `$error` indicates read failure after all data. `$cancelError` indicates failure of cancel itself |
| `options.onSseFrame: true` | The test supplies a recording callback. `observed.onSseFrame` lists the frames received |
| `take: n` | The consumer stops iterating after n elements |
| `abortWhilePending: reason` | Abort from another goroutine with this reason while a read blocks |
| `abortAfterItem: {count, reason}` | The consumer aborts with this reason after receiving element count and before fetching the next |
| `observed.pulled` | Number of elements fetched from the source, excluding controls |
| `observed.closed` | The consumer closed the source before natural completion, corresponding to the source's `yield` returning false in Go. False if the source never started |
| `observed.cancelled`, `observed.cancelReason` | Whether the body received a cancel call and its reason. `$undefined` means no reason |
| Top-level `ops` | Operation script for a stateful object. Each entry is `[method, ...args]`. The equally long `result` lists return values with `{"$error": ...}` for failures. Continue after failures |
| `captureExtras` arguments (`args`) | `[array of sources in input order, known keys, initial accumulator]`, where `result` is the final accumulator |

An object member set to `$undefined` is equivalent to an absent key in Go.

The vectors come from running the baseline on Node.js 26.15.1. The text of `SyntaxError` and `TypeError` comes from that V8 version.

## Shared types

### StreamResult and ProtocolStreamError (decode-stream.ts)

`StreamResult<T, E>` has two shapes, `{ok: true, value: T}` and `{ok: false, error: E}`. It represents expected stream failures as data. Exceptions thrown by the source propagate directly outside this union. Go must distinguish typed stream errors for the former from other errors for the latter.

| `kind` | Other fields | Meaning |
|---|---|---|
| `transport` | `error` | Underlying transport failure passed through unchanged |
| `aborted` | `reason?` | The signal was aborted. Omit the entire key for reason `undefined` and preserve null for a null reason |
| `parse` | `message`, `raw?`, `cause?` | SSE data is not a valid JSON object |
| `incomplete` | `message` | Missing stream terminal. Reserved for callers. This directory never produces it |

`ParsedTargetStreamFrame<TEvent>` is a union of `{type: "done"}`, `{type: "sse-json", data, frame: SseFrame}` and `{type: "sse-raw", data, frame: SseRawFrame}`.

### SSE and protocol frames (sse.ts)

| Type | Fields |
|---|---|
| `SseFrame` | `type: "sse"`, `event?: string`, `data: string` |
| `SseRawFrame` | `type: "sse-raw"`, `data: string`. Payload without SSE field framing |
| `SseCommentFrame` | `type: "sse-comment"`, `comment: string` |
| `EventFrame<T>` | `type: "event"`, `event: T` |
| `DoneFrame` | `type: "done"` |
| `SseWritableFrame` | `SseFrame`, `SseCommentFrame` or `SseRawFrame` |
| `SseReadableFrame` | `SseFrame` or `SseRawFrame` |
| `ProtocolFrame<T>` | `EventFrame<T>` or `DoneFrame` |

### HTTP body (request-body.ts)

| Type | Shape |
|---|---|
| `EagerUploadedFile` | `name: string`, `mediaType: string`, `bytes` |
| `LazyUploadedFile` | `name: string`, `mediaType: string`, `lazyBase64: LazyText`, `byteLength: number` |
| `UploadedFile` | Either of the two above |
| `HttpMultipartPart` | `name: string`, `value: string or UploadedFile`, `contentType?: string`. `contentType` exists only if the part declares Content-Type on the wire. `UploadedFile.mediaType` defaults to `text/plain`. These have distinct meanings |
| `HttpRequestBody` | Discriminated by `kind` into `json` (`value`), `multipart` (`parts`), `none` |
| `BufferedHttpBody` | Discriminated by `kind` into `json` (`value`), `text` (`text`), `bytes` (`bytes`), `none` |

### OpenWire (open-wire.ts)

This type has no runtime behavior. Its wire contract keeps all string enums open except the two discriminators `type` and `role`. Forward unknown values verbatim. Every numeric position may contain a raw number token. Go must accept payloads with unknown enum values.

## decode-stream.ts

`streamOk`, `streamErr`, `abortedProtocolStreamError` and `decodeTargetStreamFrames` are internal to this library. `index.ts` exports only `decodeSSEFrames` and the type `ProtocolStreamError` publicly.

| Symbol | Behavior |
|---|---|
| `streamOk(value)` | Returns `{ok: true, value}` |
| `streamErr(error)` | Returns `{ok: false, error}` |
| `abortedProtocolStreamError(signal)` | Returns `{kind: "aborted", reason}`. For reason `undefined` omit `reason`. Does not check whether the signal was actually aborted |

### decodeSSEFrames(bytes)

The input is a sequence of `StreamResult<bytes>` and the output is a sequence of `StreamResult<SseReadableFrame>`.

1. Decode each successful chunk with a streaming UTF-8 decoder and feed the text to the SSE grammar. Yield all frames completed by the chunk in order before reading the next chunk.
2. Yield a failure element unchanged, stop and close the source. Discard any unfinished block.
3. On normal source completion, flush the decoder (an incomplete UTF-8 sequence produces one U+FFFD), then append two LFs to the grammar input so the last event is emitted even without a trailing blank line.
4. Propagate source exceptions directly and discard any unfinished block.
5. Close the source if the consumer stops early.

The function accepts no signal and imposes no buffer limit.

UTF-8 decoding follows WHATWG `TextDecoder` defaults. Decoding is nonfatal, strips one initial BOM and replaces invalid sequences according to the maximal subpart rule. For example, `F0 9F 98` followed by LF produces one U+FFFD and `ED A0 80` produces three.

### SSE grammar

These rules apply to every chunk partition and give the same result as feeding all text at once.

1. **BOM**. The decoder has already stripped one U+FEFF. At the start of the stream the grammar strips one more U+FEFF or the character sequence U+00EF U+00BB U+00BF. This removes two consecutive initial BOMs. A third remains and makes the line an unknown field. Preserve BOMs elsewhere.
2. **Lines**. LF, CR and CRLF terminate lines. CR followed by LF across a chunk boundary still counts as one terminator. U+0085, U+2028, U+2029, VT and FF are ordinary characters.
3. **Block state**. The data line list starts empty, the event name is absent and the bare flag is false.

| Line | Condition | Action |
|---|---|---|
| Empty | Any | Dispatch if the data line list is nonempty, then reset all three state fields. Discard blocks with only `event` and no data |
| Any nonempty line | bare is true | Append the entire line verbatim to the data lines, even if it resembles `data:`, `event:` or a comment |
| Starts with `{` | bare is false | Append the whole line to the data lines and set bare to true |
| Starts with `:` | bare is false | Ignore as a comment |
| Other | bare is false | Split at the first `:` into field and value. Strip exactly one leading space from the value if present. Without `:` the whole line is the field and the value is empty |

Fields are case-sensitive. `data` appends the value to the data lines, even when empty. `event` sets the event name to the value or clears it for an empty value. `id`, `retry` and unknown fields have no effect on output. Lines starting with a space are unknown fields. Neither ` {` nor lines beginning with `[` trigger bare mode.

At dispatch, join data lines with LF. When bare is false, yield `SseFrame` with `event` only if an event name exists. When bare is true, yield `SseRawFrame` and discard any collected event name. Include earlier `data` lines from the same block in the raw data. CRLF becomes LF in data, so formatted JSON uses LF between lines. A blank line ends a bare payload and splits JSON containing blank lines.

An independent model of these rules matched the baseline on 300,000 cases with randomized text and chunk boundaries.

### decodeTargetStreamFrames(frames, options)

| option | Type | Meaning |
|---|---|---|
| `protocol` | string | Protocol name in error messages |
| `malformedJsonEventName` | optional string | Event name for error messages when the frame lacks one. Always used for raw frames |
| `onRawFrame` | optional boolean | Process `sse-raw` only when exactly true. Otherwise skip |
| `signal` | optional | See below |
| `onSseFrame` | optional callback | Called synchronously once per `SseFrame` before any checks, including empty data and `[DONE]`. Never called for raw frames. Callback exceptions propagate and close the source |

If the signal is already aborted at startup, yield an aborted error and stop without starting the source.

Then process each input in order.

1. For a failure element, yield `aborted` if the signal is aborted or `{kind: "transport", error}` otherwise, then stop.
2. For `SseFrame` call `onSseFrame`. Skip raw frames unless enabled.
3. Apply JavaScript `trim()` to data and skip empty results.
4. For an exact `[DONE]` match, yield `{type: "done"}` and continue reading. Each protocol decides when to stop.
5. Parse the trimmed text with `parseJSONWithRawNumbers`.
6. If parsing succeeds and produces a JSON object, yield `sse-json` or `sse-raw`. `frame` is the original frame with untrimmed `data`.

Stop on parse failure or a non-object result. If the signal is aborted, yield `aborted`. Otherwise yield the appropriate error below.

| Case | `message` | `raw` | `cause` |
|---|---|---|---|
| JSON syntax error | `Malformed upstream <protocol> SSE JSON<ctx>: <full trimmed data>` | Trimmed data | Parser's `SyntaxError` |
| Non-object, including null, arrays and scalars | `Malformed upstream <protocol> SSE JSON<ctx>: expected JSON object` | Trimmed data | Key absent |

For `<ctx>`, use the `SseFrame` frame's `event` or, if absent, `malformedJsonEventName`. Raw frames always use `malformedJsonEventName` even if the object has `event`. A nonempty name produces ` for event "<name>"`, otherwise use the empty string. An empty event string on the frame suppresses fallback and leaves `<ctx>` empty.

Abort matters only at startup, on a failure element and on parse failure as described above. Valid frames arriving after abort still yield and normal source completion remains normal. Yielding an error, early consumer termination or a callback exception closes the source. Source exceptions propagate unchanged.

JavaScript whitespace comprises U+0009 through U+000D, U+0020, U+00A0, U+1680, U+2000 through U+200A, U+2028, U+2029, U+202F, U+205F, U+3000 and U+FEFF. It includes U+FEFF and excludes U+0085, unlike Go's `strings.TrimSpace`.

## parse-sse.ts

### parseSSEStream(body, options?)

`ParseSSEStreamOptions` accepts only an optional `signal`. Apply the same UTF-8 decoding and SSE grammar as `decodeSSEFrames` to the byte body. Yield `SseReadableFrame` directly and report failures as exceptions.

| Case | Behavior |
|---|---|
| Already aborted at startup | Cancel the body with the abort reason, await completion and end normally without reading or yielding |
| Abort during a blocked read | Immediately cancel the body with the abort reason. End iteration normally without throwing or flushing an unfinished block |
| Abort detected after read returns | Discard that read's data and stop |
| Abort while yielding frames from a chunk | Cancel the body immediately. Remaining parsed frames from the chunk can still yield, then iteration ends |
| Normal EOF | Flush the decoder, append two LFs and yield remaining frames. No further abort checks or cancel callbacks occur |
| Read failure | Propagate the error and discard any unfinished block |
| Consumer stops early | Cancel the body without a reason and await completion |

Cancel runs only once. Ignore cancellation failures triggered by abort. Propagate cancellation failures triggered by early termination to the consumer. Remove the abort listener and await cancellation at shutdown. Go should release the body and monitoring goroutine before returning.

## sse.ts

| Symbol | Result |
|---|---|
| `sseFrame(data, event?)` | Key order is `type`, `event`, `data`. Omit `event` when it is `undefined` and preserve empty strings and null. `event` is usually a string, but protocols named by `event.type` pass arbitrary JSON values, preserved as supplied |
| `sseCommentFrame(comment)` | `{type: "sse-comment", comment}` |
| `sseRawFrame(data)` | `{type: "sse-raw", data}` |
| `eventFrame(event)` | `{type: "event", event}`, storing the event by reference |
| `doneFrame()` | `{type: "done"}`, newly created each time |

`serializeSseFrame(frame)` returns a string.

- For a raw frame return `data` unchanged without a trailing newline.
- For a comment split on CRLF, CR or LF, prefix each line with `: `, join with LF and append two LFs. An empty comment produces `: ` followed by two LFs.
- For `SseFrame`, when `event` is truthy, first write `event: <String(event)>` followed by LF. Thus `5` becomes `event: 5`, `[1,2]` becomes `event: 1,2`, `[]` becomes `event: ` (empty value) and `{}` becomes `event: [object Object]`. Omit missing values, null, empty strings, `0` and `false`. If the converted text contains CR or LF, throw `Error` with message `SSE event name cannot contain CR or LF`. Raw numbers (including `0.0`) follow `README.md` and throw `TypeError`. Split data using the same line rules, prefix each line with `data: `, join with LF and append two LFs. A trailing newline produces an empty `data: ` line. Empty data produces one `data: ` line.

## media-type.ts

### parseMediaType(value)

Return null for null or `undefined`. For other inputs follow these steps.

1. Strip leading SP and HTAB.
2. Take the text before the first `;` or through the end if absent. Strip trailing SP and HTAB. Ignore parameter contents entirely. Commas are ordinary characters.
3. Convert to lowercase.
4. The result must match `token "/" token` with exactly one `/` and nonempty text on both sides. Token characters are ASCII letters, digits and ``!#$%&'*+-.^_`|~``. Return null on failure.
5. Return `ParsedMediaType` with `essence` set to the complete lowercase value and `type` and `subtype` set to the two sides of `/`.

Lowercasing uses Unicode, so U+212A (KELVIN SIGN) becomes ASCII `k` and passes validation. Other whitespace (LF, U+00A0, etc.) remains and causes a null result. Non-string input throws `TypeError`, which does not occur in normal calls.

### Predicates

All functions accept a string, null or `undefined` and return false on parse failure.

| Symbol | Condition |
|---|---|
| `mediaTypeEssence(value)` | Returns the essence or null on parse failure |
| `isMediaType(value, essence)`, local | Exact essence match |
| `hasStructuredSuffix(subtype, suffix)`, local | The subtype ends in `+<suffix>` with at least one character before `+` |
| `isParsedJsonMediaType(parsed)`, local | The essence is `application/json` or the subtype has the structured suffix `json`, regardless of top-level type |
| `isJsonMediaType(value)` | Parsing succeeds and the preceding condition holds |
| `isParsedXmlMediaType(parsed)`, local | The essence is `application/xml` or `text/xml`, or has the structured suffix `xml` |
| `isXmlMediaType(value)` | Parsing succeeds and the preceding condition holds |
| `isTextualMediaType(value)` | The type is `text`, the JSON or XML condition holds, or the essence is `application/javascript` or `application/x-www-form-urlencoded` |
| `isEventStreamMediaType(value)` | The essence is `text/event-stream` |
| `isImageMediaType(value)` | The type is `image` |
| `isMultipartFormDataMediaType(value)` | The essence is `multipart/form-data` |

Neither `application/+json` nor `application/json-seq` is JSON. `image/svg+xml` is simultaneously image, XML and textual.

## image-data-url.ts

`BASE64_DATA_URL` uses the regex `^data:([^;,]+)(?:;[^,;]*)*;base64,(.*)$` with flags `i` and `s` and without `u`. `.` matches newlines and `$` matches only the end of input. Case-insensitive matching outside `u` mode does not equate U+017F with `s`. Go's `(?i)` does, so Go needs explicit ASCII case handling or a hand-written parser.

On a match, `parseBase64ImageDataUrl(url)` calls `mediaTypeEssence` on the first group and returns `{mimeType, base64}` for images or null otherwise. `mimeType` is the lowercase essence stripped of surrounding SP/HTAB. `base64` is all text after `;base64,`, possibly empty, with no character validation. `;base64` must be the final parameter. Quotes in parameters have no special meaning and commas cause a mismatch.

`isBase64ImageDataUrl(url)`

- For a string, the previous function must return a non-null value.
- For `LazyText`, call `matchInlineDataUrlPrefix` and return true on a match with an image MIME essence. The function inspects only the first chunk, which must be inline and contain a comma. It never reads the blob. Its strict MIME token grammar means `data: image/png ;base64,` returns true as a string and false as `LazyText`.

## request-body.ts

`isLazyUploadedFile(file)` returns true if the object has a `lazyBase64` key regardless of its value.

## service-tier.ts

| Symbol | Behavior |
|---|---|
| `isFastServiceTier(tier)` | True only for tier `priority` or `fast`, case-sensitive. Null and `undefined` return false. Both spellings denote the same OpenAI accelerated tier |
| `FAST_SERVICE_TIER` | `priority`. Use this spelling to request the tier on an OpenAI-format wire |

## usage.ts

`splitInclusiveInputTokens(inputTokens, cacheReadTokens, cacheWriteTokens)` splits a cache-inclusive total into `{input, cacheRead, cacheWrite}`. `input` equals the total minus both cache counts. Missing cache counts default to zero.

`splitInclusiveOutputTokens(outputTokens, reasoningTokens)` returns `{output, reasoning}`. `output` equals the total minus reasoning, which defaults to zero when absent.

Validate each non-`undefined` value in argument order as a nonnegative safe integer. Throw `RangeError` on the first invalid value, then check the difference if validation succeeds.

| Condition | `RangeError` message |
|---|---|
| Invalid value | `<name> must be a non-negative safe integer: <value>`, with name in order `input tokens`, `cache-read tokens`, `cache-write tokens` for input and `output tokens`, `reasoning tokens` for output |
| Negative input difference | `cache token counts exceed inclusive input tokens: <input> - <cacheRead> - <cacheWrite>`, writing `0` for missing terms |
| Negative output difference | `reasoning tokens exceed inclusive output tokens: <output> - <reasoning>` |

`<value>` uses JavaScript Number-to-string formatting. Null differs from absence and is rejected with the text `null`. Both functions accept Number and reject raw number tokens.

## error.ts

### Types

| Type | Fields |
|---|---|
| `DecodedProtocolError<T>` | `error: T`, where T is the complete error body |
| `OpenAIErrorDetail` | `message: string`, `type?: string`, `code?: string or null`, `param?: string or null` with additional fields allowed |
| `OpenAIErrorDetailEx` | Adds `provider_specific_fields?: object` for internal Floway diagnostics |
| `OpenAIErrorBody`, `OpenAIErrorBodyEx` | `error` is the corresponding detail. Additional fields are allowed |
| `OpenAIErrorExtra` | `param?: string`, `code?: string or null` |
| `GoogleRpcErrorResponse` | `error: {code: number or raw number, message: string, status: string, details?: object[]}` |

### Functions

| Symbol | Behavior |
|---|---|
| `isOpenAIErrorBody(value)` | A JSON object with `error` a JSON object and `error.message` a string (possibly empty). Other fields are unchecked |
| `decodeOpenAIError(body)` | If the body's `kind` is `json` and the preceding condition holds, return `{error: body.value}` with error referencing the input object. Otherwise return null. A `text` body returns null even with JSON content |
| `openaiErrorBody(message, type?, extra?)` | Return `{error: {message, type, param?, code?}}` in this key order. type defaults to `invalid_request_error`. Omit `param` and `code` when `undefined`. Preserve null code and empty strings |
| `GOOGLE_RPC_HTTP_ERROR_STATUSES`, local | See table below |
| `googleRpcStatusForHttpStatus(status)` | Look up in the table and return `undefined` for unlisted entries |
| `googleRpcHttpStatusCode(status)` | Return the result of `readSafeJsonInteger` if it is an integer from 400 through 599 inclusive, otherwise return 500 |

| HTTP | RPC status | HTTP | RPC status |
|---|---|---|---|
| 400 | `INVALID_ARGUMENT` | 429 | `RESOURCE_EXHAUSTED` |
| 401 | `UNAUTHENTICATED` | 500 | `INTERNAL` |
| 403 | `PERMISSION_DENIED` | 501 | `UNIMPLEMENTED` |
| 404 | `NOT_FOUND` | 502 | `UNAVAILABLE` |
| 408 | `DEADLINE_EXCEEDED` | 503 | `UNAVAILABLE` |
| 409 | `ABORTED` | 504 | `DEADLINE_EXCEEDED` |

## openai-stream.ts

`openaiErrorPayloadMessage(value)` extracts error text from a chunk or returns null if absent.

1. Return null if value is not a JSON object.
2. If `error` is a string, return it if nonempty or null otherwise.
3. Return null if `error` is not a JSON object.
4. Otherwise use `error.message` as the message if it is a string, even if empty. Otherwise use compact JSON for the entire `error` object, preserving raw number text. If `error.type` is a nonempty string, prepend `<type>: `.

`isOpenAIUsageOnlyEventShape(event)` detects usage-only chunks. All these conditions must hold.

1. The event is a non-null object.
2. `usage` is present and non-null. Other values including `0` and `false` count as present.
3. `choices` is an Array. An empty Array immediately returns true.
4. Every choice is a placeholder. It must be a non-null object. `text` cannot be a nonempty string. `finish_reason` must be missing, null or empty string. `delta` must be missing, null or an object with no own keys.

`delta: {"content": null}` has a key and therefore fails the placeholder test. Non-string `text` has no effect. Empty arrays also pass as choices or deltas. JavaScript treats raw number tokens as objects, so `choices: [1.0]` returns true, `choices: [1]` returns false and `delta: 1.0` returns false.

## reassemble-extras.ts

### captureExtras(source, knownKeys, into)

Enumerate the own keys of `source` in order and accumulate fields outside `knownKeys` into `into`. This mutates `into` and leaves `source` and its nested objects unchanged. Values initially stored share references.

The local `accumulate(acc, key, value)` implements accumulation using the first matching rule in order.

| New value | Existing value | Result |
|---|---|---|
| null or `undefined` | Any | Unchanged |
| string | string | Concatenate |
| Array containing only JSON objects, including an empty Array | Same | Unchanged for an empty incoming array, otherwise `mergeObjectArrays` |
| JSON object | JSON object | Shallow-merge with incoming keys taking precedence, including null members. Existing keys retain their positions and new keys append |
| Other combinations | Any or absent | Replace with incoming value |

Callers must list stable string fields repeated in every chunk in `knownKeys` to avoid repeated concatenation.

### Remaining local functions

| Symbol | Behavior |
|---|---|
| `isPlainObjectArray(value)` | An Array with every element satisfying `isJsonObject`. True for an empty Array |
| `readArrayItemIndex(value)` | Return the result of `readSafeJsonInteger` if it is a nonnegative integer, otherwise `undefined`. `0.0` and `0` denote the same index |
| `setOwnProperty(target, key, value)` | Write an own enumerable property. Explicitly define an own property for `__proto__` to preserve it as ordinary data. Go ordered objects can treat it as an ordinary key |
| `mergeObjectEntry(target, incoming)` | Merge each key into target. Skip `index`, concatenate pairs of strings, shallow-merge JSON objects, replace other non-null values and ignore null and `undefined`. Replace nested arrays wholesale without merging by index |
| `mergeObjectArrays(existing, incoming)` | See below |

`mergeObjectArrays` processes each element of existing followed by incoming. Group by index when the own `index` is valid. Shallow-copy the first item in each group and merge subsequent items with `mergeObjectEntry`. Shallow-copy items with missing or invalid indices into an unindexed list. Return groups in ascending index order followed by unindexed items in arrival order, packed without gaps.

Store the first chunk's Array unchanged, preserving order and duplicate indices. Group all entries only when a second nonempty Array arrives. Shallow copies protect source chunks from subsequent merges.

## Platform differences

- Enumerate array index keys first in ascending order, then other keys in insertion order. This affects `captureExtras` and all `JSON.stringify` output.
- `JSON.stringify` preserves raw number text, emits `\udXXX` for lone surrogates and leaves `<`, `>`, `&`, U+2028 and U+2029 unescaped. Go's `encoding/json` defaults differ.
- See the corresponding sections for the `trim()` whitespace set, WHATWG UTF-8 replacement rules and case-insensitive regex matching.

## Spill schemas

The [stream parser](libs-json.md#streaming-json-parser) admits `TextValue` at these exact string leaves. Each row names a public constant without its `_SPILL_SCHEMA` suffix. Braces denote alternatives and `[]` consumes one array element. Sibling discriminants, role and key order have no effect. Function arguments, metadata, IDs and `encrypted_content` remain eager.

| Root | Paths |
|---|---|
| `OPENAI_RESPONSES_ITEM` | `content`, `output`, `output.image_url`, `input`, `summary[].text`, `results[].text`, `tools[].input_image_mask.image_url`, `code`, `result`, `revised_prompt`, `outputs[].{logs,url}`, `operation.diff`, `error`, `{content,output}[].{text,refusal,image_url,file_data,file_url,audio_url}`, `output[].{stdout,stderr}` |
| `OPENAI_RESPONSES_PAYLOAD` | `instructions`, `input`, `tools[].input_image_mask.image_url` and all item paths beneath `input[]` |
| `OPENAI_CHAT_COMPLETIONS_PAYLOAD` | `prediction.content`, `prediction.content[].text`, `messages[].{content,refusal,reasoning,reasoning_text,reasoning_content,tool_calls[].custom.input}`, `messages[].content[].{text,refusal,image_url.url,input_audio.data,file.file_data}` |
| `OPENAI_IMAGES_EDITS_PAYLOAD` | `images[].image_url`, `mask.image_url` |
| `GEMINI_GENERATE_CONTENT_PAYLOAD` | Under `contents[].parts[]` and `systemInstruction.parts[]`, allow `text`, `inlineData.data`, `fileData.fileUri`, `functionResponse.parts[].inlineData.data` |
| `GEMINI_COUNT_TOKENS_PAYLOAD` | Generate Content paths under `generateContentRequest` plus only the `contents[].parts[]` paths at root |
| `ANTHROPIC_MESSAGES_PAYLOAD` | `system`, `system[].text`, `messages[].content`. For B = `messages[].content[]` and R = `B.content[]`, allow `B.{text,thinking,content}`, `R.{text,content[].text}` and `{B,R}.source.{data,url,content,content[].text,content[].source.data,content[].source.url}` |
