# libs/platform: Runtime capabilities

Maps to Go package `internal/platform`. This module defines the capabilities the runtime must provide and holds process-wide singletons. The platforms/node specification describes the implementations. See [libs-platform-images.md](libs-platform-images.md) for image dimension detection.

Depends on `Fetcher`, `HttpContentDecoders`, `WebSocketUpgradeFetcher`, and `DuplexStream` from libs/http.

## 1. Vectors

See [libs-http.md](libs-http.md) for markers and `transport` conventions. The files cover the following cases.

| File | Description |
|---|---|
| `uninitialized` | Errors from all getters before initialization |
| `getEnvOptional` | `env` is the injected variable map |
| `sleep` | `args` is `[delayMs, reason]`. An `abortAfterMs` of 0 means already aborted, null means never abort |
| `throwAbort` | The argument is the abort reason. `E:x` represents `Error("x")`, as in sleep |
| `gunzipBytes` | Decompressed data and errors. For a `TypeError` with an empty message, check only whether an error occurred |
| `httpContentEncoders` | `reference` is the reference output. Only the decompressed content must match. Encoded bytes may differ |
| `verifyBlobStream` | Scenarios include source chunks, descriptor, delivered chunks, and the cancellation reason received by the source |
| `iterateReadableStream` | `locked` indicates whether the source remains locked after completion |
| `fitWithin`, `dimensionsFromBytes`, `dimensionsFromBytesMutations` | Pure functions |

## 2. Process-wide singletons

Each `init` directly overwrites the previous value and can be called repeatedly without locking. Before initialization, getters throw `Error` with the messages below.

| State variable | init | getter | Message before initialization |
|---|---|---|---|
| `_getEnv` | `initEnv(fn)` | `getEnvOptional` | `Env not initialized — call initEnv() first` |
| `externalResourceFetcher` | `initExternalResourceFetcher(f)` | `getExternalResourceFetcher()` | `External resource fetcher not initialized — call initExternalResourceFetcher() first` |
| `implementation` | `initFetch(fetcher, options?)` | `getFetch()` | `Fetch not initialized — call initFetch() first` |
| `webSocketFetcher` | As above, `options.webSocketFetch` | `getWebSocketFetch()`, undefined if omitted | As above |
| `contentDecoders` | As above, `options.decoders`, defaults to an empty map | `getHttpContentDecoders()` | As above |
| `fileStore` | `initFileStore(s)` | `getFileStore()` | `FileStore not initialized - call initFileStore() first` |
| `imageCacheStore` | `initImageCacheStore(s)` | `getImageCacheStore()` | `ImageCacheStore not initialized - call initImageCacheStore() first` |
| `_kind` | `initRuntimeKind(kind)` | `getRuntimeKind()`, either `cloudflare` or `node` | `Runtime kind not initialized — call initRuntimeKind() first` |
| `current` | `initSocketDial(impl)` | `getSocketDial()` | `SocketDial not initialized` |
| `impl` | `initTimingSafeEqual(fn)` | `timingSafeEqual(a, b)` | `TimingSafeEqual not initialized — call initTimingSafeEqual() first` |

Note the distinction between `—` and `-`. Calling `initFetch` again without options resets decoders to an empty map and `webSocketFetch` to undefined.

Go may use explicit dependency injection in place of singletons, making initialization errors unreachable. Go deployments always use kind `node` and leave `getWebSocketFetch` unset.

### getEnvOptional(name, defaultValue)

Returns the default if the variable is absent. An empty string is valid and returned unchanged. Go must use `os.LookupEnv`. Getter errors propagate unchanged.

### timingSafeEqual(a, b)

Checks initialization before comparing lengths. Unequal lengths return false without calling the underlying implementation. Go uses `crypto/subtle.ConstantTimeCompare`.

### resetSocketDialForTesting()

Clears `current` for testing only. The main entry point does not export it.

## 3. Interface

### FileStore

| Method | Meaning |
|---|---|
| `put(key, bytes)`, `putStream(key, stream)` | Write, overwriting any existing value under the same key |
| `get(key)`, `getStream(key)` | Return null if absent |
| `deleteKeys(keys)` | Delete in bulk |

### ImageCacheStore and IMAGE_CACHE_POLICY

`get(key) → bytes or null`, `put(key, bytes)`, and `sweepExpired(now)`, which deletes entries with `expires_at <= now`. `IMAGE_CACHE_POLICY` sets `ttlMs = 86400000` and `refreshIfOlderThanMs = 64800000`. A cache hit refreshes expiration only once the entry reaches the latter age threshold. The implementation belongs to platforms/node.

### SqlDatabase

| Type | Members |
|---|---|
| `SqlDatabase` | `prepare(sql)`, optional `batch(statements)` returning per-statement results, and `exec(sql)` accepting multiple statements with no specified return value |
| `SqlPreparedStatement` | `bind(...values)` returns a statement, `first()` returns the first row or null, plus `all()` and `run()` |
| `SqlResult` | `results` (array of rows), `success`, `meta.changes?` |
| `SqlBindValue` | null, number, string, or bytes. Callers must convert undefined, boolean, and bigint |

### SocketDial

`connect(host, port, {tls?, signal?})` returns a `DialedSocket` with a `readable` that reaches EOF on peer FIN independently of the write side, a `writable`, and an idempotent `close()`. When `tls` is true, host serves as both SNI and the verification name. An already aborted signal fails via `throwAbort` before opening a socket. Aborting during connection interrupts it immediately. Aborting after connection closes the socket, causing read and write errors.

`startTls(transport, TlsUpgradeOptions)` establishes TLS over an existing duplex stream.

