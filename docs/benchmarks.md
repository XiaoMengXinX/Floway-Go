# Gateway benchmarks

## Streaming chat on 2027-01-01

[Floway-Go `626c1fc`](https://github.com/XiaoMengXinX/Floway-Go/commit/626c1fc390ede9f2f674aa6de70e3a30001c0956) ran against the same fixtures as [Menci/Floway `d4213c62`](https://github.com/Menci/Floway/commit/d4213c62acebdc783852b89d41d097f01964391a), the upstream revision pinned in [web/release.json](../web/release.json) at that commit. Both ran on an Apple M1 Pro with macOS 27.3 arm64. Go 1.27.4 used `CGO_ENABLED=0` and `GOMAXPROCS` of 1 or 4 (1P or 4P). Node.js 26.15.1 ran in one process with its default runtime threads.

Each client sent `Hello` to `POST /v1/chat/completions` and read the entire response before starting another request. Both gateways used in-memory SQLite and a simulated Custom upstream that returned four SSE chunks followed by `[DONE]`. The request, upstream configuration and SSE fixture were byte-identical across runs. Timing covered request construction, gateway processing, response consumption and validation. It excluded network transport, TLS, disk persistence and model inference.

| Clients | Runtime | Requests/s | P50 (ms) | P99 (ms) |
|---:|---|---:|---:|---:|
| 1 | Node.js | 1,419 | 0.56 | 3.14 |
| 1 | Go 1P | 2,847 | 0.31 | 1.26 |
| 64 | Node.js | 1,422 | 42.93 | 76.02 |
| 64 | Go 4P | 4,616 | 12.09 | 40.38 |
| 256 | Node.js | 1,377 | 174.98 | 347.87 |
| 256 | Go 4P | 4,454 | 50.24 | 166.53 |

Each column reports its own median over three four-second runs. Each run started a fresh process, completed 100 sequential warmup requests, drained background work and requested garbage collection before timing. Throughput includes the time to finish outstanding requests and drain background work. All responses passed status, length, content and stream termination checks. Upstream call counts matched completions. The runtimes ran in separate batches with no CPU pinning or control over other machine activity. Latency histograms used different resolutions.

### Sustained load with 64 clients

Each gateway ran once for 60 seconds. Throughput below covers the full minute. Median RSS uses six process samples at approximately ten-second intervals. Node.js sampled `process.memoryUsage().rss` at request boundaries during the run. Go used one-second `ps` samples timed from process launch. RSS includes the runtime and test harness, with a source-based Node.js runner and a compiled Go test binary. Production memory use depends on request sizes, concurrency, persistence and loaded plugins.

| Runtime | Completed requests | Failed requests | Requests/s | Median RSS (MiB) |
|---|---:|---:|---:|---:|
| Node.js | 94,048 | 0 | 1,567 | 683.3 |
| Go 4P | 281,334 | 0 | 4,688 | 69.4 |

## Historical comparison on 2026-12-29

The following streaming, memory and JSON tests compare Floway-Go `d722303` with [Menci/Floway `44436f24`](https://github.com/Menci/Floway/commit/44436f24b20ab60ea4cb24fc394212dda6ae14d0) on an Apple M1 Pro running macOS arm64 on 2026-12-29. The Go build used Go 1.27.4 with `CGO_ENABLED=0`. The reference ran on Node.js 26.15.1.

### Streaming chat

Each client sent `Hello` to `POST /v1/chat/completions` and read the entire response before sending another request. Both gateways used an in-memory SQLite database and a simulated Custom upstream that returned four SSE chunks followed by `[DONE]`. Timing included request construction, gateway processing, response consumption and validation. It excluded network transport, TLS, disk persistence and model inference. Latency measures time to the end of the response.

| Clients | Runtime | Requests/s | P50 (ms) | P99 (ms) |
|---:|---|---:|---:|---:|
| 1 | Node.js | 1,381 | 0.60 | 3.15 |
| 1 | Go 1P | 2,600 | 0.33 | 1.43 |
| 64 | Node.js | 1,293 | 47.87 | 93.91 |
| 64 | Go 1P | 2,471 | 24.58 | 51.16 |
| 64 | Go 4P | 4,193 | 14.18 | 36.67 |
| 256 | Node.js | 1,304 | 190.05 | 332.66 |
| 256 | Go 1P | 2,271 | 95.69 | 253.75 |
| 256 | Go 4P | 3,985 | 59.17 | 151.27 |

Each row reports the median of three four-second runs. Each run started a fresh process and warmed up with 100 requests. Runs took place one at a time with the order rotated between rounds. All measured requests passed the status, length, content and stream termination checks. Upstream call counts matched completed requests.

1P and 4P mean `GOMAXPROCS=1` and `GOMAXPROCS=4`. Node.js ran as a single process with its default runtime threads. Neither process had CPU affinity restrictions. The two runtimes used separate latency histograms. Small differences can vary between runs.

### Memory under sustained load

Each gateway ran the same workload for 60 seconds with 64 clients. The table reports the median of six process RSS samples taken at ten-second intervals. The throughput figures in this table cover the full minute.

| Runtime | Completed requests | Failed requests | Requests/s | Median RSS (MiB) |
|---|---:|---:|---:|---:|
| Node.js | 93,171 | 0 | 1,553 | 689.5 |
| Go 4P | 259,380 | 0 | 4,322 | 58.2 |

Node.js reported RSS through `process.memoryUsage()`. Go used the nearest one-second `ps` sample. RSS includes the runtime and test harness. Node.js ran the source-based test environment and Go ran a compiled test binary. Production memory use depends on the deployment, workload and duration.

### JSON parsing and serialization

In a separate single-client test, each runtime parsed and re-encoded the same English chat payload, then checked the output bytes. Median time per operation over five rounds was 3.34 µs for Go 1P and 3.19 µs for Node.js at 4 KiB. At 1 MiB the times were 680.83 µs and 681.95 µs respectively. The gateway throughput advantage applies to the full request path.

## Go revision comparison on 2027-01-01

Floway-Go `36a575f` and `df97596` ran on the same Apple M1 Pro with Go 1.27.4 and `CGO_ENABLED=0`. Both used the streaming chat workload above. The two builds alternated order across three four-second rounds in fresh processes. Each column reports its own median. Allocated KiB per request divides the change in Go's `TotalAlloc` after warmup and through task drain by the number of successful requests. It includes test allocations.

| Clients | Runtime | Revision | Requests/s | P50 (ms) | P99 (ms) | KiB allocated/request |
|---:|---|---|---:|---:|---:|---:|
| 1 | Go 1P | `36a575f` | 2,495 | 0.33 | 1.51 | 189.4 |
| 1 | Go 1P | `df97596` | 2,831 | 0.31 | 1.30 | 125.5 |
| 64 | Go 4P | `36a575f` | 4,600 | 12.31 | 39.78 | 190.8 |
| 64 | Go 4P | `df97596` | 4,745 | 11.87 | 38.83 | 126.8 |
| 256 | Go 4P | `36a575f` | 4,248 | 52.24 | 176.48 | 190.7 |
| 256 | Go 4P | `df97596` | 4,573 | 49.05 | 162.62 | 126.9 |

Each build also ran once for 60 seconds with 64 clients and 4P. RSS uses the same ten-second sampling interval. All requests in both tests passed validation and upstream call counts matched.

| Revision | Completed requests | Requests/s | Median RSS (MiB) |
|---|---:|---:|---:|
| `36a575f` | 267,225 | 4,452 | 68.0 |
| `df97596` | 279,984 | 4,665 | 68.3 |

This earlier Go-only comparison used a separate batch of runs. Compare revisions within each batch to limit the effect of changes in machine load.
