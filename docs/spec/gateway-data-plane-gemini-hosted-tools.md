# gateway/data-plane Gemini hosted tools

This covers `pipelines/chat/gemini-generate-content/stages/run-hosted-tools/`. The gateway runs `googleSearch`, `googleSearchRetrieval` and `urlContext` for upstreams that lack these capabilities. See [gateway-data-plane-gemini.md](gateway-data-plane-gemini.md) for the route and other stages and [gateway-data-plane-chat-scenarios.md](gateway-data-plane-chat-scenarios.md) for vector formats.

Dependencies

- [gateway-web-search.md](gateway-web-search.md) covers `LocalWebSearchService`, `extractUrlHostname`, `normalizeDomainEntry`, `truncatePreservingCodePoints` and the rules for `Date.parse` in section 17.
- [gateway-data-plane-common.md](gateway-data-plane-common.md) covers `createExternalImageFetcher`, `sidecarCodecFactoryFor`, `SidecarDomain` and `isAbortedOperationStreamError`.
- [libs-platform-images.md](libs-platform-images.md) covers `dimensionsFromBytes`, `fitWithin` and `ImageProcessor`.
- [libs-protocols-gemini-generate-content.md](libs-protocols-gemini-generate-content.md) covers `appendGeminiGenerateContentPart`, `hasGeminiGenerateContentPartData` and checks for terminal finish reasons and block reasons.
- `es-toolkit` supplies `isEqual` (deep equality). `libs/json` supplies `isJsonObject`, `readFiniteJsonNumber` and `encodeBase64`.

Relevant JavaScript behavior includes object key order, `JSON.stringify`, `URL`, `Date.parse`, `trim`, immediately executing Promises and `crypto.randomUUID`.

## 1. Execution model

Replace hosted tool declarations with ordinary function declarations (helpers). When the model calls a helper, the gateway executes the tool, appends the result to the conversation as `functionResponse` and calls the upstream again. Repeat until a round has no hosted calls or includes a client function call. The client receives one continuous stream.

| Type | Fields |
|---|---|
| `PreparedHostedTool` | `baseToolName`, `consumedToolConfigKeys?`, `expandHistoryInvocation(invocation, replay?)`, `hosted?`. Without `hosted`, only restore history and offer no tool |
| `HostedToolDispatchSpec` | `toolKeys`, `buildFunctionDeclaration(toolName)`, `applyToCandidate(candidate)`, `dispatcher({call, loopState, producer})` |
| `HostedToolSlot` | `id`, `run()` |
| `HostedToolExecutionResult` | `response` (for the model), `responseParts?`, `toolType`, `toolCallArgs` and `toolResponse` (for the client), `replayData`, `commitMetadata?` |
| Cancellation result | `{aborted: true, reason?}` |

`HOSTED_TOOL_REGISTRATIONS` lists `googleSearchHostedTool` and `urlContextHostedTool` in that order.

## 2. Request preparation

`prepareHostedToolsRequest(payload, model, targetApi, services)` returns `inactive`, `error` or `active`.

1. Call each registration in order. On `invalid-request` return 400 `geminiGenerateContentGatewayError`.
2. With no prepared tools, return `inactive`.
3. Call `resolveServerToolName` to allocate a name for each tool, including those used only to restore history.
4. Record `toolConfig.includeServerSideToolInvocations === true`.
5. Run `rewriteToolsAndConfig`, then use `expandServerToolHistory` to rewrite `contents`. The codec domain is `GeminiGenerateContentHostedToolCall`.

Token counting uses `rewriteGeminiGenerateContentHostedToolsPayload(payload, model, targetApi, services)`. For `inactive` return `ok(originalPayload)`, for `error` return the error and for `active` return the rewritten payload.

### 2.1 Enablement

| Tool | Disabled when |
|---|---|
| Google Search | The target is `geminiGenerateContent` and `geminiGenerateContentWebSearch` differs from `shim` |
| URL Context | The target is `geminiGenerateContent` and `geminiGenerateContentUrlContext` differs from `shim` |

Once enabled, offer a helper for each declared tool. For undeclared tools with matching history, only restore history (`hasServerToolInvocationHistory` checks for `model` content with a `toolCall` or `toolResponse` whose `toolType` matches). Any defined value counts as a declaration, including values such as `googleSearch: null` that validation rejects.

