# libs/translate/src/rerank behavior specification

Covers `libs/translate/src/rerank/index.ts`. The Go package is `internal/translate/rerank`. All functions translate requests and responses between rerank protocols synchronously, are pure, and leave inputs unchanged.

See `libs-protocols-misc.md` for protocol types. `RerankSourceProtocol` includes `cohere-v1`, `cohere-v2`, `jina-v1`, and `voyage-v1`. The target type `RerankProtocol` also includes `dashscope-compatible` and `dashscope-native`.

## 1. Dependencies and conventions

From `libs-json.md` use `isJsonNumber`, `isJsonObject`, `parseJsonNumber`, `readFiniteJsonNumber`, `readSafeJsonInteger`, and `MaybeRaw`.

- All errors are plain `Error` instances. Their messages reach the client or become upstream contract errors.
- “Missing” means `undefined`. Null is a distinct value. Key order and `JSON.stringify` follow `libs-translate-decision.md`.
- Protocol arguments are always known values. Behavior for unknown values is undefined.

## 2. Canonical types

`RerankInput` is a string or JSON object.

`CanonicalRerankRequest`

| Field | Type | Source field |
|---|---|---|
| `sourceProtocol` | Required | |
| `raw` | Required, the body itself | |
| `query` | `RerankInput` | `query` |
| `documents` | `RerankInput[]` | `documents` |
| `topN` | Optional integer | `top_n` or `top_k` for Voyage |
| `returnDocuments` | Optional bool | `return_documents` |
| `rankFields` | Optional string[] | `rank_fields` |
| `maxChunksPerDocument` | Optional integer | `max_chunks_per_doc` |
| `maxTokensPerDocument` | Optional integer | `max_tokens_per_doc` |
| `priority` | Optional integer | `priority` |
| `truncation` | Optional bool | `truncation` |
| `maxDocumentLength` | Optional integer | `max_doc_length` |
| `returnEmbeddings` | Optional bool | `return_embeddings` |

`ParsedRerankRequest` is `{model, request}`.

`CanonicalRerankResponse` contains `raw`, optional `id`, optional `model`, `results`, optional `totalTokens`, and optional `searchUnits`. `CanonicalRerankResult` contains `index` (number), `relevanceScore` (MaybeRaw, preserving the original token), optional `document`, and optional `embedding` (MaybeRaw[]).

## 3. Field readers

| Symbol | Accepted values | Error |
|---|---|---|
| `requiredString` | Nonempty string | `<field> must be a non-empty string` |
| `optionalBoolean` | Missing or boolean | `<field> must be a boolean` |
| `optionalNullableBoolean` | Also treat null as missing | Same as above |
| `optionalFiniteNumber` | Missing or finite number, returned as a double | `<field> must be a finite number` |
| `optionalNullableFiniteNumber` | Also treat null as missing | Same as above |
| `optionalPositiveInteger` | Missing or a `readSafeJsonInteger` result ≥1 | `<field> must be a positive integer` |
| `optionalNullablePositiveInteger` | Also treat null as missing | Same as above |
| `optionalInteger` | Missing or safe integer, possibly negative | `<field> must be an integer` |
| `stringArray` | Nonempty array of strings, including empty strings | `<field> must be a non-empty array of strings` |
| `stringRecord` | JSON object with only string values, possibly `{}` | `<field> must be a string or an object whose values are strings` |

A raw number such as `2.0` is a valid integer and returns the double 2.

Reading documents

- `cohereV1Documents(value)` requires a nonempty array or throws `documents must be a non-empty array`. Each entry is a string or passes through `stringRecord(…, "documents[<i>]")`.
- `jinaStructuredInput(value, field, keys)` returns strings unchanged. An object must have a string in at least one field listed in `keys`. Otherwise throw `<field> must be a string or an object with a string <keys joined by " or "> field`. Return the original object without checking other fields.
- `jinaDocuments(value)` checks the array as above. Read each entry with keys `["text","image"]` and field `documents[<i>]`.
- `baseRequest(body, sourceProtocol)` returns `{sourceProtocol, raw: body}`.
- `rejectFields(body, protocol, fields)` collects fields present in the body in `fields` order, counting null as present. If any exist, throw `<protocol> does not support <fields joined by ", ">`.

## 4. parseRerankRequest(protocol, value)

First reject non-object values with `Rerank request body must be an object` and validate `model` with `requiredString`. Then call `rejectFields` and read fields in the order shown. Ignore other unknown fields, which survive only in `raw`.

