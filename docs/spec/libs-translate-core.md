# libs/translate: IR, shared, composition and routes

Covers `libs/translate/src` and its `index.ts`, `types.ts`, `protocols/routes.ts`, `ir/`, `shared/` and `composition/`. See `libs-translate-round-trip.md` for round trips, `libs-translate-lowering.md` for lowering and `libs-translate-<protocol>.md` for protocol readers and writers, for example `libs-translate-anthropic-messages.md`. Wire types are covered separately in `libs-protocols-*.md`. See `LazyText` for the JSON value model, `libs-json.md` and raw numbers.

Contents: [1. Data flow](#1-data-flow), [2. Input IR](#2-input-ir), [3. Output IR](#3-output-ir), [4. Output IR runtime](#4-output-ir-runtime), [5. composition](#5-composition), [6. shared](#6-shared), [7. types.ts, index.ts and routes.ts](#7-typests-indexts-and-routests), [8. Go package layout](#8-go-package-layout), [9. Vector format](#9-vector-format), [10. Dependencies and platform behavior](#10-dependencies-and-platform-behavior)

## 1. Data flow

A translation is called a trip. It pairs a source protocol used by the client with a target protocol used upstream.

```
client payload ─source.read→ request header + turn slots
               ─resolveReading→ IR turns + restored native turns
               ─unspillIRLazyTurns (as required by the target)
               ─target.write→ target payload + context
upstream frames ─target.readEvents(context)→ output IR records ─source.writeEvents→ client frames (including sidecar)
upstream error body ─target.readError→ IRErrorPayload ─source.writeError→ client error body
```

The IR has two independent models. Input IR is an immutable value constructed all at once. Output IR is a stream of individual records that a collector accumulates into state. IR stays internal to translate and is never serialized on the wire.

Protocol abbreviations are C for `openai-chat-completions`, R for `openai-responses`, M for `anthropic-messages` and G for `gemini-generate-content`. The Source column lists the source protocols (input IR) or upstream protocols (output IR) that can produce a field. This constrains readers. Unlisted protocols never produce that field.

General conventions

- Optional means the key may be missing. Only types explicitly listing `null` allow `null`. An explicit `null` records a null supplied by the source. Each target writer follows its own specification to decide whether to emit it unchanged.
- Treat incoming IR as read-only at every stage. Copy the enclosing container when making changes.
- `Num` is `MaybeRaw<number>`, either a double or a raw number token.
- `Text` is `TextValue`, either a string or `LazyText`.
- Fields typed as `object` or `Record<string, unknown>` contain wire JSON and preserve key order, raw numbers and unknown fields.

## 2. Input IR

### 2.1 IRInputRequestHeader

| Field | Type | Source | Meaning |
|---|---|---|---|
| `settings` | `IRInputSettings` | All | required |
| `tools` | optional `IRInputTool[]` | All | Missing and empty arrays both mean no tools are declared. Each callable identity (kind, namespace, name) occurs once. Readers resolve duplicates for sources that allow repeated declarations |
| `tool_choice` | optional `IRInputToolChoice` | All | |

Store the header separately from turns so restored native turns can be inserted between them.

### 2.2 IRInputSettings

| Field | Type | Source | Meaning |
|---|---|---|---|
| `stream` | bool, required | All | Targets accept only true. See `requireStreaming` |
| `temperature`, `top_p` | optional Num or null | All | |
| `top_k` | optional Num | M G | |
| `stop` | optional string[] | C M G | |
| `seed` | optional Num | C G | |
| `max_visible_output_tokens` | optional Num or null | C | Limits visible output only, excluding reasoning |
| `max_output_tokens` | optional Num or null | All | Limits total output including reasoning |
| `output_format` | optional `IRInputOutputFormat` | All | |
| `metadata` | optional string-to-string map or null | C R M | Preserves key order |
| `store` | optional bool or null | C R | |
| `service_tier` | optional string or null | All | |
| `parallel_tool_calls` | optional bool or null | C R M | |
| `reasoning_effort` | optional string | All | Independent of budget. Both may be present |
| `reasoning_budget` | optional Num | M G | |
| `reasoning_budget_dynamic` | optional bool | M G | The model determines the budget |
| `reasoning_summary` | optional string | R | |
| `verbosity` | optional string | C R | |
| `prompt_cache_key`, `prompt_cache_retention` | optional string or null | C R | |
| `prompt_cache_options` | optional `{mode?: string, ttl?: string}` | C R | |
| `safety_identifier` | optional string or null | C R | |
| `user` | optional string | C R | |
| `logprobs` | optional bool or null | C R | |
| `top_logprobs` | optional Num or null | C R | |
| `choice_count` | optional Num | C G | |
| `presence_penalty`, `frequency_penalty` | optional Num or null | C R G | |

`IRInputOutputFormat`:

| Field | Type | Source |
|---|---|---|
| `type` | `text`, `json_object`, `json_schema` | All |
| `name` | optional string | All |
| `description` | optional string | C R |
| `schema` | optional JSON object | All |
| `strict` | optional bool or null | C R M |

### 2.3 Tools and tool_choice

`IRInputToolSelector` identifies a callable by `type` (`function` or `custom`), `name` (string) and optional `namespace` (string, R only). `namespace` is never null.

`IRInputTool` uses `type` as its discriminant. Each source reader handles hosted tools, which have no IR representation.

| type | Fields besides identity | Source |
|---|---|---|
| `function` | optional `description` string, optional `parameters` JSON object, optional `strict` bool (C R M) | All |
| `custom` | optional `description` string, optional `format` | C R |

`IRInputCustomToolFormat`:

| type | Fields |
|---|---|
| `text` | None |
| `grammar` | `definition` string, `syntax` string |
| `unrecognized` | `value` holds the original object. If the target cannot represent it, `requireKnownCustomToolFormat` reports an error |

`IRInputToolChoice` takes one of these forms.

- A string, `auto`, `none` or `required`.
- An `IRInputToolSelector` requiring a call to that tool.
- `{type: "allowed_tools", mode: "auto" or "required", tools: IRInputToolSelector[]}` (C R G). This restricts which tools may be called while keeping visible declarations intact.

### 2.4 Turns and items

`IRInputTurn` uses `kind` as its discriminant.

| kind | items |
|---|---|
| `client` | `instruction`, `message` (role user, system or developer), `tool_result` |
| `assistant` | `message`, `reasoning`, `function_call`, `custom_tool_call` |

Items form a flat list in conversation order. The target writer regroups them into its own messages.

| item | Field | Source |
|---|---|---|
| `instruction` | `content`: text part[] | M R G. The source reader places top-level instructions in the first client slot |
| client `message`, role `user` | `role`, `content`: user part[] | All |
| client `message`, role `system` or `developer` | `role`, `content`: text part[] | C R M |
| assistant `message` | `content`: assistant part[] without a `role` field | All |
| `reasoning` | optional `id` string (G only), optional `summary` Text[], optional `content` Text[] (R only) | M R G. Readable text only. Signed opaque reasoning stays in the sidecar |
| `function_call` | `name`, optional `namespace`, optional `call_id` string, optional `arguments` string | All. `arguments` contains raw JSON text, possibly invalid. Missing, `"null"` and `"{}"` are distinct |
| `custom_tool_call` | `name`, optional `namespace`, optional `call_id` string, `input` Text (required) | C R |
| `tool_result` | See below | All |

`tool_result`:

| Field | Type | Source | Meaning |
|---|---|---|---|
| `call_id` | optional string | All | `assignCallIds` matches results when absent |
| `name` | optional string | G | Name of the function being answered |
| `output` | Text or tool result part[] | All | Text stays opaque. Arrays preserve structured multimodal output |
| `tool_kind` | optional `function` or `custom` | C R | |
| `is_error` | optional bool | M R | |

### 2.5 Content part

| type | Fields | Allowed positions | Source |
|---|---|---|---|
| `text` | `text` Text | user, system, developer, instruction, assistant, tool result, document content | All |
| `refusal` | `refusal` Text | assistant | C R |
| `image` | `image`: `IRInputMedia`, optional `detail` string or null (C R) | user, tool result, document content | All |
| `file` | `file`: `IRInputMedia`, optional `filename` string or null (C R) | user, tool result | C R G |
| `document` | `document`: `IRInputDocument` | user, tool result | M |
| `audio` | `audio`: `IRInputMedia` | user, tool result | C R G |

`IRInputMedia` uses `source_kind` as its discriminant.

| source_kind | Field | Source | Meaning |
|---|---|---|---|
| `url` | `url` Text, optional `media_type` string (M) | C R M | The target distinguishes HTTP(S) URLs from `data:` URLs |
| `data` | `data` Text | C R | Original source data field, either a data URL or bare base64 |
| `base64` | `data` Text, optional `media_type` string | C M G | Bare base64 |
| `file` | `file_id` string | C R M | Provider file reference |

`IRInputDocument` (M only)

| Field | Type |
|---|---|
| `source` | `IRInputDocumentSource` |
| `title`, `context` | optional string or null |
| `citations` | optional `{enabled?: bool}` or null |
| `cache_control` | optional `IRInputCacheControl` or null: `{type: "ephemeral", ttl?: string}` |

`IRInputDocumentSource` can be `{source_kind: "media", media: IRInputMedia}`, `{source_kind: "text", media_type: string, text: Text}` or `{source_kind: "content", content: IRInputDocumentContentPart[]}`.

`IRInputDocumentContentPart` is a text part (also allowing optional `citations` of type object[] or null) or an image part (also allowing optional `transformations: {oversized_image?: string}` or null). Both allow optional `cache_control`.

### 2.6 Input IR invariants

1. After `resolveReading`, adjacent client turns form a single turn. Assistant turns never merge. Empty `items` are valid.
2. A `tool_result` can answer only a preceding call. `assignCallIds` enforces this constraint.
3. `IRInputTurnWithCallIds` has the same shape as `IRInputTurn` except that every `function_call`, `custom_tool_call` and `tool_result` has a `call_id`. Only `assignCallIds` produces this value.
4. A `RestoredAssistantTurn` can replace any assistant turn. Its contents remain opaque to every composition step.
5. Only IR from R contains `namespace`. After `allocateToolNames`, declarations and selectors lose this field. Call items may retain it, and writers ignore it.

### 2.7 Functions

| Function | Behavior |
|---|---|
| `requireStreaming(settings)` | Returns true if `settings.stream` is true. Otherwise throws `Error` with `A translation target requires a streaming request, but the IR states a non-streaming one.` |

`ir/input/unspill-lazy.ts`:

`unspillIRLazyTurns(turns, fileStore, options)` materializes only the content the target must inspect during serialization, leaving other `LazyText` intact. `options` has two optional settings applied in order.

1. `nonCanonicalDataUrls: "audio"` inspects only audio parts in client user messages and tool result arrays. Expand matching `url` or `data` fields concurrently with one shared blob cache, preserving order and returning the original turns if nothing matches. `nonCanonicalDataUrls: "all"` calls `unspillLazyFields` on the entire turns array with predicate `matchesNonCanonicalDataUrl`. It returns the original reference if there is no `LazyText`. It also traverses the native content of restored turns.
2. `toolResultText` creates a shared blob cache for this invocation if any client turn contains a `tool_result`. For each `tool_result` it calls `unspillToolResultText`. Always copy client turns containing `tool_result` and retain the identity of other turns.

Return the original array if neither option is set. Reads run concurrently and preserve order. Any failure fails the entire operation. See `libs-json.md` under `unspillLazyText` for errors and missing stores.

`matchesNonCanonicalDataUrl(parent, key)` requires a Text value, either `parent.source_kind` equal to `url` with key `url` or `source_kind` equal to `data` with key `data`, and a true result from `dataUrlNeedsUnspill(value)`.

`unspillToolResultText(item, fileStore, blobCache)` returns the original item for string `output` and materializes `LazyText`. For arrays it materializes only lazy `text` in text parts and returns the original item if none exist.

## 3. Output IR

### 3.1 Values

`IRJSONValue` covers all JSON values, including null, bool, Num, string, arrays and objects. `IRJSONObject` is its object form. `IROutputValue` additionally admits `IRAbsent` at any position, subject to schema restrictions.

`IRAbsent` is a unique sentinel indicating that an optional value will definitely never arrive. A missing key means it has yet to arrive. The sentinel lies outside JSON and cannot be serialized.

### 3.2 IROutput

| Path | Type | Source | Optional | append target |
|---|---|---|---|---|
| `choices` | array of units of kind `choice` | All | Initially `[]` | |
| `model` | string | All | Yes | |
| `service_tier` | string | All | Yes | |
| `usage` | object, see 3.4 | All | Yes | |

Choice:

| Field | Type | Optional | Source |
|---|---|---|---|
| `items` | array of units of kind `item` | No | All |
| `refusal_details` | `{category: string or null, explanation: string or null}`, both keys required | Yes | category: M R G, explanation: All |
| `logprobs` | array of logprob groups or null | Yes | C R G |

Items use `type` as their discriminant.

| type | Fields |
|---|---|
| `message` | Required `content` array of parts (unit `part`) |
| `reasoning` | Optional `summary` and `content` arrays of strings that serve as append targets |
| `function_call` | Optional `call_id` (string or `IRAbsent`), `name` string, optional `namespace` string or null, `arguments` string append target |
| `custom_tool_call` | Same as above with `input` replacing `arguments` |

All four item types have source “All” because they describe shapes that target readers may produce.

Content parts use `type` as their discriminant.

| type | Field | Source |
|---|---|---|
| `text` | `text` append target, optional `annotations` array of source citations or null | All |
| `refusal` | `refusal` append target | All |
| `image` | `image: {data: string, media_type?: string}`. Write `data` in full in one operation. It cannot receive appends | R G |
| `audio` | `audio: {data?, transcript?, media_type?}`. The first two fields are append targets. At least one must exist when the unit ends | C R G, `media_type` from G only |

### 3.3 Citations and logprobs

The schema treats both as opaque. Replace them only as a whole. The only internal check excludes `undefined` and `IRAbsent`.

`IROutputSourceCitation`:

| Field | Type | Source |
|---|---|---|
| `type` | `source_citation` | All |
| `source_kind` | `url`, `document`, `search_result` | All |
| `source` | string. May be null or missing only when `source_kind` is `document` or `search_result` and `source_text` is present | All |
| `source_label` | optional string or null | All |
| `source_text` | optional string | M G |
| `source_page_range` | optional `{start_one_based, end_one_based_exclusive}` | M G |
| `output_text_range` | optional `TextRange` | C R G |

`TextRange` has shape `{start, end_exclusive}`. It counts UTF-16 code units in the containing text part's `text`, including the start and excluding the end. Readers and writers for protocols using code points or UTF-8 bytes convert via `TextCoordinateIndex`.

Logprob groups use `scope` as their discriminant.

| scope | Field | Source |
|---|---|---|
| `choice` | `tokens` | C G |
| `text_part` | `item_index`, `content_index`, `tokens` | C R |

A token contains `token` string, `logprob` Num, optional `bytes` (Num array or null, C R) and optional `top_logprobs` (an array of the same structure without `top_logprobs`).

### 3.4 Usage

All fields are optional doubles. Raw numbers are invalid.

| Field | Source |
|---|---|
| `input_tokens_inclusive`, `output_tokens_inclusive`, `cached_input_tokens`, `reasoning_tokens` | All |
| `total_tokens`, `input_audio_tokens`, `input_image_tokens`, `input_text_tokens`, `output_audio_tokens`, `output_text_tokens` | C R G |
| `cache_creation_input_tokens` | C R M |

`inclusive` means totals include cached and cache creation tokens on the input side or reasoning tokens on the output side. Usage is a cumulative snapshot. Later field values overwrite earlier ones.

### 3.5 Record

`IRPath` is an array of strings and numbers. Object keys use strings and array indices use numbers. The two are not interchangeable.

`IRWrite` has `type` set to `write`.

| kind | Field | Meaning |
|---|---|---|
| `initialize` | `path`, `value` | The destination must be missing. At a unit path this opens the unit |
| `assign` | `path`, `value` | Set or replace a value that is not an append target |
| `append` | `path`, `value` string, optional `referencePieceIds` number[] | Append text to an append target. `referencePieceIds` records provenance (see 3.6) |

`IREvent`:

| type | Fields |
|---|---|
| `start` | optional `id` string, optional `created` number (Unix seconds) |
| `part_end` | `choice`, `item` and `part` indices |
| `item_end` | `choice`, `item`, optional `status`: `completed`, `incomplete` |
| `choice_end` | `choice`, `finish_reason`: `stop`, `length`, `tool_calls`, `content_filter` |
| `finish` | `status`: `completed`, `incomplete` |
| `error` | `error`: `IRErrorPayload` |
| `ping` | None |

`IRErrorPayload` is an open object with required `message` string, optional `type` string, optional `code` and `param` strings or null, optional `provider_specific_fields` object and arbitrary additional keys.

### 3.6 Stream invariants

1. The stream has exactly one `start` and ends with one `finish` or `error`, with no subsequent records. Writes and pings may precede `start`. An `error` may precede `start`.
2. Units nest as `choice ⊃ item ⊃ part`. Allocate consecutive indices from zero and create units with `initialize`.
3. Children must end before their parents. No unit may remain open at `finish`. Once a unit ends, writes to it or its descendants are forbidden.
4. All fields required by the schema must exist when the unit ends.
5. Initialize each append target to `""` and grow it by appending. Zero-length appends produce no record.
6. `call_id` has three states. A missing key means unknown, a string means known and `IRAbsent` means definitely absent. Only a missing key may be set to `IRAbsent`. After the unit ends, reading a still-missing key yields the equivalent of `IRAbsent`. See `valueOrAbsent`.
7. Records from different units may interleave. Source writers that must open native units in order queue them with `createIRUnitQueue`.
8. For provenance, the target reader registers each original upstream text segment as a fragment (`appendReadField` returns an integer ID) and attaches `referencePieceIds` to the append carrying that text. Concatenating the fragments in order must reproduce the append's `value` exactly. The source writer passes the same IDs to `appendEmittedField`. Emit each fragment at most once. Synthetic text without a source omits the field. See section 5 of the round-trip specification.

## 4. Output IR runtime

Errors in this section are `TypeError` unless otherwise specified. `<path>` denotes the result of `irPathKey(path)`, for example `["choices",0,"items",1]`.

### 4.1 schema.ts

`irSchema` encodes the structure in section 3.2 as data. All path queries traverse it. The following node kinds are available.

| kind | Properties |
|---|---|
| `string` | Optional `append` and optional `absent` (allows `IRAbsent`) |
| `number` | |
| `nullable` | `of` |
| `array` | `of` |
| `object` | Ordered `fields`, list of `optional` keys, optional `requiresAnyOf` and optional `unit` |
| `union` | `discriminant`, `cases`, optional `unit` |
| `opaque` | Replace only as a whole |

Go may replace these local construction symbols with equivalent data declarations.

| Symbol | Produces |
|---|---|
| `string`, `appendString`, `absentString`, `number` | Corresponding leaf nodes |
| `nullable`, `array`, `opaque`, `object`, `union` | Corresponding composite nodes. For `object`, `optional` defaults to empty |
| `allOptional(fields)` | Object with all fields optional, used for `usage` |
| `contentPart` | Part union with unit `part`. `audio.audio` carries `requiresAnyOf: ["data", "transcript"]` |
| `item` | Item union with unit `item` |
| `logprobs` | Nullable array of groups |
| `irSchemaTypeEquality` | Constant true. Checks schema and type agreement at compile time with no runtime effect |

Field order determines which error takes precedence. Declaration order is `choices, model, service_tier, usage` for the root, `items, refusal_details, logprobs` for choices, table order in section 3.2 for items and parts, `data, transcript, media_type` for audio and `input_tokens_inclusive, output_tokens_inclusive, total_tokens, cached_input_tokens, cache_creation_input_tokens, reasoning_tokens, input_audio_tokens, input_image_tokens, input_text_tokens, output_audio_tokens, output_text_tokens` for usage.

### 4.2 operation-paths.ts

The `root` argument holds the IR accumulated so far. When a path crosses a union, the discriminant at that position in `root` selects the variant.

| Symbol | Behavior |
|---|---|
| `irPathKey(path)` | Compact JSON text used for map keys and error messages |
| `valueAt(root, path)` | Read own properties one segment at a time. Return `undefined` on a non-object intermediate value or missing key. An empty path returns the root |
| `unitKindOf(node)` | The `unit` of an object or union, otherwise `undefined` |
| `discriminantNode` | Plain string node |
| `variantOf(union, value)` | Select a case by the value's discriminant. Return `undefined` for a non-object value or a non-string or unknown discriminant |
| `unionVariantNode(node, value)` | Strip one nullable layer. Return the variant for a union or the node itself otherwise |
| `childNode(node, key, value)` | First resolve `unionVariantNode`. Arrays require a numeric key and return the element node without checking bounds. Objects require a declared string key. Otherwise return `undefined` |
| `withDiscriminant(node, key)` | Return `discriminantNode` when the node after removing nullable is a union and the key is its discriminant. This takes priority over `childNode`, so `…,"type"]` always resolves even before the element exists |
| `resolveIRPath(path, root)` | Return `{node, units}` or `undefined` if any segment fails to resolve. `units` lists traversed units from outermost to innermost, including the path itself if it denotes a unit. An empty path yields the root node and empty units |
| `irUnitChain(path, root)` | The preceding result's `units`, empty if unresolved |
| `unitAt(path, root)` | Return the unit kind when the path points exactly to a unit |
| `isIRItemPath`, `isIRPartPath` | Test whether `unitAt` equals `item` or `part` respectively |
| `WILDCARD` | Index placeholder in a path template |
| `findUnitTemplate(node, kind, prefix)` | Search the schema depth-first and return the path template of the first unit of this kind |
| `unitTemplates` | Template cache |
| `irUnitPath(kind, ...indices)` | Use `["choices",c]` for choice, `["choices",c,"items",i]` for item and `["choices",c,"items",i,"content",p]` for part. An incorrect count throws `output IR <kind> paths take <required> indices, got <actual>`. A missing unit in the schema throws `The output IR schema has no <kind> unit`, unreachable with the fixed schema |
| `irItemPath(c, i)`, `irPartPath(c, i, p)` | Shorthand for the preceding operation |
| `irEndedUnit(event)` | For the three `*_end` events return the corresponding `{kind, path}`, otherwise `undefined` |
| `irRecordOwnerPaths(record, root)` | For writes return the owning unit paths from innermost to outermost. For `*_end` return only the ending unit. Otherwise return an empty list |

Go can construct these three fixed path shapes directly.

### 4.3 value-validation.ts

`isPlainObject` is `isJsonObject`.

`assertPlainValue(path, value)` recursively checks opaque values. On `undefined` it throws `output IR values cannot contain undefined: <path>` and on `IRAbsent` it throws `IRAbsent is not allowed at <path>`. It skips raw number internals. The path extends to the failing position with numeric array indices.

`walkValue(path, node, value, visitor, {allowAbsent})` validates a pending write against its node in this order.

1. If the value is `undefined`, throw `output IR values cannot contain undefined: <path>`.
2. For a nullable node and a null value, call the visitor and stop. Otherwise unwrap the nullable node.
3. Call `visitor(path, node, value)`. Visitor errors take precedence because the visitor runs before type checking.
4. Check the node as follows.

| Node | Checks and errors |
|---|---|
| string | For `IRAbsent`, a false `allowAbsent` throws `IRAbsent must be assigned directly to call_id` and a node without `absent` throws `IRAbsent is not allowed at <path>`. For other non-string values throw `output IR value must be a string: <path>` |
| number | Require a double or throw `output IR value must be a number: <path>` |
| array | On a type mismatch throw `output IR value must be an array: <path>`. Recurse by index |
| object, union | On a type mismatch throw `output IR value must be an object: <path>`. An unknown variant (including a missing discriminant) throws `output IR value has an unknown variant: <path>`. Recurse in the value's key order. An undeclared key throws `output IR value has no field <key>: <path>` with the containing object's path |
| opaque | `assertPlainValue` |

`walkValue` skips required-field presence checks.

`assertComplete(path, node, value)` checks a completed unit. Non-object values and unknown variants pass immediately. Recurse through arrays element by element. For objects check `requiresAnyOf` first and throw `output IR value requires one of data, transcript: <path>` if all are missing. Then check fields in schema order, throwing `output IR value requires field <key>: <path>` for a missing required field and recursing into present fields.

### 4.4 lifecycle.ts

`createCounter()` is a counter map. `get` defaults to zero, `increment` increases the count and `decrement` removes keys upon reaching zero. Decrementing a missing key throws `output IR lifecycle counter underflow: <key>`, unreachable under internal invariants.

`createLifecycle()` maintains open and closed sets and counts open children for each unit.

| Method | Behavior |
|---|---|
| `assertWritable(units, path)` | Check from outermost to innermost and throw `output IR write targets a closed <kind>: <write path>` on a closed unit |
| `openUnit(units)` | Open the last unit and increment its parent's count |
| `closeUnit(units)` | An unopened unit causes `output IR <kind> is not open: <unit path>`. Open children cause `output IR <kind> ended with an open unit inside it: <unit path>`, by which point the unit has already left the open set. On success mark it closed and decrement the parent's count |
| `assertFinishable()` | Throw `output IR finish arrived with open units` if any unit remains open |
| `isOpen(path)`, `isClosed(path)` | State queries |

### 4.5 collector.ts

`createIRCollector()` returns `{state, applyWrite, applyEvent, value, isOpen, valueOrAbsent}`. `state` starts as `{choices: []}` and retains object identity throughout its lifetime.

**Ownership.** `applyWrite` references record values directly. Before the first write to a container obtained from a record, shallow-copy it and any unowned ancestors on the path. Reuse these copies thereafter. Record values remain untouched, collectors can share records and unchanged subtrees retain identity. Go can use the same copy-on-write strategy or deep-copy on write. Copy-on-write avoids repeated copying of large texts and arrays.

`applyWrite(write)` returns a boolean indicating whether state changed. The check order is fixed.

| Order | Condition | Error message |
|---|---|---|
| 1 | Value is `undefined` | `output IR writes cannot carry undefined` |
| 2 | Resolvable path crosses a closed unit | See `assertWritable` |
| 3 | Empty path | `output IR writes require a property path` |
| 4 | Missing parent | `Missing output IR path: <parent path>` |
| 5 | Parent is neither object nor array | `output IR write parent must be an object or array` |
| 6 | `initialize` with existing destination | `output IR initialize requires an absent target` |
| 7 | Array parent with key outside the integer range from 0 through length | `output IR array write requires a contiguous nonnegative index` |
| 8 | Kind-specific checks below | |

The reference implementation performs two more checks for array holes after step 7 (`output IR array insertion must use the next index`, `output IR array initialization must use the next index`). State arrays have no holes, so neither is reachable.

`append` checks in this order.

1. If the node is not an append target or the path falls outside the schema, throw `output IR append requires an append-target path: <path>`.
2. If the current value is not a string (including uninitialized values), throw `output IR append requires a string target`.
3. If the supplied value is not a string, throw `output IR append requires a string value`.
4. For an empty string return false.

`initialize` and `assign` first require a path in the schema or throw `output IR path is not part of the output IR schema: <path>`.

`initialize` runs `walkValue` allowing `IRAbsent`. An append target initialized to anything except `""` throws `output IR append target must initialize to an empty string: <path at that position>`.

`assign`:

- For `IRAbsent`, throw `IRAbsent is not allowed at <path>` if the node disallows it and `IRAbsent may only be assigned to an absent target` if the target already exists with any value.
- Otherwise run `walkValue`, disallowing nested `IRAbsent`. An append target within the value causes `output IR append target cannot be assigned: <path at that position>`.
- Return false if the target exists and equals the new value under `Object.is`. Compare primitives by value (NaN equals NaN, 0 differs from −0) and containers by reference.

After a successful write of kind `initialize` at an exact unit path, open that unit. Child units nested in the initial value remain unopened. `assign` never opens units.

`applyEvent(event)`:

- For `*_end`, throw `output IR <kind> does not exist: <path>` if the unit is missing. Then run `closeUnit` followed by `assertComplete`.
- For `finish`, run `assertFinishable`.
- Other events have no effect. The collector ignores the count and order of `start` events.

`value(path)` is `valueAt(state, path)`.

`valueOrAbsent(path)` returns the value if present. For a missing value on a node allowing `IRAbsent` whose innermost owning unit has closed, return `IRAbsent`. Otherwise return `undefined`.

### 4.6 builder.ts

Target readers construct records with `createIRBuilder()`. Its internal collector validates each operation immediately and queues only successful operations that change state. It returns `{collector, state, initialize, assign, append, event, drain, usage, choice, item}`.

| Method | Behavior |
|---|---|
| `initialize(path, value)`, `assign(path, value)` | Write and mark the path and every nested path in the value as initialized, even if state did not change |
| `append(path, value, referencePieceIds?)` | Write and copy the ID array. Omit the key for `undefined` and retain empty arrays |
| `event(value)` | Apply before enqueueing. Do not enqueue on failure |
| `drain()` | Drain and clear the queue in order |
| `usage(fields)` | If `state.usage` is missing, first `initialize(["usage"], {})`. Then `assign` each field in key order. Unchanged values produce no records. Fields valued `undefined` cause errors and callers must omit them |
| `choice(index)` | Return a handle for the choice. Require an integer index from zero through the existing count or throw `RangeError` with `output IR choice index is out of sequence: <index>`. At the count create a choice using `{items: []}` |
| `item(choice, value)` | Ensure the choice exists, `initialize` at the next item index and return the item handle |

All handles share these members.

| Member | Behavior |
|---|---|
| `path`, `index` | Unit path and the unit's own index |
| `append`, `assign`, `initialize` | Paths are relative to the unit. A string denotes one segment and an array denotes multiple segments |
| `ensure(path, initial)` | Run `initialize` only if the path has yet to be marked initialized |
| `absolutePath(path)` | Concatenated absolute path |
| `current(path)` | Current collector value or `undefined` for snapshot reconciliation |
| `isOpen` | True until ended through this handle |

`end` is idempotent and returns immediately after the unit ends. The handle stays open if the event fails.

- On a part handle, `end()` emits `part_end`.
- On an item handle, `part(value)` creates a part at the next part index. `end(status?)` first ends all still-open parts created by this handle in creation order, then emits `item_end`, omitting `status` if it is `undefined`.
- On a choice handle, `end(finishReason)` emits `choice_end` without automatically ending items.

Units created directly with `builder.initialize` outside the handle do not count toward item or part indices.

### 4.7 stream.ts

`consumeIRRecords(records)` is the entry point for source writers. It creates one collector per stream, applies each record and yields `{record, collector}`. All elements share that collector, so consumers see state immediately after each record. The following errors are all `Error`.

| Condition | Message |
|---|---|
| Additional record after `finish` or `error` | `output IR record arrived after finish` |
| Second `start` | `Duplicate output IR start` |
| `finish` before `start` | `output IR finish arrived before start` |
| Source ends without `finish` or `error` | `output IR stream ended without finish` |

Continue pulling from the source after yielding the terminal record to detect extra records. Check before applying and propagate application errors unchanged. Close the source if the consumer stops early.

### 4.8 Writer helpers

`createIRUnitQueue()` is a FIFO queue. `head` returns the head or `undefined`. Use `enqueue(unit)` to enqueue and `dropHead()` to remove the head only when nonempty. Writers use it to open units in IR order.

`createIRUnitIndexAllocator()` numbers native units (blocks, output items and tool calls) within a stream.

| Method | Behavior |
|---|---|
| `open(path)` | Allocate increasing indices from zero without reuse after closure. Throw `output IR unit is already open: <path>` if already open |
| `get(path)` | Throw `Unknown open output IR unit: <path>` unless open |
| `close(path)` | Also requires an open unit. After closure the same path can `open` again with a new index |

`createIRUnitRegistry()` maps paths to arbitrary values with `set`, `get`, `has`, `delete` and `forRecord(record, root)`. The last returns the first registered value following `irRecordOwnerPaths` from innermost to outermost.

## 5. composition

### 5.1 reading.ts

`RestoredAssistantTurn` has shape `{kind: "restored", turn, sourceCallIds}`. `turn` is a native assistant turn in the target protocol. `sourceCallIds` lists source-side call IDs in wire order with `undefined` for missing IDs.

`SourceTurnSlot`:

| kind | Fields |
|---|---|
| `client` | `toIRInputTurns()` |
| `assistant` | `assistantTurn` (native source turn), `toIRInputTurns()` and `callIds()` |

`SourceReading` has shape `{request, turns: slot[]}`. Protocols with top-level instructions place them in the first client slot. A slot may produce multiple IR turns. For instance, an assistant slot containing server tool results produces an assistant turn followed by a client turn.

`resolveReading(reading, resolve)` processes slots one at a time in strict order.

- For a client slot, obtain and append its IR turns.
- For an assistant slot, await `resolve(slot)`. Only for `undefined` call `toIRInputTurns()` and append its turns. Otherwise append the restored turn, calling `callIds()` only on this path and skipping `toIRInputTurns()`. The native and IR paths are mutually exclusive, so IR conversion input errors cannot affect restorable turns.

When appending consecutive client turns, concatenate their items in order into a new client turn. A restored turn interrupts merging.

### 5.2 request/call-ids.ts

`assignCallIds(turns, restoredCalls, options)` assigns missing call IDs and matches each result to a call. `restoredCalls(piece)` returns the restored turn's calls as `{name, callId?}` plus target-specific fields. `options` accepts optional `maxGeneratedCallIdLength` and optional `onMatch(result, match)`.

The first pass collects all explicit IDs across the conversation from calls, results and restored calls. Invoke `restoredCalls` once per restored turn.

The second pass proceeds in order, maintaining a pending list and a call ordinal `order` increasing from zero.

- Append both restored and IR calls to pending, assigning any missing IDs.
- Generated IDs have form `<name>_call_<n>`. The conversation-wide counter n starts at 1 and advances on every attempt. Retry occupied candidates. If a length limit applies, truncate the name in UTF-16 units to fit the total length. Use an empty name if the limit is shorter than the suffix.
- Match results as follows and remove each matched call from pending.

| result | Match |
|---|---|
| Has `call_id` | First pending call with the same ID. Ignore `name` |
| Missing `call_id` but has `name` | First pending call with the same name |
| Neither | Earliest pending call |

Match duplicate IDs in encounter order. Failure to match throws `TranslateInputException`.

| Case | Message |
|---|---|
| Has `call_id` | `Cannot translate a tool result answering '<id>': no call of this conversation states that id.` |
| Only `name` | `Cannot translate a tool result that answers no call (name: <name>).` |
| Neither | `Cannot translate a tool result that answers no call.` |

Return a new turns array. Copy calls and results with `call_id` set. Other items and restored turns retain identity. Invoke `onMatch` in result order. Its first argument is the exact result object in the returned array, whose identity the target uses as a map key. `match` has shape `{order, name, callId, restored?}`, where `restored` is the original object returned by `restoredCalls`.

### 5.3 request/tool-names.ts

`allocateToolNames(request, turns)` maps callable identities to flat wire names for targets without namespaces. It returns `{request, turns, context}` with these fields in `context`.

- `customToolNames` is the set of wire names of declared custom tools.
- `originalToolNames` maps wire names to `{name, namespace?}` for namespaced or renamed callables only, in order of first appearance.

Allocation steps

1. `callableKey(selector)` is the JSON encoding of `[type, namespace, name]` with null for a missing namespace. Duplicate declared identities throw `TranslateInputException` with `Cannot translate repeated declarations of tool '<name>'.`
2. List all declarations followed by all IR calls in conversation order (`callSelector` converts an item to a selector). Exclude restored turns.
3. Reserve all names without namespaces before allocating with `assignToolNames`.
4. Rewrite names in declarations, `tool_choice` and IR calls. Remove `namespace` from declarations and selectors. Call items keep `namespace` and change only `name`. Leave `tool_result` unchanged. Rewrite `allowed_tools` individually. `customNamesOf` derives `customToolNames` from the rewritten declarations.

If `tool_choice` refers to a callable neither declared nor previously called, keep its name when unqualified. A namespaced reference throws `Cannot translate a selector for undeclared grouped tool '<namespace>.<name>'.`

`assignToolNames(callables, reserved)` processes each new identity in order.

1. For the first occurrence of a name without a namespace, use the original name verbatim without truncation.
2. Otherwise construct a base. Without a namespace (another kind with the same name), use the original name. With a namespace, truncate `first 64 code units of namespace + "_"` to 64 code units to obtain scope. Form the base as `scope + first (64 − scope length) code units of name` and replace every UTF-16 code unit outside `[a-zA-Z0-9_-]` with `_`. An astral character thus becomes two underscores.
3. Try the empty suffix, `_2`, `_3` and so on. Form each candidate as `first (64 − suffixLength) code units of base + suffix` and take the first available one.

The reference implementation uses a cursor to skip known occupied suffixes. This affects only performance.

### 5.4 request/segments.ts

`segmentTurns(turns)` splits at restored turns and returns a list interleaving segments and restored turns. A segment has shape `{kind: "ir", turns, leading}`. Only the first segment can have `leading` set to true, and only if no restored turn precedes it. Only there may the writer promote initial system content to a top-level field. Segments are never empty.

### 5.5 index.ts

`SourceProtocol`:

| Member | Meaning |
|---|---|
| `name` | Protocol identifier. See the round-trip specification |
| `read(payload)` | Returns `SourceReading` and may throw `TranslateInputException` |
| `sidecarRecognition` | Round-trip `inspect`, `verify` and `collectCandidates` |
| `writeError(error, status)` | `{body, status?}` |
| `writeEvents(payload, records, roundTripWriter)` | Stream of client frames. Receives the original payload because some content, such as declaration grouping, must echo the client's representation |

`TargetProtocol`:

| Member | Meaning |
|---|---|
| `name` | |
| `unspillLazy` | Optional settings passed to `unspillIRLazyTurns`. M and G select `"all"`, G also sets `toolResultText`, C selects `"audio"` and R uses neither option |
| `write(request, turns, options)` | `{payload, context}` |
| `readEvents(frames, context, roundTripReader)` | Record stream |
| `readError(body)` | `IRErrorPayload` or `undefined` to preserve the original response |

`composeTranslation(source, target)` returns a translator. Calling `translator(payload, options)` performs these steps.

1. When provided, await `source.unspillLazyPayload` with the payload and file store. Use its result for both `source.read(payload)` and `source.writeEvents`. Otherwise use the original payload.
2. Run `resolveReading` with `roundTripAssistantTurn(source.name, target.name, slot.assistantTurn, options.sidecarCodec, source.sidecarRecognition, options.fileStore)` as `resolve`.
3. If the target has `unspillLazy`, run `unspillIRLazyTurns`.
4. Run `target.write`.
5. Return the trip.

If any step throws `TranslateInputException`, return its `failure`. Propagate all other errors unchanged, including codec errors.

The trip's `error(status, body)` returns `undefined` if `readError` yields `undefined`. Otherwise return `{status: status from writeError or original status, body}`.

Each call to the trip's `events(frames)` creates an independent round-trip coordinator and connects `readEvents` to `writeEvents`. Execution is lazy and consumer-driven. Errors here propagate without conversion to input errors.

## 6. shared

### 6.1 input-error.ts

`TranslateInputException(message, options?)` is an `Error` with `name` set to `TranslateInputException` and `failure` set to `{type: "input-error", message, ...options}`. Options may include `param` and `code`. Go uses a typed error converted with `errors.As` at public operation boundaries.

### 6.2 json/object.ts and json/completion.ts

| Function | Behavior |
|---|---|
| `isPlainJSONObject(value)` | Same as `isJsonObject` |
| `requireJSONObject(value)` | Return JSON objects unchanged. Otherwise throw `TypeError` with `Expected a JSON object` |
| `parseJSONObject(text, parser?)` | Default to `parseJSONWithRawNumbers`. Propagate syntax errors unchanged (see the error table in `libs-json.md`). For a non-object result throw `TypeError` with `Tool arguments require a JSON object` |
| `isCompleteJSONObject(text)` | True for text that parses as an object. Only `SyntaxError` is converted to false |
| `parseJSONObjectUnlessTruncated(text, completion, parser?)` | If `completion` is `truncated`, return `{completion}` without parsing. For `complete` return `{completion, value: parseJSONObject(text, parser)}` |
| `sameJSONValue(left, right)` | See below |

`sameJSONValue` uses strict equality for primitives (0 equals −0 and NaN differs from itself). If either operand is a raw number, compare their JSON texts. Raw `1` equals double 1 while raw `1.0` differs from double 1. Compare arrays element by element and objects by key set and values regardless of key order. Other values such as `LazyText` require reference identity.

### 6.3 api-error.ts

`stringOf(value)` returns the value for strings and `undefined` otherwise. `hasErrorMessage(value)` checks whether `message` is a string.

`unwrapErrorEnvelope(envelope, transportFields = [])` returns `{source, envelopeDetails}`.

| Case | Result |
|---|---|
| `envelope.error` is a JSON object | `source` is that object and `envelopeDetails` is `extensionNamespacesOf(envelope, {"error", ...transportFields})` |
| Otherwise, empty `transportFields` | `source` is the envelope itself with empty details |
| Otherwise | `source` is a copy without transport fields, with empty details |

`extensionNamespacesOf(error, represented)` returns zero to two objects. Include `provider_specific_fields` itself if it is a JSON object, followed by an object of remaining unrepresented fields if nonempty. Discard non-object `provider_specific_fields`.

`mergeErrorExtensions(error, represented, envelopeDetails = [])` combines `extensionNamespacesOf(error, represented)` and `envelopeDetails` and returns an object or `undefined`.

1. Return `undefined` if no namespaces exist.
2. Collect values for each key in namespace order and then key order. Skip values for represented keys if they equal `error[key]` under `sameJSONValue`. Also skip values equal to any already collected for that key.
3. For a single namespace with no discarded keys, return that namespace by identity.
4. Otherwise create an object with the first value of each key. Then, in key collection order, place each remaining value under the first unused name among `<key>_1`, `<key>_2` and so on. Reserve all original keys before generating names to avoid collisions.

The result may be an empty object instead of `undefined`, for example when the only extension field duplicates a represented field.

`errorDetailsOf(error, representedFields)` is equivalent to `mergeErrorExtensions(error, representedFields)`.

`extractStandardIRError(source, envelopeDetails = [], {requireMessage}?)`:

- Use a string `message` or fall back to a string `msg`. If neither exists and `requireMessage` is true, return `undefined`. Otherwise default the missing message to `""`.
- Accept only strings for `type` and strings or null for `code` and `param`. Treat other types as unrepresented.
- Count the keys actually used as represented. Pass the rest through `mergeErrorExtensions` into `provider_specific_fields`, omitting it if the result is `undefined`.
- Use key order `message`, `type`, `code`, `param`, `provider_specific_fields`.

`irErrorFromStandardWire(source, envelopeDetails = [])`:

| source | Result |
|---|---|
| `message` is a string | `withEnvelopeDetails(source, details)` |
| `msg` is a string | Copy without `msg`, set `message` and then apply `withEnvelopeDetails` |
| Neither | `extractStandardIRError(source, details)` with message `""` |

`withEnvelopeDetails(payload, details)` returns the payload unchanged when details are empty, preserving identity and keeping unknown fields at the top level. Otherwise return a new object with only the four standard fields and `provider_specific_fields`. Obtain extensions through `mergeErrorExtensions` with the four standard fields marked represented. This operation skips type checks for `type`, `code` and `param`.

### 6.4 context-window-error.ts

`isContextExceededError(error)` requires a non-null object meeting either condition.

- `code` is `context_length_exceeded` or `model_max_prompt_tokens_exceeded`.
- `message` is a string containing any of `exceeds the context window of this model`, `maximum context length is` or `Request body is too large for model context window`, or both `input token count` and `exceeds the maximum number of tokens allowed`.

Matching is case-sensitive.

### 6.5 data-url.ts

| Function | Behavior |
|---|---|
| `leadingInlineText(value)` | The string itself, or for `LazyText` the first chunk's text if inline, otherwise `""` |
| `isDataURL(value)` | The leading text starts with `data:`, ignoring case |
| `urlScheme(value)` | Lowercase leading text before the first colon, or `""` if there is no colon |
| `toBase64DataURL(mediaType, data)` | `data:<mediaType>;base64,<data>`. The result is lazy when `data` is lazy |
| `dataUrlNeedsUnspill(value)` | The value is `LazyText` and a data URL, and `tryParseLazyDataURL` returns null |

`parseDataURL(url)` returns `{media_type?, data}` with `data` as base64 text.

Match string inputs against `DATA_URL` (`/^data:([^,]*),([\s\S]*)$/i`). On failure throw `TranslateInputException` with `Expected a data URL, got '<first 32 code units>'.`

1. If the header ends in `;base64` (`BASE64_MARKER`, case-insensitive), strip the marker and treat the body as base64.
2. If the remaining media type starts with `;`, prepend `text/plain`. If empty, omit `media_type`. Preserve original case.
3. Process the body as follows.

| Marked base64 | Contains `%` | `data` |
|---|---|---|
| Yes | No | Original body without validation |
| Yes | Yes | String formed by treating each byte from `bytesOfPercentEncodedData` as a code unit of the same value |
| No | Either | Standard base64 encoding of those bytes |

`bytesOfPercentEncodedData(value)` decodes `%` followed by two hex digits as a byte. Encode other characters (including a lone `%` and literal `+`) as UTF-8, encoding lone surrogates as `EF BF BD`. `stringOfBytes(bytes)` maps each byte to a character in U+0000 through U+00FF.

For `LazyText` inputs, `tryParseLazyDataURL` reads no blobs. A null result throws `TranslateInputException` with `Lazy data URL requires unspilling before parsing.` Return null if the first chunk is not inline, lacks a comma, or has a prefix before the comma that fails `DATA_URL_HEADER` (`/^data:([^,]*)$/i`) or lacks a trailing `;base64`. Also return null for any subsequent blob other than `base64-binary` or any inline text after the comma containing `%`. On success `data` consists of the remaining text after the comma and all subsequent chunks. Apply the same media type rules as above.

`TEXT_ENCODER` is a UTF-8 encoder.

### 6.6 document.ts

`DOCUMENT_CLOSE_TAG` is `</document>`.

`documentOpening(document)` joins `<document>`, `<title>…</title>` (if title is present and non-null, including an empty string) and `<context>…</context>` (same rule) with newlines. Escape `&`, `<` and `>` as `&amp;`, `&lt;` and `&gt;` respectively, in order.

`documentImage(part)` throws `TranslateInputException` with `Cannot translate document image transformations to this protocol.` if `transformations.oversized_image` exists, including null. Otherwise return `part.image`.

### 6.7 Other small modules

`custom-tool.ts`:

- `requireKnownCustomToolFormat(format)` throws `TranslateInputException` with `Cannot translate an unrecognized custom tool format.` for type `unrecognized`. Otherwise return the value unchanged, including `undefined`.
- `buildCustomToolInputSchema(format?)` first performs the check above and then calls the lowering function of the same name.

In `reasoning-budget.ts`, `reasoningEffortForBudget(budget)` throws `RangeError` with `reasoning_budget must be a JSON number` for non-JSON numbers or NaN. Convert raw numbers to doubles first. Values ≤0 map to `none`, ≤2048 to `low`, ≤8192 to `medium` and all others (including Infinity) to `high`.

In `tool-choice.ts`, `isAllowedToolsMode(mode)` returns true for `auto` or `required`.

`text-range.ts` defines `TextRange`. `event-writer-options.ts` defines `SourceEventWriterOptions` with optional `id`, optional `created` and required `roundTrip` (the round-trip writer).

### 6.8 text-coordinate-index.ts

`TextCoordinateIndex` converts between UTF-16 code units and another coordinate system and supports appending text. Four static constructors select the mode and accept initial text.

| Constructor | Available operations |
|---|---|
| `codePointsToUTF16(text)` | `codePointLength`, `codePointRangeToUTF16(start, end)` |
| `utf16ToCodePoints(text)` | `utf16RangeToCodePoints(range)` |
| `utf16ToUTF8(text)` | `utf16RangeToUTF8(range)` |
| `utf8ToUTF16(text)` | `utf8Length`, `utf8RangeToUTF16(start, end)` |

Only the complete concatenation of appended text determines the result, regardless of chunking. Surrogate pairs spanning chunks form a single character. A lone surrogate counts as one code point and three bytes for UTF-8 length. `append("")` has no effect. Each append costs time proportional to the added length.

Operations returning UTF-16 coordinates yield `{start, end_exclusive}`. Other coordinate systems yield `{start, end}`.

Check for errors in the following order.

| Operation | Condition | Error |
|---|---|---|
| `codePointLength`, `codePointRangeToUTF16` | Mode mismatch | `TypeError`: `Text coordinate index does not map code points to UTF-16` |
| `codePointRangeToUTF16` | Noninteger endpoint, start<0 or end<start | `RangeError`: `Invalid code-point range` |
| | End exceeds length | `RangeError`: `Code-point range exceeds text` |
| `utf8Length`, `utf8RangeToUTF16` | Mode mismatch | `TypeError`: `Text coordinate index does not map UTF-8 to UTF-16` |
| `utf8RangeToUTF16` | Text contains a lone surrogate | `TypeError`: `UTF-8 byte coordinates require well-formed Unicode` |
| | Noninteger endpoint, start<0 or end<start | `RangeError`: `Invalid UTF-8 byte range` |
| | End exceeds length | `RangeError`: `UTF-8 byte range exceeds text` |
| | Either endpoint falls inside a character | `RangeError`: `UTF-8 byte range splits a character` |
| `utf16RangeToCodePoints` | Mode mismatch | `TypeError`: `Text coordinate index does not map UTF-16 to code points` |
| `utf16RangeToUTF8` | Mode mismatch | `TypeError`: `Text coordinate index does not map UTF-16 to UTF-8` |
| | Text contains a lone surrogate | `TypeError`: `UTF-8 byte coordinates require well-formed Unicode` |
| Both `utf16Range…` operations (private `utf16Range`) | Out of bounds, reversed, noninteger or splitting a surrogate pair | `RangeError`: `output IR range is outside text or splits a surrogate pair` |
| `assertUTF16Length(length)` | Length differs from the covered length | `TypeError`: `Text coordinate index covers <actual> UTF-16 units, not <length>` |

The helpers `isHighSurrogate`, `isLowSurrogate` and `isSurrogate` test U+D800–DBFF, U+DC00–DFFF and their union respectively. `utf8Width(point)` ranges from 1 to 4. `INVALID_BOUNDARY` (0xFFFFFFFF) marks positions inside characters. `GrowableUint32Array` is a growable uint32 array with `length`, `get`, `set`, `push` and `truncate`. Out-of-bounds operations throw `RangeError` (`Coordinate index is out of range: <i>` or `Coordinate index length is out of range: <n>`). Internal calls never trigger these errors. Go uses `[]uint32` instead.

### 6.9 tool-schema-envelope.ts

Some targets reject or mishandle `oneOf`, `anyOf` and `allOf` at the root of a tool schema. This module moves the entire schema under a single property `arguments` and unwraps it on return.

Constants

| Symbol | Value |
|---|---|
| `ENVELOPE_KEY` | `arguments` |
| `ENVELOPE_POINTER` | `#/properties/arguments` |
| `ROOT_COMBINATORS` | `oneOf`, `anyOf`, `allOf` |
| `UNION_COMBINATORS` | `oneOf`, `anyOf` |
| `DYNAMIC_RECURSION_KEYS` | `$recursiveRef`, `$recursiveAnchor`, `$dynamicRef`, `$dynamicAnchor` |
| `SCHEMA_MAP_KEYWORDS` | `$defs`, `definitions`, `dependencies`, `dependentSchemas`, `patternProperties`, `properties` |
| `SCHEMA_ARRAY_KEYWORDS` | All three combinators, `items` and `prefixItems` |
| `SCHEMA_VALUE_KEYWORDS` | `additionalItems`, `additionalProperties`, `contains`, `contentSchema`, `else`, `if`, `items`, `not`, `propertyNames`, `then`, `unevaluatedItems`, `unevaluatedProperties` |

`hasRootToolSchemaCombinator(schema)` tests whether any combinator has an array value, including an empty array.

`envelopeRootToolSchema(schema)` returns the following object in the key order shown.

```json
{"type":"object","properties":{"arguments":<normalized>},"required":["arguments"],"additionalProperties":false}
```

`mapSubschemas(schema, onRef)` traverses all subschema positions and rewrites `$ref`.

- For map keywords with object values, visit each member value, treating member names as ordinary names. For array keywords with array values visit each element. For value keywords visit the value directly. Descend only into JSON objects, leaving other values unchanged.
- Ignore the contents of other keywords such as `const`, `enum`, `default` and `examples`.
- If any visited node contains a key from `DYNAMIC_RECURSION_KEYS`, throw `TranslateInputException` with `Cannot translate a tool schema with a root combinator and dynamic recursive references.`
- Rewrite string `$ref` values as `onRef(originalValue)`. A string `$id` disables `$ref` rewriting on that node and all descendants, even when the node is the root.
- Preserve unchanged subtree identity and key order. Leave the input intact.

`rewriteLocalReference(ref)` changes `#` to `#/properties/arguments`. For references starting with `#/`, prepend `#/properties/arguments` to the remainder after removing `#`. Leave other references (anchors and external references) unchanged.

`normalizeEnvelopedCombinator(schema)` handles object constraints alongside root combinators because some upstreams reject `anyOf` alongside `type` or `properties`. Compute these values first.

| Name | Definition |
|---|---|
| objectType | `type` equals `"object"` |
| props | `properties` is a JSON object |
| req | `required` is an array of strings (`stringList`) |
| addl | `additionalProperties` exists |
| siblings | Any of the above holds |
| substantive | Nonempty props, nonempty req or addl |
| union | First of `oneOf` and `anyOf` with a nonempty array value, in that order |
| canNormalize | siblings and (substantive is false, `allOf` is an array or union exists) |

1. If canNormalize holds and props is nonempty, use `allocateDefKey` to choose a name in `$defs`. Try `envelopedRootObject`, then `envelopedRootObject_2`, `_3` and so on if occupied.
2. Run `mapSubschemas`. If a name was chosen and `$ref` equals `#/properties` or starts with `#/properties/`, rewrite it as `#/properties/arguments/$defs/<name>` plus the remainder after stripping `#` and mark it hoisted. Otherwise use `rewriteLocalReference`.
3. If normalization is unavailable, return the rewritten schema directly.
4. Build the shared constraints in order with `type: "object"`, rewritten `properties` for nonempty props, `required` for nonempty req and rewritten `additionalProperties` when addl holds.
5. Remove `type` for objectType, `properties` for props, `required` for req and `additionalProperties` for addl from the rewritten schema, preserving the remaining key order.
6. If hoisted, set `$defs` to the existing `$defs` plus `<name>: shared`. Append the key at the end if `$defs` was missing.
7. If `allOf` is an array, apply `ensureBranchObjectType` to each branch when objectType holds and prepend shared when substantive holds. Leave union unchanged and stop.
8. Otherwise, if union exists, apply `pushObjectConstraintsIntoBranch` to each branch when substantive holds. If substantive is false and objectType holds, apply `ensureBranchObjectType`.

`ensureBranchObjectType(branch)` prepends `type: "object"` to a JSON object with no string `$ref`, no `type` and no root combinator. Return other branches unchanged.

`pushObjectConstraintsIntoBranch(branch, shared)`:

| branch | Result |
|---|---|
| `true` | shared |
| Non-object JSON value such as `false` | Unchanged |
| String `$ref`, root combinator or explicit `type` other than `"object"` | `{allOf: [shared, branch]}` |
| Other | Merge |

Start with the branch and set `type: "object"` followed by `properties`, `required` and `additionalProperties` when present. Existing keys keep their positions. Append new keys.

- For `properties`, use the branch value if shared lacks one. Otherwise start with shared properties and add branch properties. For unequal values under the same name (tested with `sameJSONValue`), use `{allOf: [sharedValue, branchValue]}`.
- For `required`, take the union of shared and branch entries, removing duplicates in encounter order. Omit if both lack the field.
- For `additionalProperties` use `mergeAdditionalProperties(parent, child)`. If one side is missing take the other. Any false yields false. If one side is true take the other. For equal values take parent. Otherwise use `{allOf: [parent, child]}`.

`envelopeToolArgumentsJSON(input)` maps `undefined` to `{"arguments":{}}`. Input that parses as a JSON object yields `{"arguments":<compact re-encoding preserving raw numbers>}`. Other input yields `{"arguments":{"raw_arguments":<original text>}}`.

`unwrapToolArguments(wrapped)` returns `{json, objectArgument}`. For syntax errors, non-objects or a missing `arguments` key, `json` holds the original text and `objectArgument` is false. Otherwise `json` holds the compact JSON of the value (possibly `null` or `true`) and `objectArgument` indicates whether it is a JSON object.

`envelopeRootToolSchemas(request, turns)` returns `{request, turns, names}`. `names` contains the names of function tools requiring wrapping (those with `parameters` and a root combinator). If empty, return the original request and turns. Otherwise rewrite those tools' `parameters`. For matching `function_call` items in assistant turns, wrap `arguments` even if the field was missing. Restored and client turns stay unchanged. This runs after `allocateToolNames`, so names are wire names.

## 7. types.ts, index.ts and routes.ts

`TranslateOptions`:

| Field | Type | Meaning |
|---|---|---|
| `sidecarCodec` | `SidecarCodec`, required | See the round-trip specification |
| `fileStore` | optional `LazyTextBlobStore` | Used to materialize `LazyText` |
| `fallbackMaxOutputTokens` | optional number | Upstream output limit when the target requires one and the source omits it (M) |
| `fallbackModel` | optional string | Target model ID used when the first G frame lacks `modelVersion` |

The translator returns one of the following.

| type | Fields |
|---|---|
| `trip` | `target`, `events(frames)` and `error(status, body)` returning `{status, body}` or `undefined` |
| `input-error` | `message`, optional `param`, optional `code` |

`index.ts` exports these types, `SidecarCodec`, `SidecarTaggedValue` and 12 routes. Each route in `routes.ts` is the result of `composeTranslation(source, target)`.

| Symbol | source | target |
|---|---|---|
| `routeAnthropicMessagesViaGeminiGenerateContent` | M | G |
| `routeAnthropicMessagesViaOpenAIChatCompletions` | M | C |
| `routeAnthropicMessagesViaOpenAIResponses` | M | R |
| `routeGeminiGenerateContentViaAnthropicMessages` | G | M |
| `routeGeminiGenerateContentViaOpenAIChatCompletions` | G | C |
| `routeGeminiGenerateContentViaOpenAIResponses` | G | R |
| `routeOpenAIChatCompletionsViaAnthropicMessages` | C | M |
| `routeOpenAIChatCompletionsViaGeminiGenerateContent` | C | G |
| `routeOpenAIChatCompletionsViaOpenAIResponses` | C | R |
| `routeOpenAIResponsesViaAnthropicMessages` | R | M |
| `routeOpenAIResponsesViaGeminiGenerateContent` | R | G |
| `routeOpenAIResponsesViaOpenAIChatCompletions` | R | C |

See the protocol specifications for the source and target objects defined in `protocols/<protocol>/as-source.ts` and `as-target.ts` respectively.

## 8. Go package layout

The reference directories have cyclic imports. `ir/input` references `composition` and `shared`. `shared` references `composition`, `lowering` and `round-trip`. `round-trip` uses assistant turn types from `protocols`, and `protocols` references all of the above. Moving a few files to their consumers makes dependencies unidirectional while keeping packages separate.

| Go package under `internal/translate` | Contents | Dependencies |
|---|---|---|
| `ir` | `ir/common`, `ir/output`, `ir/input/types.ts`, `ir/input/streaming.ts`, `shared/text-range.ts` | `jsonx` |
| `lowering` | All of `lowering/` | `jsonx`, `protocols` |
| `shared` | All of `shared/` except the files listed below, plus the `TranslateInputError` type | `ir`, `lowering` |
| `roundtrip` | All of `round-trip/` and four `LazyRestoreSchema` definitions | `ir`, `shared` |
| `composition` | `composition/`, `ir/input/unspill-lazy.ts`, `shared/tool-schema-envelope.ts`, `shared/event-writer-options.ts`, `TranslateOptions` and trip types | `ir`, `shared`, `roundtrip` |
| `protocols/<protocol without hyphens>` (one per protocol) | `protocols/<protocol>` | All of the above |
| [`protocols`](../../internal/translate/protocols/routes.go) | Cross-protocol routes exported through `index.ts` and `protocols/routes.ts` | Protocol adapters and composition |

The only runtime dependencies of round-trip on protocols are the four restore schemas, which are pure data. Treating native turns uniformly as `*jsonx.Object` or `*jsonx.Array` in round-trip eliminates the type dependencies.

Store vectors under `internal/translate/{ir,shared,composition,roundtrip,lowering}/testdata/vectors/`, individual protocol vectors under `internal/translate/protocols/<protocol>/testdata/vectors/` and end-to-end route vectors under `internal/translate/testdata/vectors/`.

## 9. Vector format

The following markers supplement those in `docs/spec/README.md` and `libs-json.md`.

| Marker | Meaning |
|---|---|
| `{"$absent": true}` | `IRAbsent` |
| `{"$json": text}` | Value compared by key order and original number spelling. This is the default representation for objects and arrays. Parse text as JSON preserving key order, then restore any nested markers |
| `{"$lazyText": [chunk]}` | `LazyText` |

Function result containers such as `{request, turns, context}` and `{node, units}` are Go structs compared by field name. Compare wire JSON and opaque JSON in IR by key order. Record `$map` and `$set` in insertion order.

Entries with `ops` script stateful objects. `args` supplies constructor arguments. Each operation has form `[method, ...args]` and `result` has the same length as the operation list. A throwing step produces `{"$error": {name, message}}` and execution continues, testing state after failure as well.

| File | Description |
|---|---|
| `ir/createIRCollector.json` | Return values of `applyWrite` and `applyEvent`. `state` returns current state. Also covers `value`, `valueOrAbsent` and `isOpen` |
| `ir/createIRBuilder.json` | In addition to builder methods, number handles returned by `choice` and `item` in order as `{"$handle": n, "path", "index"}`. Use `["h", n, method, ...args]` to invoke a method on handle n. `isOpen` reads the property. `drain` returns records |
| `ir/consumeIRRecords.json` | `args` is `[{"$stream": records}]`. Each result entry contains a record and the corresponding `state` |
| `ir/createIRUnitQueue.json`, `createIRUnitIndexAllocator.json`, `createIRUnitRegistry.json`, `createLifecycle.json` | Scripts |
| `ir/resolveIRPath.json` | `result` is `{kind, append, absent, units}`, giving the node kind and two flags along with the units |
| `shared/mergeErrorExtensions.json` | Supply the second argument `represented` as `$set` |
| `shared/TextCoordinateIndex.json` | `args` is `[constructorName, initialText]` |
| `composition/resolveReading.json` | `args` is `[slots]`. A slot's `turns` is the result of `toIRInputTurns`. When present, `restored` is the result of `resolve` and `callIds` supplies its IDs. `calls` records callback invocation order |
| `composition/assignCallIds.json` | `args` is `[turns, options]`. A restored turn's `turn` is the list returned by `restoredCalls`. `matches` records `onMatch` with `item` giving the result's `[turnIndex, itemIndex]` in the returned value |
| `composition/unspillIRLazyTurns.json` | Additional `blobs` maps keys to bytes. Null indicates that no store was provided |

For end-to-end scenarios in `internal/translate/testdata/vectors/` see section 9 of the round-trip specification.

## 10. Dependencies and platform behavior

From `libs/json/shared` use `isJsonObject`, `isRawNumber`, `isJsonNumber`, `parseJSONWithRawNumbers`, `createLazyText`, `isLazyText`, `isTextValue`, `lazy`, `unspillLazyFields` and `unspillLazyText`. From `libs/protocols` use `ProtocolFrame` and the protocol wire types.

| Platform behavior | Used for |
|---|---|
| Own-property order with array index keys first | Error extension merging, schema rewriting and JSON re-encoding |
| UTF-16 length and slicing | Tool names, call IDs, data URL error messages and `TextRange` |
| `Object.is` and strict equality | Collector change detection and `sameJSONValue` |
| Object identity | `onMatch`, collector copy-on-write and the single-namespace return from `mergeErrorExtensions` |
| V8 `JSON.parse` error text | `parseJSONObject` throws `SyntaxError` with text specified in `libs-json.md` |
