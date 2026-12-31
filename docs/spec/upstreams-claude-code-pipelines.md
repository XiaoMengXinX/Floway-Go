# upstreams/claude-code: pipeline

Covers `client-profile.ts`, `terminal-sentinel.ts`, and `pipelines/`. See [upstreams-claude-code.md](upstreams-claude-code.md) for vector formats, logs, and state and [upstreams-claude-code-auth.md](upstreams-claude-code-auth.md) for tokens.

Dependencies:

- `upstreams-core-stages.md`: `createFilterInboundHeadersStage`, `attachAnthropicBetaHeaderStage`, `createDecodeProtocolResponseStage`, `readHttpResponseStage`, `sendHttpStage`, `protocolError`, `rawError`, `transportError`, `abortedError`, `isUnauthorizedOperationResponse`, `PROTOCOL_OPS`.
- `upstreams-core-services.md` provides request recognition from section 6, `isOAuthTokenRateLimitError`, and `recordUpstreamMetrics`.
- `upstreams-core-http.md`: `formatBufferedBodySnippet`.
- `libs/protocols`: `decodeAnthropicMessagesStream`.
- `libs/pipeline` provides `defineStep`, `setHeader`, `getHeader`, `hasHeader`, `headersToPlainEntries`, and the scope's `next`, `cancel`, and `detach`.
- `libs/http`: `isFailoverTransportError`.

JavaScript behavior used here includes `JSON.stringify`, `JSON.parse`, `toLowerCase`, `Date.parse`, `Math.ceil`, the whitespace sets of `\s` and `trim`, and UTF-16 slicing.

## 1. Composition

`claudeCodeAccountSpace` declares request key `claudeCode.account` (`ClaudeCodeAccountCredential`).

`claudeCodePipelines` contains only `anthropicMessages`, named `claude-code:anthropic-messages`. The request requires `upstream`, `model`, `payload`, `anthropicBeta`, and `inbound.http.headers`. The response is `OPERATION_RESPONSE`. Stages are listed outermost first:

| stage | name |
|---|---|
| `createFilterInboundHeadersStage` with allowlists `ALLOWED_PASSTHROUGH_HEADER_NAMES` and `ALLOWED_STAINLESS_HEADER_RE` | `claude-code:filter-inbound-headers` |
| `attachAnthropicBetaHeaderStage` | |
| `claudeCodeLoadAccountStage` | `claude-code:load-account` |
| `claudeCodeAnthropicMessagesBuildHttpRequestStage` | `claude-code:anthropic-messages:build-http-request` |
| `claudeCodeAuthenticateRequestStage` | `claude-code:authenticate-request` |
| `claudeCodeObserveTerminalSentinelStage` | `claude-code:anthropic-messages:observe-terminal-sentinel` |
| `claudeCodeCaptureQuotaStage` | `claude-code:capture-quota` |
| `createDecodeProtocolResponseStage("anthropicMessages", {stream: decodeClaudeCodeAnthropicMessagesStream})` | `claude-code:anthropic-messages:decode-protocol-response` |
| `readHttpResponseStage`, `sendHttpStage` | |

See `stagePorts.json` for port declarations. Client headers outside the allowlist, including `authorization` and `x-api-key`, never reach the upstream.

## 2. load-account

`claudeCodeLoadAccountStage` can short-circuit:

1. If the signal has already aborted, return `aborted` without reading storage.
2. Read storage once. A missing record throws `Error` with message `Claude Code upstream {id} disappeared mid-request`. Propagate state validation failures.
3. If the account is not `active`, return `claudeCodeSynthetic503("Claude Code account is {state}: {stateMessage}")`.
4. If `claudeCodeRateLimitedUntil(quotaSnapshot, now, model.upstreamModelId)` is non-null, return `claudeCodeSynthetic429("Claude Code upstream rate-limited until {reset}", reset, now)`.
5. Call downstream with `claudeCode.account` set to this account.

A short circuit sends no outbound request and the response record contains only `response`.

### lib/errors.ts

| Function | Result |
|---|---|
| `claudeCodeSynthetic503(message)` | `protocolError(503, {type: "error", error: {type: "claude_code_upstream_unavailable", message}})` |
| `claudeCodeSynthetic429(message, retryAtIso, now)` | `protocolError(429, {type: "error", error: {type: "rate_limit_error", message}}, [["retry-after", seconds]])` |

Seconds are `max(0, ceil((retryAt - now) / 1000))`. If the time cannot be parsed, the text is `NaN`.

## 3. build-http-request

The vendor's `shapeClaudeCodeRequest(input)` (`client-profile.ts`) calls the function of the same name in section 6 of `upstreams-core-services.md`. If `shaped` is true, return unchanged. Otherwise pass the returned `headers` to `addOAuthBeta` below, leaving `payload` and `shaped` unchanged.

