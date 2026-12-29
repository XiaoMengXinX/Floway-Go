# libs/translate: round-trip

Covers `libs/translate/src/round-trip/`. See `libs-translate-core.md` for IR, composition, and shared helpers. The Go package is `internal/translate/roundtrip`.

Contents — [1. Purpose and flow](#1-purpose-and-flow), [2. Byte format](#2-byte-format), [3. hash.ts and turn-digest.ts](#3-hashts-and-turn-digestts), [4. codec.ts, sidecar.ts and content-reference-tag.ts](#4-codects-sidecarts-and-content-reference-tagts), [5. Provenance and reference-builder.ts](#5-provenance-and-reference-builderts), [6. reference-selection.ts](#6-reference-selectionts), [7. restore.ts and resolve.ts](#7-restorets-and-resolvets), [8. Other files](#8-other-files), [9. Vector format](#9-vector-format), [10. Platform behavior](#10-platform-behavior)

## 1. Purpose and flow

IR cannot represent all native upstream content, such as signed reasoning. The translator therefore attaches a sidecar to the assistant turn returned to the client. This signed string contains the upstream native assistant turn. When the client sends the history back on the next turn, a sidecar matching the current target with unchanged visible content allows direct restoration of the native turn, bypassing IR.

Writing (once per choice)

1. The target reader consumes upstream events, accumulates the native turn, and registers each piece of text as a fragment, producing field state parallel to the turn. When the turn completes it calls `reader.onAssistantTurn(choice, turn, fieldState)`.
2. The source writer sends text to the client and uses the same fragment IDs to record which output field received each piece of text.
3. At the end of the turn the source writer computes the source turn digest, calls `writer.encodeSidecar(...)`, and places the result in the protocol’s carrier field.
4. `encodeSidecar` replaces native turn fields that duplicate client-visible text with references and passes the result to `SidecarCodec` for encoding.

Reading back

1. `resolveReading` calls `roundTripAssistantTurn` for each assistant slot.
2. Find the unique sidecar issued for this source and verify the target and digest.
3. Resolve references against visible text sent back by the client to recover the native turn.

Protocol identifiers for `source` and `target` are `openaiChatCompletions`, `openaiResponses`, `anthropicMessages`, and `geminiGenerateContent`.

Each protocol defines carrier locations, digest material, replay candidates, and text channels in `protocols/<protocol>/as-source/round-trip.ts`. See the individual protocol specifications.

## 2. Byte format

This section defines the complete format for interoperability with the baseline. Each implementation must read sidecars produced by the other. Interoperability permits differences on re-encoding, but vectors compare bytes, so the Go encoder should follow these deterministic rules.

### 2.1 Layers

| Layer | Contents | Owner |
|---|---|---|
| Carrier | String in a protocol field | Each protocol’s as-source implementation |
| Transport | base64, HMAC-SHA256, CBOR envelope | Gateway implementation of `SidecarCodec` |
| Payload | Round-trip envelope, see 2.3 | This module |
| Reference | Tags 65536 and 65537 | This module |

### 2.2 Transport

`encoded = base64(signature ‖ data)` uses the standard alphabet with padding.

- `data` is the CBOR encoding of `{domain: 0, payload}`. Translated assistant turns use domain 0.
- `signature` is the 32-byte HMAC-SHA256 of `data`.
- The key is the 32-byte output of HKDF-SHA256. The IKM is the 32 bytes decoded from the API key’s `serverSecret` (64 lowercase hex digits). The salt is `floway:server-secret:v1` and the info is `floway:server-secret:subkey:v1:sidecar`, both ASCII.

During decoding, failed forgiving base64 decoding, a signature mismatch (including a total length below 32 bytes), or a different domain returns `undefined`, indicating a foreign sidecar. Valid signatures with invalid contents cause an exception. The signature ensures that the decoder sees only encoder-produced data, so the decoder need only support the forms listed here. The gateway specification covers codec caching and error messages.

### 2.3 Payload envelope

Emit keys in this order.

| Key | Type | Meaning |
|---|---|---|
| `v` | Integer | Always write 4. Accept 1, 2, 3, and 4 when reading |
| `source` | string | Client protocol identifier |
| `target` | string | Upstream protocol identifier |
| `targetTurn` | See below | Native assistant turn with references in some fields |
| `referencedContentHashes` | Optional array of byte strings | Each entry is 8 bytes. Omit the key when there are no references |
| `sourceTurnDigest` | bytes | 8 bytes |

For `targetTurn`, C uses an assistant message object (`role: "assistant"`), M uses `{role: "assistant", content: [...]}`, R uses an array of input items, and G uses an array of content entries with `role: "model"`. Preserve native turn object key order.

A reference is a CBOR tag containing an array of segments.

| Tag | Kind | Restored value |
|---|---|---|
| 65536 | text | string |
| 65537 | json | Parse the text as a JSON object |

Each segment takes one of these forms. All integers are nonnegative safe integers.

- `hashIndex` references the entire content.
- `[hashIndex, start, endExclusive]` specifies a UTF-16 code unit range with `start ≤ endExclusive`.

`hashIndex` indexes `referencedContentHashes`. Concatenate multiple segments in order.

### 2.4 CBOR encoding rules

Before encoding, recursively transform payload values, leaving object keys alone.

| Value | Transformation |
|---|---|
| `SidecarTaggedValue(tag, value)` | Tag with no further transformation inside |
| raw number | Tag 65539 containing the original spelling as a string |
| String of length ≥22 in canonical standard base64 (`decodeCanonicalBase64` returns non-null) | Tag 22 containing the decoded bytes |
| Otherwise, canonical unpadded base64url of length ≥22 | Tag 21 containing the decoded bytes |
| Bytes, primitives | Unchanged |

Check standard base64 before base64url. Measure length in UTF-16 code units. Ordinary alphanumeric text meeting the threshold with length divisible by four therefore also encodes as tag 22 and decodes to its original text.

Then encode according to this table.

| Value | Bytes |
|---|---|
| Integers 0 through 2^32−1 | Major type 0, shortest form. Encode −0 as `00` too |
| Integers −2^32 through −1 | Major type 1, shortest form |
| Other numbers, including larger integers | `fb` + big-endian float64 |
| String without lone surrogates | Major type 3, shortest length header for the UTF-8 byte count |
| String with lone surrogates | Tag 273 (`d9 01 11`) containing WTF-8 bytes |
| Bytes | Major type 2, shortest length header, untagged |
| Array | Major type 4, definite length, shortest length header. Encode holes and `undefined` elements as `f7` |
| Object | **Always** use `b9` plus a two-byte big-endian count, giving `b9 00 00` for an empty object. Above 65535 keys use `ba` plus four bytes. Keys are strings in own-property order |
| null, `undefined`, true, false | `f6`, `f7`, `f5`, `f4` |
| Tag | Major type 6, shortest form. Encode 21 and 22 as `d5` and `d6`, and 65536 as `da 00 01 00 00` |

Emit object properties whose value is `undefined`, including them in the count and encoding their value as `f7`. Native turns originate in JSON and usually lack such properties.

Decode tag 65539 to a raw number, 22 and 21 to their respective base64 text forms, 273 to a string, and other tags ≥65536 to `SidecarTaggedValue`. Object keys are always strings.

For example, with a secret of `11` repeated 32 times and payload bytes `01 02 03`, data is as follows.

```
b9 0002  66 646f6d61696e 00  67 7061796c6f6164  43 010203
```

### 2.5 Hash and digest

`hash8(text)` writes each UTF-16 code unit as two little-endian bytes, computes SHA-256, and takes the first eight bytes. Write lone surrogates with their original values. `hash8("hello")` is `06 e4 4d c1 b9 5c 46 9f`.

`sourceTurnDigest = hash8(JSON.stringify(material))`. The source protocol projects `material` according to version `v`. Use compact JSON with keys in material construction order, original raw number spellings, and lone surrogates escaped as `\udxxx`.

Each entry in `referencedContentHashes` is `hash8(full referenced content)`. The full text of a JSON candidate is its compact JSON.

## 3. hash.ts and turn-digest.ts

| Symbol | Behavior |
|---|---|
| `utf16Bytes(text)` | UTF-16LE bytes, twice the code unit count in length |
| `hashRoundTripContent(text)` | `hash8` |
| `stringifyReplayMaterial(material)` | For `LazyText` throw `TypeError` with message `Replay material contains spilled LazyText; unspill before computing turn digest`. For serialization failure throw `TypeError` with message `Replay material is not JSON-serializable`. Otherwise return compact JSON |
| `computeRoundTripTurnDigest(material)` | Apply `hash8` to the result above |
| `verifyRoundTripTurnDigest(material, digest)` | True only if lengths and every byte match |
| `createTurnDigestComputer(materialOf)` | Return `turn → digest` using `materialOf(turn, 4)`. For a turn containing `LazyText` throw `TypeError` with message `Turn contains spilled LazyText; unspill before computing turn digest` |
| `createTurnDigestVerifier(materialOf)` | Return `(turn, digest, version) → bool`. For a turn containing `LazyText` throw `TypeError` with message `Turn contains spilled LazyText; unspill before verifying turn digest` before checking the version. For unsupported versions return false without calling `materialOf` |

`replayMaterialsByType(materials, bucketOf?)` groups material into buckets and returns an array of `[bucket name, material[]]` pairs. Bucket names default to `material.type`. Preserve order within each group and sort groups by ascending UTF-16 code unit order of bucket names. This makes the digest independent of the relative order of different item types. The resulting array of pairs enters the material directly.

See each protocol specification for full version definitions. C differs between v1 and v2 onward. R has distinct definitions for v1–v2, v3, and v4. M and G each use the same definition across versions.

## 4. codec.ts, sidecar.ts and content-reference-tag.ts

The caller injects `SidecarCodec` with methods `encode(payload) → string` and `decode(encoded) → value or undefined`. Both must preserve tagged values, bytes, and raw numbers. The caller owns the `decode` result exclusively and may mutate it in place.

`SidecarTaggedValue(tag, value)` represents a tag the codec leaves uninterpreted. The constructor only stores the two fields.

Constants are `THIN_TEXT_TAG` = 65536, `THIN_JSON_TAG` = 65537, `ROUND_TRIP_SIDECAR_VERSION` = 4, and `SUPPORTED_SIDECAR_VERSIONS` = 1 through 4.

| Symbol | Behavior |
|---|---|
| `isReferenceIndex(value)` | A double that is a nonnegative safe integer |
| `isContentReferenceSegment(value)` | The preceding case or an array of three values satisfying `isReferenceIndex` with the second ≤ the third |
| `mapValue(value, transform)` | Transform top down and rebuild containers. Stop descending when the transformed result is a tagged value, bytes, or a raw number |
| `tagContentReferences(value)` | Replace `ContentReference` with `SidecarTaggedValue`, copying segments. Copy other containers while preserving their shape |
| `untagContentReferences(value)` | Reverse the operation in place and return the same container. Both reference tags require an array of segments or throw `TypeError` with message `Thin reference sidecar tag requires reference parts`. An empty array is valid. Leave other tags unchanged |
| `isSupportedSidecarVersion(value)` | A number equal to 1, 2, 3, or 4 |
| `isAssistantTurnProtocol(value)` | One of the four identifiers |
| `hasRoundTripTarget(sidecar, target)` | The targets match |

For `encodeRoundTripSidecar(codec, sidecar)`, `encodedRoundTripSidecar` applies `tagContentReferences` to the entire envelope. A non-object result throws `TypeError` with message `Round-trip sidecar must encode to an object` (unreachable). Then call `codec.encode`.

`decodeRoundTripSidecar(codec, source, data)`

1. After `codec.decode(data)` apply `untagContentReferences`. If the result is `undefined`, return `undefined`.
2. For a non-JSON-object result or non-string `source` throw `TypeError` with message `Authenticated assistant-turn sidecar envelope is invalid`.
3. If `source` differs from the argument, return `undefined` without checking the remaining fields.
4. `assertRoundTripEnvelope` checks the following in order. All errors are `TypeError` instances.

| Condition | Message |
|---|---|
| Unsupported `v` | `Assistant-turn sidecar version is unsupported` |
| Unknown `source` | `Assistant-turn sidecar source is invalid` |
| Unknown `target` | `Assistant-turn sidecar target is invalid` |
| `assertTargetTurnContainer` for C finds a non-object or a role other than `assistant` | `Chat Completions assistant turn is invalid` |
| Same check for M, additionally requiring an array for `content` | `Messages assistant turn is invalid` |
| Same check for R and G finds a non-array | `<target> assistant turn is invalid`, for example `openaiResponses assistant turn is invalid` |
| Present `referencedContentHashes` is not an array of byte strings (including null) | `Assistant-turn sidecar referenced contents are invalid` |
| `sourceTurnDigest` is not a byte string | `Assistant-turn sidecar turn digest is invalid` |

5. Return the same object. Hash and digest lengths are unchecked.

## 5. Provenance and reference-builder.ts

### 5.1 Data structures

The reader and writer share one `ReferenceBuilder` per stream.

| Field | Meaning |
|---|---|
| `fragments` | Fragment text indexed by `TextFragmentId` |
| `fragmentPlacements` | Fragment ID to `{emittedFieldId, start, endExclusive}`, a UTF-16 range relative to the output field |
| `nextEmittedFieldId` | Increments from 0 |

Fragment IDs are unique across the stream, with one counter shared across choices.

`ReadFieldState` describes a native turn field with `kind` (`text` or `json`), `valid`, `text` (accumulated original text, or the JSON text of the arguments for JSON), and `textFragmentIds`. `EmittedFieldState` describes a field written to the client with `kind`, `emittedFieldId`, and `text`. The private marker `fieldStatePhase` distinguishes the two (`read`, `emitted`). Go uses two types instead.

The field state tree mirrors the turn. Object keys and array indices correspond to positions in the turn and leaves hold field states. Only positions with state are present, so arrays may contain holes. **State object key order determines traversal order and thus hash table order**. Traverse arrays in ascending index order. Each protocol specification must document state key insertion order.

### 5.2 Functions

| Function | Behavior |
|---|---|
| `createReferenceBuilder()` | Empty builder |
| `createReadFieldState(kind)` | `valid` is true and everything else is empty |
| `appendReadField(builder, field, text)` | Register a fragment, append it to the field, and return its ID. If `valid` is false throw `Error` with message `Cannot append provenance to an invalid field`. Register even empty text |
| `invalidateReadField(field)` | Set `valid` to false. Always write the field as a literal afterward |
| `createEmittedFieldState(builder, kind)` | Allocate `emittedFieldId` |
| `appendEmittedField(builder, content, text, ids?)` | See below |
| `isReadFieldState(value)`, `isEmittedFieldState(value)` | Check the marker |
| `textView(kind, value)` | For text return a string value or `undefined` otherwise. For JSON return compact JSON for a non-array object or `undefined` otherwise |

`appendEmittedField` first appends text to `content.text`. Stop if `ids` is missing or empty. Otherwise register a range for each ID in sequence starting at the pre-append length. All errors are `Error` instances.

| Condition | Message |
|---|---|
| Unknown ID | `Unknown ReferenceBuilder fragment <id>` |
| Fragment already registered for output | `ReferenceBuilder fragment <id> has multiple output occurrences` |
| After all registrations, total fragment length differs from text length | `output IR text and its original parts have different lengths` |

Only lengths are compared here. Content is checked when generating references. Changes made before an error persist.

`pairedChildren(value, state)` yields `[key, child value, child state]` according to state.

- For array state, a non-array value throws `TypeError` with message `ReferenceBuilder state array does not match its assistant turn`. Skip holes and use ascending indices.
- For object state, require a non-array object value or throw `TypeError` with message `ReferenceBuilder state object does not match its assistant turn`. Use state key order.
- Other states yield nothing.

`collectEmittedFieldPlacements(turn, contentState, textPlacements?)` returns `emittedFieldId → {enclosingText, offset}`. Traverse the completed source turn according to state. For each emitted leaf obtain `textView`. If it differs from `state.text`, skip registration because the final field differs from streamed output. If equal and `textPlacements` contains a record for the enclosing object (by identity) and key, use that record for a text leaf. Otherwise use `{text, 0}`.

`textPlacements` comes from `collectTextPlacementIndex`. Multiple text parts in a channel form one canonical text so references remain valid when clients merge or resegment text parts.

### 5.3 createFieldReferencer

`createFieldReferencer(builder, placements)` returns `{referencedContentHashes, referenceField}`. `referenceField(original, field)` returns `original` or `ContentReference`.

1. If the field has no fragments or `restoresOriginal` is false, return the original.
2. For each fragment return the original if it has no registered placement or its output field is absent from `placements`. Compute the absolute range within `enclosingText` and return the original if the text there differs from the fragment.
3. Once all pass, obtain each fragment’s hash index in order. Merge with the preceding segment if the hashes match and the ranges are contiguous.
4. Encode a segment covering exactly `[0, full text length)` as `hashIndex` and all others as triples. Empty text fragments participate and may yield empty ranges.
5. Return `ContentReference(field.kind, segments)`.

`restoresOriginal(field, original)` returns false for invalid fields. For text require `field.text` to equal the original. For JSON require a non-array original object and an exact match between parsed and re-encoded `field.text` and the original’s compact JSON. Key order and original number spellings must match. Syntax errors yield false. If the parsed value is not an object, propagate the `TypeError` unchanged.

Allocate hash indices in first-use order. Identical contents or identical digests share an index. An index remains allocated even if its reference is later rejected.

## 6. reference-selection.ts

`referenceAssistantTurn(turn, fieldState, builder, placements)` returns `{targetTurn, referencedContentHashes?}`. Cost estimates are fixed and independent of the codec. Selection results must match to produce identical sidecars.

Constants are `REFERENCE_OVERHEAD` = 8, `HASH_COST_ESTIMATE` = 16, and `HASH_TABLE_COST_ESTIMATE` = 32.

`estimateReferenceCost(reference)` equals `8 + Σ(4 per integer segment, 16 per triple)`.

`estimateJSONLiteralCost(value)`

| Value | Cost |
|---|---|
| raw number | Length of the original spelling |
| null, bool, double | 1 |
| string | Code unit count |
| Array | Sum of element costs |
| Object | Sum of key lengths and value costs |
| Other | `TypeError` with message `JSON reference cost requires a JSON value` |
| Cyclic reference | `TypeError` with message `JSON reference cost requires an acyclic value` |

Steps

1. Traverse depth first using `pairedChildren`. For a non-string value corresponding to text state throw `TypeError` with message `Text field state does not match its assistant turn`. Check JSON state values with `requireJSONObject`.
2. Skip literals costing ≤12 without computing a hash. Text costs its length and JSON uses the table above.
3. Call `referenceField`. A returned reference becomes a candidate if `savings = literal cost − reference cost` is positive. Record its distinct hash indices in first-occurrence order.
4. If there are no candidates return `{targetTurn: turn}` using the original object.
5. For each candidate add `savings / number of hashes in the candidate` (floating point) to each of its hashes.
6. Consider candidates in order. Select a candidate only if every one of its hashes has an accumulated value greater than 16.
7. Total savings for selected candidates must exceed `32 + 16 × number of distinct selected hashes`. Otherwise return `{targetTurn: turn}`.
8. Keep only used hashes in their original relative order and renumber the indices.
9. Copy containers along state paths, preserving array holes, and replace selected leaves with references. Share other content with the turn. Leave the original turn unchanged.

## 7. restore.ts and resolve.ts

### 7.1 restoreAssistantTurn

`restoreAssistantTurn(protocol, candidates, targetTurn, hashes?, {fileStore?, blobCache?}?)` returns `{ok: true, value}` or `{ok: false, reason: "missing-reference"}`. The caller exclusively owns `targetTurn`, which is mutated in place and returned as value.

1. When `hashes` is present, expand each candidate in order using `unspillLazyText` for Text and compact JSON for objects. Build a table keyed by the hex representation of `hash8` storing the expanded text and original Text. Later entries overwrite earlier ones with the same hash. If `hashes` is absent skip candidates entirely. A non-serializable candidate throws `TypeError` with message `Replay candidate is not JSON-serializable`.
2. `restoreValue` traverses depth first, preserving raw numbers and bytes unchanged.

For a `ContentReference`, obtain text through `referencedText`.

| Condition | Result |
|---|---|
| Missing `hashes` | `TypeError` with message `Thin reference requires referenced contents` |
| Index out of bounds | `RangeError` with message `Referenced content hash index is out of bounds: <i>` |
| Hash absent from table | Return `missing-reference` for the entire turn and retain earlier mutations |
| Triple | Slice the expanded text, clipping out-of-bounds portions |
| Integer | Use the original Text when lazy restoration is allowed, otherwise use expanded text |

Join segments with `concatTextValues`. For JSON references then call `parseJSONObject` and propagate errors unchanged. Each restoration produces a fresh object.

Lazy restoration requires text kind and a `LazyRestoreSchema` at that position equal to `true` or containing `text: true`. The schema mirrors the turn, with `fields` by key and `items` applying to every array element. Positions without a schema always use strings. The following table gives `LAZY_RESTORE_SCHEMA_BY_PROTOCOL`.

| Protocol | Positions allowing lazy restoration |
|---|---|
| M | `content`, `content[].text`, `content[].thinking` |
| G | `[].parts[].text`, `[].parts[].inlineData.data` |
| C | `content`, `content[].text`, `content[].refusal`, `refusal`, `reasoning`, `reasoning_text`, `reasoning_content`, `tool_calls[].custom.input` |
| R | `[].content`, `[].content[].text`, `[].content[].refusal`, `[].summary[].text`, `[].input` |

Examples outside this table include C’s `function.arguments` and G’s `audioTranscription.text`.

### 7.2 roundTripAssistantTurn

The source protocol supplies `SidecarRecognition`.

| Member | Meaning |
|---|---|
| `inspect(turn)` | List all potential carriers in document order as `{data, withoutSidecar()}`. `withoutSidecar` returns a new turn with that carrier removed |
| `verify(turn, digest, version)` | Verify the digest on a turn free of `LazyText` |
| `collectCandidates(turn)` | Text and JSON objects eligible for references |

`roundTripAssistantTurn(source, target, turn, codec, recognition, fileStore?)`

1. Decode carriers in order. Skip `undefined` (foreign content). A second recognized sidecar throws `Error` with message `Assistant turn has multiple recognized round-trip sidecars` even if the two targets differ. Propagate decoding errors immediately.
2. If none is recognized or the target differs, return `undefined` without verifying the digest.
3. Remove the carrier, expand all `LazyText` using a fresh blob cache, and call `verify`. On verification failure return `undefined`. Other foreign carriers remain in the turn and participate in verification.
4. Collect candidates from the unexpanded turn with the carrier removed and call `restoreAssistantTurn` with the same cache.
5. On failure throw `Error` with message `Authenticated assistant-turn sidecar restoration failed: missing-reference`.

When the result is `undefined` the caller takes the IR path.

## 8. Other files

In `coordinator.ts`, `createRoundTripCoordinator(source, target, codec)` creates a shared builder and returns `{reader, writer}`.

- `reader` is `{builder, onAssistantTurn(choice, turn, fieldState)}` and stores the last turn registered for each choice.
- `writer` is `{builder, encodeSidecar(choice, sourceTurnDigest, turn, contentState, textPlacements)}`. The `turn` and `contentState` arguments are the completed source turn and its emitted state. An unregistered choice throws `Error` with message `Missing native assistant turn for choice <n>`. Otherwise collect placements, call `referenceAssistantTurn`, and encode as in section 2.3.

`reader.ts` and `writer.ts` define only these two interfaces. For a given choice `onAssistantTurn` must precede `encodeSidecar`.

`provenance.ts` supports replaying finalized text with its original segmentation. A span is `{start, endExclusive, textFragmentIds?}`.

- `provenanceSpanForAppend(fullText, appended, ids?)` returns the trailing range occupied by appended. If `fullText` does not end with appended, throw `Error` with message `Provenance append does not match accumulated text`. Omit the ids key when its value is `undefined`.
- `replayTextProvenance(finalText, spans, append)` calls `append(text, ids)` for each span in order. Emit gaps between spans and at the end without IDs. Skip empty gaps but emit empty spans. Overlapping, reversed, or out-of-bounds spans throw `RangeError` with message `Text provenance spans must be ordered, disjoint, and in bounds`. Earlier callbacks have already run.

`text-groups.ts` groups parts by channel. `project(part)` returns `{channel, field, text}` or `undefined` for an excluded part.

- `collectTextGroups(parts, project)` maps channels to `{text, fields: [{part, field, offset}]}` in first-occurrence order. The `offset` is the part’s UTF-16 start within the combined text.
- `collectTextValueGroups(parts, project)` maps channels to Text combined using `concatTextValues`.
- `collectTextPlacementIndex(channels, views)` populates `views` with a mapping from part identity to field to `{enclosingText: combined text, offset}`. Existing entries retain other fields and overwrite the same field.

In `reference/types.ts`, `ContentReference(kind, parts)` only stores fields. The `parts` field is replaceable. `ReplayContent` is Text or a JSON object. `reference/assistant-turn-types.ts`, `input-assistant-turn.ts`, and `source-assistant-turn.ts` define only types, indexing the shapes of native turns, reference-bearing turns, and state by protocol identifier. The following fields allow references.

| Protocol | text | json |
|---|---|---|
| C | `content` or `content[].text`, `content[].refusal`, `refusal`, `reasoning`, `reasoning_text`, `reasoning_content`, `function_call.arguments`, `tool_calls[].function.arguments`, `tool_calls[].custom.input` | |
| R | Message `content` or `content[].text`, `content[].refusal`, reasoning `summary[].text` and `content[].text`, `arguments`, `input` | |
| M | `content[].text`, `content[].thinking`, `content[].input.input` | `content[].input`, `content[].input.arguments` |
| G | `[].parts[].text`, `inlineData.data`, `audioTranscription.text`, `functionCall.args.input` | `functionCall.args`, `functionCall.args.arguments` |

In M and G, `input` and `args` take three forms, namely a whole-value reference, envelope-wrapped `arguments`, or custom-tool-wrapped `input`.

## 9. Vector format

The following markers supplement those in section 9 of the core specification.

| Marker | Meaning |
|---|---|
| `{"$tagged": [tag, value]}` | `SidecarTaggedValue` |
| `{"$contentRef": {"kind", "parts"}}` | `ContentReference` |

Scenario files in `internal/translate/roundtrip/testdata/vectors/`

| File | Description |
|---|---|
| `sidecarCodec.json` | `args` is `[serverSecret, payload]` and `result` is `{encoded, cborHex, decoded}`. The package implementing the codec runs these checks for sections 2.2 and 2.4. `cborHex` encodes `{domain, payload}` and is truncated with a trailing `…` when longer than 4000 characters. Entries with `symbol` equal to `sidecarCodec.decode` use `args` of `[serverSecret, encoded]` and represent foreign content |
| `createReferenceBuilder.json` | `args` is `[script]`. Operations `["read", kind]` and `["emit", kind]` create sequentially numbered states. Other operations are `["appendRead", n, text]`, `["appendEmit", n, text, ids?]`, and `["invalidate", n]`. `result.steps` lists each step’s return value or error, followed by `fragments`, `placements`, and `fields` |
| `referenceAssistantTurn.json` | `args` is `[protocol, turn, script, readState, sourceTurn, emitState, placementRule]`. State tree leaves are `{"$field": n}` and null in an array denotes a hole. `placements` is a list of `[emittedFieldId, placement]` pairs. `placementRule` is null or `{"parts": path, "type", "field"}`, combining the specified field of parts matching the type at that path into one channel. The result can go directly to `restoreAssistantTurn` |
| `restoreAssistantTurn.json`, `roundTripAssistantTurn.json` | Additional `blobs` map keys to bytes. The latter uses `args` of `[source, target, turn, serverSecret]` and the real codec |
| `decodeRoundTripSidecar.json` | `args` is `[source, codec.decode result]` |

The end-to-end scenarios in `internal/translate/testdata/vectors/routes.json` use the real codec.

| Field | Meaning |
|---|---|
| `symbol` | Route name |
| `args` | `[payload, {serverSecret, fallbackModel?, fallbackMaxOutputTokens?}]` |
| `frames` | Upstream protocol frames |
| `target` | `trip.target` or `inputError` |
| `events` | `{"$stream", "$error"?}`, frames returned to the client |
| `replay` | On the next turn `args` is the client payload containing the sidecar and `target` is the restored upstream payload |

In `routeErrors.json`, `args` is `[status, body]` and `result` is the return value of `trip.error`. Vectors specifying `projector`, `project`, or `bucket` define their callback in `name`.

End-to-end vector generation fixes the clock at 1700000000 seconds. Random byte request n (zero-based) returns bytes all equal to `n & 255`. Call n to `randomUUID` returns `00000000-0000-4000-8000-` followed by n in 12 hex digits. Go tests may inject the same sources or normalize IDs and times before comparison. They do not affect sidecar contents.

## 10. Platform behavior

Dependencies include the following exports of `libs/json/shared`, namely `concatTextValues`, `containsLazyText`, `encodeHex`, `isJsonObject`, `isRawNumber`, `isTextValue`, `unspillAllLazyText`, and `unspillLazyText`, plus `shared/json/object.ts` and the four protocol restore schemas. The codec additionally requires `decodeCanonicalBase64`, `decodeCanonicalBase64url`, `decodeForgivingBase64`, and server secret subkey derivation.

| Platform behavior | Use |
|---|---|
| UTF-16 length, slicing, and LE encoding | Hashing, all ranges and offsets, cost estimation |
| Compact `JSON.stringify` output and key order | Digests and JSON references |
| Object identity as map keys | `TextPlacementIndex` |
| float64 division and accumulation | Selection step 5 must accumulate in candidate order |
| Sparse arrays | State and turns. Go may use `map[int]` or an explicit empty marker |