### 2.2 Names

| Tool | Name constant | `toolType` |
|---|---|---|
| Web search | `WEB_SHIM_TOOL_NAME` = `google_search` | `GOOGLE_SEARCH_WEB_TOOL_TYPE` = `GOOGLE_SEARCH_WEB` |
| Image search | `IMAGE_SHIM_TOOL_NAME` = `google_image_search` | `GOOGLE_SEARCH_IMAGE_TOOL_TYPE` = `GOOGLE_SEARCH_IMAGE` |
| URL Context | `SHIM_TOOL_NAME` = `google_browse` | `URL_CONTEXT_TOOL_TYPE` = `URL_CONTEXT` |

`GOOGLE_SEARCH_WEB_TOOL_TYPES`, `GOOGLE_SEARCH_IMAGE_TOOL_TYPES` and `URL_CONTEXT_TOOL_TYPES` are arrays containing only the corresponding value.

`resolveServerToolName(base, payload, allocated)` treats assigned helper names, names in `functionDeclarations`, historical `functionCall` and `functionResponse` names and `allowedFunctionNames` as taken. Use `base` if available, otherwise try `<base>_2` through `<base>_1000` in order. If all are taken, throw `Error("Unable to resolve a free server tool function name for <base>")`.

### 2.3 rewriteToolsAndConfig(payload, active)

`tools` removes hosted tool `toolKeys` and keys with undefined values from each group, dropping groups that become empty. Combine all helper declarations into one group `{functionDeclarations}` and insert it immediately before the position of the first group that lost a key. If helpers need insertion but no group matched, throw `Error("Hosted server-tool registration did not match any request tool")`. Omit `tools` if the result is empty.

From `toolConfig` remove `includeServerSideToolInvocations` and each tool's `consumedToolConfigKeys` (for search, `retrievalConfig` only when offering a helper). When helpers are available and `functionCallingConfig` exists, apply the following rules.

| Condition in priority order | Result |
|---|---|
| `mode: "NONE"` with client function declarations | `{...originalValue, mode: "VALIDATED", allowedFunctionNames: [helper…]}` |
| `mode: "NONE"` without client function declarations | Remove `functionCallingConfig` |
| `mode: "ANY"` without client function declarations | Remove the configuration |
| Nonempty `allowedFunctionNames` | Append helper names and deduplicate in order |
| Other | Unchanged |

Place `functionCallingConfig` last. Omit empty `toolConfig`. Move `tools` and `toolConfig` to the end of the payload. A missing `contents` becomes `[]` after rewriting.

`NONE` disables only client functions. Server tools remain available through helper calls. Retain client declarations in `tools` to keep the prompt prefix unchanged.

## 3. Loop

`runGeminiGenerateContentHostedToolsStage` (`gateway:gemini-generate-content:run-hosted-tools`) uses services `GatewayServices`, needs `model` and `payload` and provides `payload`. The response needs and provides `response`. The stage can short-circuit with `response`.

- For image targets or `inactive`, call `next` with the original request.
- On `error`, short-circuit.
- Without helpers, call `next` with the rewritten payload and leave the stream unchanged.
- Otherwise start the first round. Return failures unchanged so failover can switch candidates. On success return the wrapped stream with the first round's head.

`loopState.iterationCount` starts at 1 and increments before each continuation request.

### 3.1 Reading a round with consumeTurnStreaming

Process each event as follows.

1. A stream error ends the round with `stream-error`.
2. Emit error events immediately and continue reading. The round ends with `error`.
3. Update the latest `responseId` and `modelVersion` and this round's `usageMetadata` (last value wins).
4. If `promptFeedback.blockReason` indicates blocking, immediately end the round with `blocked` and stop reading.
5. Process only candidates whose `index` strictly equals numeric 0 (missing or null counts as 0). Drop other candidates. A raw number `0.0` does not equal 0. First use `appendGeminiGenerateContentPart` to add each part to `rawModelParts`, then classify it.

| Part | Handling |
|---|---|
| `functionCall` with a helper name | Call `dispatcher` immediately so tools start running in parallel. Record the call, nonempty signature and slot |
| Other `functionCall` | Add to `pendingClientCalls` |
| Signature only (`isSignatureOnlyPart`, no data but has `thoughtSignature`) | Add to `pendingSignatureOnlyParts` |
| Empty text placeholder (`isEmptyTextPlaceholderPart`, `text` is an empty string, `thought` is not true, no signature or other keys) | Discard |
| Other | Emit in this event |