- If `shaped` is true, return unchanged.
- If `shaped` is false, process headers with `addOAuthBeta` and leave everything else unchanged.

`addOAuthBeta(headers)` takes the first `anthropic-beta` and splits it on `,` without trimming, using an empty list if absent. If it already includes `oauth-2025-04-20`, return the original headers. Otherwise call `setHeader("anthropic-beta", ["oauth-2025-04-20", …original tokens].join(","))` to place it first. `setHeader` merges duplicate `anthropic-beta` entries at the first entry's position or appends the header if missing.

`claudeCodeAnthropicMessagesBuildHttpRequestStage`:

| Key | Value |
|---|---|
| `outbound.http.url` | `ANTHROPIC_MESSAGES_ENDPOINT`: `https://api.anthropic.com/v1/messages?beta=true` |
| `outbound.http.method` | `POST` |
| `outbound.http.headers` | Headers above (empty list if absent). If `shaped` is true and `content-type` is missing, call `setHeader("content-type", "application/json")` |
| `outbound.http.body` | `{kind: "json", value: {...payload, model: model.upstreamModelId, stream: true}}` |

- If `shaped` is false, this stage leaves `content-type` for `sendHttp` to append at the end, placing it after `authorization`.
- `stream` is always true. Replace existing payload keys `stream` and `model` in place. Append missing keys in order, `model` then `stream`.
- Leave LazyText in the payload unchanged and expand it at send time.

Build only once and reuse the result on a 401 retry.

## 4. authenticate-request

`claudeCodeAuthenticateRequestStage` consumes `claudeCode.account` and can short-circuit.

```
abort? ► aborted
Acquire lease (initialAccount = account already read, skip another storage read)
  └─ failure ► classify error
First call
  ├─ status other than 401, setup-token, or freshly minted token ► return unchanged
  └─ cancel first call, abort? ► aborted
       lease.invalidate(), abort? ► aborted
       Reacquire lease (read storage, non-force)
         └─ failure ► classify error
       abort? ► aborted
       Second call, return unchanged (including 401)
```

- `isUnauthorizedOperationResponse` identifies 401 responses, including both `protocol` and `raw`.
- If another request has rotated the token, `invalidate` skips the write and the new lease uses that token directly without a token request. If the reread shows a setup token or an invalidated account, follow the state just read.
- Append header `setHeader("authorization", Secret)` at the end because no header of that name exists.
- Token requests use `http.fetcher(upstream)` directly, bypassing capture and producing no `outbound.dialStartedAt`.
- Register the refresh flight through `scope.detach` so concurrent requests share one refresh.
- On failure before retry, discard the first result and return a record containing only `response`.

Error classification in order:

| Condition | Result |
|---|---|
| Signal already aborted | `abortedError(signal, error)` |
| `isOAuthTokenRateLimitError` | `rawError({status, headers}, body)` from the error. The gateway uses this to switch upstreams |
| `ClaudeCodeOAuthSessionTerminatedError` | `claudeCodeSynthetic503("Claude Code refresh failed: {upstreamMessage}")` |
| `isFailoverTransportError`, including refresh timeout | `transportError(error)` without a head |
| Other, such as a token endpoint 500 | Rethrow |

## 5. observe-terminal-sentinel

### terminal-sentinel.ts

`detectClaudeCodeTerminalSentinel(status, bodyText)` returns `{reason, message}` or null. Both errors indicate permanent organization deactivation. Retries, refreshes, and reimports cannot restore access.

1. Return null for statuses other than 400 and 403.
2. Parse with ordinary `JSON.parse`. On failure, call `logWarn("claude_code_unparseable_error_body", {status, body_snippet: first 256 code units})` and return null.
3. Require body and `error` to be objects and `error.type` and `error.message` to be strings, otherwise return null.
4. Compare `error.type` as shown below and search for the text in the lowercased message:

| Status | `error.type` | Contains | `reason` | `message` |
|---|---|---|---|---|
| 400 | `invalid_request_error` | `ORG_DISABLED_400_SENTINEL`: `organization has been disabled` | `org_disabled_400_sentinel` | `Organization disabled by Anthropic — re-import will not recover; contact support: {original message}` |
| 403 | `permission_error` | `ORG_BANNED_403_SENTINEL`: `oauth authentication is currently not allowed` | `org_banned_403_sentinel` | `Organization banned from OAuth by Anthropic — re-import will not recover; contact support: {original message}` |

### claudeCodeObserveTerminalSentinelStage

Return the response unchanged. Inspect only failures with `kind` equal to `protocol` or `raw` and status 400 or 403. `extractErrorBodyText(error)` supplies the text:

