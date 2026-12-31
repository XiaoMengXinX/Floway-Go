# Floway-Go architecture

Floway-Go is a clean-room implementation of the server in [Menci/Floway at `2bee5e76`](https://github.com/Menci/Floway/commit/2bee5e76ba2d8bb149f3b35cc4e2414f0cae98b6). The target is the standalone Node deployment. The Go server reports the same `node` runtime kind. Cloudflare Workers is outside the scope of this port.

The [configuration guide](configuration.md) covers deployment. The [behavior specifications](spec/README.md) describe the reference contract. The [asset manifest](../web/release.json) pins the Dashboard and Plugin SDK to the same upstream commit. [Compatibility notes](known-quirks.md) distinguish differences in the Go runtime from behavior shared with the reference.

## Request flow

1. [The entry point](../cmd/floway) starts [the server](../internal/server). Startup binds platform services, opens SQLite, applies migrations and loads the plugin registry before listening.
2. [The application](../internal/gateway/app) mounts the control plane for administration and the data plane for model requests. [Route contracts](../internal/gateway/contracts/paths.go) define the public model endpoints. The Dashboard and Plugin SDK share a disk or embedded file tree by default. Either can use an explicit directory.
3. [Data-plane routes](../internal/gateway/dataplane) compose stages for request handling, model selection, dispatch, metering and response streaming. Stages pass keyed request and response records. Typed accessors let native Go stages share this interface with JavaScript plugins.
4. [Upstream drivers](../internal/upstreams) handle provider-specific configuration, credentials, model discovery and requests. The translation layer converts requests and events between protocols when required. The HTTP and WebSocket hosts deliver the result and manage stream cancellation.

## Package map

| Reference area | Go packages |
|---|---|
| `platforms/node` | `cmd/floway`, `internal/server` |
| `gateway` | `internal/gateway/{app,controlplane,dataplane,repo,plugins,...}` |
| `upstreams/core` | `internal/upstreams/core` and its `shared` and `controlplane` subpackages |
| Provider drivers | `internal/upstreams/{azure,chatgpt,claudecode,copilot,custom,kimicode,ollama,vertex}` |
| Protocols and translation | `internal/protocols` and `internal/translate`, including the shared intermediate representation in `internal/translate/ir` |
| HTTP, proxies and platform interfaces | `internal/httpx`, `internal/proxy`, `internal/platform` |
| Pipeline execution | `internal/pipeline` |
| JSON, hashing and pricing | `internal/jsonx`, `internal/polyhash`, `internal/pricing` |

### Upstream client identity

ChatGPT, Copilot and Claude Code keep client versions, editor and device identifiers, OAuth client IDs and header values in each driver's `identity.go`. The provider specifications describe when each value appears on the wire.

## Values and control flow

- Open-ended JSON payloads use `*jsonx.Object` and `*jsonx.Array` to preserve unknown fields. Gateway-owned records generally use Go structs. Object enumeration visits array-index keys in ascending order, then other string keys in insertion order.
- `nil` represents JSON `null`. Serialization omits object properties with an `undefined` value. Use `Object.Define` and `Get` when an explicitly undefined property has to remain distinct from a missing property. Tests can use `Case.JSArg` for this distinction.
- `jsonx.Number` retains numeric tokens that cannot round-trip through a JavaScript number. Ordinary numbers use JavaScript formatting. `jsonx.LazyText` represents large text values.
- Strings use UTF-8 with WTF-8 for lone surrogates. Use the `jsonx` UTF-16 helpers for JavaScript indexing, slicing, string length and ordering. [Zod string limits](spec/zod-behavior.md#string) count Unicode code points.
- Asynchronous operations typically take a `context.Context`. Cancellation reasons travel through `context.Cause`. Async iterables generally use `iter.Seq2[T, error]` and byte streams use `io.ReadCloser`. A non-nil iterator error terminates the sequence.
- Go errors represent thrown values. Typed errors preserve distinctions visible to callers through `errors.As`. Tests compare observable messages. Stack traces come from the local runtime. Clocks, randomness and ID generators can be injected where the contract requires deterministic behavior.

## Runtime services

**Dashboard assets.** The [asset builder](../tools/webassets) verifies a cached distribution or extracts the pinned layers from the public upstream image. The [embedded build](../web/embed.go) reads the same files through `embed.FS` and uses the release timestamp and per-file content digests for cache validation. For Docker, the builder writes a private manifest and Brotli files outside the public directory. The [Docker build](../Dockerfile) links the manifest digest into the binary. On a Brotli cache miss, the server looks up the source file by content hash and verifies the compressed bytes before caching them. A missing or mismatched entry falls back to runtime compression. Both paths use the same response headers and cache limits.

**Storage.** `modernc.org/sqlite` runs with a single connection and foreign keys enabled. Release rows, connections and transactions before reusing the pool. The [driver](../internal/gateway/repo/sqldb/connection.go) caches up to 12 idle statements per connection across parameterized reads and single-statement INSERTs and UPDATEs. API key authentication leases one connection for the key, user and settings lookups. Each request reads the current values. Reentrant operation hooks use the pool between lookups. The driver resets each statement and clears its bindings before reuse. The migration runner records applied files in `_migrations`. File contents, including plugin archives, live in the file store. Back up both stores together.

**Concurrent access.** The native SQLite [performance store](../internal/gateway/repo/performance.go) reads summaries and histogram buckets from one snapshot during export. Clearing performance data deletes both sets of rows in one transaction. The [access record store](../internal/gateway/repo/access_records.go) holds the same connection from the sort order check through the write in `Save` and `Replace`. This prevents another request from claiming the same position between those steps.

**Metering.** The [write queue](../internal/gateway/repo/record_queue.go) groups background usage, performance and API key timestamp writes. After an idle period it waits 1 ms for related writes. Under sustained load it spaces batch starts 20 ms apart to give reads time on the same connection. The wait holds no database connection and includes time spent executing the previous batch. Incoming writes cannot extend the deadline. Each caller waits for its own result, though the HTTP response can finish before the transaction commits. The interval controls batching only. Lock contention and disk I/O can add further delay. After a confirmed rollback, workers retry their writes independently to isolate the failure. An uncertain commit is never replayed. Cancellable calls, in-memory databases and SQLite URI filenames use independent writes.

**Large requests.** For multipart requests and JSON routes with a spill schema, the HTTP host checks the site setting `offload_large_request_fields` when the declared or observed body size reaches 4 MiB. The setting defaults to off for the standalone server. When enabled, the parser can store eligible JSON strings of at least 128 KiB in a temporary pack. It measures the decoded string in UTF-8 bytes. [Multipart parsing](spec/gateway-multipart.md) streams binary parts of at least 128 KiB into the pack when offloading is enabled. The pack stays available until background work and dump capture finish. Responses WebSocket connections retain packs referenced by later turns. [Session resolution](spec/gateway-data-plane-responses-session.md#44-runopenairesponseswebsocketturn) backfills or refreshes history when durable writes are enabled. The subsequent expiry check closes the connection if the hydrated input references a pack at least three hours old.

**Client disconnects.** The default policy cancels an upstream attempt. With [onClientDisconnect](spec/gateway-disconnect.md) set to `complete`, an eligible in-flight attempt can finish in the background for up to ten minutes. Metering and dump capture follow the retained attempt.

**Plugins.** The [plugin manager](spec/gateway-plugins-manager.md) validates epoch 2 archives and coordinates six server drivers. They register upstreams, model catalog contributions, custom model metadata, pipeline stages, control routes and scheduled jobs. The Dashboard renders panel contributions. Plugin KV and file writes become available on activation. Scheduled jobs claim five-minute locks in SQLite. The [host](../internal/gateway/plugins/host/host.go) creates a QuickJS realm with `modernc.org/quickjs` when it loads the first server plugin. All server plugins in the process share that realm and its gateway modules and Web APIs. The host [embeds the SDK versions of Zod and Hono](../internal/gateway/plugins/host/third_party/README.md), including `hono/client`, plus `@hono/zod-validator` and `urlpattern-polyfill`. Node is only needed to regenerate these bundles. Built-in provider drivers run directly in Go. The browser runs web entries. `internal/jsregexp` uses QuickJS for JavaScript regular expressions.

**Networking.** The direct fetch path controls request header order and HTTP framing. Platform sockets use `httpx.StartNodeTLS` with `crypto/tls`. The separate userspace path uses uTLS to configure the ClientHello. The trust store uses embedded Mozilla roots plus certificates supplied through `NODE_EXTRA_CA_CERTS`. See [TLS identity checks](spec/libs-http-tls.md).

**Images.** The server reads the first frame, scales down with Lanczos3 when requested, converts to sRGB and encodes WebP at quality 82. It uses goimgtools, gav1d for AVIF and a JPEG-in-TIFF path for shared tables and strips. Outputs up to 16,384 pixels use the Go port of libwebp. Larger outputs use the context-aware go-webp/v2 encoder. Cache keys incorporate the source digest, dimensions and quality.

**Compression.** The server uses Go implementations of gzip, zlib, Brotli and zstd. For whole-buffer gzip inputs up to 32 bytes, it chooses a stored or fixed Huffman block. Responses storage records the SHA-256 digest of the compressed bytes. The reader validates the descriptor format and decompresses the payload without recomputing that digest.

## Verification

From the repository root, run the checks independently.

```sh
go run ./tools/parity
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 python3 .github/scripts/check_tests.py
```

[Parity tables](parity/) map upstream symbols to Go declarations. `go_symbol` contains one or more comma-separated names such as `httpx.AbortReason` or `package.Type.Method`. A row with no Go declaration requires a `note` explaining where the behavior lives. Pass a table name without the extension, such as `libs-http`, to check one module. This checks declaration coverage only.

The tests exercise package interfaces with [golden vectors](spec/README.md#golden-vectors) and focused regressions. The [CI test runner](../.github/scripts/check_tests.py) compares failures with the [known differences](known-quirks.md#strict-vector-comparisons). Matching failures produce warnings. New or changed failures block publication. Run `go test -count=1 ./...` to see the raw failures and a nonzero exit status while those differences remain. For concurrent changes, run the relevant package tests with `-race` on a supported host with cgo enabled.

The [gateway benchmarks](benchmarks.md) measure throughput, full-response latency and process memory with a simulated upstream.

The [MIT license](../LICENSE) retains the upstream copyright. [NOTICE](../NOTICE) lists third-party attributions.