| Protocol | Rejected fields in order | Read order |
|---|---|---|
| `cohere-v1` | `max_tokens_per_doc`, `priority`, `top_k` | `rank_fields` (stringArray), `top_n` (PositiveInteger), `return_documents` (Boolean), `max_chunks_per_doc` (PositiveInteger), `query` (requiredString), `documents` (cohereV1Documents) |
| `cohere-v2` | `rank_fields`, `return_documents`, `max_chunks_per_doc`, `top_k` | `top_n`, `max_tokens_per_doc` (both PositiveInteger), `priority` (Integer), `query` (requiredString), `documents` (stringArray) |
| `jina-v1` | `top_k`, `rank_fields`, `max_chunks_per_doc`, `max_tokens_per_doc`, `priority` | `return_documents` (NullableBoolean, default true), `top_n` (NullablePositiveInteger), `truncation` (NullableBoolean), `max_doc_length` (PositiveInteger, rejects null), `return_embeddings` (NullableBoolean), `query` (jinaStructuredInput with keys `["image"]`), `documents` (jinaDocuments) |
| `voyage-v1` | `top_n`, `rank_fields`, `max_chunks_per_doc`, `max_tokens_per_doc`, `priority`, `max_doc_length`, `return_embeddings` | `return_documents` (Boolean, default false), `truncation` (Boolean, default true), `top_k` (NullablePositiveInteger), `query` (requiredString), `documents` (stringArray) |

Omit missing optional fields from the canonical object. Fields with defaults are always present. Jina accepts an empty query string and rejects a query object containing only `text` with `query must be a string or an object with a string image field`.

## 5. rerankRequestIncompatibility(protocol, request)

Return the first incompatibility message or null. Run the checks even when target and source match.

| Order | Condition | Message |
|---|---|---|
| 1 | Source is `jina-v1`, the query or any document is an object with a string `image`, and the target is neither `jina-v1` nor `dashscope-native` | `image query/documents require a Jina or DashScope native target` |
| 2 | Target differs from `cohere-v1` and either `rankFields` or `maxChunksPerDocument` is present | `rank_fields and max_chunks_per_doc require a Cohere v1 target` |
| 3 | Target differs from `cohere-v2` and either `maxTokensPerDocument` or `priority` is present | `max_tokens_per_doc and priority require a Cohere v2 target` |
| 4 | Target differs from `jina-v1` and `maxDocumentLength` is present | `max_doc_length requires a Jina target` |
| 5 | Target differs from `jina-v1` and `returnEmbeddings` is true | `return_embeddings=true requires a Jina target` |
| 6 | Target is neither `jina-v1` nor `voyage-v1` and `truncation` is false | `truncation=false requires a Jina or Voyage target` |

## 6. serializeRerankRequest(protocol, model, request)

1. If an incompatibility message exists, throw an `Error` with that message.
2. When target and source match, shallow-copy `raw` and set `model`, preserving the position of the original `model` key.
3. Otherwise construct the object as shown. `?` means emit only when the canonical value is present. Keys follow the listed order.

`stringInput(input)` returns strings unchanged. For an object whose `text` is a string (possibly empty), use `text`. Otherwise use `JSON.stringify` on the object.

| Target | Keys |
|---|---|
| `cohere-v1` | `model`, `query` (stringInput), `documents`, `top_n`?, `rank_fields`?, `return_documents`?, `max_chunks_per_doc`? |
| `cohere-v2` | `model`, `query` (stringInput), `documents` (stringInput), `top_n`?, `max_tokens_per_doc`?, `priority`? |
| `jina-v1` | `model`, `query` (original value), `documents` (original value), `top_n`?, `return_documents`?, `truncation`?, `max_doc_length`?, `return_embeddings`? |
| `voyage-v1` | `model`, `query` (stringInput), `documents` (stringInput), `top_k`?, `return_documents`?, `truncation`? |
| `dashscope-compatible` | `model`, `query` (stringInput), `documents` (stringInput), `top_n`? |
| `dashscope-native` | `model`, `input: {query, documents}` (original values), `parameters: {top_n?, return_documents?}` (omit if empty) |

For `cohere-v1` send `documents` unchanged if every entry is a string or an object with only string values. If any entry fails this condition, apply `stringInput` to all entries.

For `cohere-v2` and `dashscope-compatible` silently drop `returnDocuments`. The gateway restores documents during rendering. Targets lacking support also silently drop `truncation: true` and `returnEmbeddings: false`.

## 7. parseRerankResponse(protocol, value)

Reject a non-object value with `Rerank response body must be an object`. **Parse usage before all other fields** so usage errors take precedence.