| Error | Text |
|---|---|
| `protocol` | `JSON.stringify(error)` |
| `raw`, json | `JSON.stringify(value)` |
| `raw`, other | `formatBufferedBodySnippet(body)`, or `<empty>` for an empty body, truncated beyond 1024 code units. Neither is JSON, so both produce the log above |
| Other | Null, skip inspection |

On a match:

1. Immediately call `logWarn("claude_code_terminal_sentinel_detected", {upstream_id, upstream_status, reason})`.
2. Use `scope.detach` to run `persistClaudeCodeTerminalAccountState` in the background. If the stored account is still `active`, write `state: "refresh_failed"`, `stateMessage`, `stateUpdatedAt` (read once before writing), and `accessToken: null`, then call `logWarn("claude_code_account_state_flip", {upstream_id, account_uuid, from_state, to_state: "refresh_failed", reason, upstream_status, message})`. If the account is no longer `active`, skip both write and log to preserve earlier diagnostics.
3. On background failure, call `log.warn("Claude Code terminal sentinel state flip failed", {upstreamId, upstreamStatus, reason, error: message text})` without affecting the request.

This stage runs below authentication and checks responses from both the initial call and the retry.

## 6. capture-quota

`claudeCodeCaptureQuotaStage` reads `response` after calling downstream and returns the response unchanged:

1. Continue for decoded 2xx and HTTP 429, including 429 body read failures. Skip all other failures, including undecodable 2xx.
2. Call `parseClaudeCodeQuotaHeaders`. Skip if `raw` is empty. Parsing runs synchronously on the request path. A reset time outside the Date range fails the entire request with `RangeError` and cancels the response body.
3. Use `scope.detach` to run `persistClaudeCodeQuotaSnapshot` in the background. On failure, call `log.warn("Claude Code quota snapshot persistence failed", {upstreamId, model, error: message text})`.

For SSE, trigger on receipt of the head without waiting for the stream to end.

`persistClaudeCodeQuotaSnapshot(repo, upstreamId, modelId, snapshot, log)`:

1. Read the current time `fetchedAt` once. Use `saveState` to write `quotaSnapshot: {fetchedAt, modelId, data: snapshot}` with `modelId` set to `upstreamModelId`. Always overwrite the old value without comparing timestamps.
2. `recordUpstreamMetrics(claudeCodeQuotaMetrics(snapshot), fetchedAt)`.
3. If the pre-write status (null without a snapshot) differs from the new status, call `log.info("claude_code_quota_state_transition", {upstream_id, account_uuid, from_status, to_status, reset_at_iso, representative_claim, model})`. A metrics write failure prevents this step.

In this section and the preceding one, `log` is the pipeline stage logger. It emits a message and a fields object containing `stage`. Other logs use the single-line format of `log.ts`.

## 7. lib/decode-stream.ts

`decodeClaudeCodeAnthropicMessagesStream` replaces the default stream decoder. Its items, order, and termination timing exactly match `decodeAnthropicMessagesStream`. It adds a single diagnostic log.

First read `model.upstreamModelId` and response headers `request-id`, `cf-ray`, and `traceresponse` (null if absent). Then use `onSseFrame` to count all SSE frames and retain the latest `STREAM_DIAGNOSTIC_FRAME_LIMIT` (3), each represented as `{event, data}`. Missing `event` becomes null. If `data` exceeds `STREAM_DIAGNOSTIC_FRAME_DATA_CHARS` (256) code units, keep the first 253 and append `...`.

Track two values:

| Value | Update |
|---|---|
| terminal event | On receipt of a `message_stop` or `error` event |
| stream error | Set to `formatStreamError(error)` on an err item and stop after forwarding it. Set to `oneLineError(error)` if the decoder throws and propagate the error |

At completion, if the signal has not aborted and either the terminal event is missing or a stream error occurred, emit:

`logWarn("claude_code_messages_stream_incomplete", {model, request_id, cf_ray, trace_response, raw_sse_frames, terminal_event, error, last_sse_frames})` with the `JSON.stringify` serialization of the retained frame array as the last field. Fields without values are null.

Client aborts and early reader termination both abort the signal, suppressing the log. Unopened streams also produce no log. An upstream `error` event counts as normal completion.

| Function | Behavior |
|---|---|
| `formatStreamError(error)` | For `transport` with inner `transport`, use `oneLineError(underlying error message)`. If either level is `aborted`, use `aborted`. Otherwise use `oneLineError(message)` |
| `oneLineError(error)` | Use the message for an Error, otherwise `String(error)`. Replace each run of `\s+` with a single space and trim. Beyond 512 code units, keep the first 509 and append `...` |