6. Merge candidate fields other than `content` into `terminalCandidate`. Later values win. Set `index` to 0.
7. When there are output parts, use `buildModelPartsFrame` to emit `{responseId?, modelVersion?, candidates: [{index: 0, content: {role: "model", parts}}]}`.

After EOF, return `error` if an error event occurred, `incomplete-stream` if `terminalCandidate.finishReason` is nonterminal, otherwise `finished`.

Emit `finishReason`, usage and grounding only once in the final terminal frame. Withhold them during the round.

### 3.2 After a round

Cancel the round's `next` first (absent in round one), then release the reader so the upstream sees the abort first. Accumulate usage with `sumGeminiGenerateContentUsage` and update the latest `responseId` and `modelVersion`. Check the following conditions in order.

| Condition | Action |
|---|---|
| `stream-error` | Emit the error and stop. If the signal has aborted and the error itself is not cancellation, substitute `aborted` |
| Signal aborted | Emit `aborted` and stop |
| `error` | Stop without further output |
| `blocked` | Emit a terminal frame containing only `promptFeedback` |
| `incomplete-stream` | Emit `{kind: "incomplete", message: GEMINI_GENERATE_CONTENT_MISSING_TERMINAL_MESSAGE}` |
| `finished` | Proceed to 3.3 |

The first five cases do not wait for tools already running. Construct `aborted` with `abortedStreamError` and omit reason when undefined.

### 3.3 Tool results

Await each `slot.run()` in call order.

- Exception. Terminate the stream with the thrown error.
- Cancellation. Emit `aborted` and stop.
- Success. Call `commitMetadata` and use `buildFunctionResponsePart` to generate `functionResponse` with `name` and `id` from the call, `response` and nonempty `parts` if present.

When `includeServerSideToolInvocations` is enabled, also generate the following for each call.

- `{toolCall: {toolType, id: slot.id, args: toolCallArgs}}`
- `{toolResponse: {toolType, id: slot.id, response: toolResponse}, thoughtSignature}` signed with encoded replay data `{v: 1, toolType, functionCall, upstreamThoughtSignature?, data: replayData}` (`SERVER_TOOL_REPLAY_VERSION` is 1).

When all finish, emit all `toolCall` in one frame, then all `toolResponse` in another.

**Stop** when there are no hosted calls or any client calls. If `pendingClientCalls` or `pendingSignatureOnlyParts` is present, emit both in that order in a single frame. Then emit the terminal frame. In a mixed round with client calls, the client receives hosted results only when `includeServerSideToolInvocations` is enabled. The gateway makes no further upstream request.

**Continue** with next-round payload `demoteForcedToolConfig(currentPayload)`, appending `{role: "model", parts: rawModelParts}` and `{role: "user", parts: functionResponseParts}` to `contents`. In `demoteForcedToolConfig`, if `mode` is `ANY`, change it to `VALIDATED` for nonempty `allowedFunctionNames` or `AUTO` otherwise to avoid forcing endless calls. This round's `pendingSignatureOnlyParts` go only into `rawModelParts` and stay hidden from the client.

Check for abort immediately before the request and again after `next` returns. On abort emit `aborted` and stop. Handle failures as follows.

| Error | Action |
|---|---|
| `aborted` | Emit the error |
| `transport` | Throw the original error |
| `protocol`, `raw` | Emit a `operationErrorToGeminiGenerateContentErrorEvent` event and stop. HTTP status is already 200 |

Subsequent rounds use the same candidate without further failover.

**Terminal frame** (`buildTerminalFrame`) has the form `{responseId?, modelVersion?, candidates?: [candidate], promptFeedback?, usageMetadata?}`. Pass the candidate through each helper's `applyToCandidate` in order. Usage is the sum across rounds.

When the stream producer ends, including early consumer exit, cancel any outstanding `next`.

## 4. Execution and limits in shared.ts

`HOSTED_TOOL_ITERATION_CAP` is 30. From round 31 onward, helper calls immediately return error results without execution so the model can answer based on those results. The gateway does not force the loop to end.

`settleHostedToolExecution(run, signal)` returns an idempotent wait function.

