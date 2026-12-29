# gateway/contracts — Dump schemas and types

Storage and wire contracts for request dumps in `dump-schemas.ts` and `dump-types.ts`. See `zod-behavior.md` for common Zod behavior. Depends on the export from `upstreams/core/shared` named `UPSTREAM_KIND_PATTERN`.

Vectors share the directory with this module's other vectors. Each exported schema has one file. `result` is `{success, data}` or `{success, issues, errorMessage}`.

Unless noted, objects are strict, fields are required, and validation and output follow table order. `number` rejects NaN and infinities.

## dump-schemas.ts

### Errors, upstreams, and protocols

- `dumpErrorSchema` discriminates on `kind`. `upstream` and `gateway` contain only `kind`. `failed` also has `reason: string`. On discriminator mismatch, the option order is `upstream`, `gateway`, `failed`.
- `dumpUpstreamRefSchema` requires strings for `id` and `name`. `kind` must match `UPSTREAM_KIND_PATTERN` with message `Invalid upstream kind`. `hue` is a number with no range restriction.
- `dumpTargetApiSchema` is an enum of `anthropicMessages`, `geminiGenerateContent`, `openaiResponses`, `openaiChatCompletions`, `openaiImagesGenerations`, `openaiImagesEdits`.

### `dumpMetadataSchema`

| Field | Type | Description |
|---|---|---|
| `id` | string | |
| `startedAt`, `completedAt` | number | |
| `method`, `path` | string | |
| `status` | number or null | |
| `upstream` | `dumpUpstreamRefSchema` or null | |
| `model` | string or null | |
| `inputTokens`, `outputTokens` | number or null | |
| `requestBytes`, `responseBytes`, `durationMs` | number | |
| `ttftMs` | number, null, or absent | Time to first token. Unavailable for non-streaming requests, failures before the first token, warmups, and older records |
| `error` | `dumpErrorSchema` or null | |
| `targetApi` | `dumpTargetApiSchema`, null, or absent | Target protocol when protocol conversion occurs |

Missing `ttftMs` and `targetApi` remain absent from the output.

`persistedDumpMetadataSchema` uses the same schema without `upstream`. It remains strict, so inputs containing `upstream` produce an unknown-key error.

### Headers, bodies, and streams

| Schema | Rules |
|---|---|
| `dumpHeadersSchema` | Array of `[string, string]` preserving order and duplicate names |
| `dumpBodyDescriptorSchema` | `key: string`, `type: 'bytes' \| 'events' \| 'capture'` |
| `dumpProtocolFrameSchema` (internal) | Discriminated by `type`. `event` also requires `event` with unrestricted content. `done` has no other fields |
| `dumpStreamEventSchema` | `frame`, `ts: number` |
| `dumpStreamEventsSchema` | Array of the preceding schema |
| `rawBodySchema` (internal) | `encoding: 'utf8' \| 'base64'`, `data: string`. Does not validate data as base64 |
| `frameBodySchema` (internal) | `encoding` as above, `byteLength` is a nonnegative safe integer |

A missing `event` key produces `Invalid input: expected nonoptional, received undefined`.

### capture

The internal `captureSchema(bodySchema)` generates the same structure for each body type.

| Path | Type |
|---|---|
| `exchanges[]` | object |
| `exchanges[].upstreamId` | string |
| `exchanges[].request` | `url` and `method` as strings, `headers`, `body` |
| `exchanges[].response` | null or an object containing `body`, `complete: boolean`, `error: string \| null`, `status: number`, `headers` |
| `exchanges[].error` | string or null |
| `response` | Optional. When present, contains `body`, `complete`, and `error`, excluding `status` and `headers` |

- `dumpCaptureSchema` uses `rawBodySchema` for the wire representation returned to the dashboard.
- `dumpCaptureFrameSchema` describes the first line of the capture file. `capture` uses `frameBodySchema`. Optional `upstream` contains `status: number | null`, `headers`, and `body`. `body` discriminates on `type`. `stream` adds `byteLength` (a nonnegative safe integer). `bytes` adds `body` (`frameBodySchema`). `none` has no other fields. The `upstream` object itself is non-strict and strips unknown keys.

Raw bytes follow the first line in document order, with each exchange's request and response bodies first, then the final response body, then the upstream body.

`dumpBrokerFrameSchema` requires `event` to be the literal `appended` and `data` to conform to `dumpMetadataSchema`.

## dump-types.ts

The schema-inferred types are `DumpTargetApi`, `DumpCapture`, `DumpUpstreamRef`, `DumpErrorMeta`, `DumpMetadata`, and `DumpStreamEvent`. `DumpRecordId` is a string.

Write representations are for in-process use only.

| Type | Fields |
|---|---|
| `DumpWriteBody` | `byteLength` and `open()`, which returns a fresh byte stream on each call and supports repeated calls |
| `DumpWriteExchange`, `DumpWriteCapture` | Same structure as `DumpCapture` with every body replaced by `DumpWriteBody` |
| `PreparedDumpRequestBody` | `encoding: 'identity' \| 'gzip'`, `bytes`, `decodedByteLength` |
| `StoredDumpResponseBody` | `{type:'stream', events}`, `{type:'bytes', body: bytes}`, `{type:'none'}` |
| `StoredDumpUpstreamResponse` | `status: number \| null`, `headers`, `body` |
| `StoredDumpResponse` | Same as above plus optional `upstream`, present only for requests that undergo protocol conversion and obtain upstream content |
| `DumpWriteRecord` | Optional `capture`, `meta`, `request {method, path, headers, body: PreparedDumpRequestBody}`, `response: StoredDumpResponse` |

Wire representations follow.

| Type | Fields |
|---|---|
| `DumpBody` | `encoding: 'utf8' \| 'base64'`, `data` |
| `DumpResponseBody` | Same as storage, replacing byte bodies with `DumpBody` |
| `DumpUpstreamResponse` | `status`, `headers`, `body` |
| `DumpRecord` | Optional `capture: DumpCapture`, `meta`, `request {method, path, headers, body: DumpBody}`, `response {status, headers, body, upstream?}` |
