# gateway/dump

Request dumps collect data while a request runs, write it to SQLite and files on completion, support queries within the API key's retention period, and push new records to the dashboard. The corresponding Go package is `internal/gateway/dump`.

See [gateway-contracts-dump.md](gateway-contracts-dump.md) for types and Zod schemas, `gateway-repo-migrations*.md` and [gateway-repo-responses.md](gateway-repo-responses.md) for tables, triggers, and file collection, [gateway-scheduled.md](gateway-scheduled.md) for cleanup scheduling, and [gateway-runtime.md](gateway-runtime.md#1-vectors) for shared vector markers.

Contents [1. Vectors](#1-vectors), [2. Data flow](#2-data-flow), [3. accumulator.ts](#3-accumulatorts), [4. http-capture.ts](#4-http-capturets), [5. dump-store.ts](#5-dump-storets), [6. Stored capture documents](#6-stored-capture-documents), [7. record-wire.ts](#7-record-wirets), [8. wire.ts](#8-wirets), [9. storage-codec.ts and codec.ts](#9-storage-codects-and-codects), [10. stream.ts](#10-streamts), [11. ulid.ts](#11-ulidts), [12. registry.ts and broker.ts](#12-registryts-and-brokerts)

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
| `stream` | Check chunk lengths or contents |
| `storageCodec`, `dumpCodec` | Ordinary functions |
| `storedCapture` | Compare the stored JSON document string and the exact rendered output in `opened` |
| `httpCapture` | `args[0]` supplies requests for successive `capture()` calls. `args[1]` uses `[request index, recorder method, arguments]`. `stream` denotes a streaming request body and `{error}` a read failure. Zero the original buffer after `recordChunk`. Error text consists of `<stack>` plus the first stack line |
| `accumulator` | Feed `request.bytes` to the request writer. Call `fail` for a request stream error and `finish` otherwise. `ops` calls the named methods in order. `advance` advances the clock, `capture` creates an exchange, and `respond` takes `[exchange index, status, body]` to record and finish a response. Then pass `response` to `writeCaptured`. `trace` lists store, broker, and repo calls with bodies expanded to `{byteLength, bytes}`. For `failed` and `error`, argument `{error: m}` represents `Error(m)` |
| `FileDumpStore` | Scenarios follow [gateway-repo.md](gateway-repo.md) for `setup`, `after`, and `filesAfter`. A `now` step changes the clock. `failFiles` fails the specified file operations. Supply bytes directly in the `put` record. `files` records file operations for the step and `uuids` lists UUIDs in consumption order. `{"$gunzip": bytes}` represents decompressed file contents |

IDs in `accumulator` depend on process-wide ULID state (incrementing within the same millisecond). The first uses `random` and each subsequent ID increments by 1. When running cases independently, compare only the timestamp and format.

## 2. Data flow

When the API key's `dumpRetentionSeconds` is null, skip accumulator creation and incur no dump overhead. Otherwise follow this sequence.

```
Request arrives ─► assign a ULID and open a spill session
During execution ─► capture inbound bytes, upstream exchanges, events, usage and errors
Response ends ─► drain background work and finalize HTTP capture
              ─► store the record, publish metadata and discard unadopted files
```

Each request and blob writer tracks uncompressed length and strict UTF-8 validity across writes, including an incomplete tail at EOF. It ignores empty chunks and writes after termination. Whole-buffer helpers feed slices of at most 64 KiB. Streaming helpers take ownership of a reader, wait for each write, abort on error and release the reader on exit. A failed uploader wakes a blocked producer. Finish returns memory bytes or waits for the active upload to close. Abort drops buffered chunks and waits for the sink to settle. Finish after abort yields empty memory bytes with the tracked encoding.

The spill threshold applies to each body separately. Capture preserves all bytes. Client SSE chunks, event lists and queued response writes can still grow with the request. Archive errors are logged and propagated to the background scheduler.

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

`DumpAccumulator(apiKey, request, startedAt, bindings?)` generates a ULID from `startedAt` and calls `store.createSession(keyId, recordId, startedAt)`. `DumpRequestSnapshot` contains method, path and original header pairs. Both HTTP and WebSocket start with empty request bytes, length zero and null stream error.

`beginRequestBody(contentType)` opens one writer with the original Content-Type or an empty string. For JSON and multipart, count each nonempty chunk and await its write before parsing. Capture the full wire body including the preamble, part headers, boundaries, epilogue and remaining bytes after a syntax error. Multipart uses base64 even for ASCII input. At EOF finish capture before joining small buffers, finishing parsing or committing the inbound pack.

On a write failure, save the first error, abort the writer and keep counting incoming bytes. At EOF record the actual total. A write or finish failure surfaces when archival needs the request body, before storage or publication. On a reader failure, `fail` resets the length to zero, records `oneLineError(reason)`, aborts the active writer, discards staged files and restores empty bytes. The host continues with a missing body. Explicit `discard` waits for HTTP finalization and request capture to settle before releasing staged files. The inbound pack has its own lifetime.

`exchanges` lists upstream exchanges. `httpCapture` is the capture function supplied to the upstream layer from the internal `httpCaptureSession`.

The following methods run synchronously without I/O during execution.

| Method | Effect |
|---|---|
| `requestedModel(model)` | Sets `model` |
| `setUpstream(id)` | Sets `upstreamId` |
| `setTtftMs(ms)` | Keeps the first non-null value, including 0 |
| `markClientDisconnected()` | Sets the retained disconnect flag permanently, independently of the error |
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

### writeCaptured(response)

The argument is `{status, headers, rawCaptured, streamed?, bytes, encoding?, payloadBytes, streamError}`. Run the steps in order, throwing and stopping on the first failure.

1. Await `httpCaptureSession.finalize()`.
2. Set `completedAt = now`. Use the ID assigned at construction.
3. Use `{type: "stream", events}` for response content if frames exist. Otherwise, if bytes are nonempty or `streamError` is present, use `{type: "bytes", body}`. In all other cases use `{type: "none"}`.
4. Use `upstreamId` or, if absent, the last exchange's `upstreamId`. Resolve a non-null ID through `resolveUpstreamRef`. A deleted upstream yields null.
5. Assemble metadata as described below.
6. `buildTranslatedUpstreamView()`.
7. Await the captured request body.
8. `store.put(apiKey.id, record)`.
9. Call `broker.publish(apiKey.id, meta)`. Commit the row first so subscribers can read details immediately upon notification. Publication failures throw after the record has been saved.

After step 1 succeeds, discard unadopted staged files on exit, including failures during lookup, persistence or publication.

The host drains background work before writing or discarding the dump and releases the inbound pack afterward. A retained disconnect before response headers produces status 499, empty headers, zero payload, no raw capture, no streaming and a null stream error. An ordinary disconnect before headers discards the dump. During streaming, retained cancellation preserves the response status and captured bytes. Cancellation itself leaves the stream error null.

Metadata

| Field | Value |
|---|---|
| `clientDisconnected` | Emit true when marked and otherwise omit. Both metadata schemas accept an absent field or a boolean and reject null and explicit undefined |
| `durationMs` | `completedAt - startedAt` |
| `requestBytes`, `responseBytes` | The recorded request length and `response.payloadBytes`, respectively |
| `ttftMs` | Use the recorded value if `streamed` is strictly true, otherwise null |
| `error` | Use the first applicable value in order from `errorMeta`, request read failure `{kind: "failed", reason}`, response read failure `{kind: "failed", reason}`, and null |
| `targetApi` | The configured target protocol or null |

The record always includes `capture.exchanges`. Include `capture.response` only when `rawCaptured` is true, with value `{body, complete: streamError === null, error: streamError}`. Include `response.upstream` only when step 6 yields a result.

`buildTranslatedUpstreamView()` returns undefined and ignores recorded upstream frames when no target protocol is set. Otherwise use the first applicable case.

| Condition | Result |
|---|---|
| `upstreamApiError` present | Its status and headers. A null body yields `none`, otherwise `bytes`. Even an empty body yields `bytes` |
| Upstream frames present | Winning response status and headers (default null and `[]`), with body `stream` |
| Winning response present | Its status and headers. Reuse its blob reference or memory bytes and use `none` if empty |
| Other | undefined |

To select the winning response, use the last exchange if `upstreamId` is null. Otherwise use the last exchange for that upstream, falling back to the last exchange overall if none match. If the selected exchange lacks a response, there is no winning response.

## 4. http-capture.ts

- `errorText(error)` uses `stack` for an Error, falling back to its message, and `String` for other values. Go writes the error message and its own stack.
- `redactHeadersAtRest(headers)` replaces Secret values with `[redacted]` and leaves other values unchanged, preserving order, case, and duplicates. Secrets never reach disk. Plain string credentials persist on disk and undergo name-based redaction on read.

Capture appends each exchange in invocation order with empty request bytes, null response and null error. Use the first case-insensitive Content-Type or an empty string. Copy nonempty buffered requests before starting asynchronous blob capture. For streams, acquire the tee branch synchronously and start reading immediately.

A response head starts a fresh blob writer with the status, redacted headers, empty bytes, `complete: false` and null error. A later head replaces the response even after a terminal callback. Only the last writer contributes to the record. Ignore empty chunks and chunks before a head or after termination. Copy accepted chunks synchronously and serialize their writes in the background. Stop accepting chunks when a write failure becomes known and retain the first failure.

The first terminal callback wins. Finish marks an existing response complete. Cancel preserves partial data and records an error only for a supplied reason. Fail always records an error. Before a response head the error belongs to the exchange. After a head it belongs to the response.

Finalization takes the current pending list once and waits concurrently for requests and responses, including partial responses. After queued writes settle, finish successful writers and abort failed ones. Replace placeholders on success. A capture error fills only a missing error on the corresponding exchange or response and preserves transport completion.

## 5. dump-store.ts

### FileDumpStore

`FileDumpStore(db, files, options)` uses `spillThresholdBytes` (default 524288) for both session writers and terminal storage. The threshold applies separately to each raw body. Files use streaming gzip compression and decompression. Each allocation gets a fresh UUID, including retries for the same record. Paths have the form `dumps/v1/<keyId>/<YYYYMMDDHH>/<recordId>-<uuid>.<side>.gz`. The hour is UTC. Always open the exact key stored in the descriptor or capture document.

| Side | Owner kind | Uncompressed data |
|---|---|---|
| `req` | `dump-request` | Request bytes |
| `resp` | `dump-response` | Response bytes or a JSON event array |
| `resp.up` | `dump-response-upstream` | Capture document, standalone upstream bytes or a JSON event array |
| `blob.N` | `dump-blob` | Raw bytes of blob N |

Stage each file in `spilled_files` before upload. Use SQLite `json_array(keyId, recordId)` for descriptor owners and `json_array(keyId, recordId, N)` for blobs, with an integer index. Set `state` to `staged` and `collect_after` to the current time plus 3600000 ms.

### Session lifecycle

`createSession(keyId, recordId, startedAt)` uses the start hour. Request and blob writers buffer until a nonempty write brings the total to the threshold or above. Start the upload, flush the buffered prefix including that write, then forward chunks with backpressure. Assign zero-based indices to blobs in spill order. Aborts may leave gaps. Memory sessions keep all bytes in memory.

Finish waits for the upload and returns the raw byte length, encoding, file key and applicable index. An upload failure triggers best-effort release and propagates the original error. Discard drains all staged keys independently, including after successful storage. Only the caller that changes an unclaimed staged row to retired with `collect_after = 0` may delete its file, then delete the still-unclaimed retired row. The collector handles cleanup failures.

### Terminal write

`put(keyId, record)` allocates new descriptor files using the completion hour. Stage them together before uploading any, in request, response, upstream order.

1. Reuse a positive-length spilled request. Write nonempty memory requests to a new file. Leave empty request descriptors null.
2. Store downstream bytes only when nonempty. A stream always stores a validated event array, including an empty array. Only a `none` response has null headers. Byte descriptors include the supplied encoding or the encoding detected from the corresponding headers.
3. With a capture, always write a capture document as described in Section 6. Otherwise omit a missing or empty upstream body, write nonempty bytes or stream events, and discard standalone upstream status and headers. A nonempty spilled standalone body fails with `Standalone upstream body cannot reference a capture blob: <fileKey>`.
4. Insert the parent with `created_at = meta.completedAt` and the upstream ID or null. Insert the distinct blob rows into `dump_record_blobs` after the parent in the same SQLite transaction. The triggers adopt staged files and retire them on deletion. Duplicate records fail without replacing the winner's files. Failed writes may leave staged files for collection.

### Queries and expiry

`list(keyId, {before?, q?, failures?, limit})` returns metadata ordered by `created_at` and then `id`, both descending.

- Return visible records only.
- `before` is the last ID on the previous page. Return records following it. If the ID is absent under this key, return `[]`. An expired cursor record remains usable.
- When `failures` is true, require non-null `error`, `status >= 400` or `clientDisconnected` equal to true (SQLite JSON value 1).
- For nonempty `q`, use SQLite `lower` and `instr` for substring matching (ASCII-only case folding, no wildcards). Join `id`, path, model, current upstream name, status, and error reason or kind with spaces to form the searchable text.
- Filter before limiting. Resolve `upstream` from the current upstream table, showing the new name after a rename and null after deletion.
- Invalid metadata in any row fails the entire call with `Invalid dump record <id> metadata: …`.

`openWireStream(keyId, recordId)` returns null for an invisible record. Otherwise parse the row and return a JSON stream of `DumpRecord`.

1. Parse metadata, upstream, and the three descriptors in order. The descriptor contexts are `dump record <id> request body descriptor`, `response body descriptor`, and `upstream response body descriptor`.
2. Parse the request and any response headers before opening files.
3. For a capture, fully decompress, strictly decode UTF-8, parse and validate the JSON document, and close the file before returning. Wrap JSON and schema errors with context `dump record <id> capture`.
4. Open other files lazily as Section 7 reaches each field. Missing files fail at open with `dump body missing for key=<key>`.

`deleteExpiredBatch(keyId, now, limit)` deletes up to limit records and returns the count for `dump_records` alone. First delete expired records according to retention. If capacity remains and the key is deleted or missing or retention is null, delete up to the remaining allowance. Both statements use ascending `created_at, rowid` order and commit independently. Count with `RETURNING` or an equivalent that excludes trigger writes.

`findOldestCreatedAt(keyId)` returns the earliest `created_at` regardless of retention, or null if none exists.

## 6. Stored capture documents

The gzip payload is one UTF-8 JSON document validated against `dumpStoredCaptureSchema`. It requires `capture` and optionally includes `upstream`. Preserve exchange order and nullable responses and errors. Omit absent optional fields. A captured upstream stream contains its validated events directly.

Process each exchange request and response, then the final raw response and upstream bytes. Use each message's headers for encoding detection, with downstream headers for the final response. Each body has exactly one of these shapes.

- Inline bodies contain `encoding` and string `data`.
- References contain a nonempty `fileKey` and `encoding`. Reuse pre-spilled references. Spill memory bodies at or above the threshold in traversal order, starting one above the highest pre-spilled index across the document, or zero when none exist. Adopt shared file keys once. Equal byte content alone creates no sharing.

Migration 0123 purges earlier capture records once before the first document write. Both formats use the same descriptor discriminator.

`renderCapture()` emits compact `DumpCapture` JSON in the following key order.

```
{"exchanges":[{"upstreamId","request":{"url","method","headers","body"},"response":null or {"status","headers","body","complete","error"},"error"}],"response":{"body","complete","error"}}
```

Omit `response` when absent. `renderUpstream()` emits `{"status","headers","body"}` with body `{"type":"stream","events":…}`, `{"type":"bytes","body":…}`, or `{"type":"none"}`. Both renderers redact sensitive headers and expand every body to `{"encoding":"…","data":"…"}`. Open each referenced blob once per occurrence.

## 7. record-wire.ts

`renderDumpRecordWire(input)` streams `DumpRecord`. `emptyBody` is an empty stream. Use the following key order.

```
{"capture":…,"meta":…,"request":{"method","path","headers","body"},"response":{"status","headers","body","upstream":…}}
```

- Include `capture` only when a capture file exists.
- `meta` contains persisted fields with `upstream` last. Take `request.method`, `path`, and `response.status` from metadata.
- Emit request and response headers **unredacted** as stored because the key owner sent and received them. Redact only upstream exchange and upstream view headers.
- `request.body` is a `DumpBody`. With no body, data is an empty string and content-type still determines encoding.
- Without response headers, `response.headers` is `[]` and the body is `{"type":"none"}`. Headers without a descriptor yield empty `bytes`.
- For `upstream`, use the upstream view in the capture file if present. Otherwise a separate upstream file yields `{"status":null,"headers":[],"body":…}`. Use the stored encoding. For legacy standalone bytes without an encoding, use an empty content-type. Omit the field if neither source exists.

`renderStoredBody(body, contentType)` renders `events` as `{"type":"stream","events":<file contents>}` and everything else as `{"type":"bytes","body":<DumpBody>}`.

Close every active reader on completion, failure, or cancellation. A midstream failure delivers truncated JSON to the client.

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

`renderOpenBody(open, contentType)` uses a known encoding directly. Legacy text bodies without an encoding require a 64 KiB validation pass before rendering. Defer the rendering open until the consumer has read the encoding and data prefix. Render in slices of at most 48 KiB, carrying up to two trailing bytes across base64 slices.

Output is independent of chunk boundaries. Go can validate UTF-8 directly on bytes and stream escaped output. Memory must stay within a fixed bound.

## 9. storage-codec.ts and codec.ts

Internal helpers `parseJson(text, context, schema)` and `encodeJson(value, context, schema)` wrap any failure in `Error("Invalid <context>: <original message>")` with the original error as cause. For a non-Error cause, omit the part after the colon. Encoding applies `JSON.stringify` to the schema output in schema key order.

| Function | Schema |
|---|---|
| `encodePersistedDumpMetadata`, `decodePersistedDumpMetadata` | `persistedDumpMetadataSchema`. Remove `upstream` before encoding. Reject the `upstream` key when decoding. Preserve the absence of `ttftMs`, `targetApi` and `clientDisconnected` in older records |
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

Signal cancellation before waiting for iterator cleanup. Interrupt pending reads immediately. Check cancellation both before opening a file and when the open resolves. Close a late handle without reading it. Stop before any further open, including after an encoding probe. Detach cancellation listeners and preserve the original read error.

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

### Control-plane stream

The records and stream endpoints under `/api/dump/keys/:keyId` check key ownership and logging. The list defaults to 100 records and accepts a positive integer limit up to 200, a nonempty cursor, a trimmed query up to 200 UTF-16 units and the strings `true` or `false` for `failures`.

Subscribe before loading the latest 100 records with the same query and failure filter. The stream validates but ignores the cursor and limit. Emit a `snapshot` containing a records array followed by `appended` events containing individual metadata objects. Live filtering treats missing status as zero and uses Unicode lowercase matching on the same fields as the SQL query. The disconnect flag affects only the failure filter. A snapshot failure cancels the subscription and propagates. A subscription read failure emits an `error` event with a message. Close the subscription when the request or stream ends.
