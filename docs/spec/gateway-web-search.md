# gateway/web-search behavior specification

This specification covers `gateway/web-search/src`. The Go implementation lives in `internal/gateway/websearch`. The module provides three search backends (Tavily, Microsoft Web IQ, and Jina), parses and executes OpenAI search commands locally, and records usage.

Local Alpha Search and the Responses shim execute `image_query` through
the same search session and usage accounting as text queries. Each image query
has its own result cap (`image_settings.max_results`, falling back to the text
cap); an explicit zero limit skips the backend. Results keep approved direct
image links in model feedback and expose a structured Responses image only
when a distinct source page is available. Image captions are opt-in.
Responses defaults to text-only and advertises and executes only the query types
declared by `search_content_types`. Existing native and Alpha-passthrough calls
are forwarded as before. The signed replay data retains the feedback and does
not add the separate public image list.

Local page open/find honors cached or indexed-only access settings without
falling back to a live fetch; Microsoft Web IQ supports indexed reads. The
page cache separates indexed-only and live results. An explicit empty tool
allow-list denies all destinations; a returned redirect destination is
checked before its content is made available or cached.

### Shared execution IR

Local Alpha Search, Responses hosted search, Anthropic native-tool shims, and
Gemini search/URL context consume ordered operation outcomes independently of
wire-specific tool identifiers and replay formats. Each valid operation has
a local numeric ID; invalid command diagnostics retain their positions without
becoming execution operations.

The status of each outcome is `ok`, `skipped`, or `failed`. Failure scope
distinguishes unavailable configuration, page-batch errors, and individual
operation errors, each with a code and optional message. A successful empty
query differs from a skipped operation. An empty allowed-domain intersection
or zero image limit skips before backend resolution and usage recording.
Page operations preserve original and returned URLs and share a tool-session
cache keyed by indexed-only mode, byte limit, and original URL. A cached
redirect destination is checked against current filters. Unexpected execution
errors and cancellation propagate instead of fabricating backend failures.

Gemini URL context renders batch failures separately from per-URL failures.
Gemini image downloads check every redirect against the original search
policy before fetching it; a blocked redirect cannot become a URL-only
fallback. Anthropic skips executed-search count for filtered operations and
does not emit results after cancellation. Responses groups configuration
failures once per hosted call and retains the existing signed replay path.

Null command values are ignored; empty batches still receive the applicable
schema diagnostic. Hosted Responses mixed image diagnostics depend on the
actual image command, not merely the advertised image capability.