- If the signal has already aborted at creation, return the cancellation result without running `run`.
- Otherwise start immediately. If the signal has aborted at completion, both success and failure become cancellation (`abortedHostedToolReturn`). Retain failures to throw at wait time, preventing unhandled rejections.

In Go, start a goroutine at dispatch and wait for it or cancel it when the producer ends.

`buildHostedToolExecutionResult({toolType, toolCallArgs, response, responseParts?, toolResponse, commitMetadata?})` treats empty `responseParts` as absent. `replayData` is `{toolCallArgs, response, responseParts?}`.

`formatSearchResults(groups)` generates the following text for the model.

```
[SearchResults(query="q", results=[PerQueryResult(index="1.1.1", publication_time="…", snippet="…", source_title="…", url="…")])]
```

Serialize each value with `JSON.stringify`. For groups without `query` omit `query=…, `. Without publication time omit `publication_time=…, `. Separate elements with `, `.

### 4.1 mergeGroundingMetadata(existing, incoming)

If `incoming` has neither queries nor chunks, return the original `existing` reference. Otherwise preserve other fields of `existing`, concatenate query arrays without deduplication and omit empty arrays.

Keep all chunks from `existing` unchanged, including duplicates, so indexes in `groundingSupports` stay valid. Then use `appendGroundingChunk` to add new chunks one at a time.

- For nonempty `web.uri`, if the URI already exists, fill missing `title` and `domain` from the new values. If anything changes, replace the entry in place with an object containing only `uri`, `title` and `domain`. Append new URIs.
- For nonempty `image.imageUri`, follow the same rules with fields `imageUri`, `sourceUri`, `domain` and `title`.
- Append all other chunks.

For existing duplicates, use the first occurrence.

### 4.2 createHostedToolHistoryExpander(options)

Return a `(invocation, replay?)` function.

1. A mismatched `toolType` yields undefined.
2. With replay, throw `TypeError(invalidReplayMessage)` if `isHostedToolReplayData` fails. It requires `toolCallArgs` and `response` to be objects and `responseParts` to be undefined or an array whose entries all satisfy `isFunctionResponsePart` (in `inlineData`, `mimeType` and `data` are strings and `displayName` is undefined or a string).
3. If the invocation lacks `args` or it deeply equals `toolCallArgs`, return `{callSource: "replay", response, responseParts?}`.
4. Otherwise return `{callSource: "synthesized", synthesizedCall: {id?, args: args ?? {}}, response: invocation.response ?? {notice}}`.

| Tool | `invalidReplayMessage` | `notice` |
|---|---|---|
| `expandGoogleSearchHistoryInvocation` | `Invalid Google Search replay data` | `Prior Google Search results were not preserved in conversation history. Call google_search again if you need them.` |
| `expandGoogleImageSearchHistoryInvocation` | `Invalid Google Image Search replay data` | `Prior Google Image Search results were not preserved in conversation history. Call google_image_search again if you need them.` |
| `expandUrlContextHistoryInvocation` | `Invalid URL Context replay data` | `Prior URL context contents were not preserved in conversation history. Call google_browse again if you need them.` |

## 5. History expansion with expandServerToolHistory

Restore client-returned `toolCall` and `toolResponse` to the `functionCall` and `functionResponse` seen by the upstream. If no such parts exist, return a shallow array copy. Process only `model` content containing these parts, retaining other content by reference.

For each content item, proceed as follows.

1. Decode all nonempty `thoughtSignature` in parallel. Ignore undefined codec results (foreign data or another domain). If decoding succeeds but `isHostedToolReplayPayload` fails, throw `TypeError("Invalid hosted-tool replay data")`. It requires `v` to equal 1, `toolType` to be a string, `functionCall` to be an object with string `name` and `upstreamThoughtSignature` to be undefined or a string.
2. Index replay data by part ID (later values win), queuing entries without IDs. For each `toolResponse` with an ID, also index its `response` by ID.
3. Process parts in order.

| Part | Handling |
|---|---|
| `toolCall` | Take and expand replay, write `functionCall` (copy `upstreamThoughtSignature` into `thoughtSignature` when present) and register the pending response for matching |
| `toolResponse` with a registered call of the same type (match by ID if present, otherwise in order) | Write the call's prepared `functionResponse` and ignore the part's own `response` |
| Unmatched `toolResponse` | Take and expand replay, writing both `functionCall` and `functionResponse` |
| Undefined expansion | Keep the original part |
| Other | Flush accumulated responses before adding to model parts |