`parseRerankUsage(protocol, value)` uses `cohereUsage(value.meta)` for both Cohere versions and `optionalUsage(value, requiredTotalTokensFrom)` for the rest. A non-object value yields `{}`.

- `optionalUsage(value, parser)` checks `usage`. If missing return `{}`, otherwise `{totalTokens: parser(usage)}`. Null counts as present and causes an error.
- `requiredTotalTokensFrom(value)` requires finite `total_tokens` or throws `usage.total_tokens must be a finite number`. For a negative value throw `usage.total_tokens must not be negative`. Fractions are accepted.
- `optionalRecord(value, field)` returns `undefined` for missing or null values. Reject non-objects with `<field> must be an object or null`.
- `cohereUsage(meta)` processes `meta`, `meta.billed_units`, and `meta.tokens` in order with `optionalRecord`. Read `meta.billed_units.search_units` and `meta.tokens.input_tokens` with `optionalNullableFiniteNumber`. Negative values throw `meta.billed_units.search_units must not be negative` and `meta.tokens.input_tokens must not be negative` respectively, checked in that order. Return `{totalTokens?: input_tokens, searchUnits?: search_units}`.

Envelopes

| Protocol | Order and fields |
|---|---|
| Both Cohere versions | Retain `id` when it is a string, then read `results` |
| `jina-v1` | `listEnvelopeModel`, `results` |
| `voyage-v1` | `listEnvelopeModel`, `data` |
| `dashscope-compatible` | `listEnvelopeModel`, validate `id` with `requiredString("id")`, then read `results` |
| `dashscope-native` | Reject non-object `output` with `output must be an object`. Validate `request_id` using `requiredString("request_id")` and store it as `id`. Then read `output.results` |

`listEnvelopeModel(value)` requires `object` to equal `"list"` or throws `object must be "list"`. Validate `model` with `requiredString("model")`.

`resultsArray(value, field)` uses field `results`, `data`, or `output.results`. Reject non-arrays with `<field> must be an array` and apply `resultItem(item, "<field>[<i>]")` to each entry.

`resultItem(value, F)` proceeds in order.

1. Reject non-objects with `F must be an object`.
2. If `index` is not a nonnegative safe integer, throw `F.index must be a non-negative integer`.
3. For invalid `relevance_score` throw `F.relevance_score must be a finite number`.
4. Read `embedding` with `optionalEmbedding`. Ignore missing or null values. For a non-array or any nonfinite or nonnumeric entry throw `F.embedding must be an array of finite numbers`. Preserve each raw token and keep empty arrays.
5. Ignore missing or null `document`. Otherwise `resultDocument` requires a string or object and throws `F.document must be a string or an object` on failure.

Do not check index bounds or uniqueness. Preserve order.

## 8. renderRerankResponse(sourceProtocol, targetProtocol, response, request)

When source and target match, return `response.raw` itself. Otherwise construct the source response in original result order and preserve the original token for `relevance_score`.

| Source | Keys | Each result |
|---|---|---|
| `cohere-v1` | `id`?, `results`, `meta`? | `index`, `relevance_score`, `document`? |
| `cohere-v2` | `id`?, `results`, `meta`? | `index`, `relevance_score` |
| `jina-v1` | `model`, `object:"list"`, `usage: {total_tokens}`?, `results` | `index`, `relevance_score`, `document`?, `embedding`? |
| `voyage-v1` | `object:"list"`, `model`, `usage: {total_tokens}`?, `data` | `index`, `relevance_score`, `document`? |

- Emit `document` only when `request.returnDocuments` is true. Use documents from the **request** and ignore the upstream document. `sourceDocument(request, result)` throws `Rerank response result index <index> is outside the request documents array` for an out-of-bounds index. Skip bounds checks when no document is needed.
- For `cohere-v1` use `cohereDocument`, wrapping strings as `{text}` and keeping objects unchanged. For `jina-v1` use the original value. For `voyage-v1` use `stringInput`.
- Set `model` to `response.model` or, if absent, `request.raw.model`.
- `renderedCohereMeta(response)` checks `searchUnits` and `totalTokens`. If both are absent omit `meta`. Otherwise `meta` contains `billed_units: {search_units}`? and `tokens: {input_tokens}`? in order.

## 9. Vectors and platform behavior

Directory `internal/translate/rerank/testdata/vectors/` contains one file per exported function. See `README.md` for the format. Encode canonical objects as JSON with the field names in section 2, omitting absent keys. Compare object key order.

Required JavaScript behavior includes own-property key order, `JSON.stringify` (preserving raw number spelling), and safe integer checks.