Contents — [1. Vector format](#1-vector-format), [2. Dependencies](#2-dependencies), [3. types.ts](#3-typests), [4. Utilities](#4-utilities), [5. backends/shared.ts](#5-backendssharedts), [6. HTTP transport conventions](#6-http-transport-conventions), [7. Tavily](#7-tavily), [8. Microsoft Web IQ](#8-microsoft-web-iq), [9. Jina](#9-jina), [10. backend.ts](#10-backendts), [11. config.ts](#11-configts), [12. Usage recording](#12-usage-recording), [13. service.ts](#13-servicets), [14. operations.ts parsing](#14-operationsts-parsing), [15. operations.ts IR and text](#15-operationsts-ir-and-text), [16. operations.ts execution](#16-operationsts-execution), [17. Date.parse](#17-dateparse), [18. Platform behavior](#18-platform-behavior)

## 1. Vector format

Vectors live in `internal/gateway/websearch/testdata/vectors/`. Pure functions follow the format in `README.md`, with one file per symbol. The time zone is UTC and the clock is fixed at `2026-06-21T00:00:00Z`. The following formats cover additional scenarios.

### `<backend>.<method>.json`

The backend is `tavily`, `microsoft-web-iq`, or `jina`. The method is `search`, `searchImages`, or `fetchPage`. `args[0]` contains the request without the signal.

| Field | Meaning |
|---|---|
| `apiKey` | Key used to construct the backend |
| `signal` | When present, the request includes a signal. `state` is `live` or `aborted` (aborted before invocation). `reason` specifies the abort reason and defaults to `AbortError` when omitted. `abortAtSleep: n` triggers an abort during the nth retry delay. |
| `exchanges[]` | HTTP exchanges in dispatch order |
| `exchanges[].request` | `method`, `url`, `headers` (in insertion order), `body` (verbatim text), `signal` (whether a signal was passed) |
| `exchanges[].response` | `{status, body?}` or `{status, chunks[], bodyError?}`, where `bodyError` indicates a read failure after all chunks have been sent. `{error}` indicates a request failure, with `{"thrown": x}` for a non-Error value. `{abort: reason}` triggers an abort during the request. |
| `sleeps` | Requested delays in milliseconds, in order |
| `result` or `error` | Return value or Promise rejection error |

`fetchPage` requests multiple URLs concurrently. The contract leaves the interleaving of `exchanges` and `sleeps` unspecified. Match each response sequence by the `url` in the request body and compare `sleeps` as a multiset.

### `testWebSearchConfigConnection.json`

`args[0]` holds the config. All other fields follow the format above.

### Functions that take a repo

This format applies to `loadWebSearchConfig`, `saveWebSearchConfig`, `recordWebSearchUsage`, `runWebSearchAndRecordUsage`, `runWebImageSearchAndRecordUsage`, and `fetchPageAndRecordUsage`. `repo.get` lists successive return values of `webSearchConfig.get` (null once exhausted). `repo.recordError` and `repo.saveError` specify errors thrown on writes. `repoCalls` lists calls in order. `consoleError` lists the arguments to `console.error`. `args[0].backendResult` supplies the stub backend result, with `{"$error"}` indicating a throw.

### `operations.json`

`args[0]` contains `{commands, session, search, fetchPage, recordError?}`. `search` and `fetchPage` list successive backend results. When `search` is an object, look up results by query. `{"$error"}` and `{"$throw": x}` indicate throws. `session.configured` gives the result of `getBackend`. Execution proceeds as follows.

1. Call `parseWebSearchOperations(commands)` and then `startBatchFetch` to obtain `batch` (a `$map` in insertion order) or `batchError`. Proceed to steps 2 and 3 only on success.
2. Call `executeOperationToIr` for each op in order to produce `ir[]`.
3. Call `executeOperationToText` for each non-search op in order to produce `text[]`.
4. When `multi` is present, call `runBackendSearchMulti` with all search ops.

`backendCalls` contains `[method, request (without signal), whether a signal is present]` entries. `backendResolves` counts calls to `getBackend`. `usage` lists usage writes. `pageCache` holds the final cache.

### `createLocalWebSearchService.json`

`steps` records the results of two calls to `resolveBackend`, one call to `loadConfig`, and a further resolution that returns the same instance. Use `repoCalls` to verify that the config was read only once. The `createSession` entry records the session fields.

## 2. Dependencies

| Source | Symbols |
|---|---|
| `gateway-contracts.md` | `WebSearchConfig`, `WebSearchBackendName`, `WEB_SEARCH_BACKEND_NAMES`, `isWebSearchBackendName`, `WebSearchUsageAction`, `currentHour` |
| gateway-repo specification | `Repo`, `getRepo`, `webSearchConfig.get`, `webSearchConfig.save`, `webSearchUsage.record` |
| `libs-json.md` | `isJsonObject` |
| `libs-platform.md` | `sleep` |
| `libs-protocols-misc.md` | `isOpenAIAlphaSearchContextSize`, `isOpenAIAlphaSearchResponseLength` |
| `libs-protocols-openai-responses-types.md` | `OpenAIResponsesWebSearchAction`, `OpenAIResponsesWebSearchTextResult` |
| `libs-protocols-anthropic-messages-types.md` | `AnthropicMessagesWebSearchErrorCode` |

`index.ts` exports `testWebSearchConfigConnection`, `loadWebSearchConfig`, `parseWebSearchConfigDefault`, `parseWebSearchConfigStrict`, `saveWebSearchConfig`, `extractUrlHostname`, `normalizeDomainEntry`, `actionSearchQueries`, `assertLocalWebSearchSupport`, `CONTEXT_SIZE_TO_MAX_RESULTS`, `DEFAULT_SEARCH_CONTEXT_SIZE`, `executeOperationToIr`, `executeOperationToText`, `isSearchContextSize`, `isSearchResponseLength`, `maxResultsForContextSize`, `parseWebSearchOperations`, `renderWebSearchCallOutput`, `runBackendSearchMulti`, `schemaErrorIr`, `startBatchFetch`, `UNSUPPORTED_LOCAL_WEB_SEARCH_FEATURE_ERROR_NAME`, `UnsupportedLocalWebSearchFeatureError`, `unsupportedLocalWebSearchFeatureIr`, `createLocalWebSearchService`, `truncatePreservingCodePoints`, and the associated types. All other symbols are internal to the module.

## 3. types.ts

`DEFAULT_WEB_SEARCH_RESULT_COUNT` is 10 and `DEFAULT_FETCH_PAGE_MAX_BYTES` is 10240.

`WebSearchBackendErrorCode` comprises `AnthropicMessagesWebSearchErrorCode` excluding `max_uses_exceeded`. This module produces `invalid_tool_input`, `query_too_long`, `too_many_requests`, `request_too_large`, and `unavailable`.

`WebSearchBackendRequest`

| Field | Type | Meaning |
|---|---|---|
| `query` | string | |
| `allowedDomains`, `blockedDomains` | optional string[] | An explicit empty allow-list rejects all results; an empty blocked list excludes nothing |
| `userLocation` | optional `{city?, region?, country?, timezone?, coordinates?: {latitude, longitude}}` | Only `country` and `coordinates` are used |
| `language` | optional BCP-47 tag | |
| `maxResults` | optional number | Defaults to 10 |
| `recencyDays` | optional number | |
| `publishedAfter`, `publishedBefore` | optional date string | Take precedence over `recencyDays` |
| `signal` | optional AbortSignal | Passed to HTTP requests and retry delays |

| Type | Shape |
|---|---|
| `WebSearchImageResult` | `imageUrl` and optional `sourceUrl`, `title`, `domain`, `description` |
| `WebSearchBackendResult` | `{type:"ok", results: [{source, title, pageAge?, content: [{type:"text", text}]}]}` or error |
| `WebSearchImageBackendResult` | `{type:"ok", images: WebSearchImageResult[]}` or error |
| `WebSearchFetchPageRequest` | `urls: string[]`, optional `maxBytes` (UTF-8 byte limit per page), optional `signal` |
| `WebSearchFetchPageResult` | `{type:"ok", pages: [{url, title?, content, truncated, fullContentBytes}], failures: [{url, errorCode, message?}]}` or error |
| error | `{type:"error", errorCode, message?}` |
| `WebSearchPreviewResult` | `title`, `url`, `pageAge?`, `previewText` |
| `WebSearchBackend` | `search`, `searchImages`, `fetchPage` |
| `ConfiguredWebSearchBackend` | `{type:"disabled"}`, `{type:"missing-credential", backend}`, `{type:"enabled", backend, impl}` |
| `WebSearchConfigConnectionTestResult` | `{ok:true, backend, query, results}` or `{ok:false, backend, query, error:{code, message}}` |

## 4. Utilities

### text.ts — truncatePreservingCodePoints(s, max)

Count UTF-16 code units. Return the input unchanged if its length is at most max. Otherwise take the first max units and drop the last one if it is a high surrogate. Leave existing lone low surrogates unchecked.

### backends/truncate.ts — truncateUtf8(content, maxBytes)

Return `{content, truncated, fullContentBytes}`. `fullContentBytes` is the UTF-8 byte length, counting each lone surrogate as the three bytes of U+FFFD. If the content fits within maxBytes, return it unchanged, preserving lone surrogates. Otherwise back up from maxBytes to a code point boundary and decode the prefix. Decoding replaces lone surrogates with U+FFFD and strips one leading U+FEFF through BOM handling.

### domain-normalize.ts

`DOMAIN_PATTERN`

```
^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)(?:\.(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?))+$
```

| Function | Behavior |
|---|---|
| `normalizeDomainEntry(raw)` | Trim and lowercase the input. Return the result if it matches, otherwise null. The IP address `1.2.3.4` is valid. Single labels, trailing dots, `_`, non-ASCII characters, schemes, and ports are invalid. U+212A becomes valid when lowercased to `k`. |
| `normalizeDomainList(raw)` | `undefined` yields an empty array. Otherwise normalize each entry and discard invalid entries, preserving order and duplicates. |
| `extractUrlHostname(url)` | Return the `hostname` from WHATWG URL parsing, or `undefined` if empty or parsing fails. |

## 5. backends/shared.ts

| Symbol | Behavior |
|---|---|
| `MAX_WEB_SEARCH_QUERY_LENGTH` | 1000 |
| `RETRY_DELAYS_MS` | 1000, 2000, 4000, 8000 |
| `RETRYABLE_HTTP_STATUS` | 429, 500, 502, 503, 504 |
| `MAX_PROVIDER_ERROR_BODY_BYTES` | 8192 |
| `discardResponseBody(response)` | Cancel the body and ignore failures. |
| `httpStatusToErrorCode(status)` | Map 429 to `too_many_requests`, 413 to `request_too_large`, 400 to `invalid_tool_input`, and all other statuses to `unavailable`. |
| `toWebSearchTextBlocks(content)` | A string that remains nonempty after trimming yields `[{type:"text", text:<trimmed value>}]`. Otherwise return `[]`. |
| `concatChunks(chunks, totalBytes)` | Concatenate the bytes. |

`fetchWithRetry(doFetch, signal?)` issues a request. Return the response if the status is non-retryable or four delays have already elapsed. Otherwise discard the body, wait the corresponding number of milliseconds, and retry. Make at most five requests. Ignore `Retry-After` and apply no jitter. Propagate thrown request errors immediately without retrying. An abort during a delay fails with the signal's reason.

`validateWebSearchQuery(query)` returns `{type:"ok", query:<trimmed value>}` or `{type:"error", result}`.

| Condition | `errorCode` | `message` |
|---|---|---|
| Empty after trimming | `invalid_tool_input` | `Search query must not be empty.` |
| UTF-16 length exceeds 1000 after trimming | `query_too_long` | `Search query must be at most 1000 characters.` |

`parseIsoDateMs(value, field)` returns `undefined` for an omitted value. Trim the input and parse it with `Date.parse` (section 17). For an empty or invalid string, throw `RangeError` with the message `<field> must be a valid ISO 8601 date-time string: '<original value>'.`

`resolveWebSearchDateFilter(request)` applies the following rules in order.

1. Parse `publishedAfter`, then `publishedBefore`.
2. If both bounds exist and after is later than before, throw `RangeError` with the message `publishedAfter must not be later than publishedBefore.` Equal bounds are valid.
3. If either bound exists, return `{kind:"range", afterMs?, beforeMs?}` and ignore `recencyDays`.
4. If `recencyDays` is present, return `{kind:"relative", range}`. Map values ≤1 to `day`, ≤7 to `week`, ≤30 to `month`, and all others (including NaN) to `year`.
5. Otherwise return `undefined`.

`resolveFetchPageMaxBytes(maxBytes)` defaults to 10240. Otherwise round down. If the value is nonfinite or rounds down to ≤0, throw `RangeError` with the message `maxBytes must be a positive finite number: <String(original value)>.`

`readBodyCapped(response, maxBytes)` reads the body stream until it reaches maxBytes, then immediately stops and cancels the body. Use nonfatal UTF-8 decoding, replacing invalid bytes with U+FFFD and stripping the leading BOM. Return empty text for an absent body. Propagate read errors.

`extractWebSearchBackendErrorMessage(response)` reads up to 8192 bytes. Empty text yields `undefined`. Return the text if JSON parsing fails or the parsed value is not an object. For objects, take the first string (including an empty string) in this order — `detail`, `error`, `error.message`, `message`, `userMessage`, `technicalDetails`. If none qualifies, return the entire text. Truncating oversized JSON causes parsing to fail, so return the text from the first 8192 bytes.

## 6. HTTP transport conventions

`createTavilyWebSearchBackend`, `createMicrosoftWebIqWebSearchBackend`, and `createJinaWebSearchBackend` all have the signature `(apiKey, {fetch?}?)` and return a stateless `WebSearchBackend`. The Go implementation should allow HTTP client injection.

- Requests use global fetch and connect directly, bypassing the gateway's proxy dial. The module uses the default fetch timeouts of 10 seconds to connect, 300 seconds for response headers, and 300 seconds between body chunks.
- `JSON.stringify` produces JSON bodies with keys in the order listed here, no whitespace, unescaped non-ASCII characters, and lone surrogates encoded as `\udXXX`.
- Follow up to 20 redirects automatically. For POST, 301, 302, and 303 switch to GET and remove the body and `content-type`. Statuses 307 and 308 preserve the method and body. On a change of origin, remove `authorization` and retain `x-apikey`. Return a 3xx response without `location` as an ordinary response.
- Decode JSON responses as nonfatal UTF-8, strip the leading BOM, then use ordinary `JSON.parse` without preserving raw numbers.

HTTPS connections offer `http/1.1` followed by `h2` via ALPN. The server selects the protocol. The reference runtime adds headers to those set by the code. The wire order is as follows.

1. HTTP/1.1 uses `host` and `connection: keep-alive`. HTTP/2 uses `:authority`, `:method`, `:path`, and `:scheme`.
2. Headers set by the code, in insertion order with lowercase names.
3. `accept: */*` (unless set by the code), `accept-language: *`, `sec-fetch-mode: cors`, `user-agent: node`.
4. `accept-encoding: br, gzip, deflate, zstd`. Plain HTTP uses `gzip, deflate` and occurs only on redirects to `http:`.
5. `content-length` when a body is present.

Responses are automatically decompressed according to `content-encoding` for the four encodings above. Vectors record only headers set by the code.

Each backend's `catch` includes error text in the result sent to the client, so transport error messages must match exactly.

| Case | Error |
|---|---|
| DNS, connection, or TLS failure, connection or response header timeout, disconnect before response headers, or too many redirects | `TypeError` with `fetch failed` |
| Disconnect, timeout, or decompression failure while reading the body | `TypeError` with `terminated` |
| Signal abort, including during body reads | Throw the signal's reason itself, even a non-Error value. The default is `AbortError` with `This operation was aborted` |
| Header value contains a character above U+00FF | `TypeError` with `Cannot convert argument to a ByteString because the character at index <i> has a value of <code> which is greater than 255.` Here i is the UTF-16 index in the entire header value, including `Bearer `. |
| Header value contains NUL or an interior CR or LF | `TypeError` with `Headers.append: "<header value>" is an invalid header value.` |
| Header value contains another control character (except HTAB) or U+007F | `TypeError` with `fetch failed` |
| Invalid JSON response | `SyntaxError` with the text specified in `libs-json.md` |

Strip leading and trailing SP, HTAB, CR, and LF from header values. Send U+0080 through U+00FF as single Latin-1 bytes. Header errors occur before dispatch.

## 7. Tavily

`TAVILY_SEARCH_URL` is `https://api.tavily.com/search` and `TAVILY_EXTRACT_URL` is `https://api.tavily.com/extract`. All requests use POST with `authorization: Bearer <key>` followed by `content-type: application/json`. Tavily never retries.

| Symbol | Behavior |
|---|---|
| `tavilyDomainList(domains)` | Return the result of `normalizeDomainList`, or `undefined` if empty. |
| `toTavilyLanguage(language)` | Trim, replace `_` with `-`, and lowercase. Map `zh`, `zh-hans`, `zh-hans-*`, `zh-cn`, and `zh-sg` to `zh-cn`. Map `zh-hant`, `zh-hant-*`, `zh-tw`, `zh-hk`, and `zh-mo` to `zh-tw`. Otherwise take the segment before the first `-`. Use it if it consists of exactly two `[a-z]` letters, otherwise return `undefined` (`zh-xx` yields `zh`). |
| `normalizeResult(value)` | Require both `title` and `url` to be strings, otherwise return null. Produce `{source:url, title, pageAge?, content}`. If `published_date` is nonempty after trimming, set `pageAge` to the original value. Process content with `toWebSearchTextBlocks`. |

### executeTavilySearch(request, includeImages)

1. Call `validateWebSearchQuery` and return its error on failure.
2. Set limit to `maxResults` or 10, with no upper bound.
3. Build the body in key order — `query`, `max_results`, `country`? (original unvalidated text if nonempty after trimming), `language`?, `include_domains`?, `exclude_domains`?, `include_images: true` and `include_image_descriptions: true` (image searches only), then the date fields.
4. Call `resolveWebSearchDateFilter` outside `try`, so a `RangeError` rejects the entire call. For `range`, set `start_date`? and `end_date`? to the first 10 characters of the UTC `toISOString` string. Years outside 0 through 9999 can produce strings such as `-000001-12`. For `relative`, set `time_range`.
5. Send the request.

| Response | Result |
|---|---|
| Non-2xx | Return an error with the status-derived code and extracted message. If the text is absent, use `Tavily rate limited the request.` for 429, `Tavily rejected the search query.` for 400, `Tavily rejected the request as too large.` for 413, and `Tavily search failed.` otherwise. |
| 2xx with a non-object payload or a non-array `results` | `unavailable` with `Tavily returned an unexpected payload shape; check provider status.` |
| Thrown error | `unavailable` with the message of the `Error`, or `Tavily search failed.` for a non-Error value |

`search` applies `normalizeResult` to each entry, drops nulls, and takes the first limit entries. `searchImages` calls `collectTavilyImages(results, images, limit)`.

### collectTavilyImages(results, rawImages, limit)

Process each result's `images` array in order, then the top-level `images` array. Skip non-object results and non-array `images` values. Use the result's `url` and `title` as source metadata when nonempty after trimming. Top-level images have no source metadata.

A string entry supplies imageUrl directly. An object must have a string `url`. Keep `description` if nonempty after trimming. Ignore other entries. Skip an imageUrl if it is empty after trimming, has already appeared, or the count has reached limit. Set `domain` to `extractUrlHostname(sourceUrl or imageUrl)`. If a source URL exists but lacks a hostname, there is no fallback. Key order is `imageUrl`, `sourceUrl`?, `title`?, `domain`?, `description`?. The internal helpers are `pushImage` and `readImageEntry`.

### fetchPage

1. Call `resolveFetchPageMaxBytes` before anything else. An error rejects the call.
2. Send one POST with body `{"urls":[…],"extract_depth":"basic","format":"markdown"}`, even when `urls` is empty.

| Response | Result |
|---|---|
| Non-2xx | Error with the extracted message or `Tavily extract failed (HTTP <status>).` |
| 2xx with a non-object payload | `unavailable` with `Tavily extract returned an unexpected payload.` |
| Neither `results` nor `failed_results` is an array | `unavailable` with `Tavily extract returned an unexpected payload shape; check provider status.` |
| Thrown error | `unavailable` with the error message or `Tavily extract failed.` |

One array suffices. Treat the other as empty if necessary. In both arrays, keep only objects with a string `url`. Each page has the shape `{url, title? (nonempty string), content, truncated, fullContentBytes}`. Take its content from `raw_content`, default to an empty string for non-strings, and apply `truncateUtf8`. Each failure has the shape `{url, errorCode:"unavailable", message? (nonempty string from error)}`.

## 8. Microsoft Web IQ

| Constant | Value |
|---|---|
| `MICROSOFT_WEB_IQ_SEARCH_URL` | `https://api.microsoft.ai/v3/search/web` |
| `MICROSOFT_WEB_IQ_IMAGE_SEARCH_URL` | `https://api.microsoft.ai/v3/search/images` |
| `MICROSOFT_WEB_IQ_BROWSE_URL` | `https://api.microsoft.ai/v3/browse` |
| `MICROSOFT_WEB_IQ_IMAGE_MAX_RESULTS` | 30 |
| `MICROSOFT_WEB_IQ_BROWSE_DEFAULT_MAX_LENGTH` | 50000 |
| `MICROSOFT_WEB_IQ_BROWSE_MAX_LENGTH` | 500000 |

`postMicrosoftJson(httpFetch, apiKey, url, body, signal?)` sends a POST via `fetchWithRetry` with `content-type: application/json` followed by `x-apikey: <key>`. All three endpoints use this helper.

| Symbol | Behavior |
|---|---|
| `toMicrosoftQuery(request, query)` | Join the query, one `site:<domain>` per allowed domain, and one `-site:<domain>` per blocked domain with spaces. |
| `toMicrosoftRegion(userLocation)` | Trim country and uppercase it if it matches `/^[a-z]{2}$/i`. Otherwise return `undefined`. |
| `toMicrosoftLanguage(language)` | Trim, take the segment before the first `-` or `_`, and lowercase it. Require exactly two `[a-z]` letters. |
| `toMicrosoftLocation(userLocation)` | If coordinates exist and latitude is in [-90, 90] and longitude in [-180, 180], return `lat:<latitude>;long:<longitude>` using JavaScript number formatting. Otherwise return `undefined`. NaN is invalid. |
| `formatIsoUtcWholeSeconds(ms)` | Truncate the milliseconds from `toISOString`. |
| `toMicrosoftFreshness(request)` | For a relative filter, use `day` or the corresponding range name. For a range, use `<start>/<end>` with `..` for each missing bound. Without a filter, return `undefined`. |

### search

1. Validate the query.
2. Body keys in order are `query` (including site filters), `count` (limit, uncapped), `contentFormat:"passage"`, `region`?, `language`?, `location`?, `freshness`?. Date errors occur outside `try` and reject the call.
3. For 2xx, a non-object payload or a non-array `webResults` yields `unavailable` with `Microsoft Web IQ returned an unexpected payload shape; check provider status.` Otherwise apply `normalizeResult` to each entry, drop nulls, and take the first limit entries.
4. For non-2xx after retries, use the extracted message. If absent, use `Microsoft Web IQ rate limited the request.` for 429, `Microsoft Web IQ rejected the search query.` for 400, `Microsoft Web IQ rejected the request as too large.` for 413, and `Microsoft Web IQ search failed.` otherwise.
5. For thrown errors, return `unavailable` with the message or `Microsoft Web IQ search failed.`

`normalizeResult(value)` uses the same validity criteria as Tavily. For `pageAge`, prefer `lastUpdatedAt` if nonempty after trimming, otherwise use `crawledAt`. Keep the original value.

### searchImages

Body keys in order are `query` (without domain filters), `maxResults: min(limit, 30)`, `region`?, `language`?. Ignore dates and location without validating them. A 2xx response requires an `imageResults` array, otherwise the message is `Microsoft Web IQ image search returned an unexpected payload shape; check provider status.` For a non-2xx response without text, use `Microsoft Web IQ image search failed (HTTP <status>).` For a non-Error exception, use `Microsoft Web IQ image search failed.` Apply `normalizeImageResult`, drop nulls, and take the first limit entries.

`normalizeImageResult(value)` requires a nonempty `url` after trimming. Keep only text fields that remain nonempty after trimming. Map `hostPageUrl` to `sourceUrl`, keep `title`, and map `caption` to `description`. Use the trimmed `domain` if present, otherwise use `extractUrlHostname(sourceUrl or imageUrl)`. Key order matches Tavily.

### fetchPage

1. If `urls` is empty, immediately return an empty ok result without validating maxBytes.
2. Call `resolveFetchPageMaxBytes` and set `maxLength = min(500000, max(50000, maxBytes))`.
3. Run `browseOneUrl` concurrently for every URL with no concurrency limit.

The body keys for `browseOneUrl` are `url`, `maxLength`, `liveCrawl:"fallback"`, `contentFormat:"markdown"`, and `renderDynamicPages:true` in that order.

| Response | Result |
|---|---|
| 202 | cold |
| Non-2xx | fail with httpStatus set to the response status and the extracted message or `HTTP <status>` |
| 2xx with a non-object payload or a non-string `url` | fail with httpStatus set to the response status and `Microsoft Web IQ browse returned an unexpected payload.` |
| 2xx | ok with the response's `url`, string `title` (possibly empty), and `content` |
| Thrown error (including JSON errors) | fail with httpStatus 0 and the error text or `String(value)` |

If every outcome is fail with httpStatus 0 or ≥500, return `{type:"error", errorCode:"unavailable", message:<first URL's message>}`. Otherwise build pages and failures in URL order. For ok, apply `truncateUtf8(content or "", maxBytes)`. For cold, return `{url, errorCode:"unavailable", message:"live crawl pending"}`. For fail, derive errorCode from the status, additionally mapping 430 to `too_many_requests`, and set `url` to the requested URL.

## 9. Jina

| Constant | Value |
|---|---|
| `JINA_SEARCH_URL` | `https://s.jina.ai/` |
| `JINA_READER_URL` | `https://r.jina.ai/` |
| `JINA_SEARCH_MAX_TOKENS_PER_RESULT` | 500 |
| `JINA_SEARCH_MAX_COUNT` | 20 |

`JINA_WORLD_LANGUAGES`

```
af ak sq am ar hy az eu be bem bn bh bs br bg km ca chr ny zh-cn zh-tw co hr cs da nl en eo et ee fo
tl fi fr fy gaa gl ka de el gn gu ht ha haw iw hi hu is ig id ia ga it ja jw kn kk rw rn kg ko kri
ku ckb ky lo la lv ln lt loz lg ach mk mg ms ml mt mi mr mfe mo mn sr-ME ne pcm nso no nn oc or om ps
fa pl pt pt-br pt-pt pa qu ro rm nyn ru gd sr sh st tn crs sn sd si sk sl so es es-419 su sw sv tg ta
tt te th ti to lua tum tr tk tw ug uk ur uz vi cy wo xh yi yo zu
```

`toJinaLanguage(language)` normalizes input as Tavily does. Apply these rules in order. Map `sr-me` to `sr-ME`. Apply Tavily's Chinese language rules. Map `he` or `he-*` to `iw`. Use the full value if it belongs to the set, then try its first segment. Otherwise return `undefined`. For `zh-xx`, the set excludes `zh`, so the result is `undefined`.

| Symbol | Behavior |
|---|---|
| `parseEnvelope(payload)` | For an object with numeric `code`, return `{code, status?, data, name?, message?}`, dropping optional fields of the wrong type. Otherwise return null. |
| `isAssertionEmptyResults(envelope)` | `name` equals `AssertionFailureError` and `message` matches `/no search results/i`. |
| `buildSiteHeader(allowedDomains)` | Normalize and join with `, `. Return `undefined` if empty. |
| `normalizeSearchResult(value)` | Require strings for `title` and `url`. Use `content` if it is a string, otherwise use a string `description` (an empty `content` string still takes precedence). If `publishedTime` is nonempty after trimming, set `pageAge` to the original value. |
| `normalizeImageSearchResult(value)` | Require a nonempty `imageUrl` after trimming. Use `url` as `sourceUrl`. Keep `title` and `description` only if nonempty after trimming. Derive `domain` from the hostname. |

### runSearch(query, request, limit, searchType)

Set limit to `min(maxResults or 10, 20)`. Send a single GET without retries. Append form-urlencoded parameters to `https://s.jina.ai/?` in this order — `q`, `count`, `type=images` (images only), `gl`? (lowercase country if it consists of two ASCII letters after trimming), `hl`?. Encode spaces as `+`. Leave ASCII letters, digits, and `*-._` unchanged. Encode all other UTF-8 bytes as uppercase `%XX`, including `~`. Treat lone surrogates as U+FFFD.

Headers in order are `authorization: Bearer <key>`, `accept: application/json`, `x-max-tokens: 500`, `x-site`?. Ignore blockedDomains, dates, and coordinates. Invalid dates cause no error.

Read the response as JSON. Treat any read or parse failure as null.

| Condition | Result |
|---|---|
| Non-2xx and `isAssertionEmptyResults` | ok with empty results regardless of status |
| Non-2xx | Derive the code from the status. Use the envelope's `message` or `Jina search failed (HTTP <status>).` |
| 2xx with a null envelope or non-array `data` | `unavailable` with `Jina search returned an unexpected payload shape; check provider status.` The value of `code` is unchecked. |
| Request throws | `unavailable` with the error message or `Jina search failed.` |

`search` and `searchImages` validate the query first, then normalize results, drop nulls, and take the first limit entries.

### fetchPage

1. If `urls` is empty, immediately return an empty ok result.
2. Run `readOneUrl` concurrently for every URL with no concurrency limit.
3. If all outcomes are hard failures, return an error under the same rules as Microsoft Web IQ.
4. **Only then** call `resolveFetchPageMaxBytes`. For invalid maxBytes, the requests have already been sent when the call rejects with `RangeError`. This error never occurs if all outcomes are hard failures.
5. Build pages and failures in URL order, with no special handling for cold or 430.

`readOneUrl` sends a POST via `fetchWithRetry` to the reader URL with headers `authorization`, `accept: application/json`, and `content-type: application/json` in that order and body `{"url":…}`.

| Response | Result |
|---|---|
| Non-2xx | fail with the extracted message or `HTTP <status>` |
| Null envelope | fail with `Jina reader returned an unexpected payload shape.` |
| `extractReaderPage` returns null | fail with the envelope's `message` or `Jina reader returned no content.` |
| Thrown error | fail with httpStatus 0 and the error text or `String(value)` |

For a fail outcome on a 2xx response, the status maps to errorCode `unavailable`.

`extractReaderPage(envelope, requestedUrl)` requires `code` to equal 200 and `data` to be an object, otherwise it returns null. For `url`, use `data.url` if it is a string, otherwise use the requested URL. Default `content` to an empty string for non-strings. Keep `title` if it is a nonempty string.

## 10. backend.ts

`BACKEND_FACTORIES` maps names to keys and constructors. `tavily` uses `config.tavily.apiKey`, `microsoft-web-iq` uses `config.microsoftWebIq.apiKey`, and `jina` uses `config.jina.apiKey`.

`resolveConfiguredWebSearchBackend(config)` maps `disabled` to `{type:"disabled"}`. An empty key string yields `{type:"missing-credential", backend}`. Otherwise return `{type:"enabled", backend, impl}`.

`toPreviewText(content)` joins the text blocks with `\n` and takes the first 280 UTF-16 code units, potentially splitting a surrogate pair.

`testWebSearchConfigConnection(config)` always uses the query `React documentation`.

| Case | `error.code` | `error.message` |
|---|---|---|
| disabled | `disabled` | `Search backend is disabled.` |
| Missing key | `missing_credential` | `Missing API key for <backend>.` |
| Search returns an error | Its errorCode | Its message or `Search test failed.` |
| No results | `no_results` | `Search returned no preview results.` |

On success, `results` contains `{title, url, pageAge?, previewText}` for the first three entries. The test records no usage and passes neither signal nor maxResults.

## 11. config.ts

`DEFAULT_WEB_SEARCH_CONFIG` is `{backend:"disabled", tavily:{apiKey:""}, microsoftWebIq:{apiKey:""}, jina:{apiKey:""}, passthroughOpenAiSearch:{enabled:false, upstreamId:"", model:""}}`. `FIXED_WEB_SEARCH_CONFIG_TEST_QUERY` is `React documentation`. `parseWebSearchConfigDefault()` returns a fresh deep copy.

`parseWebSearchConfigStrict(input)` checks the following conditions in order and throws `Error` on the first violation.

| Condition | Message |
|---|---|
| Input is not an object | `search config must be a JSON object` |
| Invalid backend | `search config backend must be one of 'disabled', 'tavily', 'microsoft-web-iq', 'jina', got <JSON.stringify(value)>`, using `undefined` for a missing value |
| Check `tavily`, `microsoftWebIq`, and `jina` in order for a non-object value | `search config <name> must be an object` |
| Its `apiKey` is not a string | `search config <name>.apiKey must be a string` |
| Passthrough is not an object | `search config passthroughOpenAiSearch must be an object` |
| Any of the three fields has the wrong type | `search config passthroughOpenAiSearch must contain enabled, upstreamId, and model` |
| Passthrough is enabled and upstreamId or model is empty after trimming | `enabled OpenAI search passthrough requires an upstream and model` |

The result contains only known fields. Trim all strings.

`loadWebSearchConfig(repo = getRepo())` returns the defaults if stored is null. Otherwise parse strictly and throw on corrupt data. `saveWebSearchConfig(config, repo = getRepo())` parses first, skipping the write on failure. On success, write and return the parsed result.

## 12. Usage recording

`recordWebSearchUsage({backend, keyId, action, requests?, repo?})` calls `webSearchUsage.record({backend, keyId, action, hour: currentHour(), requests: requests ?? 1})`. The repo defaults to `getRepo()`. Errors propagate.

`runAndRecordSearchUsage(opts, execute)` runs the backend and then awaits a single `search` write whether the backend succeeds, returns an error, or throws. Log write failures with `console.error("Web search usage record error:", error)` and ignore them, preserving the original result or exception.

| Function | Call | Usage |
|---|---|---|
| `runWebSearchAndRecordUsage` | `backend.search` | `search`, requests = 1 |
| `runWebImageSearchAndRecordUsage` | `backend.searchImages` | `search`, requests = 1 |
| `fetchPageAndRecordUsage` | `backend.fetchPage` | One `fetch_page` record with requests equal to the URL count |

Both search methods first validate the trimmed query using `validateWebSearchQuery`. Return its error directly for an empty query or more than 1000 UTF-16 code units, skipping the backend and usage write. Pass the original request, including query whitespace, to the backend on success. Once invoked, the backend counts as one request even for an HTTP 400 with the same error code as a local rejection. Usage writes run independently of request cancellation.

## 13. service.ts

Create `createLocalWebSearchService({repo})` once per request. It returns the following methods.

| Method | Behavior |
|---|---|
| `loadConfig()` | Memoize `loadWebSearchConfig(repo)` so concurrent calls share one read. Clear the cached promise on failure so the next call retries. |
| `resolveBackend()` | Memoize `loadConfig` followed by `resolveConfiguredWebSearchBackend`. Clear the cached promise on config failure. After success, return the same backend instance. |
| `search`, `searchImages`, `fetchPage` | Call the corresponding function in section 12 with this repo. |
| `createSession(opts)` | Return a `WebSearchExecutionSession`. Copy `apiKeyId`, `filters`, `includeSearchActionSources`, optional `responseLength`, and optional `signal`. Create a fresh empty `pageCache`, set `getBackend` to `resolveBackend`, and include `repo`. |

## 14. operations.ts parsing

### Result counts

`CONTEXT_SIZE_TO_MAX_RESULTS` maps `low` to 10, `medium` to 20, and `high` to 40. `DEFAULT_SEARCH_CONTEXT_SIZE` is `medium`. `isSearchContextSize` and `isSearchResponseLength` are the two protocols predicates. They accept only `low`, `medium`, `high` and `short`, `medium`, `long`, respectively. `maxResultsForContextSize(size)` looks up the size, defaulting to `medium` when omitted. `maxResultsForResponseLength(length)` maps `short` to 10, `medium` to 20, and `long` to 40.

### Types

`WebSearchFilters` has optional fields `allowedDomains`, `blockedDomains`, `userLocation` (`city`, `region`, `country`, `timezone`), and `maxResults`.

`WebSearchOperation` uses `kind` as its discriminant.

| `kind` | Fields |
|---|---|
| `search` | `arrayIndex`, `query`, and optional `domains`, `recencyDays`, `error`, `errorKind` |
| `open` | `arrayIndex`, `url`, and optional `error`, `errorKind` |
| `find` | `arrayIndex`, `url`, `pattern`, and optional `error`, `errorKind` |
| `unsupported` | `subProperty`, `arrayIndex` |
| `wrong-type` | `subProperty` (`search_query`, `open`, `find`), `actualType` |

`errorKind` is `invalid-ref` or `missing-arg`. `ParsedWebSearchOperations` is either `{kind:"ops", ops}` or `{kind:"malformed"}`.

### Supported features

| Symbol | Value |
|---|---|
| `SUPPORTED_KEYS` | `search_query`, `open`, `find` |
| `SUPPORTED_SCALAR_COMMANDS` | `response_length` |
| `LOCAL_SUPPORTED_COMMAND_FIELDS` | `search_query` — `q`, `recency`, `domains`. `open` — `ref_id`. `find` — `ref_id`, `pattern` |
| `UNSUPPORTED_LOCAL_WEB_SEARCH_FEATURE_ERROR_NAME` | `UnsupportedLocalWebSearchFeatureError` |

`UnsupportedLocalWebSearchFeatureError` extends `Error`. Its `name` is the constant above. The constructor takes a path and sets the message to ``The configured web search backend does not implement OpenAI search feature `<path>`.``

`assertLocalWebSearchSupport(commands)` first checks all top-level keys in input order and throws this error on the first violation. Skip keys with null values. `response_length` must satisfy `isSearchResponseLength`, otherwise the path is `commands.response_length`. For a key outside `SUPPORTED_KEYS`, use `commands.<key>`. Then check nested fields in the order `search_query`, `image_query`, `open`, `find`. Skip non-array values. For each element i, call `assertObjectHasOnly` with the path `commands.<key>[<i>]`. `assertObjectHasOnly(value, allowed, path)` ignores non-objects, arrays, and fields with null values. For any other disallowed field, throw with the path `<path>.<field>`.

### parseWebSearchOperations(args)

Null yields `malformed`. Otherwise produce ops in the fixed order `search_query`, `open`, `find`, then all remaining keys. Missing keys produce no op. A non-array value (including null) produces one `wrong-type` op. `describeJsonType` returns `null`, `array`, or the JavaScript `typeof` result. A raw number yields `object`.

`stringField(entry, key)` returns the property if entry is an object or array and the property is a string. Otherwise return an empty string.

| Command | Per-entry rules |
|---|---|
| `search_query` | If `q` is empty, set query to an empty string and report missing `q` with `missing-arg`. Otherwise keep the untrimmed query. For a `domains` array, keep only string entries and include the list only if nonempty. A nonnegative safe integer in `recency` supplies `recencyDays`, including exact raw integer representations such as `3.0`. Nonintegral or unsafe raw values are rejected. |
| `open` | If `ref_id` is empty, set url to an empty string and report missing `ref_id`. If `isUrl` fails, keep the original url and report `invalid-ref`. |
| `find` | Check in order for an empty `ref_id` (keep pattern), validity under `isUrl`, and an empty `pattern` (keep url). |

`isUrl(s)` requires successful WHATWG URL parsing, a protocol of `http:` or `https:`, and a nonempty hostname. `https:a.com` and URLs with surrounding spaces are valid. The op preserves the original text.

`missingArgError(field)` — `Error: missing required argument "<field>".`
`refIdError(refId)` — `Error: ref_id must be a fully-qualified URL in the gateway shim (got '<refId>'). The gateway shim does not preserve prior-call ids across turns.`

Process remaining keys except `response_length` in key order. Each array element produces one `unsupported` op. Empty arrays produce none. Any other value (including null) produces one op with `arrayIndex` set to 0.

## 15. operations.ts IR and text

`WebSearchCallIR` has the shape `{action, results, outputText?}`. Each `results` entry has the shape `{type:"text_result", url, title, snippet}`.

| Function | Result |
|---|---|
| `searchIrFromQueries(queries, results, sources?)` | Action `{type:"search", query:<joined with " \| ">, queries, sources?}` |
| `searchIr(query, results, sources?)` | Same as above for a single query |
| `openPageIr(url, results)` | Action `{type:"open_page", url}`, omitting `url` when url is empty |
| `findInPageIr(url, pattern, results)` | action`{type:"find_in_page", url, pattern}` |
| `schemaErrorIr(queryLabel, title, snippet)` | Search action with the label as query and the sole entry in queries, plus one result with an empty url |
| `unsupportedLocalWebSearchFeatureIr(action, message)` | Use the supplied action. Set the result title to `Unsupported search feature`, the snippet to message, and `outputText` to message. |
| `errorSnippet(title, snippet)` | Result with an empty url |

Error text

| Function | Text |
|---|---|
| `searchFailedText(m)` | `Search failed: <m>` |
| `openFailedText(url, m)` | ``Error fetching URL `<url>`: <m>`` |
| `unsupportedOperationError(p)` | Use the path `commands.<p>` for an `UnsupportedLocalWebSearchFeatureError`. |
| `wrongTypeOperationText(p, t)` | ``Error: the `<p>` sub-property must be an array of objects; got <t>.`` |

`actionSearchQueries(action)` returns `queries` if present (even an empty array). Otherwise, if `query` is present, return `[query]`. In all other cases return `[]`.

`renderWebSearchCallOutput(ir)` returns `outputText` if present (even an empty string). Otherwise call `renderOperationOutputText`.

- `search` joins the queries with ` | ` to form the label. `formatSearchResultsText` emits `Search results for "<label>":` on the first line followed by a blank line. For zero results, emit `(no results)`. Otherwise format each entry as `[<n>] <title>\n<url>\n<snippet>`, numbering from 1 and separating entries with a blank line.
- `open_page` returns the first result's snippet, or `Open <url or "(no url)">: (no body returned)` if absent.
- `find_in_page` returns the first result's snippet, or an empty string if absent.

### Domain filtering

Domain rules accept a hostname and an optional path prefix containing `*` wildcards. Hosts match themselves and subdomains, including a URL hostname with a trailing dot. Paths retain case, normalize percent-encoded unreserved bytes and non-ASCII UTF-8, and require a path boundary after the last literal segment unless it ends in a wildcard. Escaped separators and wildcards are not decoded. Invalid URL hosts are rejected. An explicitly empty or entirely invalid allowed list denies all; blocked rules take precedence.

The shared search service sends only hostname hints to the backend. A path-specific exclusion must not exclude the entire host. All returned text and image hits are checked against the original domain rules and per-query host scope. A provider click URL may identify a known destination host without identifying its destination path: a restricted request accepts that destination only if a whole-host allowance covers it and no exclusion covers it. Unknown destination hosts are rejected when a filter applies. Internal destination metadata is removed before returning hits to callers.

### In-page search

`findMatches(text, pattern, {maxMatches, contextChars})` returns `[]` for an empty pattern. Apply JavaScript `toLowerCase` separately to text and pattern. Find up to maxMatches nonoverlapping matches in order in the lowercase text. Use indices from the lowercase text to slice `before`, `matched`, and `after` from the **original text**. Limit `before` and `after` to contextChars code units each. The length of `matched` equals the lowercase pattern length. Preserve the resulting misalignment when lowercasing changes the length (as with `İ`). Context boundaries may split surrogate pairs. `FindMatch` has the shape `{before, matched, after}`.

`formatMatches(pattern, url, matches)` returns ``No matching `<pattern>` found on <url>.`` when there are no matches. Otherwise use the following format.

```
<n> match for pattern: `<pattern>`

Match 1:
"...<before>[<matched>]<after>..."

Match 2:
…
```

Use `matches` when n exceeds 1. Join lines with `\n` and strip trailing whitespace.

`truncateString(s, maxChars)` returns the input unchanged if it fits. Otherwise use the result of `truncatePreservingCodePoints` followed by `…` (U+2026). `MAX_SEARCH_SNIPPET_CHARS` is 2048.

## 16. operations.ts execution

`WebSearchExecutionSession` contains optional `responseLength`, `getBackend`, `filters`, `apiKeyId`, `pageCache: Map<url, PageCacheEntry>`, `includeSearchActionSources`, optional `signal`, and optional `repo`. `PageCacheEntry` has the shape `{content, truncated, fullContentBytes, title?}`. `WebSearchPageFetchMap` is an ordered map from URLs to `{ok:true, cached}` or `{ok:false, output}`.

`resolveActiveBackend(session)` calls `getBackend` and propagates its errors. A disabled backend yields `{unavailable:"Web search backend is not configured on this gateway."}`. A missing credential yields `{unavailable:"Web search backend <backend> is missing its credential on this gateway."}`.

### Search

Allowed-domain intersection compares normalized hostnames, retaining the more specific hostname for every overlapping parent/subdomain pair. Query overrides are local to the query and do not change the restrictions for other operations. An explicitly empty intersection skips the operation without contacting the backend or recording usage.

`runOneSearchQuery(op, session, active)`

1. Compute allowedDomains. For an empty array, immediately return `{results: []}` without a backend call, usage write, or sources. This also applies when `filters.allowedDomains` is an empty array.
2. Build the request with `query`, `maxResults` (use the mapping for `responseLength` when present, otherwise `filters.maxResults`), `allowedDomains`, `blockedDomains`, `userLocation`, `recencyDays`?, and `signal`?.
3. Call `runWebSearchAndRecordUsage`.
4. For an error result, return one `errorSnippet("Search error", searchFailedText(message or errorCode))` without sources.
5. For ok, produce `{type:"text_result", url:source, title, snippet}` per entry. Join the content blocks with `\n` and apply `truncateString(…, 2048)` to form the snippet. When `includeSearchActionSources` is set, include `sources: [{type:"url", url}]`.
6. If an exception occurs after the signal has aborted, rethrow it unchanged. Otherwise handle it as an error using the error text or `String(value)` as the message. A returned backend error result never triggers a throw, even after an abort.

`runBackendSearch(op, session)` checks the op for an `error`. If present, return search IR titled `Missing argument` or `Invalid ref_id` and skip backend resolution. An unavailable backend yields a `Search error` snippet. Otherwise run the query.

`runBackendSearchMulti(ops, session)` resolves the backend once, even for empty ops. An unavailable backend yields a single snippet. Otherwise run queries concurrently and merge results in op order. When `includeSearchActionSources` is set, always include `sources` (possibly empty). Otherwise omit it. The caller must prefilter ops because this function skips checking `op.error`. Any thrown query error rejects the entire call.

### Page retrieval

`startBatchFetch(parsed, session)` returns an empty map for `malformed`. Collect `open` and `find` ops with no error and a nonempty url, deduplicating by original URL string. Set aside URLs for which `isUrlAllowed` returns false. Call `fetchAndCacheManyPages` for the rest, then append the blocked URLs with `openFailedText(url, "Blocked by tool filters")`.

`fetchAndCacheManyPages(urls, session)` deduplicates URLs, immediately marks `pageCache` hits as successes, and passes the rest to `runBatchFetch` in one batch. Skip backend resolution if nothing needs fetching. The returned map lists cache hits first, then newly fetched entries.

`runBatchFetch(needFetch, session)`

1. For an unavailable backend, fail every URL with `openFailedText(url, reason)`.
2. Pass `{urls, signal?}` to `fetchPageAndRecordUsage`, omitting maxBytes.
3. On an error result or exception, fail every URL using the same message selection rules as search. Propagate thrown errors unchanged if the signal has aborted.
4. For ok, claim an outcome for each URL in request order, checking failures before pages. Among unclaimed entries, `claimFetchOutcome(outcomes, claimed, requestedUrl)` first looks for an exact url match, then for equal `comparablePageUrl` values. Mark the match as claimed immediately.
5. Fan-out page backends retain the original requested URL separately from the returned URL; use this identity to associate multiple simultaneous redirects without ambiguity. For backends without this metadata, pair a single remaining unmatched URL with its single unmatched outcome. Make no other guesses. Before exposing or caching content, check the final returned URL against the tool filters.
6. For a failure, use `openFailedText(url, message or errorCode)`. For a missing outcome, use `openFailedText(url, "No page returned")`. Store each page in `pageCache` under the requested URL and mark it successful.

`comparablePageUrl(value)` returns the `href` after WHATWG parsing and fragment removal. On parse failure, return the original string.

### Individual operations

`executeOperationToIr(op, session, batch)`

| `kind` | Result |
|---|---|
| `search` | `runBackendSearch` |
| `open` | `runBackendOpenPage` |
| `find` | `runBackendFind` |
| `unsupported` | Reject with `unsupportedOperationError(subProperty)` |
| `wrong-type` | `schemaErrorIr("wrong-type sub-property: <p>", "Malformed sub-property", wrongTypeOperationText(p, t))` |

`runBackendOpenPage(op, batch)` returns **search** IR for an op with an `error`, using op.url as query and `Missing argument` or `Invalid ref_id` as title. A batch failure yields open_page IR with an `Open page error` snippet. On success, call `openPageSuccessIr(url, cached)`. The result uses the requested URL, a title defaulting to an empty string, and the content as snippet. For truncated content, append the following text.

```


[Content truncated; full page is <fullContentBytes> bytes. Use the `find` sub-property with a pattern to locate specific content.]
```

The line begins after `\n\n`.

`runBackendFind(op, batch)` always returns find_in_page IR. For an op with an `error`, use the titles above. On failure, use `Find error` as title. On success, search with maxMatches 10 and contextChars 200. Use `Matches` or `No match` as title, the requested URL as url, and `formatMatches` as snippet. Search only the cached content, which may be truncated.

The caller guarantees that the batch contains the URL of every error-free open and find op.

`executeOperationToText(op, session, batch)` throws the same error for `unsupported`. For `wrong-type`, return `wrongTypeOperationText` directly. For all other ops, pass the IR through `renderWebSearchCallOutput`.

## 17. Date.parse

`publishedAfter` and `publishedBefore` may come directly from clients, making V8's permissive parsing observable. `resolveWebSearchDateFilter.json` records over 230 inputs. Names beginning with `legacy ` identify edge cases. The caller has already trimmed the input. The rules below were checked individually against V8 on random inputs.

### Token

Tokenize from left to right.

| Token | Contents |
|---|---|
| number | Consecutive ASCII digits. Length counts all digits. For the value, skip leading zeros, take the first nine significant digits, and discard the rest. |
| word | Consecutive non-whitespace characters with code units ≥U+0041, including `_`, `[`, non-ASCII letters, and non-ASCII digits |
| space | Consecutive JavaScript `\s` characters except U+2028 and U+2029, which belong to word |
| comment | From `(` to the matching `)`, allowing nesting, or to the end if unmatched |
| symbol | Any other single character |

Identify words by the first three characters, ignoring ASCII case. Month names from `jan` to `dec` need only match those three characters and allow any suffix (`mayor` means May and `marchx` means March). Other keywords require an exact match. These include `am` and `pm` and the following time zones with offsets in hours — `ut`, `utc`, `z`, and `gmt` are 0, `est` −5, `edt` −4, `cst` −6, `cdt` −5, `mst` −7, `mdt` −6, `pst` −8, `pdt` −7.

### ISO format

When the entire input matches the following form, use ISO rules and skip legacy parsing.

```
YYYY[-MM[-DD]][THH:mm[:ss[.f+]][Z | (+|-)HH[:]mm]]
```

YYYY is four digits or a sign followed by six digits, excluding `-000000`. Both `T` and `Z` are case-insensitive.

- Require month 1–12, day 1–31, hour 0–24, and minute and second 0–59. At hour 24, minutes, seconds, and every fractional digit must be zero. Offset hours must be ≤23 and minutes ≤59. Any violation invalidates the input.
- Date-only inputs use UTC. A time without a zone uses local time.
- Days beyond the end of a month roll into the next month.
- Fraction conversion is described below.

If the input starts with a valid `YYYY`, `YYYY-MM`, or `YYYY-MM-DD` immediately followed by `T` but the rest fails to match the form above, the entire input is invalid. This applies to both `2025-06-01T10:00:00+05` and `2025-06-01T10:00:00 Z`.

### Fractions

Let d be the number of fractional digits and v the number token's value (up to nine significant digits). For d below 3, milliseconds equal `v × 10^(3−d)`. Otherwise they equal `floor(v / 10^(min(d,9)−3))`. This misreads fractions with at least ten digits and leading zeros. For example, `.0012345678901` yields 123 milliseconds.

### Legacy format

First add any leading ISO year, month, and day to the date list. A year has four digits or a sign and six digits. Each subsequent `-` followed by two in-range digits supplies the month and then the day. At the first nonmatching token, continue with the rules below starting at that token, retaining numbers already read. “A number has been read” means a number token has already been processed or the date list is nonempty.

The time list holds up to four entries in order — hour, minute, second, millisecond. A number n qualifies as a time component if the list has one or two entries and n≤59, or three entries and n≤999.

Apply these rules to a number in order.

1. If `:` follows, consume it. If another `:` follows, consume it, require an empty time list (otherwise the input is invalid), and append n and 0 in order. Otherwise append n, rejecting the input if the list already has four entries. Consume any immediately following `.` in this latter case.
2. If `.` follows, consume it. If n qualifies as a time component, append n and require the next token to be a number, otherwise the input is invalid. If n fills the millisecond slot, consume the fractional digits without changing the time. Otherwise append the converted fraction and pad the remaining entries with zeros. Thus `10:05.02` gives 10 hours, 5 minutes, and 20 seconds. If n does not qualify, continue with the rules below.
3. If the time zone has hours but no minutes yet and n≤59, use n as the time zone minutes.
4. If n qualifies as a time component, append it, pad the remaining entries with zeros, and finish the time. Require end of input, space, `z`, `+`, or `-` next. Otherwise the input is invalid.
5. Otherwise append n to the date list, rejecting the input if it already has three entries. Consume an immediately following `-`.

Apply these rules to a word in order.

1. For `am` or `pm` with a nonempty time list, record the marker.
2. For a month name, set the month, overwriting any earlier value. Consume an immediately following `-`.
3. For a time zone name after a number has been read, set the time zone, overwriting any earlier value.
4. For other words, the input is invalid if a number has been read or the next token is a number. Otherwise ignore the word.

For `+` or `-`, start an offset if the time zone is exactly UTC (zero offset) or the time list is nonempty. Set the sign and read the immediately following number, using zero for both value and digit count if absent. From this point on, treat a number as having been read.

- If `:` follows, leave it unconsumed. Use the value as hours and leave minutes pending.
- For one or two digits, use the value as hours and zero minutes.
- For three or four digits, divide the value by 100. Use the integer quotient as hours and the remainder as minutes.
- Any other case is invalid.

For other tokens, `)` and any `+` or `-` outside the conditions above invalidate the input if a number has been read. Otherwise ignore them. Ignore space, comment, and all remaining symbol tokens.

### Assembling the date

1. An empty date list is invalid. Pad shorter lists with ones to reach three entries.
2. Without a month name, interpret the entries as month, day, year if the first entry is in 1–31, otherwise as year, month, day. With a month name, interpret them as day, year if the first entry is in 1–31, otherwise as year, day. Ignore the third entry in this case.
3. Add 2000 to years 0–49 and 1900 to years 50–99. Thus the padding value 1 for a missing year becomes 2001.
4. Require month 1–12 and day 1–31. Days beyond the end of the month roll forward.
5. Pad the time with zeros. With `am` or `pm`, require an hour in 0–12 and take the remainder modulo 12. For `pm`, add 12.
6. Require hour ≤23, minute and second ≤59, and millisecond ≤999, or exactly hour 24 with all other components zero. Otherwise the input is invalid.
7. Without a time zone, use local time. With a time zone, compute the offset in seconds as `hours×3600 + minutes×60` modulo 2^32. Values above 2^31−1 are invalid. Pending minutes default to zero. Legacy parsing imposes no range limits on offset hours or minutes.

Both formats reject results outside ±8.64e15 milliseconds. The reference container leaves `TZ` unset and uses UTC as its local time zone.

## 18. Platform behavior

- WHATWG URL parsing covers hostname, `href`, IDNA conversion to ASCII, numeric IPv4 forms, tab and newline removal, and backslash handling. Go's `net/url` is not equivalent.
- Full Unicode `toLowerCase` includes the expansion of `İ` to two code units and the conversion of word-final `Σ` to `ς`.
- Preserve UTF-16 length, `slice`, and `indexOf` semantics. `trim` includes U+FEFF, U+00A0, and Zs. Preserve number-to-string conversion and the extended year format of `toISOString`.
- All regular expressions use simple case-insensitive ASCII patterns without `u`. They do not fold U+017F or U+212A to ASCII.
- Section 6 covers fetch header validation, decompression, redirects, and error text.