To flush responses, first write accumulated model parts as `{role: "model", parts}`, then write `{role: "user", parts: responses}`. One content item can thus split into alternating items. Consecutive calls and responses form one pair. A `toolCall` without a corresponding `toolResponse` produces no `functionResponse`.

**takeReplay** uses each replay at most once and requires matching `toolType`. Try the part itself first, then the same ID. Without an ID take the first queued entry. An unmatched ID never falls back to the queue.

**resolveExpansion** calls `expandHistoryInvocation` on each active tool in order and takes the first defined result. `replay` uses the recorded `functionCall` and upstream signature. `synthesized` uses the currently assigned helper name. A `replay` expansion without replay throws `TypeError("Hosted-tool history expansion matched an absent replay")`.

A `toolCall` invocation includes `toolResponse.response` found by ID, so client-visible content remains available even without replay data.

## 6. Google Search

### 6.1 Configuration via validateAndExtractGoogleSearchConfig(tools, retrievalConfig)

Check tools in order. Later tools override earlier values. `<p>` stands for `tools[<i>].googleSearch`.

| Field | Rules and errors |
|---|---|
| `googleSearch` | Require an object or report `<p> must be an object.` |
| Non-null `timeRangeFilter` | Require an object or report `<p>.timeRangeFilter must be an object.` |
| Defined `startTime`, `endTime` | `parseRfc3339Ms` requires a nonblank string or reports `<path> must be a non-empty RFC 3339 timestamp string.`. `Date.parse` must succeed or report `<path> is not a valid RFC 3339 timestamp: '<original text>'.`. Ignore both endpoints if the start is later than the end |
| Non-null `searchTypes` | Require an object or report `<p>.searchTypes must be an object.`. If at least one of `webSearch` and `imageSearch` is defined, enable each according to its presence. Otherwise retain current settings |
| Non-null `excludeDomains` | Require an array or report `<p>.excludeDomains must be an array of domain strings.`. Allow at most `MAX_EXCLUDE_DOMAINS` (2000) entries or report `<p>.excludeDomains accepts at most 2000 entries.` |
| `googleSearchRetrieval` | Require an object or report `tools[<i>].googleSearchRetrieval must be an object.`. Enable web search |

Initially web search is enabled and image search is disabled.

`normalizeExcludeDomains` reports `<p>.excludeDomains[<j>] must be a string.` for non-string entries. Trim the rest. For strings starting with `http://` or `https://`, extract the hostname. Then apply `normalizeDomainEntry`. Skip invalid entries and deduplicate in order.

`retrievalConfig` takes the trimmed value of `languageCode` when it is a nonblank string. Use coordinates from `latLng` when both `latitude` and `longitude` are finite numbers.

The result is `{blockedDomains?, publishedAfter?, publishedBefore?, language?, coordinates?, webSearch, imageSearch}` with original timestamp strings preserved.

`sharedSearchOptionsFromConfig(config, signal)` produces search request fields `blockedDomains`, `publishedAfter`, `publishedBefore`, `language`, `userLocation: {coordinates}` and `signal`.

### 6.2 Declarations

Both helpers take one `queries` parameter with schema `{type: "OBJECT", properties: {queries: {type: "ARRAY", description, items: {type: "STRING"}}}, required: ["queries"]}`.

| Function | `description` | `queries.description` |
|---|---|---|
| `buildWebSearchFunctionDeclaration` | `Search the web for relevant information when up-to-date knowledge or factual verification is needed. The results will include relevant snippets from web pages.` | `The list of queries to issue searches with` |
| `buildImageSearchFunctionDeclaration` | `Searches for images based on a list of text queries.` | `The entities to search for.` |

`GOOGLE_SEARCH_HOSTED_TOOL_KEYS` consists of `googleSearch` and `googleSearchRetrieval`. `buildWebHostedTool` and `buildImageHostedTool` construct the corresponding `PreparedHostedTool` from configuration.

### 6.3 createSearchDispatcher(options)

Perform these steps synchronously at dispatch.

