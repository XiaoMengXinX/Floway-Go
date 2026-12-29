# gateway/repo: Responses state, file spill and expiration

See [gateway-repo.md](gateway-repo.md) for shared conventions. All times are Unix milliseconds.

## gateway/repo/src/openai-responses/clone.ts

| Symbol | Behavior |
|---|---|
| `cloneStoredOpenAIResponsesItem(item)` | Shallow copy, cloning payload with `cloneJsonValue` |
| `cloneStoredOpenAIResponsesSnapshot(snapshot)` | Shallow copy with a copy of `itemIds` |
| `scopedOpenAIResponsesKey(apiKeyId, id)` | Join with NUL |
| `compareOpenAIResponsesItemsByFreshness(a, b)` | Descending refreshedAt, then ascending id using `localeCompare` |

## gateway/repo/src/openai-responses/snapshot-codec.ts

`encodeOpenAIResponsesSnapshotItemIds` uses `JSON.stringify`. `decodeOpenAIResponsesSnapshotItemIds(raw, id, apiKeyId)` uses `parseStoredJson` with message `responses_snapshots.item_ids_json is malformed for id=<id>, api_key_id=<apiKeyId>`.

## gateway/repo/src/openai-responses/retention.ts

- `OPENAI_RESPONSES_REFRESH_GRANULARITY_MS` is 86400000.
- `quantizeOpenAIResponsesRefreshedAt(t)` throws `RangeError('OpenAI Responses refresh timestamp must be a non-negative safe integer')` unless the timestamp is a nonnegative safe integer. Round down to the UTC day boundary.
- `openaiResponsesStateCutoff(evaluatedAt, retentionSeconds)` throws `RangeError('OpenAI Responses retention must be a whole-day integer from 86400 to 315360000 seconds')` for zero or invalid retention. Return `evaluatedAt - retentionSeconds * 1000 - 86400000`, which may be negative. The extra day compensates for rounding to the day boundary.

## gateway/repo/src/openai-responses/hash.ts

| Symbol | Behavior |
|---|---|
| `RESPONSES_POLY_HASH_DOMAIN` | `floway:responses-content:v3` |
| `CANONICAL_HASH_DOMAIN_PREFIX` | UTF-8 `floway:responses-canonical:v3\n` |
| `HASH_OUTPUT_PREFIX` | `v3:` |
| `toCheckpoint`, `fromCheckpoint` | A checkpoint is a `PolyHashDigest`. Only the type changes |
| `createIncrementalByteHasher(key)` | Return `{create(initial?), finalize(checkpoint)}` as described below |
| `validateStoredOpenAIResponsesBlobHash(hex, n)` | Call `parsePolyHashDigestHex` solely for validation |
| `createInternalOpenAIResponsesHasher(serverSecret)` | Full hasher described below |
| `createOpenAIResponsesContentHasher(serverSecret)` | Expose `createBlobTextHasher`, `incrementalHasher`, `hashValue` and `assertSameItem` |

The key is `derivePolyHashKey(deriveServerSecretSubkey(serverSecret, 'responses-content'), RESPONSES_POLY_HASH_DOMAIN)`.

On a stream returned by `create`, `writeBytes` and `writeUtf8` append content. `writeBlob(blob)` appends a precomputed digest and throws `ExternalBlobRef <fileKey> has no precomputed textHash` if `textHash` is missing. `writeCheckpoint(c)` appends a digest. `checkpoint()` returns the current digest without ending the stream. `finalize()` returns `v3:` followed by `finalizePolyHashHex`.

- `hashValue(value)` writes the domain prefix, calls `writeValueToHashStream(value)` and finalizes. Key order and undefined properties do not affect the result. `LazyText` hashes identically to a string with the same content without reading files.
- `assertSameItem(expected, actual)` compares `id`, `apiKeyId`, `itemHash` and the payload's `hashValue`. Any difference throws `OpenAI Responses item id collision: <expected.id>`. It ignores refreshedAt. After checking the three identity fields, identical payload references pass immediately, even when lazy text lacks a textHash. Distinct references require both payload hashes.
- `createBlobTextHasher()` creates an independent stream under the same key. Append `updateUtf8(text)` and `updateBytes(bytes)` in call order. `digest()` returns raw PolyHash digest hex without canonical framing or finalization. Splice the digest with its text byte length for flat-string equivalence.