| Field | Meaning |
|---|---|
| `host` | SNI, omitted for IP addresses. Also the default verification identity |
| `verifyHost?` | Separate verification identity |
| `alpn?` | Offered protocols in preference order |
| `insecure?` | Skip chain and name verification |
| `prefix?` | Bytes written before the handshake |
| `signal?` | Effective during and after the handshake |

The optional `shouldConnectErrorFallbackToFetch?(error)` determines whether a connection error permits fallback to runtime fetch. Node omits it.

### Other types

- `BackgroundScheduler` accepts work already in progress so it can continue after the original request ends.
- `ExternalResourceFetcher` takes `(URL, signal) → Response`.
- `ChannelCodec<T>` provides `encode(value) → string` and `decode(string) → value`.
- `ChannelBroker<T>` provides `publish(channelId, payload)`, `subscribe(channelId, signal) → async sequence`, and `closeChannel(channelId, reason)`.
- `ImageProcessor` provides `compressToWebp(bytes, target or null) → bytes`. A null target preserves the original dimensions.

## 4. channel-broker.ts

### iterateReadableStream(stream)

Converts a stream to an async iterator, acquiring the reader immediately when the iterator is created.

- Each concurrent `next()` corresponds to one read. On stream error, every pending `next()` receives that error, a behavior the built-in iterator cannot provide.
- EOF or error puts the iterator in a terminal state. Subsequent `next()` calls immediately report completion.
- The first `return(value)` cancels the source with value, waits for all pending reads to settle, releases the reader, then waits for cancellation. If cancellation fails, every `return()` fails with the same error. The result is `{done: true, value}`. A terminal iterator skips cancellation.
- Exiting the loop early cancels the source with reason undefined.

The Go equivalent is `iter.Seq2[T, error]`. Stop after an error and close the source if the consumer stops early. A single consumer has no concurrent `next()` calls, so Go needs no equivalent handling.

## 5. gzip.ts, http-content-encoders.ts

| Symbol | Behavior |
|---|---|
| `createGzipTransform()`, `createGunzipTransform()` | Streaming gzip compression and decompression, respectively |
| `bytesStream(bytes)` | Single-chunk stream |
| `collect(stream)` | Read to completion and return bytes |
| `gzipBytes(bytes)` | Compress. The reference header starts with `1f 8b 08 00`, with mtime 0 and XFL 0. The OS byte varies by platform |
| `gunzipBytes(bytes)` | Decompress. Empty input, truncation, CRC errors, non-gzip input, trailing data, and a second member all cause errors |
| `deflateBytes(bytes)` | Compress in zlib format |

Decompression errors are of type `TypeError`, with the same categories as in [libs-http.md §7](libs-http.md).

### PORTABLE_HTTP_CONTENT_ENCODERS, contentEncoders, initHttpContentEncoders, getHttpContentEncoders

The built-ins `gzip` and `deflate` are available in that order even before initialization. Each `initHttpContentEncoders(encoders, createResponse?)` merges anew from the built-in table. Replacements keep their positions and new names append at the end. Node registers `zstd` and `br`, yielding gzip, deflate, zstd, br. Omitting `createResponse` restores the default factory.

### encodedResponseFactory, defaultEncodedResponse, createEncodedResponse(bytes, init)

Builds a response from encoded bytes without re-encoding based on `content-encoding`. The default constructs a Response directly. Go can write the bytes directly.

## 6. sha256.ts, sleep.ts

`sha256Hex(bytes)` returns lowercase hex.

`sleep(delayMs, signal?)` fails immediately if already aborted. Aborting while waiting clears the timer and fails. Completion removes the listener. Unlike `signalAbortReason`, it throws the original reason without wrapping strings or other non-Error values. A null or undefined reason throws `AbortError` with message `Aborted`.

## 7. socket-dial.ts

`throwAbort(signal)` follows the rules of `signalAbortReason` in libs/http and throws directly.

`normalizeDialHost(host)` removes one character at each end only if host starts with `[` and ends with `]`. Otherwise it returns host unchanged. `[]` becomes the empty string. `[::1]:80` and a lone `[` remain unchanged.

## 8. verified-blob.ts

### VerifiedBlobError, VerifiedBlobError.constructor

`name = "VerifiedBlobError"` with only a message.

### verifyBlobStream(stream, {fileKey, byteLength, sha256})

Returns a stream that verifies data as it is read. Creation locks the source immediately and synchronously throws `TypeError` if already locked. A highWaterMark of 0 prevents read-ahead. Each pull follows these steps.

1. Read one chunk, skipping empty chunks.
2. A non-byte chunk raises `Blob stream yielded a non-Uint8Array chunk: {fileKey}`.
3. If the running total exceeds `byteLength`, raise `Blob size mismatch for {fileKey}: exceeded expected {byteLength} bytes` and withhold that chunk.
4. Update SHA-256 and deliver the original chunk.
5. At EOF, a short read raises `Blob size mismatch for {fileKey}: expected {byteLength}, got {n}`. Then compare the lowercase hex digest. A mismatch raises `Blob hash mismatch for {fileKey}`. End normally only if both checks pass.

Consumers may receive all bytes before an error and must wait for EOF before trusting the content. The errors above are of type `VerifiedBlobError`. Source errors propagate unchanged.

Steps 2 and 3 cancel the source with that error and release the lock, ignoring cancellation failures. At source EOF, release the lock without cancelling. Consumer cancellation cancels the source with the same reason, ignores any cancellation error, and produces no length error.

Go wraps `io.ReadCloser`. On verification failure, the `Read` that would return `io.EOF` returns the verification error instead. Digest comparison uses strict string equality, so uppercase hex never matches.

## 9. JavaScript platform behavior

Depends on `CompressionStream`, `DecompressionStream`, `AbortSignal.reason`, Web Streams reader semantics, and the handling of NaN by `Math.round` and `Math.min`.
