# gateway/dump

Request dumps collect data while a request runs, write it to SQLite and files on completion, support queries within the API key's retention period, and push new records to the dashboard. The corresponding Go package is `internal/gateway/dump`.

See [gateway-contracts-dump.md](gateway-contracts-dump.md) for types and Zod schemas, `gateway-repo-migrations*.md` and [gateway-repo-responses.md](gateway-repo-responses.md) for tables, triggers, and file collection, [gateway-scheduled.md](gateway-scheduled.md) for cleanup scheduling, and [gateway-runtime.md](gateway-runtime.md#1-vectors) for shared vector markers.

Contents [1. Vectors](#1-vectors), [2. Data flow](#2-data-flow), [3. accumulator.ts](#3-accumulatorts), [4. http-capture.ts](#4-http-capturets), [5. dump-store.ts](#5-dump-storets), [6. capture-frame.ts](#6-capture-framets), [7. record-wire.ts](#7-record-wirets), [8. wire.ts](#8-wirets), [9. storage-codec.ts and codec.ts](#9-storage-codects-and-codects), [10. stream.ts](#10-streamts), [11. ulid.ts](#11-ulidts), [12. registry.ts and broker.ts](#12-registryts-and-brokerts)

Dependencies

| Module | Symbol |
|---|---|
| `gateway/contracts` | Dump schemas and types, `isSensitiveHeader`, `REDACTED_HEADER_VALUE` (`[redacted]`), `sumInputTokenQuantities`, `outputTokenQuantity` |
| `gateway/repo` | `getRepo`, `parseUpstreamKind`, `parseUpstreamHue`, `SPILLED_FILE_STAGE_GRACE_MS` (3600000) |
| `libs/platform` | `FileStore`, `SqlDatabase`, `gzipBytes`, `createGzipTransform`, `createGunzipTransform`, `ChannelBroker`, `ChannelCodec` |
| `libs/json` | `jsonByteChunks`, `encodeJsonBody`, `encodeBase64` |
| `libs/pipeline` | `isSecret` |
| `libs/protocols/common` | `isTextualMediaType`, `ProtocolFrame` |
| `upstreams/core` | Types including `HttpCapture` and `HttpCaptureRecorder` |
| Third party | `ulid` 3.0.2 |

JavaScript behavior includes `JSON.stringify` (key order and escaping), fatal `TextDecoder` error text, UTF-16 counting, V8 `JSON.parse` errors, and `Error.stack`.

## 1. Vectors

Vectors live in `internal/gateway/dump/testdata/vectors/`.

| File | Format |
|---|---|
| `registry` | `broker` supplies the `closeChannel` failure message, null for success, or `uninitialized` for an uninitialized broker. `calls` records call arguments and `logs` lists argument lists written to stderr |
| `ulid` | Start each scenario with fresh module state. `steps[].random` lists individual random bytes in hex in read order for that call |
| `wire` | `args[0]` lists body chunks. `{"$fill": [byte, n]}` represents n identical bytes. `chunkBytes` describes output chunking solely to check the memory bound. It falls outside the contract |
| `stream` | `FramedByteReader` uses a sequence of operations. Other cases use chunk lengths or contents |
| `storageCodec`, `dumpCodec` | Ordinary functions |
| `captureFrame` | `args` contains the capture, final response content-type, upstream view, and error context. `request.declared` supplies a fabricated `byteLength`. `result` contains the first file line and subsequent bytes. `truncateBytes` counts bytes removed from the end. `opened.render` gives successive rendering results |
| `httpCapture` | `args[0]` supplies requests for successive `capture()` calls. `args[1]` uses `[request index, recorder method, arguments]`. `stream` denotes a streaming request body and `{error}` a read failure. Zero the original buffer after `recordChunk`. Error text consists of `<stack>` plus the first stack line |
| `accumulator` | `ops` calls the named methods in order. `advance` advances the clock, `capture` creates an exchange, and `respond` takes `[exchange index, status, body]` to record and finish a response. Then pass `response` to `writeCaptured`. `trace` lists store, broker, and repo calls with bodies expanded to `{byteLength, bytes}`. For `failed` and `error`, argument `{error: m}` represents `Error(m)` |
| `FileDumpStore` | Scenarios follow [gateway-repo.md](gateway-repo.md) for `setup`, `after`, and `filesAfter`. A `now` step changes the clock. `failFiles` fails the specified file operations. Supply bytes directly in the `put` record. With `identity: true` the request body bypasses `prepareRequestBody`. `files` records file operations for the step and `uuids` lists UUIDs in consumption order. `{"$gunzip": bytes}` represents decompressed file contents |

IDs in `accumulator` depend on process-wide ULID state (incrementing within the same millisecond). The first uses `random` and each subsequent ID increments by 1. When running cases independently, compare only the timestamp and format.

## 2. Data flow

When the API key's `dumpRetentionSeconds` is null, skip accumulator creation and incur no dump overhead. Otherwise follow this sequence.

```
Request arrives ─► new DumpAccumulator (start compressing the request body immediately)
During execution ─► record frames, tokens, errors. httpCapture records each upstream HTTP exchange
Response ends ─► background task waits for host background work to finish ─► writeCaptured
                 ├─ store.put registers staged files ─► write files ─► write row
                 └─ broker.publish pushes metadata
```

- Keep all collected content in memory until writing. Retain the compressed request body and keep the response body, upstream requests and responses, and frames in their original form until writing finishes.
- **No size limit** applies. Keep bodies intact and limit record counts only through retention. Only error reasons are subject to a 500-character truncation threshold.
- Log write failures without retrying or affecting the client response. See `submitDumpWrite` in [gateway-data-plane-hosts.md](gateway-data-plane-hosts.md).
- Stream reads in slices of at most 64 KiB so memory usage is independent of record size.

### Retention

Read the key's current `dump_retention_seconds` on every query. Changes therefore apply immediately to existing records.

| Timing | Rule |
|---|---|
| Visible | The key is undeleted, retention is non-null, and `created_at >= now - retention * 1000` |
| Eligible for deletion | `created_at < now - retention * 1000`, or all records if the key is deleted or missing or retention is null |
| Next cleanup | The oldest record's `created_at + retention * 1000 + 1` |

`created_at` is the completion time. Expired records become invisible before physical deletion. When a row is deleted, a trigger marks its files `retired` for deletion in the same or next maintenance tick.

## 3. accumulator.ts

### Helpers

- `oneLineError(err)` uses the message for an Error and `String` for other values. Collapse whitespace runs to a single space and trim. Above 500 code units, take the first 497 and append `…` for a total of 498.
- `resolveUpstreamRef(repo, id)` returns null for an empty ID or no result from `upstreams.getById`. Otherwise keep only `id`, `name`, `kind`, and `hue`.

### DumpAccumulator

The constructor takes `apiKey {id}`, a request snapshot `{method, path, headers, bodyByteLength, streamError}`, request body bytes, `startedAt`, and optional `{repo, dumpStore, dumpBroker}` (defaulting to process-wide instances looked up on each use through internal methods `repo()`, `store()`, and `broker()`).

Construction immediately calls `store.prepareRequestBody(requestBody)` and stores the result in `preparedRequestBody`. Any failure surfaces later in `writeCaptured`.

`exchanges` lists upstream exchanges. `httpCapture` is the capture function supplied to the upstream layer from the internal `httpCaptureSession`.

The following methods run synchronously without I/O during execution.

| Method | Effect |
|---|---|
| `requestedModel(model)` | Sets `model` |
| `setUpstream(id)` | Sets `upstreamId` |
| `setTtftMs(ms)` | Keeps the first non-null value, including 0 |
| `beginFailoverAttempt()` | Clears the upstream error marker for this attempt |
| `markUpstreamAttemptError(id)` | Sets that marker |
| `consumeFailoverAttemptUpstreamError()` | Returns and clears the marker, or returns null if absent |
| `error(kind, upstream?)` | Sets `errorMeta = {kind}` and also sets `upstreamId` if an upstream is supplied |
| `failed(reason)` | Sets `errorMeta = {kind: "failed", reason}`. Keep strings unchanged and pass other values through `oneLineError` |
| `frame(frame)` | Appends `{frame, ts: now - startedAt}` |
| `setUpstreamTargetApi(api)` | Marks the request as having undergone protocol translation |
| `upstreamFrame(frame)` | Appends the pre-translation frame in the same format as `frame` |
| `upstreamApiError({status, headers, body})` | Saves the original upstream error and copies the header list |
| `recordSentPayloadBytes(n)`, getter `sentPayloadBytes` | Tracks cumulative bytes sent |
| `success(identity, quantities)` | Sets `model` and `upstreamId` and adds tokens when quantities is non-null |

- `error` and `failed` overwrite each other. The last call wins.
- Repeated `success` calls accumulate non-null results from `sumInputTokenQuantities` and `outputTokenQuantity` separately. Each total stays null until it receives a non-null value.
- Store frames by reference without copying or serialization. Callers must leave them unchanged afterward.

The corresponding private fields are `events`, `_sentPayloadBytes`, `model`, `upstreamId`, `inputTokens`, `outputTokens`, `ttftMs`, `errorMeta`, `attemptUpstreamErrorId`, `preparedRequestBody`, `upstreamEvents`, `upstreamTargetApi`, and `upstreamApiErrorEnvelope`.

### writeCaptured(response)

The argument is `{status, headers, rawCaptured, streamed?, bytes, payloadBytes, streamError}`. Run the steps in order, throwing and stopping on the first failure.

1. Await `httpCaptureSession.finalize()`.
2. Set `completedAt = now` and `id = ulid(completedAt)`.
3. Use `{type: "stream", events}` for response content if frames exist. Otherwise, if bytes are nonempty or `streamError` is present, use `{type: "bytes", body}`. In all other cases use `{type: "none"}`.
4. Use `upstreamId` or, if absent, the last exchange's `upstreamId`. Resolve a non-null ID through `resolveUpstreamRef`. A deleted upstream yields null.
5. Assemble metadata as described below.
6. `buildTranslatedUpstreamView()`.
7. Await `preparedRequestBody`.
8. `store.put(apiKey.id, record)`.
9. Call `broker.publish(apiKey.id, meta)`. Commit the row first so subscribers can read details immediately upon notification. Publication failures throw after the record has been saved.

Metadata

| Field | Value |
|---|---|
| `durationMs` | `completedAt - startedAt` |
| `requestBytes`, `responseBytes` | The snapshot's `bodyByteLength` and `response.payloadBytes`, respectively |
| `ttftMs` | Use the recorded value if `streamed` is strictly true, otherwise null |
| `error` | Use the first applicable value in order from `errorMeta`, request read failure `{kind: "failed", reason}`, response read failure `{kind: "failed", reason}`, and null |
| `targetApi` | The configured target protocol or null |

The record always includes `capture.exchanges`. Include `capture.response` only when `rawCaptured` is true, with value `{body, complete: streamError === null, error: streamError}`. Include `response.upstream` only when step 6 yields a result.

`buildTranslatedUpstreamView()` returns undefined and ignores recorded upstream frames when no target protocol is set. Otherwise use the first applicable case.

| Condition | Result |
|---|---|
| `upstreamApiError` present | Its status and headers. A null body yields `none`, otherwise `bytes`. Even an empty body yields `bytes` |
| Upstream frames present | Winning response status and headers (default null and `[]`), with body `stream` |
| Winning response present | Its status and headers. Read the body into memory and use `none` if empty |
| Other | undefined |

To select the winning response, use the last exchange if `upstreamId` is null. Otherwise use the last exchange for that upstream, falling back to the last exchange overall if none match. If the selected exchange lacks a response, there is no winning response.

## 4. http-capture.ts

- `errorText(error)` uses `stack` for an Error, falling back to its message, and `String` for other values. Go writes the error message and its own stack.
- `redactHeadersAtRest(headers)` replaces Secret values with `[redacted]` and leaves other values unchanged, preserving order, case, and duplicates. Secrets never reach disk. Plain string credentials persist on disk and undergo name-based redaction on read.

`createHttpCapture(exchanges)` returns `{capture, finalize}`.

`capture(request)` synchronously appends an exchange and returns a recorder. The initial exchange is `{upstreamId, request: {url, method, headers, body}, response: null, error: null}`.

Request bodies

| Type | Handling |
|---|---|
| Absent | Length 0 |
| Bytes | Make a copy |
| stream | Acquire the stream synchronously, gzip while reading in the background, and keep compressed chunks in memory. The exchange body length stays 0 until `finalize` |

`finalize()` waits for all streaming request bodies to finish reading and clears the pending list. On success set the actual length. Each `open()` call returns a fresh decompression stream. On read failure discard collected content, leave the body length at 0, and write the error text to `exchange.error` if null. This leaves `finalize` itself successful.

Recorder

| Method | Behavior |
|---|---|
| `recordResponse(head)` | Sets `response` to `{status, headers, body, complete: false, error: null}`. Repeated calls replace the head and retain collected chunks. Works even after termination |
| `recordChunk(chunk)` | Copies and appends the chunk. Ignores empty chunks |
| `finish()` | Sets `complete = true` if a response exists |
| `cancel(reason?)` | Only terminates if reason is undefined. Otherwise also records the error, representing null as `null` |
| `fail(error)` | Records the error |

The first call to `finish`, `cancel`, or `fail` terminates the recorder. Ignore all subsequent calls except `recordResponse`. Write errors to `response.error` or, if there is no response, `exchange.error`.

## 5. dump-store.ts

### Constants and helpers

| Symbol | Description |
|---|---|
| `DUMP_FILE_PREFIX` | `dumps/v1/` |
| `HOUR_MS` | 3600000 |
| `hourBucket(ms)` | `YYYYMMDDHH` in UTC |
| `bodyPath(keyId, bucket, recordId, side)` | `dumps/v1/<keyId>/<bucket>/<recordId>-<random UUID>.<side>.gz` with side `req`, `resp`, or `resp.up` |
| `hydrateUpstream(row)` | Returns null if `upstream_id` or the joined name is NULL. Otherwise validate kind and hue with `parseUpstreamKind` and `parseUpstreamHue` and propagate validation errors |
| `putGzipStream`, `putRawBody`, `putJsonBody` | Compress and write to `files.putStream`. The last two return `{key, type}` |
| `putPreparedBody` | For `gzip` call `files.put` directly. For `identity` compress before writing. The descriptor type is `bytes` |
| `fetchBodyStream(files, descriptor)` | Opens and decompresses the file. A missing file throws `Error("dump body missing for key=<key>")` |

### FileDumpStore

`FileDumpStore.constructor(db, files)`.

`prepareRequestBody(body)` returns `{encoding: "gzip", bytes, decodedByteLength}`. Compress even an empty body, but skip it at write time because `decodedByteLength` is 0.

`put(keyId, record)`

1. Derive the bucket from `meta.completedAt` and generate keys for required files in request, response, upstream order.

| File | Required when | Descriptor type |
|---|---|---|
| `req` | `decodedByteLength` is nonzero | `bytes` |
| `resp` | The body is `stream` or nonempty `bytes` | `events` or `bytes` |
| `resp.up` | Always with `capture`, otherwise when the upstream body is `stream` or nonempty `bytes` | `capture`, otherwise as above |

2. If files exist, insert all `spilled_files` rows in one statement. Set `owner_kind` to `dump-request`, `dump-response`, or `dump-response-upstream`, `owner_key` to `json_array(keyId, recordId)`, `state` to `staged`, and `collect_after = now + 3600000`.
3. Write files in the same order. Validate `stream` using `validateDumpStreamEvents` with context `dump record <id> response events` before writing a JSON array. With a capture, merge the upstream view into the capture file as in Section 6 with context `dump record <id>`. For `stream` without a capture, use context `dump record <id> upstream response events`.
4. Insert into `dump_records`. Set `created_at` to `completedAt` and take `upstream_id` from metadata. `response_headers_json` is NULL for a `none` response. Encode JSON columns as in Section 9. A trigger marks the files `owned` and registers cleanup for the key.

The steps span separate transactions. Any failure propagates immediately without leaving a record row missing its files. Written or registered files remain `staged` for collection after one hour. A duplicate ID raises a SQLite UNIQUE error and leaves the original record unchanged.

`list(keyId, {before?, q?, failures?, limit})` returns metadata ordered by `created_at` and then `id`, both descending.

- Return visible records only.
- `before` is the last ID on the previous page. Return records following it. If the ID is absent under this key, return `[]`. An expired cursor record remains usable.
- When `failures` is true, require non-null `error` or `status >= 400`.
- For nonempty `q`, use SQLite `lower` and `instr` for substring matching (ASCII-only case folding, no wildcards). Join `id`, path, model, current upstream name, status, and error reason or kind with spaces to form the searchable text.
- Filter before limiting. Resolve `upstream` from the current upstream table, showing the new name after a rename and null after deletion.
- Invalid metadata in any row fails the entire call with `Invalid dump record <id> metadata: …`.

`openWireStream(keyId, recordId)` returns null for an invisible record. Otherwise parse the row and return a JSON stream of `DumpRecord`.

1. Parse metadata, upstream, and the three descriptors in order. The descriptor contexts are `dump record <id> request body descriptor`, `response body descriptor`, and `upstream response body descriptor`.
2. For a `capture` upstream descriptor, immediately open the file and parse the first line so missing files or corruption detected here surface before the response begins.
3. Parse headers with contexts `dump record <id> request headers` and `response headers`.
4. Return the stream from Section 7. Open other files only when reached. Missing files cause midstream failure.

Go must close open files on every failure path after step 2, including when the caller closes the stream without reading it.

`deleteExpiredBatch(keyId, now, limit)` deletes up to limit records and returns the count for `dump_records` alone. First delete expired records according to retention. If capacity remains and the key is deleted or missing or retention is null, delete up to the remaining allowance. Both statements use ascending `created_at, rowid` order and commit independently. Count with `RETURNING` or an equivalent that excludes trigger writes.

`findOldestCreatedAt(keyId)` returns the earliest `created_at` regardless of retention, or null if none exists.

## 6. capture-frame.ts

Before gzip, a capture file consists of a single JSON line followed by `\n` and the raw body bytes without separators. The first line follows `dumpCaptureFrameSchema` in schema key order. Write each exchange's request and response bodies in turn, then the final response, then the upstream body.

`encodeCaptureFrame(capture, responseContentType, upstream, context)`

1. Assign `{encoding, byteLength}` to each body. Determine `encoding` through `chooseBodyEncoding` using that message's content-type. This requires a full read.
2. For an upstream `stream`, validate with context `<context> upstream response events` and serialize, recording only the length in the first line. Handle `bytes` and `none` according to their types.
3. Validate the first line and throw `ZodError` on failure.
4. Return a stream. Check each body's length after writing it. A mismatch fails the stream with `Error("dump capture body is <actual> bytes but its header declares <declared>")`.

Internal names are `textEncoder`, `text`, `J` (`JSON.stringify`), `slot` (step 1), and `frameChunks` (step 4).

`openCaptureFrame(stream)` reads and validates the first line. On failure cancel the stream before rethrowing the original error, which may be `Error("dump capture frame is truncated")` for truncation, a JSON `SyntaxError`, or `ZodError`. Return `{hasUpstream, renderCapture, renderUpstream, cancel}`.

The file supports forward reads only. Run `renderCapture` to completion before `renderUpstream`, each exactly once.

`renderCapture()` emits compact `DumpCapture` JSON in the following key order.

```
{"exchanges":[{"upstreamId","request":{"url","method","headers","body"},"response":null or {"status","headers","body","complete","error"},"error"}],"response":{"body","complete","error"}}
```

Omit `response` when absent. `renderUpstream()` emits `{"status","headers","body"}` with body `{"type":"stream","events":…}`, `{"type":"bytes","body":…}`, or `{"type":"none"}`. Copy event bytes verbatim without reparsing. A missing upstream throws `Error("dump capture frame has no upstream view")`. Both renderers pass headers through `redactSensitiveHeaders`.

## 7. record-wire.ts

`renderDumpRecordWire(input)` streams `DumpRecord`. Internal names `textEncoder`, `text`, and `J` are as above. `emptyBody` is an empty stream. Use the following key order.

```
{"capture":…,"meta":…,"request":{"method","path","headers","body"},"response":{"status","headers","body","upstream":…}}
```

- Include `capture` only when a capture file exists.
- `meta` contains persisted fields with `upstream` last. Take `request.method`, `path`, and `response.status` from metadata.
- Emit request and response headers **unredacted** as stored because the key owner sent and received them. Redact only upstream exchange and upstream view headers.
- `request.body` is a `DumpBody`. With no body, data is an empty string and content-type still determines encoding.
- Without response headers, `response.headers` is `[]` and the body is `{"type":"none"}`. Headers without a descriptor yield empty `bytes`.
- For `upstream`, use the upstream view in the capture file if present. Otherwise a separate upstream file yields `{"status":null,"headers":[],"body":…}`. Treat content-type as an empty string, so bytes always use base64. Omit the field if neither source exists.

`renderStoredBody(body, contentType)` renders `events` as `{"type":"stream","events":<file contents>}` and everything else as `{"type":"bytes","body":<DumpBody>}`.

Close the capture file on completion, failure, or cancellation. A midstream failure delivers truncated JSON to the client.

## 8. wire.ts

| Symbol | Behavior |
|---|---|
| `SLICE_BYTES` | 49152, a multiple of 3 so base64 slices concatenate directly |
| `contentTypeOf(headers)` | The first `content-type` value (case-insensitive name), or an empty string if absent |
| `redactSensitiveHeaders(headers)` | When `isSensitiveHeader` matches the name, replace the value with `[redacted]`, even for empty values |

`chooseBodyEncoding(open, contentType)` checks `isTextualMediaType` on the content-type. If false, return `base64` immediately without opening the body. Otherwise read the body and return `utf8` for entirely valid UTF-8. On the first invalid byte, immediately cancel the source and return `base64`. Empty bodies yield `utf8` or `base64` according to content-type. Chunk boundaries may split characters. Preserve the BOM.

`renderBody(encoding, chunks)` emits `{"encoding":"…","data":"…"}`.

- `utf8` (`encodeUtf8Data`) escapes content according to `JSON.stringify`. Invalid bytes or a truncated final sequence fail with `TypeError("The encoded data was not valid for encoding utf-8")`.
- `base64` (`encodeBase64Data`) uses the standard alphabet with padding and encodes continuously across chunks.

`renderOpenBody(open, contentType)` selects the encoding before reopening the body for rendering, so textual bodies open twice.

Output is independent of chunk boundaries. Go can validate UTF-8 directly on bytes and stream escaped output. Memory must stay within a fixed bound.

## 9. storage-codec.ts and codec.ts

Internal helpers `parseJson(text, context, schema)` and `encodeJson(value, context, schema)` wrap any failure in `Error("Invalid <context>: <original message>")` with the original error as cause. For a non-Error cause, omit the part after the colon. Encoding applies `JSON.stringify` to the schema output in schema key order.

| Function | Schema |
|---|---|
| `encodePersistedDumpMetadata`, `decodePersistedDumpMetadata` | `persistedDumpMetadataSchema`. Remove `upstream` before encoding. Reject the `upstream` key when decoding. Preserve the absence of `ttftMs` and `targetApi` in older records |
| `encodeDumpHeaders`, `decodeDumpHeaders` | `dumpHeadersSchema` |
| `encodeDumpBodyDescriptor`, `decodeDumpBodyDescriptor` | `dumpBodyDescriptorSchema` |
| `validateDumpStreamEvents` | `dumpStreamEventsSchema`, validation only, with the same error wrapping |

`dumpCodec.encode(meta)` emits `{"event":"appended","data":<metadata>}` and throws `ZodError` directly for invalid input. `dumpCodec.decode(text)` returns data and wraps failures in `Error("Invalid dump broker frame: <original message>")`.

## 10. stream.ts

`STREAM_CHUNK_SIZE` is 65536. These streams produce data only on consumer demand without reading ahead.

| Function | Behavior |
|---|---|
| `bytesToStream(bytes)` | At most 64 KiB per read without copying |
| `chunksToStream(chunks)` | Emits chunks individually, skipping empty chunks |
| `jsonToStream(value)` | Emits the output of `jsonByteChunks` |
| `iterableToStream(source)` | Closes the iterator on cancellation |
| `readChunks(stream)` | Converts to an iterator and skips empty chunks. Cancel the source on early termination or completion, ignoring cancellation failures |
| `readStreamBytes(stream)` | Reads all bytes. On read failure cancel the source and rethrow the original error |
| `concatBytes(parts)` (internal) | Concatenates parts |

For `FramedByteReader`, `FramedByteReader.constructor(stream)` acquires the stream immediately and `pending` stores unconsumed bytes. `readLine()` returns the contents before `\n` and consumes the newline. `take(length)` streams exactly the next length bytes. `cancel()` cancels the source and ignores failures. Private method `next()` reads the next chunk. Premature end of data throws `Error("dump capture frame is truncated")`.

Go uses `bufio.Reader` and `io.LimitReader` and must convert premature EOF to the error above.

## 11. ulid.ts

`ulid(now = Date.now())` returns 26 uppercase Crockford Base32 characters, with 10 for time and 16 for randomness. `lastTimestamp` (initially -1) and `generateUlid` are process-wide state.

- The effective time is `max(now, previous timestamp)`, retaining the maximum time if the clock moves backward.
- When time advances, regenerate the random part. Draw one random byte per character and use `floor(byte / 256 * 32)`, the high 5 bits. The first generated character goes on the far right.
- When time stays the same or goes backward, increment the random part by 1 with Base32 carry.

IDs therefore increase strictly within a process. Time 0 is valid and shares its incrementing sequence with a subsequent time of 1. Only invalid time arguments trigger the errors shown in the vectors. Normal Unix millisecond values never trigger them.

Go requires locking.

## 12. registry.ts and broker.ts

`DumpBroker` is a `ChannelBroker<DumpMetadata>` with the API key ID as channel ID. `DUMP_DISABLED_REASON` is `dump retention disabled`.

| State | init | Getter when uninitialized |
|---|---|---|
| `_store` | `initDumpStore` | `getDumpStore` throws `Error("DumpStore not initialized — call initDumpStore() first")` |
| `_broker` | `initDumpBroker` | `getDumpBroker` throws `Error("DumpBroker not initialized — call initDumpBroker() first")` |

`notifyDisabledBestEffort(keyId, where)` calls `closeChannel(keyId, DUMP_DISABLED_REASON)` to end dashboard connections viewing that key. On failure log `[dump] closeChannel failed during <where>`, keyId, and the error. This function never throws. The control plane calls it after deleting a key, disabling retention, deleting a user, or importing data.

Section 5 lists `DumpListOptions` and the methods of `DumpStore` (`store-contract.ts`).

The Node broker dispatches by channel within the process. Subscriptions take effect immediately upon calling `subscribe`, so subscribing before reading the list prevents gaps. A record may appear in both sources. The client deduplicates by ID. With no subscribers, `publish` retains nothing.