1. Use `call.id` for the slot ID. If absent, use prefix `gs_` or `gi_` followed by the first 16 characters of a UUID after removing hyphens.
2. If `iterationCount` exceeds 30, return an error result with `Web search iteration limit (30) reached. Summarize what you have already found and answer the user directly.` for web search or `Image search iteration limit (30) reached. Answer using the images already retrieved.` for image search.
3. If `extractQueries(call.args)` fails, return an error result.
4. Otherwise start immediately via `settleHostedToolExecution`.

In error results, `response` and `toolResponse` both equal `{error: message}`. For steps 2 and 3, `toolCallArgs` holds the original arguments (`{}` for non-objects). There is no grounding.

`extractQueries(args)`

- For a non-object, report ``Arguments must be a JSON object with a non-empty `queries` array.``
- Read `queries ?? query`. Process arrays item by item, treat a string as one item and other values as empty. Keep up to `MAX_QUERIES_PER_CALL` (10) distinct nonempty trimmed strings.
- If none remain, report ``` `queries` must contain at least one non-empty search query string. ```

If `resolveBackend()` throws, the tool fails. If unavailable, return an error result but still record the query. `disabled` yields `Web search is not enabled in Floway search settings.` and `missing-credential` yields `Configured web search backend '<backend>' is missing its API credential.`. When available, run the search. Both `toolCallArgs` and `toolResponse` equal `{queries}`. Record the query and grounding chunks at commit time.

`createQueryGroundingCollector(field)` accumulates across the request. `field` is `webSearchQueries` for web search and `imageSearchQueries` for image search. `applyToCandidate` uses `mergeGroundingMetadata` to write `groundingMetadata` and returns the original candidate if unchanged.

### 6.4 Web search

Call `localWebSearch.search` for all queries in parallel. Any exception fails the tool. `response` is `{result: formatSearchResults(queries)}`.

`renderWebQueryGroup(query, result, turn, position)`

- On error produce one item with `index` set to `<turn>.<position>.1`, `snippet` set to `Search failed: <message ?? errorCode>`, empty title and url strings and no chunk.
- For each successful item, set `index` to `<turn>.<position>.<n>`. Use `pageAge` as `publicationTime` when available. For `snippet`, join content texts with `\n`, trim and truncate with `truncatePreservingCodePoints` to `MAX_SEARCH_SNIPPET_CHARS` (2048). For an empty title use hostname, falling back to source. The chunk is `{web: {uri, title?, domain?}}` with empty titles omitted.

### 6.5 Image search

1. Call `localWebSearch.searchImages` for all queries in parallel. Record failures in `errors` as `{query, error}`, taking error from `message` or defaulting to `Image search failed (<errorCode>).`
2. Select candidates round-robin across queries by rank, deduplicating by `imageUrl` and keeping at most `MAX_IMAGE_CANDIDATES_TO_FETCH` (8). `rank` is the image's rank within its own query.
3. Fetch thumbnails in parallel. Create the fetcher on first use and reuse it throughout the request so each URL downloads only once. Limits are `IMAGE_FETCH_MAX_BYTES` (10 MiB) and `IMAGE_FETCH_TIMEOUT_MS` (10 seconds).
4. Take the first `MAX_IMAGES_PER_CALL` (4) successful results in candidate order. If none succeed, take the first four candidates without image data.

`fetchCompressedImageThumbnail` returns null on download failure or when `dimensionsFromBytes` cannot identify the image and the media type (`mediaTypeEssence` takes the trimmed lowercase text before `;`) falls outside `SUPPORTED_IMAGE_MEDIA_TYPES` (`image/jpeg`, `image/png`, `image/gif`, `image/webp`). Compress to WebP targeting `fitWithin(dims, {maxLongEdge: 768})` (`IMAGE_THUMBNAIL_MAX_LONG_EDGE`, null when dimensions are unknown) and return base64. Compression failure yields null. Throw if the signal has aborted.

Generate the following for each selected item.

- The chunk is `{image: {imageUri, sourceUri?, domain?, title?}}`.
- When data exists, the response part is `{inlineData: {mimeType: "image/webp", data, displayName: "image_<n>.webp"}}`, where n counts existing parts.
- The entry is `{query, rank, image_url, filename?, landing_page_url?, scene_description?, source_title?}`.

`response` is `{retrieved_images: entries, errors?}`. Omit `errors` when there are no errors.

## 7. URL Context