## gateway/repo/src/openai-responses/payload.ts

Convert the payload to skeleton JSON, moving large strings into blob files, then gzip the skeleton. Store the compressed skeleton in `payload_json`. If too large, store it in a file and keep only its descriptor in the column.

| Symbol | Value |
|---|---|
| `BLOB_SPILL_THRESHOLD_BYTES` | 32768 |
| `INLINE_PAYLOAD_LIMIT_BYTES` | 65536 |
| `MAX_INLINE_DATA_URL_HEADER_CHARS` | 256 |
| `URL_SCHEME_PREFIX` | `/^[A-Za-z][A-Za-z0-9+.-]{0,63}:(?:\/\/)?/` |
| `OPENAI_RESPONSES_ITEMS_FILE_ROOT` | `responses-items/v3/objects/` |
| `OPENAI_RESPONSES_ITEM_BLOBS_FILE_ROOT` | `responses-items/v3/blobs/` |
| `LAZY_TEXT_SENTINEL_KEY` | `$flowayLazyText` |
| `ESCAPED_OBJECT_SENTINEL_KEY` | `$flowayEscaped` |
| `SHA256_HEX_PATTERN` | `/^[0-9a-f]{64}$/` |
| Spill eligibility | [Responses item schema](libs-protocols-common.md#spill-schemas) relative to `payload.item` |
| `encoder`, `decoder` | UTF-8. The nonfatal decoder strips the BOM |

### Format

`payload_json` contains compact JSON with the following key order.

```
{"version":3,"storage":"inline","encoding":"gzip","sha256":<hex>,"payload":<standard base64>}
{"version":3,"storage":"file","encoding":"gzip","sha256":<hex>,"byteLength":<n>}
```

`sha256` and `byteLength` refer to the gzipped bytes. The skeleton is `{"item": …}`.

The file keys below use `A = sha256hex(apiKeyId)`, `I = sha256hex(apiKeyId + NUL + itemId)` and `R`, where the last component is 16 random bytes encoded as unpadded base64url (22 characters).

- skeleton: `responses-items/v3/objects/<A>/<I>/<gzip sha256>-<R>.gz`
- blob: `responses-items/v3/blobs/<A>/<I>/<R>.bin` or `.txt`

Spilled strings appear in the skeleton as `{"$flowayLazyText": [chunk…]}`. Each chunk is an inline string or the following object with key order `k, e, rb, tb, jb, ph`.

| Key | Meaning |
|---|---|
| `k` | file key |
| `e` | `utf8` or `base64-binary` |
| `rb` | File size in bytes |
| `tb` | UTF-8 byte length of the original text |
| `jb` | Byte length of the original text escaped inside a JSON string, excluding quotes |
| `ph` | Blob digest over original base64 text via `updateUtf8` or UTF-8 bytes via `updateBytes` |

### Encoding

`encodeItemValue` processes values recursively in depth-first key order, making blob numbering and random draw order deterministic.

- Strings remain unchanged when spilling is disallowed. Otherwise call `trySpillStringToChunks` and write a sentinel if it returns a result.
- For `LazyText` call `encodeLazyText`.
- Keep raw numbers and other primitives unchanged, preserving the original spelling of raw numbers.
- Process arrays element by element. Undefined elements become JSON null.
- Omit undefined object properties. Match exact leaves independently of item type. A match grants nothing to descendants. If the resulting object has exactly one key and it is either sentinel key, wrap it as `{"$flowayEscaped": <object>}` to distinguish it from a sentinel.

`trySpillStringToChunks(value, ctx)` evaluates these conditions in order.

1. If `value.length * 3 < 32768`, keep the string inline.
2. If `matchInlineDataUrlPrefix` matches and the portion after the comma is canonical base64 of at least 32768 code units, return `[header, base64 blob]`.
3. If the whole string is canonical base64 of at least 32768 code units, return `[base64 blob]`.
4. If the string contains a lone surrogate, keep it inline.
5. If its UTF-8 length is less than 32768 bytes, keep it inline.
6. If `extractInlineUrlPrefix` returns a result shorter than the whole string, return `[prefix, utf8 blob of the remainder]`.
7. Return `[utf8 blob]`.

`extractInlineUrlPrefix(value)` handles strings starting with `data:` (ASCII case-insensitive) by returning the portion through the first comma inclusive if its index is below 256, otherwise the first five characters. For other strings return the `URL_SCHEME_PREFIX` match or null.

| Helper | Behavior |
|---|---|
| `spillBase64Bytes(ctx, base64, bytes)` | Store decoded bytes in a file with extension `bin`. Set `tb = jb = base64.length` and compute `ph` over the base64 text |
| `spillUtf8Text(ctx, bytes)` | Store UTF-8 in a file with extension `txt`. Set `rb = tb` |
| `jsonEscapedUtf8ByteLength(bytes)` | Start with the byte length. Add 1 for each `"` and `\`, 1 for each 0x08, 0x09, 0x0A, 0x0C or 0x0D, and 5 for each other byte below 0x20 |
| `makeBlobFileKey(ctx, encoding)`, `randomFileSuffix()` | See file keys above |
| `appendSerializedChunk(out, chunk)` | Skip empty strings and merge adjacent strings |

`encodeLazyText` restores a string with `unspillLazyText` when spilling is disallowed. Otherwise pass inline chunks through `trySpillStringToChunks`. For each blob occurrence require textHash during preparation and queue a copy to a fresh key. Defer source reads until writing. Preserve encoding, counts and textHash regardless of the actual contents. The source keeps its own ownership. Validation failures use these messages.

- `External lazy-text blob missing while re-staging: <key>`
- `External lazy-text blob missing textHash while re-staging: <key>`

`prepareStoredOpenAIResponsesPayload(id, apiKeyId, payload, hasher, sourceFileStore?)` returns `{payloadJson, skeletonSha256, file: {key, body} | null, blobs}` without writing files. Use inline storage when the inline descriptor fits within 65536 UTF-8 bytes and file storage otherwise. Generate random suffixes for blobs first and the skeleton last. The decision depends on compressed size. At the boundary either result is valid because gzip implementations vary.

Prepared blobs share a zero-based encounter index. Each carries `blobIndex`, `fileKey` and either `kind: "upload", body` or `kind: "copy", sourceFileKey`. `writePreparedStoredOpenAIResponsesPayload` awaits the optional skeleton and all uploads in parallel, then streams copies serially in order from source `getStream` to destination `putStream`. The source defaults to the destination. A null stream raises the missing-blob error above. Failure leaves staged files collectible and prevents item SQL.

### Decoding

`parseStoredOpenAIResponsesPayload(id, raw, fileKey, fileStore = getFileStore())` returns `{item}` or null. It reads only the skeleton file and skips blobs.

`parseDescriptor(id, raw)` throws `Malformed responses_items.payload_json JSON for id=<id>: <message>` for JSON syntax errors and `Invalid responses_items.payload_json for id=<id>` for non-objects. Return null if `version` differs from 3. Other format violations throw `Invalid responses_items.payload_json for id=<id> (storage=<string or unknown>, encoding=<string or absent>)`. Ignore extra keys.

| Condition | Message |
|---|---|
| Inline with fileKey | `Inline OpenAI Responses payload unexpectedly owns a file for id=<id>` |
| File storage without fileKey | `Stored OpenAI Responses payload file key missing for id=<id>` |
| Missing file | `Stored OpenAI Responses payload file missing for id=<id>` |

Require gzip, a 64-character lowercase hex SHA-256, and a string inline payload or nonnegative safe integer file length. Accept gzip bytes regardless of digest or length mismatch. Decode inline base64 with `decodeForgivingBase64`. `ungzipToString(bytes)` decompresses and decodes the bytes.

`parseSkeletonPayloadJson(id, json)` throws `Malformed stored OpenAI Responses payload JSON for id=<id>: <message>` for syntax errors and `Invalid stored OpenAI Responses payload for id=<id>` for non-objects or a missing `item`. Ordinary `JSON.parse` loses raw number spelling on read (`1.0` becomes 1). Insert compares stored metadata, so this change in spelling becomes observable on hydration.

`decodeSkeletonValue(id, value)` checks single-key objects for sentinels and recurses otherwise. The value of `$flowayEscaped` must be an object or the decoder throws `Invalid escaped object sentinel in OpenAI Responses payload for id=<id>`. Skip sentinel recognition for the immediate wrapped object and resume at deeper levels.

`decodeLazyTextSentinel(id, chunks)` throws `Invalid lazy-text sentinel in OpenAI Responses payload for id=<id>` unless chunks is a nonempty array and `Lazy-text sentinel contains no external blobs for id=<id>` if it contains no blobs. Return the result of `createLazyText`.

`parseBlobRef(id, value)` ignores extra fields including legacy `s` and validates in the following order. All messages end with ` in OpenAI Responses payload for id=<id>`.

| Condition | Message prefix |
|---|---|
| Value is not an object | `Invalid lazy-text blob entry` |
| Any requirement fails. `k` must be a nonempty string, `e` valid, `rb`/`tb`/`jb` nonnegative safe integers, and `ph` a string | `Invalid lazy-text blob metadata` |
| base64-binary: `tb ≠ ceil(rb / 3) * 4` or `jb ≠ tb` | `Inconsistent base64-binary blob lengths` |
| utf8: `rb ≠ tb` or `jb < tb` | `Inconsistent utf8 blob lengths` |
| Invalid `ph` | `Invalid lazy-text blob hash` with cause |

`isRecord(value)` accepts non-null objects excluding arrays.

In `payload.json` vectors, `files` contains initial files and `random` supplies random values. For `prepare…`, `args` is `[id, apiKeyId, payload, serverSecret]` and `result.payloadJson` is normalized. `parsed` is the result of parsing after writing files and `unspilled` is the result after additionally restoring all `LazyText` values. For `parse…`, `args` is `[id, raw, fileKey]`.

## gateway/repo/src/openai-responses/state-sql.ts

Tables `responses_items`, `responses_item_blobs`, `responses_snapshots` and `spilled_files`. `(id, api_key_id)` is unique. `refreshed_at` must fall on a day boundary. Triggers maintain file ownership as described in the migration specification. Inserting an item or blob row requires the corresponding `spilled_files` row to be `staged` and transitions it to `owned`. Replacing or deleting an item marks its files `retired` with `collect_after = 0`.

| Symbol | Value or behavior |
|---|---|
| `OPENAI_RESPONSES_ITEM_COLUMNS` | `id, api_key_id, payload_json, item_hash, payload_hash, payload_file_key, refreshed_at` |
| `OPENAI_RESPONSES_IN_QUERY_CHUNK_SIZE` | 80 |
| `OPENAI_RESPONSES_INSERT_CHUNK_SIZE` | 14 |
| `OPENAI_RESPONSES_BLOB_INSERT_CHUNK_SIZE` | 15 |
| `OPENAI_RESPONSES_REFRESH_CHUNK_SIZE` | 45 |
| `mapSequentially(values, fn)` | Await one at a time in order |
| `requireApiKeyHasher(hashers, item, message)` | Throw `Error(message)` if the key has no hasher |
| `uniqueHashedOpenAIResponsesItems(items, hashers)` | For each item, resolve its key before quantizing its timestamp. Keep first-seen order, first payload and maximum day per scoped ID. Save the first payload hash. Check duplicate item hashes first, then hash only distinct payload references and compare with the saved hash. Any conflict aborts before writes |
| `toStoredOpenAIResponsesItem(row, fileStore?)` | Parse the payload. Return null for descriptor versions other than 3 |
| `EFFECTIVE_RESPONSES_RETENTION_SQL` | Effective retention in seconds for the key. Take the first non-NULL `openaiResponsesRetentionSeconds` from key, user and global settings in that order, defaulting to 0 |

Chunk sizes reflect D1 parameter limits and affect results only for ties on `refreshed_at`. Batch up to 14 items per statement, then up to 15 blob adoptions per statement in the same transaction.

### SqlOpenAIResponsesItemsRepo

`lookupByColumn(apiKeyId, column, values, cutoff)` deduplicates values and returns `[]` if empty. Require the same key, `refreshed_at >= cutoff`, descriptor version 3 and a matching column value. Query 80 values at a time. Call `hydrateCurrentItem` for each row, dropping nulls and rows whose column value no longer matches after rereading.

- `lookupMany(apiKeyId, ids, cutoff)` looks up ids and returns results in order of first occurrence in the input.
- `lookupManyByItemHash(apiKeyId, hashes, cutoff)` queries by `item_hash`, sorting by descending `refreshed_at` then ascending id. With more than 80 hashes, ordering holds only within each chunk.

`hydrateCurrentItem(row, cutoff)` parses the payload. On failure reread the row under the same conditions. Return null if the row is no longer visible. If both `payload_json` and `payload_file_key` are unchanged, propagate the original error. Otherwise retry with the new row without a retry limit. This handles replacement and file collection during reads.

`loadHashersByApiKeyId(ids)` reads `api_keys.server_secret` including deleted keys and builds a `Map<id, hasher>`, omitting missing keys. Resolve current secrets for distinct keys on each operation. Each repository caches up to 64 hashers by parsed secret, promoting hits and evicting the least recently used entry. Propagate secret parsing errors.

`insertMany(items, cutoff, sourceFileStore?)`

1. Return immediately for empty input. Read hashers and existing visible item metadata in parallel.
2. Run `uniqueHashedOpenAIResponsesItems` and compare against existing items. Differences throw a collision before any writes.
3. Prepare missing items sequentially using the saved payload hashes. Resolve source files from the override, repository store or platform default in that order. Write to the persistent repository store.
4. Register files with `stageFiles`, then write files one item at a time. Registering first allows collection after interruption.
5. Write item and blob rows in one atomic batch. Write only for keys present in `api_keys`. Overwrite an existing row with the same id only if `refreshed_at < cutoff` or its descriptor version differs from 3. Insert blob rows only when both `sha256` and `payload_file_key` on the item row match this write. A losing concurrent writer therefore registers no blob rows and its files remain `staged` for later collection.
6. Reread metadata for pending IDs only. Check the winning row against ID, API key ID, item hash and payload hash. Reuse the initial metadata for previously visible rows. A missing item throws `OpenAI Responses item disappeared after insert: <id>`.
7. For items whose stored refreshedAt precedes the input value, group by input timestamp and run `refreshHashed`.

Reinserting an identical item can only increase refreshedAt. If the key is missing from the outset, step 2 fails with the step 6 message before any writes. If the key disappears in the meantime, step 6 fails. Registered or written files remain for collection.

`stageFiles(prepared)` skips writes when there are no files. Register one row per file.

| File | `owner_kind` | `owner_key` |
|---|---|---|
| skeleton | `responses-item` | `json_array(apiKeyId, itemId)` |
| blob | `responses-item-blob` | `json_array(apiKeyId, itemId, blobIndex)` with an integer index |

Set `state = 'staged'` and `collect_after = Date.now() + SPILLED_FILE_STAGE_GRACE_MS`. `owner_key` is compact JSON that triggers compare as text.

`lookupExistingMetadata(items, cutoff)` groups distinct IDs by API key and queries up to 80 at a time with the same inclusive cutoff and v3 filter as content lookups. Select only ID, API key ID, item hash, payload hash and refresh time. Index by scoped ID. This path never hydrates skeletons or reads files.

`refreshMany(items, refreshedAt, cutoff)` returns immediately for empty input. Otherwise load hashers and run `refreshHashed`.

`refreshHashed(items, refreshedAt, cutoff, hashers)`

1. Apply the same scoped deduplication and collision checks as insert before quantizing the explicit target.
2. Group by API key in batches of up to 45. In an atomic batch write the new timestamp to visible version 3 rows with a matching `payload_hash` and a lower `refreshed_at`.
3. Reread metadata. For the first missing item in input order, throw `OpenAI Responses item disappeared before retention refresh: <id>`. Then validate both identity fields and both saved hashes for every item. A missing hasher uses the same message. Step 2 updates have already committed before these checks.

`deleteExpiredBatch(apiKeyId, now, limit)` returns the number of deleted items, excluding rows affected by triggers.

1. For an undeleted key with positive effective retention, delete rows satisfying `refreshed_at < now - 86400000 - retention * 1000`, taking the first `limit` in `refreshed_at, rowid` order.
2. If the count falls short of `limit` and the key is missing, deleted or has zero effective retention, delete up to the remaining allowance in the same order.

`findOldestRefreshedAt(apiKeyId)` returns the minimum refreshed_at or null. `deleteAll()` deletes all items, triggering retirement of their files.

### SqlOpenAIResponsesSnapshotsRepo

`toStoredOpenAIResponsesSnapshot(row)` maps the row and decodes `item_ids_json`.

| Method | Contract |
|---|---|
| `lookup(apiKeyId, id, cutoff)` | Row satisfying `refreshed_at >= cutoff` or null |
| `insert(snapshot)` | Round refreshedAt down before upserting. Overwrite existing rows only when their refreshed_at is strictly lower than the new value, so repeated writes on the same day have no effect. Skip key checks |
| `deleteExpiredBatch(apiKeyId, now, limit)`, `findOldestRefreshedAt(apiKeyId)`, `deleteAll()` | Same as for items |

## gateway/repo/src/openai-responses/upstream-state-sql.ts

Table `upstream_responses_state` has primary key `(upstream_id, api_key_id, prefix_hash)`. `MAX_ANCESTOR_DELETE_DEPTH` is 1000. `requireChanges(result, label)` behaves as for plugins with label `upstreamResponsesState.<method>…`.

`SqlUpstreamResponsesStateRepo`

| Method | Contract |
|---|---|
| `lookupLongestPrefix(upstreamId, apiKeyId, candidates, now)` | In candidate order, return the first `{prefixHash, responseId, expiresAt}` satisfying `expires_at > now` or null if none match. Empty input skips the query |
| `upsert(record)` | Overwrite `response_id`, `parent_prefix_hash` and `expires_at` on an existing row only if the new `expiresAt` is at least the old value |
| `deleteAncestors(upstreamId, apiKeyId, prefixHash)` | Delete the row and ancestors reached via `parent_prefix_hash` within the same scope, ascending at most 1000 levels. Return the deletion count or 0 for a missing starting row. Cycles terminate |
| `deleteExpiredBatch(now, limit)` | Delete up to limit rows satisfying `expires_at <= now`, earliest expiration first. Return the deletion count |

## gateway/repo/src/spilled-files-sql.ts

`SqlSpilledFilesRepo`

- `stageInboundPack(fileKey, apiKeyId, requestId, collectAfter)` inserts a staged `inbound-json-pack` with owner `json_array(apiKeyId, requestId)`, millisecond deadline and null claim fields. Propagate constraint errors. Memory storage ignores owner identities and rejects duplicates with `Duplicate spilled file key: <fileKey>`.
- `claimStagedInboundPack(token, fileKey, now)` atomically sets token and time only for an unclaimed staged inbound pack. Return true on acquisition regardless of deadline. Existing claims, even stale or identical ones, fail. Memory checks key existence and null token.

- `claimCollectible(token, now, staleClaimedBefore, limit)` selects rows whose `state` differs from `owned`, with `collect_after <= now` and either no claim or `claimed_at < staleClaimedBefore`. Take the first limit rows in `collect_after, file_key` order and write token and now. Then return all keys held by the token in ascending `file_key` order, including earlier claims by the same token.
- `acknowledge(token)` deletes rows held by the token and returns the row count. The caller deletes files before acknowledging. If interrupted between these operations, processing resumes after the claim expires.

## gateway/repo/src/expiration-sweeps-sql.ts

Table `expiration_sweeps` queues pending cleanup by `(domain, key_id)`. Triggers write most rows. Each new scheduling request increments `revision` to detect changes during processing.

`SqlExpirationSweepsRepo`

- `schedule(domain, keyId, dueAt)` inserts a row or sets `due_at` to the smaller value and increments revision by 1, preserving the claim.
- `claim(token, now, staleClaimedBefore)` selects the first row in `due_at, key_id, domain` order among rows with `due_at <= now` and either no claim or a stale claim (strictly less than the threshold). Write token and now. Return `{domain, keyId, revision}` or null. Preserve revision. Tokens must be unique. Claiming another row with a token that still holds a claim raises a UNIQUE error.
- `complete(token, expectedRevision, completion)`

| completion | Same revision | Different revision |
|---|---|---|
| `drained` with null `nextDueAt` | Delete the row | Release only the claim and preserve `due_at` |
| `drained` with `nextDueAt` | Set `due_at = nextDueAt` and release | Set `due_at = min(due_at, nextDueAt)` and release |
| `partial` | Set `due_at = retryAt` and release | Same |

The first case executes two independent statements in sequence. If stored rows remain for the domain, a trigger rejects deletion with `expiration sweep cannot be removed while stored rows remain` and retains the claim. Silently ignore tokens holding no rows. `expiration sweep completion is missing its next due time` is an unreachable guard.

### Backfill

Register rows left by older versions and track progress in `cleanup_backfills`. The following table lists `CLEANUP_BACKFILL_SOURCES`.

| source | domain | Key column |
|---|---|---|
| `dump_records` | `dumps` | `key_id` |
| `responses_items` | `responses` | `api_key_id` |
| `responses_snapshots` | `responses` | `api_key_id` |

`isCleanupBackfillSource(source)` checks membership in the table.

`backfillCleanupTracking(limit)` throws `Retention cleanup backfill limit must be positive: <limit>` unless limit is a positive integer. Process unfinished sources by ascending name. While the remaining allowance is positive, allocate `max(1, floor(remaining / (n - i)))` to source i (zero-based, n sources), then subtract the actual number processed. Unknown sources throw `Unknown retention cleanup backfill source: <source>`.

In `backfillCleanupSource(source, cursor, limit)` each statement commits independently.

1. Read up to limit rows with `rowid > cursor` in rowid order.
2. If there are rows, schedule a sweep with `due_at = 0` for each distinct key. For existing rows, set the due time to 0 and increment revision by 1 only if claimed or `due_at > 0`.
3. For source `dump_records` run `registerDumpFiles`.
4. Advance `next_rowid` to the last row without ever decreasing it. If fewer than limit rows were read, mark complete (only from 0 to 1). Return the row count. Reprocessing the same batch after interruption is safe.

`registerDumpFiles(rows)` registers non-NULL `request_body_descriptor`, `response_body_descriptor` and `response_upstream_body_descriptor` with owner kinds `dump-request`, `dump-response` and `dump-response-upstream` respectively, owner key `json_array(keyId, recordId)` and state `owned`. At registration recheck that the dump row exists and its descriptor still points to that key. Leave already registered keys unchanged.

`decodeDumpBodyDescriptorKey(text, context)` parses JSON, validates with `dumpBodyDescriptorSchema` and returns `key`. On failure throw `Invalid <context>: <original message>` with the original cause. The context is `dump record <keyId>/<id> request body descriptor during expiration backfill`, substituting `response body descriptor` or `upstream response body descriptor` for the other two cases.
