# Compatibility notes

The reference is [Menci/Floway at `124b5fcb`](https://github.com/Menci/Floway/commit/124b5fcb717f04a48eddc1b1dac781c63a4bac5b). These notes separate observable differences in the Go port from known behaviors in that reference.

## Local compatibility patches

- Chat Completions [stream reassembly](spec/libs-protocols-openai-chat-completions.md#4-reassemblets) treats a null `delta.function_call` as absent. The `function_call null` vector now expects a completed message. The original reference raises a TypeError.
- [Messages to Chat Completions](spec/libs-translate-anthropic-messages.md#2-source-entry-point) accepts tool additions and removals in system messages. Other translation routes retain their existing validation.

## Pending target compatibility constraint

- Chat Completions' disabled round-trip sidecar mode omits raw provider-bound
  opaque or redacted reasoning data (including malformed protected carriers)
  without rewriting unrelated stream frames. Existing signed affinity validation
  remains unchanged; the new `thinking_blocks` encrypted-carrier domain is
  distinct from `reasoning_details` and `reasoning_opaque`.

## Strict vector comparisons

The 2026-12-30 replay on macOS arm64 with Go 1.27.4 matched 55,769 of 55,780 distinct golden cases for `124b5fcb`, including the local expectations above. The eleven failing cases below retain the reference expectations. They cause `go test ./...` to return a nonzero status. The count covers [recorded inputs](spec/README.md#golden-vectors) only.

| Package | Cases | Observable difference |
|---|---:|---|
| `internal/gateway/plugins/host` | 3 | QuickJS and V8 produce different error messages, including the TypeError when a plugin tries to construct `VerifiedBlobError` from the current platform exports. Deep recursion raises `InternalError` in QuickJS and `RangeError` in V8. |
| `internal/gateway/app` | 1 | A missing plugin export produces `not a function` in QuickJS and `nope is not a function` in V8 for the recorded call. |
| `internal/server` | 2 | The zstd frames differ byte for byte. Both decompress to the same input. |
| `internal/server` | 3 | CMYK JPEG, Display P3 and SVG inputs produce WebP images with some different pixel values. |
| `internal/server` | 2 | Both runtimes reject the damaged JPEG and HEIC header samples. The diagnostics differ. |

[CI](../.github/workflows/ci.yml) runs the full suite with `CGO_ENABLED=0 python3 .github/scripts/check_tests.py`. The [baseline](../.github/scripts/known-failures.json) pairs each failing test with the SHA-256 of its Go assertion diagnostics, including the expected and actual values. Source locations are stripped before hashing. A match produces a warning. New failures, changed diagnostics and missing or skipped tests from the baseline block publication. A passing case produces a notice to remove its entry. Review the underlying behavior before changing a fingerprint. Keep the original assertions in the tests.

## Other runtime differences

- **Plugins.** QuickJS provides the [plugin host](spec/gateway-plugins-host.md) and selected Web APIs. Plugins that depend on Node-specific APIs, WebAssembly memory, table or global constructors, or the full SubtleCrypto, Performance and Navigator interfaces need separate testing. The host supports `ArrayBuffer` transfer in `structuredClone`. A cloned view over a resizable buffer can keep its initial length when the buffer grows. Other transferables, stream backpressure, BYOB readers and complex `URLPattern` expressions can behave differently. Timer handles track their reference state within the plugin. They do not control the lifetime of the gateway process. The host processes compression streams incrementally. If a gzip input chunk ends inside a DEFLATE block, a read may wait for more input even when Node already returns a prefix. In QuickJS, a break from a `for await...of` loop can finish before the iterator’s asynchronous `return()` settles. Await `return()` explicitly when the caller needs to observe a cleanup failure. An async cleanup after a terminal stream error may finish after the gateway returns the error.
- **SQLite.** The current Go driver embeds SQLite 3.54.1. The reference Node runtime used 3.55.0. `sqlite_version()` exposes the difference. Extension support and uncommon SQL inputs may vary. The repository stores IDs as signed 64-bit integers. Imported IDs outside that range can pass numeric validation and fail during the write. Reading integers beyond JavaScript's safe range can raise `RangeError`.
- **JSON.** Go uses iterative traversal or explicit depth limits for large lazy values. V8 stack limits vary with the call site and JIT state, so extremely deep input can fail at a different depth.
- **HTTP and TLS.** Malformed gzip streams may produce different inner diagnostics from Node zlib. On the platform socket path, Go's `crypto/tls` applies the configured cipher suite list only to TLS versions before 1.3. Trust roots come from the embedded Mozilla bundle and optional extra CAs. See [TLS](spec/libs-http-tls.md).
- **Scheduling.** The SQLite session store writes synchronously during login. If a write blocks, the gateway waits for it. An asynchronous adapter in the reference can surface a preference-read error first. Concurrent registry updates can also invoke the same listener concurrently in Go.
- **Dump storage.** Go returns a staging error if SQLite cannot register a spill file. The reference stream may stall in this case. Calling the internal writer's `Finish` twice after a successful write returns the same result in Go. The reference can return a zero-filled buffer on the second call.

## Behavior inherited from the reference

The following cases are part of the reference behavior. Review the corresponding specifications and vectors before changing them. In particular, treat control-plane usage errors as sensitive and review the [proxy limitations](spec/libs-proxy.md#reference-defects) before relying on a proxy.

| Area | Behavior |
|---|---|
| Anthropic event writer | A block closed while output is blocked emits no `content_block_stop`. |
| Gemini target | A stream stops with `Expected a JSON object` when the upstream returns `functionCall.args: null`. |
| Anthropic to Anthropic | Tool input truncated by `max_tokens` raises `SyntaxError`. No public route uses this composition. |
| Responses item storage | Inserting an item with a raw number such as `1.0` can report an ID conflict after the row has been written. |
| `querySlices` | `dimension: 'none'` with `includeTotals: true` doubles the count. The control plane does not use this combination. |
| `canonicalizeStoredJson` | A raw number becomes `{"rawJSON": …}`. |
| Migration `0062` | Shifting the decimal point to the significant-digit boundary adds an extra `0`. |
| Migration `0100` | `authStyle: "none"` retains `apiKey`. |
| Chat Completions to Responses | Text after a tool call that never received an ID ends the stream with `Responses output snapshot requires a terminal status`. |
| Responses custom tools | A `null` custom input becomes the text `null`. |
| Chat Completions assistant messages | An empty content array drops the refusal. |
| Kimi Code `/usage` | A control-plane 502 error can echo the API key in its message. The separate `accountError` field matches the stored key exactly and can miss an echo if trailing whitespace was trimmed. |
| REALITY authentication (D1) | TLS 1.2 negotiation or a missing server certificate can still count as success, exposing the VLESS UUID to the peer. |
| REALITY signatures (D2) | Ed25519 CertificateVerify is rejected. |
| REALITY authentication failure (D3) | A server flight in one chunk can raise a raw `TypeError`, interrupt fallback and leave backoff unrecorded. |
| SOCKS5 (D4) | A CONNECT reply carrying subsequent data can hang indefinitely. |
| Proxy timeout (D5) | The dial deadline does not cover the wait for the proxy reply. |
| Plain HTTP over SOCKS5 or HTTP CONNECT (D6) | The proxy socket stays open after each successful request. |
| HTTPS or VLESS proxy addressed by IP (D7) | The connection fails with `tcp-connect`. |