Declaration validation in `validateUrlContextDeclarations` requires `urlContext` to be an object or reports `tools[<i>].urlContext must be an object.`. Ignore its contents. `URL_CONTEXT_HOSTED_TOOL_KEYS` is `urlContext`.

`buildUrlContextFunctionDeclaration` has description `Extract all content from the given list of URLs.` and parameter `urls` with description `The list of URLs to extract content from`, structured as in 6.2.

Run synchronously at dispatch with slot ID prefix `uc_`.

| Condition in priority order | Error |
|---|---|
| Beyond round 30 | `URL context iteration limit (30) reached. Answer using the pages already retrieved.` |
| `extractUrls` fails | See below |
| 20 URLs already allocated for this request | `URL context limit (20 URLs per request) reached. Answer using the pages already retrieved.` with `toolCallArgs` set to `{urls}` |

`MAX_URL_CONTEXT_URLS` is 20 per request. When the remaining quota is insufficient, take the leading URLs that fit and count the rest as skipped. Charge at dispatch so parallel calls stay within quota. Failed fetches consume quota too.

`extractUrls(args)`

- For a non-object, report ``Arguments must be a JSON object with a non-empty `urls` array of HTTP(S) URLs.``
- Read `urls ?? url`. If neither an array nor a string, report ``Missing required `urls` array of HTTP(S) URLs.``
- Keep valid trimmed strings (`isHttpUrl` requires a parseable URL with scheme http or https), deduplicating by text. If none remain, report ``` `urls` must contain at least one valid HTTP or HTTPS URL. ```

Execute one `localWebSearch.fetchPage({urls, maxBytes: 65536, signal})` (`MAX_URL_CONTEXT_PAGE_BYTES`).

On batch failure (`buildBatchErrorResult`), the result is `{error}`. Record `URL_RETRIEVAL_STATUS_ERROR` for each URL.

| Reason | message |
|---|---|
| Backend error | `message`, defaulting to `URL retrieval failed (<errorCode>).` |
| `disabled` | `URL context retrieval requires an enabled web search backend in Floway search settings.` |
| `missing-credential` | `Configured web search backend '<backend>' is missing its API credential.` |

On success, match a page for each requested URL. First match `page.url` exactly, then compare `canonicalUrlWithoutFragment` (canonical form without the fragment, or the original text if parsing fails). Finally, if exactly one URL was requested and one page returned, use that page directly. For duplicate keys, use the last page.

| Result | Contents |
|---|---|
| Page found | `index` is `<turn>.<n>`. `snippet` is the content with `\n\n[Content truncated at 65536 bytes.]` appended if truncated. Use `page.url` for an empty title. The url is `page.url`, metadata is `URL_RETRIEVAL_STATUS_SUCCESS` and the chunk is `{web: {uri: page.url, title?, domain?}}` |
| Missing page | `snippet` is `I'm sorry. I'm not able to access the website(s) you've provided (<reason>).`. Take the reason from the failure's `message`, then `errorCode`, then `unavailable`. Both title and url use the requested URL. Metadata is `URL_RETRIEVAL_STATUS_ERROR` |

`response` is `{result: formatSearchResults([{results}]), warning?}`. If any URLs were skipped, `warning` is `Skipped <n> URL(s) due to the 20-URL per-request limit.`. `toolCallArgs` is `{urls: fetchedUrls}`. `toolResponse` is `{urlMetadata: [{retrievedUrl, urlRetrievalStatus}]}`, where `retrievedUrl` is the requested URL.

`createUrlContextCollector` accumulates metadata and chunks. `applyToCandidate` returns the original candidate if metadata is absent. Otherwise merge `groundingMetadata` and set `urlContextMetadata` to `{urlMetadata: [existing…, new…]}`.

## 8. Vectors

| File | Coverage |
|---|---|
| `hosted-tools` | Functions from section 4. Arguments to `createHostedToolHistoryExpander` are those of the returned function. Options are `toolTypes: ["A"]`, `invalidReplayMessage: "bad replay"` and `missingHistoryNotice: "gone"` |
| `stage-hosted-tools-config` | Validation in sections 2 and 6.1. `expect.downstream` is the rewritten payload |
| `stage-hosted-tools-loop` | Sections 3, 6 and 7 |
| `stage-hosted-tools-history` | Section 5 |
| `scenario-hosted-tools` | Full loops through four targets, subsequent round failures, cancellation and keepalive |
