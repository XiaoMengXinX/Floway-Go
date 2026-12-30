# libs/translate/src/decision behavior specification

Covers `libs/translate/src/decision/index.ts`. The Go package is `internal/translate/decision`. This module translates requests and responses between three decision protocols.

| `DecisionProtocol` | Abbreviation | Name in upstream documentation |
|---|---|---|
| `typesafe-systemone` | S | System One |
| `openai-decisions` | O | OpenAI Decisions |
| `gemini-decisions` | G | Gemini Decisions |

Requests follow source body → canonical request → target body. Responses follow target response → canonical response → source response. All functions are synchronous, perform no I/O, and leave inputs unchanged.

Contents — [1. Dependencies](#1-dependencies), [2. Canonical types](#2-canonical-types), [3. Common helpers and constants](#3-common-helpers-and-constants), [4. System One asset](#4-system-one-asset), [5. Parsing System One requests](#5-parsing-system-one-requests), [6. Multipart](#6-multipart), [7. Parsing OpenAI requests](#7-parsing-openai-requests), [8. Parsing Gemini requests](#8-parsing-gemini-requests), [9. Compatibility checks](#9-compatibility-checks), [10. Serializing requests](#10-serializing-requests), [11. Parsing responses](#11-parsing-responses), [12. Rendering responses](#12-rendering-responses), [13. Vectors and platform behavior](#13-vectors-and-platform-behavior)

## 1. Dependencies

| Source | Symbols |
|---|---|
| `libs-json.md` | `encodeBase64`, `isJsonObject`, `parseJSONWithRawNumbers`, `parseJsonNumber`, `readFiniteJsonNumber`, `MaybeRaw` |
| `libs-protocols-common.md` | `isJsonMediaType`, `isLazyUploadedFile`, `mediaTypeEssence`, `HttpMultipartPart` |
| `libs-protocols-misc.md` | `DecisionProtocol` |

Conventions

- Unless otherwise specified, the module throws plain `Error` instances with no subclasses. The client receives `error.message`.
- A “JSON object” satisfies `isJsonObject`, excluding raw numbers, arrays, and null. “Missing” means `undefined`. Null is always a distinct value.
- `<x>` denotes text interpolation. `json(x)` denotes `JSON.stringify(x)`, with `undefined` as the literal text for missing x and the original spelling for raw numbers.
- Objects follow JavaScript key order, with array indices in ascending order followed by other keys in insertion order. This determines the first error and the order of questions and options.
- Construction follows `Object.fromEntries` semantics. Duplicate keys retain their first position and last value. `__proto__` is an ordinary key.

## 2. Canonical types

`DecisionContentPart` is one of the following types.

| Type | Fields |
|---|---|
| `DecisionTextPart` | `type:"text"`, `text` |
| `DecisionJsonPart` | `type:"json"`, `data` (object or array) |
| `DecisionMediaPart` | `type` is `image`, `audio`, `video`, or `document`. `source` is a `DecisionMediaSource` |

`DecisionMediaSource` is either `{data, mimeType}` (base64 string or `LazyText`) or `{uri}`.

`DecisionState` and `DecisionInstructions`

| `kind` | Fields | Meaning |
|---|---|---|
| `text` | `value: string` | Single text segment |
| `json` | `value` is an object or array. Only state has optional `images: DecisionMediaPart[]` | Structured value, with `images` holding assets referenced by the value |
| `parts` | `parts: DecisionContentPart[]` | Ordered mixed content |

`DecisionEntry` is a string, object, array, or null. `DecisionDescription` is `DecisionEntry` excluding null.

`DecisionQuestion` is discriminated by `type`. All variants have `name` and optional `instructions`.

| `type` | Additional fields |
|---|---|
| `noul` | Optional `criteria: {true?, false?}` with `DecisionDescription` values |
| `choice` | `options: DecisionChoiceOption[]` with entries of the form `{value: string or bool, description?}`. `true` and `"true"` are distinct options |
| `score` | `levels: DecisionScoreLevel[]` with entries of the form `{label: DecisionDescription, description?}`, ordered lowest to highest. The index is the level number |

`CanonicalDecisionRequest`

| Field | Meaning |
|---|---|
| `sourceProtocol` | Client protocol |
| `raw` | The received body itself (same object by identity) |
| `state`, `questions` | See above |
| `uncarriedAssetReferences` | Optional `{question, reference}[]`. S always includes this field, possibly as an empty array. O and G omit it |

`ParsedDecisionRequest` is `{model, request}`.

`DecisionAnswer` is discriminated by `type`. Every variant has `name`.

| `type` | Fields |
|---|---|
| `noul` | `noul: MaybeRaw`, the probability of a yes answer |
| `choice` | `choice: string or bool`, `confidence: MaybeRaw`, `probabilities: {value, probability}[]` |
| `score` | `score` and `confidence` are `MaybeRaw`. Also includes `probabilities: {value: number, label?: string, probability}[]` and optional `legend: Record<string, DecisionEntry>` |
| `refusal` | No additional fields |

`CanonicalDecisionResponse` contains `raw` (the body itself), optional `model`, `answers`, optional `blocked: {reason, message?}`, and `usage: DecisionUsage`. `DecisionUsage` has four optional double fields, `inputTokens`, `cachedTokens`, `cacheWriteTokens`, and `outputTokens`. Both cache counts are subsets of `inputTokens`.

`SystemOneAssetIndex` is `{byRef: Map<string, DecisionMediaPart>, keysLongestFirst: string[]}`. `SystemOneImageAssetResult` is `{ok:true, format, dataBase64}` or `{ok:false, reason}`. See section 10 for `SystemOneCarrier`.

## 3. Common helpers and constants

| Symbol | Behavior |
|---|---|
| `requiredString(value, field)` | Return a nonempty string or throw `<field> must be a non-empty string` |
| `finiteNumber(value, field)` | Use `parseJsonNumber`, preserving raw spelling. On failure throw `<field> must be a finite number` |
| `optionalString(value, field)` | Return `undefined` if missing. Return strings including empty strings. For anything else, including null, throw `<field> must be a string` |
| `bounded(items, field, min, max)` | Return the original array if its length falls within the inclusive bounds. Otherwise throw `<field> must have <min>-<max> entries` |
| `CHOICE_OPTION_MIN`, `CHOICE_OPTION_MAX` | 2, 255 |
| `SCORE_LEVEL_MIN`, `SCORE_LEVEL_MAX` | 2, 10 |
| `GEMINI_LEVEL_MAX`, `GEMINI_QUESTION_MAX` | 255, 1000 |
| `SYSTEMONE_TOP_LEVEL_FIELDS` | `model`, `state`, `questions`, `assets` |
| `OPENAI_TOP_LEVEL_FIELDS` | `model`, `input`, `questions`, `prompt_cache_key`, `prompt_cache_options`, `safety_identifier` |
| `GEMINI_TOP_LEVEL_FIELDS` | `model`, `input`, `questions` |
| `OPENAI_MESSAGE_ROLES` | `user`, `developer`, `system`, `assistant` |
| `GEMINI_QUESTION_KEY` | `^[A-Za-z0-9_-]{1,64}$`, where `$` matches only the end of input |
| `PNG_SIGNATURE` | `89 50 4E 47 0D 0A 1A 0A` |
| `SYSTEMONE_MULTIPART_IMAGE_CONTENT_TYPES` | `image/png`, `image/jpeg`, `image/jpg`, `application/octet-stream` |
| `systemOneTextEncoder` | UTF-8 encoder that replaces lone surrogates with U+FFFD |
| `systemOneFatalUtf8Decoder` | Fatal UTF-8 decoder that strips one leading BOM |

### parseDecisionRequest(protocol, value)

1. If value is not a JSON object, throw `Decision request body must be an object`.
2. Validate `model` with `requiredString(…, "model")` before checking the protocol.
3. Dispatch to the protocol parser in section 5, 7, or 8 and return `{model, request}`.
4. For an unknown protocol, throw `Unhandled decision protocol: <protocol>`.

## 4. System One asset

### detectSystemOneImageFormat(bytes)

If the first eight bytes equal `PNG_SIGNATURE`, return `png`. For at least three bytes starting with `FF D8 FF`, return `jpeg`. Otherwise return `undefined`.

### buildSystemOneAssetIndex(assets)

Return an empty index for non-JSON objects. Skip entries with an empty reference key, a non-object value, or a present `type` other than `"image"` (null counts as present). Store the remaining entries as image parts.

- Set `mimeType` to `image/<format>`. Use a string `format` verbatim except that exact, case-sensitive `jpg` becomes `jpeg`. Default to `png` for non-strings.
- Use `data_base64` when it is a string or `LazyText`. Otherwise set `data` to the empty string.

Neither format nor base64 is validated. Sort `keysLongestFirst` by descending UTF-16 length, retaining insertion order for ties.

### scanSystemOneString(text, index, onRef, onText?)

Return whether a match occurred. An empty index yields false.

1. If the text exactly equals a reference, invoke only `onRef` once and return true.
2. Otherwise scan left to right. At each step find the first occurrence of each reference at or after the cursor. Choose the earliest match, breaking ties by longest length. Invoke `onText` for any nonempty preceding text, then `onRef`. Advance past the match to prevent overlap.
3. After any match, invoke `onText` for nonempty trailing text. If nothing matched, skip `onText` and return false.

Searches use UTF-16 code units. A lone surrogate reference can match half a surrogate pair, as in vector `asset surrogate half`.

### Other asset functions

| Symbol | Behavior |
|---|---|
| `splitSystemOneTextWithAssets(text, index)` | Use the scan above to interleave text and image parts. Return null if nothing matches |
| `walkAssetImages(value, index, visit)` | Return immediately for an empty index. Scan strings and recurse over array values in index order and object values in key order. Ignore object keys and other scalars |
| `collectAssetImages(value, index)` | Collect one image per distinct reference in first-occurrence order |
| `systemOneImageFormat(mimeType)` | For an ASCII case-insensitive `image/` prefix, lowercase the suffix after character six. Map `png` to `png` and `jpeg` or `jpg` to `jpeg`. Otherwise return `undefined`. Parameters and whitespace receive no special handling |
| `systemOneAsset(part, index)` | See below |

`systemOneAsset` checks the following conditions in order and sets `reason` on failure.

| Condition | `reason` |
|---|---|
| `part.type` is not `image` | `<type> evidence cannot reach a System One target` |
| Source lacks a `data` key | `image <index> must be a base64 data URL to reach a System One target` |
| `systemOneImageFormat` is `undefined` | `image <index> must be png or jpg to reach a System One target` |

For a string, strip every JavaScript `\s` character from `dataBase64`. Preserve `LazyText` unchanged.

## 5. Parsing System One requests

### parseSystemOneRequest(value)

Follow this exact order and throw on the first error.

1. For keys outside `SYSTEMONE_TOP_LEVEL_FIELDS` regardless of value, throw `System One does not support <keys joined by ", ">`, listing all such keys in key order.
2. `validateSystemOneJsonAssets(value.assets)`.
3. If `state` is missing, throw `state is required`.
4. `typesafeSystemOneState`.
5. If `questions` is not an object, throw `questions must be an object keyed by question name`.
6. Call `parseSystemOneQuestion` for each question in key order.
7. If there are no questions, throw `questions must contain at least one question`.
8. Compute `uncarriedAssetReferences` by flattening each question’s `questionAssetReferences` in question order.

### validateSystemOneJsonAssets(assets)

Return if missing. For a non-object, including null, throw `assets must be an object keyed by reference`. Check each entry as follows.

| Condition | Message |
|---|---|
| Key is empty after trimming | `assets reference key must be a non-empty string` |
| Value is not an object | `assets.<key> must be an object` |
| `type` is present and differs from `"image"` | `assets.<key>.type must be "image"` |
| `part` is present (including null) | `assets.<key>.part requires a multipart/form-data request` |

### Question

`typesafeSystemOneState(state, index)` maps strings containing references to `parts` and other strings to `text` (possibly empty). Objects and arrays become `json` with `images` attached if references occur. Otherwise throw `state must be a string, an object, or an array`.

`typesafeSystemOneInstructions(value, field, index)` returns a spreadable `{instructions?}`. Missing or null values omit `instructions`. Strings containing references become `parts` and other strings become `text`. Objects and arrays become `json`. Otherwise throw `<field> must be a string, an object, an array, or null`.

`parseSystemOneQuestion(name, value, index)` throws `questions.<name> must be an object` for a non-object value. If `type` is outside `noul`, `choice`, and `score`, throw `questions.<name>.type must be one of noul, choice, score`. All types parse instructions first using field `questions.<name>.instructions`. C in the table denotes `questions.<name>.criteria`.

| Function | Rules |
|---|---|
| `typesafeSystemOneNoul` | Missing or null criteria omit `criteria`. For a non-object throw `C must be an object`. Check `true` then `false`. A present value must be a string, object, or array (null is invalid), otherwise throw `C.true must be a string, an object, or an array` or the equivalent for `false`. The resulting `criteria` includes only the recognized keys present and may be `{}`. Ignore other keys |
| `typesafeSystemOneChoice` | For a non-object throw `C must be an object`. Each null creates an option without a description. Strings, objects, and arrays serve as descriptions. Otherwise throw `C.<option> must be a string, an object, an array, or null`. Then if the count falls outside 2–255, throw `C must have 2-255 options` |
| `typesafeSystemOneScore` | For a non-array throw `C must be an array of level descriptions`. Check the count first, throwing `C must have 2-10 levels` on failure. Each entry must be a string, object, or array, otherwise throw `C[<i>] must be a string, an object, or an array`. Each level has only `label` |

`questionAssetReferences(question, index)` returns references the question cannot carry over, deduplicated in traversal order. Visit `json` instructions first, then noul `criteria.true` and `criteria.false`, each option description, or each level’s `label` and `description`. Exclude references in string instructions because they have already become image parts.

## 6. Multipart

`parseSystemOneMultipartRequest(parts, fileStore?)` resolves image references before canonical request parsing. The Go HTTP stage calls `ParseSystemOneMultipartRequestWithStore(ctx, parts, store)`. The `HttpMultipartPart` field `value` holds a string or `UploadedFile`.

1. If there are no parts, throw `System One multipart request must include a first part named "request"`.
2. If the first part is not named `request`, throw `System One multipart request first part must be named "request"`.
3. Obtain the body with `readMultipartRequestJson`.
4. Process the remaining parts in order, starting i at 1.

   | Condition | Message |
   |---|---|
   | Empty name | `System One multipart image part <i> must have a non-empty name` |
   | Name is `request` | `System One multipart part name "request" is reserved for the first part` |
   | Duplicate name | `System One multipart part name <json(name)> is duplicated` |

   Then validate the image part’s declared type. Defer signature reads until the asset references that part.

5. If the body lacks `assets` and image parts exist, throw `System One multipart part <json(first name)> is not referenced by any asset`. Otherwise, when assets are absent, return `parseDecisionRequest("typesafe-systemone", body)`.
6. If `assets` is not an object, throw `assets must be an object keyed by reference`.
7. Check each asset in the order shown.

   | Condition | Message |
   |---|---|
   | Key is empty after trimming | `assets reference key must be a non-empty string` |
   | Value is not an object | `assets.<key> must be an object` |
   | `type` is present and differs from `"image"` | `assets.<key>.type must be "image"` |
   | `part` is missing | Keep the entry unchanged and continue without error |
   | `part` is not a nonempty string | `assets.<key>.part must be a non-empty string` |
   | `format` is present and outside `png`, `jpg`, and `jpeg` | `assets.<key>.format must be one of png, jpg, jpeg` |
   | No matching part | `assets.<key> references missing multipart part <json(part)>` |
   | Another asset already uses the part | `System One multipart part <json(part)> is referenced by more than one asset` |
   | Bytes are neither PNG nor JPEG | `System One multipart part <json(part)> must be a PNG or JPEG image` |

   Read up to eight decoded bytes per referenced image in asset order. Use `readLazyBase64PrefixBytes` for lazy files. For a single binary blob the read starts at offset zero and requests `min(8, rawByteLength)` bytes. Replace the entry with `{type:"image", format:<detected format>, data_base64:<original LazyText or standard base64 of eager bytes>}`. Ignore the declared `format` and `data_base64`.

8. For the first unused image part in part order, throw `System One multipart part <json(name)> is not referenced by any asset`.
9. Use a copy of the body with `assets` replaced in its original position to call `parseDecisionRequest`. Errors involving `model`, unknown fields, and similar issues therefore follow all multipart errors. The resulting `raw` is this copy and contains no `part`.

`readMultipartRequestJson(part)`

| Condition | Message |
|---|---|
| `contentType` is present and fails `isJsonMediaType` (including the empty string) | `System One multipart "request" part must have content type application/json` |
| Bytes are invalid UTF-8 | `System One multipart "request" part must be valid UTF-8 JSON` |
| `parseJSONWithRawNumbers` fails | `System One multipart "request" part must be valid JSON` |
| Result is not an object | `Decision request body must be an object` |

Read lazy request files in full with `readLazyBase64Bytes`. Fetch a single binary blob directly. For other chunk layouts materialize the text and apply forgiving base64 decoding. Decode file bytes as strict UTF-8. A leading BOM is stripped from bytes. A string value retains its leading BOM, causing an invalid JSON error.

Check each image part’s explicit `contentType`. If `mediaTypeEssence` is null or outside the allowed set, throw `System One multipart part <json(name)> has unsupported content type <json(contentType)>`. For a string value return its UTF-8 bytes. Keep eager bytes or the lazy file reference. Blob read failures propagate as `LazyTextBlobError`.

## 7. Parsing OpenAI requests

### parseOpenAIDecisionsRequest(value)

In order, reject unknown fields with `OpenAI Decisions does not support <…>`, reject missing `input` with `input is required`, call `openAIInputState`, reject non-array `questions` with `questions must be an array`, apply `openAIQuestion` to each entry, and reject an empty array with `questions must contain at least one question`.

### openAIInputState(input)

- A string becomes `text` and may be empty.
- For a non-array or empty array after the string case, throw `input must be a string or a non-empty array`.
- For each entry i, throw `input[<i>] must be an object` for a non-object. If `String(role)` falls outside `OPENAI_MESSAGE_ROLES`, throw `input[<i>].role is not supported`. Parse content with `openAIContent` using field `input[<i>].content`. String content becomes one text part, possibly empty. Append array contents in order. Discard roles and turn boundaries.
- If the result is a single JSON part, return `{kind:"json", value}`. Otherwise return `parts`, even for a single text part.

`String(role)` uses JavaScript coercion. `["user"]` and `[["system"]]` become `user` and `system` and are accepted. An ordinary object becomes `[object Object]` and is rejected. A raw number, an array containing a raw number, or an object with a non-callable own `toString` property such as `{"toString":1}` throws `TypeError` with message `Cannot convert object to primitive value`.

### openAIContent, openAIContentPart

`openAIContent(content, field)` returns strings unchanged. Otherwise require a nonempty array or throw `<field> must be a string or a non-empty array of parts`. Call `openAIContentPart(part, "<field>[<i>]")` for each entry.

`openAIContentPart(part, field)` throws `<field> must be an object` for a non-object.

| `type` | Handling |
|---|---|
| `input_text` | Validate `text` with `requiredString("<field>.text")` |
| `input_image` | First require `detail` to be missing, null, or accepted by `isImageDetail` (`low`, `high`, `auto`, `original`), otherwise throw `<field>.detail must be one of low, high, auto, original`. Then process `image_url` with `requiredString("<field>.image_url")` and `openAIImageSource`. Omit `detail` from the canonical representation |
| `input_json` | Require `data` to be an object or array, otherwise throw `<field>.data must be an object or an array` |
| Other | `<field>.type <json(type)> is not supported` |

`openAIImageSource(imageUrl, field)` checks for the lowercase prefix `data:`. Without it, return `{uri: imageUrl}` without scheme validation. This includes `DATA:`. Otherwise match `/^data:([^;,]+)(?:;[^;,]+)*;base64,(.*)$/is` or throw `<field> must be a base64 data URL`. On success return group one as `mimeType` and group two as `data`, preserving case and whitespace. The regex has no `u` flag and folds only ASCII case. `.` matches newlines and `$` matches only the end of input.

### openAIQuestion(value, index)

Let Q denote `questions[<index>]`. First reject non-objects with `Q must be an object`. Validate `name` with `requiredString("Q.name")` and required `instructions` with `openAIContent(…, "Q.instructions")`. Strings, including empty strings, yield `text` and arrays yield `parts`. Then dispatch on `type`.

| `type` | Handling |
|---|---|
| `predicate` | `noul` without criteria |
| `choice` | Reject non-array `choices` with `Q.choices must be an array`. Apply `openAIChoiceOption(…, "Q.choices[<j>]")` to each entry, then call `bounded(…, "Q.choices", 2, 255)` |
| `score` | Reject non-array `levels` with `Q.levels must be an array`. Apply `openAILevel(…, "Q.levels[<j>]")` to each entry, then call `bounded(…, "Q.levels", 2, 10)` |
| Other | `Q.type must be one of predicate, choice, score` |

`openAIChoiceOption(value, field)` rejects non-objects with `<field> must be an object`. Require `value` to be a string or boolean or throw `<field>.value must be a string or boolean`. A present `description` must be a string or throw `<field>.description must be a string`. Duplicates are unchecked.

`openAILevel(value, field)` checks the object as above, validates `label` with `requiredString("<field>.label")`, and checks `description` as above.

Entry errors precede count errors. Duplicate question names are allowed.

## 8. Parsing Gemini requests

### parseGeminiDecisionsRequest(value)

In order, reject unknown fields with `Gemini Decisions does not support <…>`, reject missing `input` with `input is required`, call `geminiInputState`, reject non-object `questions` with `questions must be an object keyed by question name`, apply `geminiQuestion` to each entry, reject an empty object with `questions must contain at least one question`, and reject more than 1000 entries with `questions must contain at most 1000 questions`.

### geminiInputState(input)

- Reject the empty string with `input must not be empty`. A nonempty string yields `text`.
- For non-arrays, reject non-objects with `input must be a string, a content block, or an array of content blocks`. Treat an object as a singleton array with error field `input[0]`.
- Reject an empty array with `input must not be empty`.
- For each entry let F denote `input[<i>]`. Reject non-objects with `F must be a content block`. When `type` is `text`, use `geminiTextBlock` and concatenate with the immediately preceding text part without a separator. Otherwise use `geminiMediaPart`.
- A single resulting text part yields `text`. If the combined string is empty, throw `input must not be empty`. All other results yield `parts`, where empty text is allowed.

`geminiTextBlock(block, field)` returns the text for an object whose `type` is `text` and whose `text` is a string. Otherwise throw `<field> must be a text content block`.

`geminiMediaPart(block, field)` uses `isGeminiMediaType` to accept only `image`, `audio`, `video`, and `document`, otherwise throwing `<field>.type <json(type)> is not supported`. Exactly one of `data` and `uri` must be present (null counts) or throw `<field> must carry exactly one of data or uri`. For `uri` call `requiredString("<field>.uri")` and ignore `mime_type`. Otherwise require nonempty strings for `<field>.data` and `<field>.mime_type` in that order.

### geminiQuestion(name, value)

1. If the name fails `GEMINI_QUESTION_KEY`, throw `questions key <json(name)> must be 1-64 characters of A-Z, a-z, 0-9, _ or -`.
2. For a non-object throw `questions.<name> must be an object`.
3. Call `geminiInstructions(…, "questions.<name>.instructions")` before checking the type. The result always has `{kind:"text"}`.
4. Dispatch on `type` using criteria field `questions.<name>.criteria`. For other types throw `questions.<name>.type must be one of noul, choice, score`.

| Symbol | Behavior |
|---|---|
| `geminiInstructions(value, field)` | For missing or null values throw `<field> is required`. Return strings including empty strings. Parse non-arrays as a single text block. For an empty array throw `<field> must contain at least one text block`. Parse each array entry using `<field>[<i>]` and concatenate without separators |
| `geminiNoulCriteria(value, field)` | Missing yields `undefined`. Reject non-objects including null with `<field> must be an object`. Process `true_description` then `false_description` with `optionalString`. If both are missing return `undefined`. Otherwise include only present keys, preserving empty strings |
| `geminiChoiceOptions(value, field)` | Reject non-objects with `<field> must be an object`. Check each key first, throwing `<field> key <json(key)> is not a Gemini option ID` on failure. Require a string value or throw `<field>.<key> must be a string`. An empty string yields an option without a description. Finally call `bounded(…, 2, 255)` |
| `geminiScoreLevels(value, field)` | Reject non-arrays with `<field> must be an array of level descriptions`. Require each entry to be a nonempty string or throw `<field>[<i>] must be a non-empty string`. Finally call `bounded(…, 2, 255)` |

### isGeminiOptionKey(key)

All conditions must hold. The key must be nonempty, contain at most 128 code points (one per lone surrogate), and occupy at most 512 UTF-8 bytes (three per lone surrogate). Neither end may be U+0020. After removing every U+0020, no character may have Unicode general category Cc or Zs. Thus U+00A0, U+3000, and U+0085 are rejected, while U+2028 and U+200B are accepted.

## 9. Compatibility checks

`decisionRequestIncompatibility(targetProtocol, request)` returns a description or null. It reports incompatibilities as return values. Check in this order.

1. If the target equals `sourceProtocol`, return null without checks, even for an unknown protocol.
2. For nonempty `uncarriedAssetReferences`, use the first entry to return `question <question> references the image asset <json(reference)>, which only System One can express`.
3. Check the target and return the first issue. An unknown target throws `Unhandled decision protocol: <target>`.

`stateParts(state)` returns the parts for `parts`. For `json` it returns `images` or an empty list. For `text` it returns an empty list. `mediaIncompatibility(parts, reason)` skips text and JSON parts, calls `reason` with indices from the full parts list, and returns the first non-null result. `systemOnePartsIncompatibility` uses `systemOneAsset` as `reason`. `openAIPartsIncompatibility` uses `openAIMediaIncompatibility` as `reason`.

**O** checks questions in order, then state parts.

- For noul with `criteria` (including `{}`), return `question <name> defines noul criteria, which OpenAI Decisions cannot express`.
- For a score with more than 10 levels, return `score question <name> has <n> levels, and OpenAI Decisions allows at most 10`.
- `openAIMediaIncompatibility(part, index)` returns `<type> evidence cannot reach an OpenAI Decisions target` for non-images. If `uri` fails `/^https?:\/\//i`, return `image <index> must be a base64 data URL or an HTTP(S) URL to reach an OpenAI Decisions target`.

Media in instructions are checked only during serialization.

**S** checks questions in order. For each question check `choiceKeyCollision(question, "System One label")`, then `parts` instructions. Finally check state parts.

`choiceKeyCollision(question, label)` detects duplicates by `String(value)` and returns `choice question <name> has values that collapse to the same <label>` on a duplicate. Two identical string values also count.

**G** uses the following order.

1. For more than 1000 questions return `the request has <n> questions, and Gemini Decisions allows at most 1000`.
2. For an empty text state return `empty text input cannot reach a Gemini Decisions target`.
3. For a state part whose `uri` fails `/^https?:\/\//i`, return `<type> URI <json(uri)> cannot reach a Gemini Decisions target`.
4. Check each question in question order as follows.

   | Condition | Message |
   |---|---|
   | Name fails `GEMINI_QUESTION_KEY` | `question name <json(name)> is not a Gemini question key` |
   | Missing instructions | `geminiMissingInstructions` returns `question <name> has no instructions, which Gemini Decisions requires` |
   | First media part in `parts` instructions | `question <name> has <type> instructions, which Gemini Decisions cannot express` |
   | Duplicate choice | `choice question <name> has values that collapse to the same Gemini option ID` |
   | First choice key failing `isGeminiOptionKey` | `choice question <name> has option <json(String(value))>, which is not a Gemini option ID` |
   | A level has an empty string for `geminiText(levelEntry(level))` | `score question <name> has an empty level, which Gemini Decisions rejects` |

## 10. Serializing requests

### serializeDecisionRequest(protocol, model, request)

1. If the compatibility check returns a message, throw an `Error` with that message.
2. If the target equals `sourceProtocol`, shallow-copy `raw` and set `model`. Keep an existing `model` key in place or append it if absent.
3. Otherwise serialize for the target. An unknown protocol throws `Unhandled decision protocol: <protocol>`.

Output object keys follow the order listed below.

### Shared functions

| Symbol | Behavior |
|---|---|
| `levelEntry(level)` | Use the label when the description is absent, otherwise `{label, description}`. An empty description counts as present |
| `geminiText(entry)` | Return strings unchanged and use `JSON.stringify` for other values |

`JSON.stringify` uses no indentation, preserves raw number spellings, adds no extra escaping for U+2028, `<`, or similar characters, and emits lone surrogates as `\udXXX`.

### serializeSystemOne

Emit `model`, `state`, and `questions`. Append `assets` when assets exist.

`typesafeSystemOneCarrier()` creates `{assets, reference(part, index)}`. Text returns its text and JSON returns its data. Process media with `systemOneAsset`. On failure use `reason` as the message for an `Error`. On success generate `image-<n>` (n starts at 0 and increments), store in `assets` the entry `{type:"image", format, data_base64}`, and return the reference. Identical images are retained separately.

**Process questions before state** so reference numbering starts with instructions.

- `typesafeSystemOneInstructionsValue` returns the value for `text` and `json`. For `parts` always return an array, even for one element.
- `typesafeSystemOneStateValue` returns the value for `text`. For `json` return the value when there are no images, otherwise `[...image references, value]`. For `parts` return the sole mapped element if there is exactly one, otherwise the array. Preserve the original reference text in `json` state.

Key questions by name and emit each entry as follows.

| Type | Key order |
|---|---|
| noul | `type`, `instructions`?, `criteria`? (original object) |
| choice | `type`, `instructions`?, `criteria` mapping `String(value)` to the description or null if absent |
| score | `type`, `instructions`?, `criteria` containing each level’s `levelEntry` |

Only the last question with a given name survives. Keep assets generated by all of them.

### serializeOpenAIDecisions

Emit `model`, `input`, and `questions`.

- `openAIImageUrl(part, index)` first runs `openAIMediaIncompatibility` and throws an `Error` for any issue. For `data` emit `data:<mimeType>;base64,<data>` verbatim, preserving whitespace. Concatenate the header with lazy data without fetching it. Return `uri` unchanged.
- `openAIContentParts(parts)` maps text to `{type:"input_text", text}`, JSON to `{type:"input_json", data}`, and media to `{type:"input_image", image_url}`.
- `openAIInstructionsValue` maps `text` to a string, `json` to `JSON.stringify(value)`, and `parts` to content parts.
- `openAIStateValue` maps `text` to a string. For `json` return the unwrapped value without images or `[{role:"user", content:[...input_image, {type:"input_json", data:value}]}]` with images. For `parts` return `[{role:"user", content}]`.

Questions form an array.

| Type | Key order |
|---|---|
| noul | `type:"predicate"`, `name`, `instructions`? |
| choice | `type`, `name`, `instructions`?, `choices: [{value, description?}]` |
| score | `type`, `name`, `instructions`?, `levels: [{label, description?}]` |

Structured descriptions and labels from S retain their object or array form. State is evaluated before questions, affecting which error appears first.

### serializeGeminiDecisions

Emit `model`, `input`, and `questions`.

- `geminiMediaBlock(part)` yields `{type, data, mime_type}` or `{type, uri}`.
- `geminiContentBlock(part)` maps text to `{type:"text", text}` and JSON to `{type:"text", text: geminiText(data)}`. Media follow the rule above.
- `geminiInstructionsValue(question)` throws the message from `geminiMissingInstructions` if missing. Map `text` to a string, `json` to JSON text, and `parts` to a block array.
- `geminiStateValue(state)` maps `text` to a string. For `json` use a single text block object without images or `[...image block, text block]` with images. Map `parts` to a block array.
- `geminiNoulCriteriaValue(criteria)` emits present `true_description` and `false_description` in that order using `geminiText` for their values. If both are absent, return `undefined` and omit `criteria`.

Key questions by name. Each entry has keys `type`, `instructions`, and `criteria`. Choice criteria map `String(value)` to description text or `""` when absent. Score criteria use `geminiText(levelEntry(level))` for each level.

## 11. Parsing responses

### parseDecisionResponse(protocol, body)

The caller guarantees a JSON object body. Call `parseDecisionUsage` before protocol-specific parsing. An unknown protocol throws `Unhandled decision protocol: <protocol>`.

`parseDecisionUsage(protocol, body)` checks `usage` and returns `{}` for a non-object. Read each value with `readFiniteJsonNumber` and omit unreadable keys without error.

| canonical | S, O | G |
|---|---|---|
| `inputTokens` | `input_tokens` | `total_input_tokens` |
| `cachedTokens` | `input_tokens_details.cached_tokens` | `total_cached_tokens` |
| `cacheWriteTokens` | `input_tokens_details.cache_write_tokens` | None |
| `outputTokens` | `output_tokens` | `total_output_tokens` |

Preserve negative and fractional values. Keys follow table order.

### parseSystemOneResponse and parseGeminiDecisionsResponse

S rejects non-object `answers` with `answers must be an object keyed by question name`. Retain `model` for strings including empty strings. Apply `mapAnswer` in key order.

G follows these steps.

1. If `prompt_feedback` is an object, read `block_reason` using `optionalString("prompt_feedback.block_reason")`. Null causes an error.
2. When block_reason is present (even empty), if `answers` is present and either a non-object or nonempty, throw `answers must be empty when prompt_feedback.block_reason is set`. Read `block_reason_message` using `optionalString("prompt_feedback.block_reason_message")`. Return `answers: []` and `blocked`.
3. Otherwise follow S but omit `model`.

### mapAnswer(name, value, protocol)

Let A denote `answers.<name>`. Proceed in order.

1. Reject non-objects with `A must be an object`.
2. When `type` is `noul`, G first requires a finite number for `A.confidence` and discards it. Then read `A.noul`.
3. For all other types first read `A.confidence`, so missing confidence takes precedence over an invalid type.
4. For `choice` call `requiredString("A.choice")` then `requiredNumberRecord(probabilities, "A.probabilities")`.
5. For `score` read `A.score`, then use `entryRecord(legend)`, present only for objects. G throws `A.legend must be an object` for a missing legend. Read probabilities next.
6. For other types throw `A.type must be one of noul, choice, score`.

`requiredNumberRecord(value, field)` rejects non-objects with `<field> must be an object`. Process each value with `finiteNumber("<field>.<key>")`. `legendEntry(legend, level)` reads only own properties.

Each score probability has `value` given by JavaScript `Number(key)`. Include `label` only when `legendEntry(legend, original key)` is a string. Emit keys in order `value`, `label`?, `probability`. Answer keys end with optional `legend`. Retain the original `legend` object without validating its contents.

`Number(key)` maps a trimmed empty string to 0. It supports decimal, exponent notation, `0x`, `0o`, `0b`, and `Infinity`. Other inputs yield NaN. Both `"01"` and `"1"` yield 1.

### parseOpenAIDecisionsResponse

Reject non-array `answers` with `answers must be an array`. For each entry i proceed as follows.

1. Reject non-objects with `answers[<i>] must be an object`.
2. Validate `name` with `requiredString` using the fixed field `answers[].name` without an index.
3. For `refusal` retain only the name.
4. For `predicate` set `noul` to `answers.<name>.probability`.
5. For other types first read `answers.<name>.confidence`.
6. For `choice` require `choice` to be a string (possibly empty) or boolean or throw `answers.<name>.choice must be a string or boolean`. Then call `openAITypedProbabilities`.
7. For `score` first call `openAIScoreProbabilities`, then read `answers.<name>.score`. Build `legend` from labeled levels keyed by `String(value)`, with later entries overwriting earlier ones. Omit it when no level has a label.
8. For other types throw `answers[<i>].type <json(type)> is not supported`.

Let P denote `answers.<name>.probabilities`.

| Symbol | Errors in order |
|---|---|
| `openAITypedProbabilities` | `P must be an array`, `P[<j>] must be an object`, `P[<j>].value must be a string or boolean`, `P[<j>].probability must be a finite number` |
| `openAIScoreProbabilities` | First two as above, then `P[<j>].value must be a number` (use `readFiniteJsonNumber` to obtain a double). For a present non-string `label` throw `P[<j>].label must be a string`. Check probability as above |

Retain `model` when it is a string.

## 12. Rendering responses

`renderDecisionResponse(protocol, response)` reads only canonical fields and ignores `raw` even when source and target match. An unknown protocol throws `Unhandled decision protocol: <protocol>`.

`renderUsage(response, protocol)` yields `undefined` when no fields can be emitted. In that case omit `usage`.

| Protocol | Output |
|---|---|
| G | Emit `total_input_tokens`, `total_cached_tokens`, and `total_output_tokens` individually when present |
| O | `input_tokens`, `input_tokens_details: {cached_tokens?, cache_write_tokens?}`, `output_tokens` |
| S | `input_tokens`, `output_tokens`. Omit usage entirely when only cache counts exist |

`blockedPromptError(blocked, dialect)` returns `the upstream blocked the prompt under its input policy (<reason>[: <message>]), which <dialect> cannot express`.

### renderSystemOneResponse

When `blocked` is present throw the error above with dialect `System One`. Emit `model`?, `answers` (object), `usage`?.

| Answer | Output |
|---|---|
| refusal | Throw `answers.<name> is a refusal, which System One cannot express` |
| noul | `{type, noul}` |
| choice | `{type, choice: String(choice), confidence, probabilities: {String(value): probability}}` |
| score | `{type, score, confidence, probabilities: {String(value): probability}, legend?}` |

### renderOpenAIDecisionsResponse

For `blocked` use dialect `OpenAI Decisions`. Emit the same keys as above with `answers` as an array.

| Answer | Output |
|---|---|
| refusal | `{type, name}` |
| noul | `{type:"predicate", name, probability}` |
| choice | `{type, name, choice, confidence, probabilities:[{value, probability}]}` |
| score | `{type, name, score, confidence, probabilities:[{value, label?, probability}]}` |

A score `value` may be NaN or Infinity, encoded as JSON `null`.

### renderGeminiDecisionsResponse

Always omit `model`. With `blocked` emit `{answers:{}, prompt_feedback:{block_reason, block_reason_message?}, usage?}`. Otherwise emit `{answers, usage?}`.

| Answer | Output |
|---|---|
| refusal | Throw `answers.<name> is a refusal, which Gemini Decisions cannot express` |
| noul | `{type, noul, confidence}`. Preserve the original token for `noul` and compute `confidence` as a double using `max(p, decimalComplement(p))` |
| choice | Same as S |
| score | `{type, score, confidence, probabilities, legend}`. Always include `legend`, possibly `{}` |

Build the score legend per level. Use `String(value)` to look up `legendEntry(answer.legend, …)`. If missing or null use that entry’s `label`. If still missing omit the entry. Otherwise use `geminiText(label)`, converting objects, numbers, and booleans to JSON text. This lookup uses the key after numeric conversion, whereas parsing uses the original key.

### decimalComplement(probability)

Compute the exact decimal complement 1−p. For p≤0 return 1. For p≥1 use double subtraction `1 - p`. Otherwise take JavaScript’s shortest decimal spelling of p, compute `1 - p` exactly using decimal integers, and convert the resulting text to the nearest double. For example, 0.07 yields 0.93 and 1e-320 yields 1.

Thus confidence is 1 for p<0 and p for p>1.

## 13. Vectors and platform behavior

Directory `internal/translate/decision/testdata/vectors/` contains one file per exported function. See `README.md` for the format.

- Encode canonical requests and responses as JSON with the field names in section 2. Omit keys with undefined values. Include `raw` in results to check content. Code review verifies identity.
- Represent objects with lone surrogate keys as `{"$map": [[key, value]]}`, with keys encoded as `{"$utf16": […]}`.
- Multipart parts use `{name, contentType?, value}`. File bytes use `{"$bytes"}`. Lazy files include `lazyBase64` and `byteLength`.
- Compare object key order for `serializeDecisionRequest` and `renderDecisionResponse`.

Required JavaScript behavior includes own-property key order, `String()` and `Number()` coercion, `JSON.stringify`, UTF-16 `indexOf` and length, `trim` and `\s` (including U+FEFF and U+00A0), Unicode categories `Cc` and `Zs`, and shortest decimal number formatting.
