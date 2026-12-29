# libs/translate/src/images behavior specification

Covers the following files under `libs/translate/src/images`, namely `canonical.ts`, `index.ts`, `routes.ts`, `protocols/gemini-generate-content.ts`, and `protocols/openai-images.ts`. The Go package is `internal/translate/images`. This module lets OpenAI Images clients use Gemini image models and Gemini GenerateContent clients use OpenAI Images models.

Contents — [1. Data flow and dependencies](#1-data-flow-and-dependencies), [2. Canonical types](#2-canonical-types), [3. canonical.ts](#3-canonicalts), [4. Reading Gemini requests](#4-reading-gemini-requests), [5. Writing Gemini requests](#5-writing-gemini-requests), [6. Reading Gemini events](#6-reading-gemini-events), [7. Writing Gemini events](#7-writing-gemini-events), [8. Reading OpenAI requests](#8-reading-openai-requests), [9. Writing OpenAI requests](#9-writing-openai-requests), [10. OpenAI events](#10-openai-events), [11. Error bodies](#11-error-bodies), [12. routes.ts and index.ts](#12-routests-and-indexts), [13. Unvalidated input](#13-unvalidated-input), [14. Vectors and platform behavior](#14-vectors-and-platform-behavior)

## 1. Data flow and dependencies

```
source payload → CanonicalImageRequest → target payload
target frames → ImageIRRecord stream → source frames
target error body → IRErrorPayload → source error body
```

| Source | Symbols |
|---|---|
| `libs-json.md` | `TextValue`, `isJsonObject`, `readFiniteJsonNumber`, `readSafeJsonInteger` |
| `libs-protocols-common.md` | `mediaTypeEssence`, `isImageMediaType`, `googleRpcHttpStatusCode`, `eventFrame`, `doneFrame`, `ProtocolFrame`, `UploadedFile` |
| `libs-protocols-gemini-generate-content.md` | `geminiGenerateContentPartKind`, `isGeminiGenerateContentErrorEvent`, `createGeminiGenerateContentEventAccumulator`, and wire types |
| `libs-protocols-misc.md` section 4 | `isOpenAIImagesErrorEvent`, `isOpenAIImagesPartialImageEvent`, `isOpenAIImagesCompletedEvent`, `OpenAIImagesEditsRequest`, and wire types |
| `libs-translate-core.md` | `TranslateInputException`, `TranslateInputError`, `TranslateTrip`, `ApiErrorTranslator`, `IRErrorPayload` |
| Error specifications for each translate protocol | `geminiGenerateContentErrorFromIR`, `geminiGenerateContentErrorFromEvent`, `readGeminiGenerateContentErrorBody`, `openaiChatCompletionsErrorFromIR`, `openaiChatCompletionsErrorFromEvent`, `readOpenAIChatCompletionsErrorBody` |

An “input error” means throwing `TranslateInputException(message, {param})`. Public operations convert it to a `{type:"input-error", message, param}` return value. Trimming and case conversion use JavaScript semantics.

## 2. Canonical types

`ImageOperation` is `generate` or `edit`. `ImageBackground` is `auto`, `transparent`, or `opaque`. `ImageOutputFormat` is `png`, `jpeg`, or `webp`. `ImageResponseFormat` is `b64_json` or `url`.

| Type | Fields |
|---|---|
| `CanonicalInlineImage` | `mimeType`, `data: TextValue` (base64) |
| `CanonicalImageDimensions` | `width` and `height`, both positive doubles |
| `CanonicalImageSize` | `"auto"` or `{raw, width, height}`, where `raw` is the trimmed original text |
| `CanonicalImageAspectRatio` | `{label, width, height}` |
| `CanonicalImageRequest` | `operation`, `n: number`, optional `hasMask` (true only), `size`, `aspectRatio`, `background`, `outputFormat`, `outputCompression`, `responseFormat` (all optional after n) |
| `CanonicalImageUsage` | All optional doubles, `inputTokens`, `outputTokens`, `totalTokens`, `inputTextTokens`, `inputImageTokens`, `outputTextTokens`, `outputImageTokens` |
| `CanonicalGeneratedImage` | `mimeType`, `b64Json: string` |
| `ParsedGeminiGenerateContentImageRequest` | `request`, `promptSegments: TextValue[]`, `inputImages: CanonicalInlineImage[]` |
| `ParsedOpenAIImagesRequest` | `request`, `prompt` (trimmed), `stream: boolean`, `echo` |
| `OpenAIImagesResponseEcho` | Optional `background` (`transparent` or `opaque` only), `outputFormat`, `size`, and `quality` for echoing in response events |

`ImageIRRecord`

| `type` | Fields |
|---|---|
| `partial-image` | `index`, `image` |
| `image` | `image` |
| `usage` | `usage` |
| `error` | `error: IRErrorPayload` and optional `status` |

An error record always ends the stream.

## 3. canonical.ts

| Function | Behavior |
|---|---|
| `captureImageInputError(fn)` | Return `{type:"ok", value}`. Convert `TranslateInputException` to its `failure` and propagate all other errors unchanged |
| `composeImageErrorTranslator(readError, writeError)` | Return a function taking `(status, body)`. If `readError(body)` yields `undefined`, return `undefined`. Otherwise return `writeError(ir, status)` |
| `outputFormatToMime(format)` | After lowercasing, map `jpeg` and `jpg` to `image/jpeg` and `webp` to `image/webp`. Map everything else (including `undefined`, whitespace-padded values, and full MIME types) to `image/png` |
| `mimeToOutputFormat(mimeType)` | Look up the `mediaTypeEssence` result. Map `image/png` and `image/x-png` to `png`, `image/jpeg`, `image/jpg`, and `image/pjpeg` to `jpeg`, and `image/webp` to `webp`. Otherwise return `undefined` |
| `parsePixelDimensions(size)` | Trim and match `/^(\d+)x(\d+)$/i`. Convert to numbers and return null if either is zero or exceeds double range (Infinity). `\d` matches ASCII digits only. Leading zeros are allowed |
| `parseAspectRatio(ratio)` | Trim and match `/^(\d+(?:\.\d+)?):(\d+(?:\.\d+)?)$/`. Otherwise follow the rules above |

## 4. Reading Gemini requests

### Constants

| Symbol | Value |
|---|---|
| `GEMINI_IMAGE_ASPECT_RATIOS` | In order, `1:1`, `3:2`, `2:3`, `4:3`, `3:4`, `5:4`, `4:5`, `16:9`, `9:16`, `21:9`. Each entry contains `{label, ratio}`, with ratio equal to width divided by height |
| `GEMINI_SYMBOLIC_IMAGE_SIZES` | `IMAGE_SIZE_UNSPECIFIED`, `IMAGE_SIZE_FIVE_TWELVE`, `IMAGE_SIZE_ONE_K`, `IMAGE_SIZE_TWO_K`, `IMAGE_SIZE_FOUR_K`, `512`, `512PX`, `0.5K`, `1K`, `2K`, `4K`, `8K` |
| `GEMINI_POLICY_REFUSAL_FINISH_REASONS` | `SAFETY`, `RECITATION`, `BLOCKLIST`, `PROHIBITED_CONTENT`, `SPII`, `IMAGE_SAFETY`, `IMAGE_PROHIBITED_CONTENT`, `IMAGE_RECITATION` |

All `GEMINI_NAMED_ASPECT_RATIOS` keys start with `ASPECT_RATIO_`.

| Suffix | Value | Suffix | Value |
|---|---|---|---|
| `ONE_BY_ONE` | `1:1` | `NINE_BY_SIXTEEN` | `9:16` |
| `TWO_BY_THREE` | `2:3` | `SIXTEEN_BY_NINE` | `16:9` |
| `THREE_BY_TWO` | `3:2` | `TWENTY_ONE_BY_NINE` | `21:9` |
| `THREE_BY_FOUR` | `3:4` | `ONE_BY_EIGHT` | `1:8` |
| `FOUR_BY_THREE` | `4:3` | `EIGHT_BY_ONE` | `8:1` |
| `FOUR_BY_FIVE` | `4:5` | `ONE_BY_FOUR` | `1:4` |
| `FIVE_BY_FOUR` | `5:4` | `FOUR_BY_ONE` | `4:1` |

### readGeminiGenerateContentImageRequest(payload)

Follow this order and throw on the first error. Let GC denote `generationConfig`, IC denote `generationConfig.imageConfig`, and RF denote `generationConfig.responseFormat.image`. Treat missing or null path components as absent.

1. If `tools` has `length` greater than 0, raise input error `Image generation targets do not support Gemini tools.` with param `tools`.
2. `parseGeminiImageSizing`.
3. `parseGeminiBackground(IC.background)`.
4. `parseGeminiOutputFormat`.
5. If `GC.candidateCount` is present (including null) and is not a safe integer ≥1, raise `generationConfig.candidateCount must be a positive integer.` with param `generationConfig.candidateCount`.
6. Traverse `systemInstruction.parts` and then `contents`.

`parseGeminiImageSizing(payload)` returns optional `size` and `aspectRatio`.

- Read `imageSize` from IC, falling back to RF only for missing or null values. An empty string prevents fallback. Missing or blank trimmed values yield no size. A case-insensitive match for `auto` after trimming yields `"auto"`. A successful `parsePixelDimensions` parse yields `{raw, width, height}`. Values whose uppercase form occurs in `GEMINI_SYMBOLIC_IMAGE_SIZES` are accepted without producing a size. Otherwise raise input error `Unsupported generationConfig.imageConfig.imageSize '<original value>'.` with param `generationConfig.imageConfig.imageSize`.
- Apply the same fallback to `aspectRatio`. For nonempty values call `normalizeGeminiAspectRatio`.

`normalizeGeminiAspectRatio(aspectRatio)` trims and uppercases the input. `ASPECT_RATIO_UNSPECIFIED` yields no value. Use the label from the named table on a match. Otherwise remove a leading `ASPECT_RATIO_` (ASCII case-insensitive) and replace the first `_` with `:`. The label must parse with `parseAspectRatio` or raise input error `Unsupported generationConfig.imageConfig.aspectRatio '<original value>'.` with param `generationConfig.imageConfig.aspectRatio`. Membership in the supported list is optional. `1.91:1` is valid.

`parseGeminiBackground(raw)` returns `undefined` for missing input. Uppercase without trimming. Map `BACKGROUND_UNSPECIFIED` and `AUTO` to `auto` and `TRANSPARENT` and `OPAQUE` to their lowercase forms. Otherwise raise `Unsupported generationConfig.imageConfig.background '<raw>'.` with param `generationConfig.imageConfig.background`.

`parseGeminiOutputFormat(payload)`

- Read the format from `IC.imageOutputOptions.mimeType`, falling back to `RF.mimeType` if missing or null. Try `mimeToOutputFormat` first. For an unrecognized value, trim, lowercase, and check for `image_png`, `image_jpeg`, or `image_webp`. Otherwise raise `Unsupported Gemini image output mimeType '<original value>'.` with param `generationConfig.imageConfig.imageOutputOptions.mimeType`.
- A present `IC.imageOutputOptions.compressionQuality` must be a safe integer from 0 through 100. Null is invalid. Raise `generationConfig.imageConfig.imageOutputOptions.compressionQuality must be an integer between 0 and 100.` with that path as param.

For parts, `readPartKindOrThrow(part, param)` calls `geminiGenerateContentPartKind` and converts any thrown error to an input error with the same message. Skip parts with null kind or `thought === true`. Kind errors precede the thought check.

| Location | Kind | Handling |
|---|---|---|
| `systemInstruction`, param `systemInstruction` | `text` | Append to `promptSegments` |
| | Other | `Image generation targets do not support '<kind>' parts in systemInstruction.` |
| `contents`, param `contents` | `text` | Discard when `role` is `model`, otherwise append to `promptSegments` |
| | `inline_data` | If `mediaTypeEssence` is null or outside the image type, raise `Unsupported non-image inlineData MIME type '<original value>' for image generation.`. Otherwise use the essence as `mimeType` and append to `inputImages` regardless of role |
| | Other | `Image generation targets do not support '<kind>' parts.` |

The returned `request` has keys `operation`, `n`, `size`?, `aspectRatio`?, `background`?, `outputFormat`?, `outputCompression`?. With input images set `operation` to `edit`, otherwise `generate`. The default for `n` is 1. `promptSegments` and image data may be `LazyText` and retain their original references. The caller handles empty prompts.

## 5. Writing Gemini requests

`assertGeminiGenerateContentImageRequestCompatible(request)` raises input errors in order.

| Condition | Message | param |
|---|---|---|
| `hasMask` is true | `Gemini image targets do not support image edit masks.` | `mask` |
| `n > 1` | `Gemini image targets support n = 1 only; received n = <n>.` | `n` |
| `responseFormat` is `url` | `Gemini image targets do not support response_format 'url'; use 'b64_json'.` | `response_format` |

`writeGeminiGenerateContentImagePayload(request, prompt, resolvedImages)`

1. Run the checks above.
2. If the trimmed prompt is empty, raise `prompt must be a non-empty string.` with param `prompt`.
3. If `operation` is `edit` and there are no images, raise `Image edits require at least one input image.` with param `image`.
4. Return the following object.

```
{contents: [{role: "user", parts: [...{inlineData: {mimeType, data}}, {text: <trimmed prompt>}]}],
 generationConfig: {responseModalities: ["IMAGE"], imageConfig?: {aspectRatio?, background?, imageOutputOptions?: {mimeType?, compressionQuality?}}}}
```

Omit empty `imageOutputOptions` and `imageConfig`. Use the canonical label for `aspectRatio` or derive it from a non-auto size with `closestGeminiAspectRatioForDimensions` if absent. Omit `imageSize` and `candidateCount`. Any format allows `compressionQuality`.

`closestGeminiAspectRatioForDimensions(width, height)` computes `|ln((width/height)/ratio)|` for each candidate and chooses the minimum, breaking ties by list order.

`toGeminiBackground(background)` uppercases `auto`, `transparent`, and `opaque`.

## 6. Reading Gemini events

`readGeminiGenerateContentImageEvents(frames)` is a lazy async generator. It emits images only after reading the entire source.

1. Read one frame at a time. Stop reading at `done`. An error event (`isGeminiGenerateContentErrorEvent`) emits `{type:"error", error: geminiGenerateContentErrorFromEvent(event), status: googleRpcHttpStatusCode(error.code)}` and ends the stream, discarding all previously received images. Pass other events to the accumulator and propagate its errors directly.
2. For each candidate in `result()` in ascending index order, record any nonempty string `finishReason`. Skip parts with `thought === true`. For parts with `inlineData`, collect only those with an image essence and nonempty string `data`. Ignore the rest of those parts. For parts without inline data, record `text` in the text list if nonempty after trimming.
3. If images exist, emit image records in order, then compute usage and emit a usage record unless it is `undefined`. `finishReason` has no effect.
4. Otherwise emit one error record.

When there are no images, join the following details in order with `; ` and wrap them in ` (<details>)`. Omit the entire parenthetical when there are no details.

- Include `blockReason=<reason>` when `promptFeedback.blockReason` is a nonempty string.
- Include `finishReason=<comma-separated without spaces>` when at least one finishReason exists.
- For `text=<json>` join the texts with spaces, take the first 200 UTF-16 code units, then apply `JSON.stringify`. Truncation can leave a lone surrogate, emitted in the form `\ud83d`.

| Condition | `status` | `error` |
|---|---|---|
| A blockReason exists or any finishReason belongs to the policy set | 400 | `{message:"Gemini upstream refused image generation due to content policy<suffix>.", type:"invalid_request_error", code:"content_policy_violation"}` |
| Otherwise | 502 | `{message:"Gemini upstream did not return an image<suffix>.", type:"server_error", code:"bad_gateway"}` |

`sumModalityTokens(details, modality)` sums entries whose uppercased `modality` equals the target and whose `tokenCount` is a finite number. Missing details yield 0.

`canonicalUsageFromGemini(usage)` returns `undefined` for missing input. Read each count with `readFiniteJsonNumber` and treat unreadable counts as absent.

- hasInput holds when `promptTokenCount` or `toolUsePromptTokenCount` exists. Set `inputTokens` to their sum.
- hasOutput holds when `candidatesTokenCount` or `thoughtsTokenCount` exists. Set `outputTokens` to their sum.
- If neither holds and `totalTokenCount` is absent, return `undefined`. Otherwise always emit `totalTokens`, defaulting to input plus output.
- For a nonempty `promptTokensDetails` array, use `inputImageTokens = min(inputTokens, sum of IMAGE counts)` and assign the remainder to `inputTextTokens`.
- For a nonempty `candidatesTokensDetails` array, use `outputImageTokens = min(candidatesTokenCount or 0, sum of IMAGE counts)` and `outputTextTokens = outputTokens − outputImageTokens`, so thinking tokens count as text.
- Emit details only when the corresponding hasInput or hasOutput flag is true.

Keys follow the order in section 2.

## 7. Writing Gemini events

`writeGeminiGenerateContentImageEvents(records, {modelVersion})` buffers all images, ignores `partial-image`, and keeps the last usage record.

- On an error record immediately emit the `{error: geminiGenerateContentErrorFromIR(error, status)}` event followed by done. Stop reading the source and terminate.
- If the stream ends without images, emit an error event derived from `{message:"Image upstream response did not contain inline image data.", type:"server_error"}` and status 502, followed by done.
- Otherwise emit a single event `{modelVersion, candidates, usageMetadata?}` followed by done. Image i corresponds to `{index:i, content:{role:"model", parts:[{inlineData:{mimeType, data}}]}, finishReason:"STOP"}`.

`geminiUsageFromCanonical(usage)` emits keys in order `promptTokenCount`, `candidatesTokenCount`, `totalTokenCount`, `promptTokensDetails`, `candidatesTokensDetails` and returns `undefined` if no keys exist. `modalityDetailsFromCanonical(text, image)` emits positive counts only, in order `{modality:"TEXT", tokenCount}` then `{modality:"IMAGE", tokenCount}`, or `undefined` when neither exists.

## 8. Reading OpenAI requests

`readOpenAIImagesGenerationsRequest(payload)` is equivalent to `readOpenAIParams("generate", payload, {hasMask:false, allowStringCoercion:false})`.

`readOpenAIImagesEditsRequest(request)` checks `images`. If empty, raise input error `Image edits require at least one input image.` with param `image`. Otherwise call `readOpenAIParams("edit", request.parameters, {hasMask: mask present, allowStringCoercion:true})`. String coercion handles multipart form values.

Each reader uses the field as param. Missing values return `undefined` and null is an error.

| Symbol | Behavior | Error |
|---|---|---|
| `parseOptionalString(raw, field)` | String without trimming | `<field> must be a string.` |
| `parseOptionalInteger(raw, field, allowString)` | Safe integer. When strings are allowed, the trimmed string must match `/^-?\d+$/` and represent a safe integer | `<field> must be an integer.` |
| `parseOptionalBoolean(raw, field, allowString)` | Boolean. When strings are allowed, the trimmed lowercase value must be `true` or `false` | `<field> must be a boolean.` |

`parseBackground(raw)` accepts `auto`, `transparent`, or `opaque` after trimming and lowercasing. Otherwise raise `Unsupported background '<raw>'. Expected 'auto', 'transparent', or 'opaque'.` with param `background`.

`parseOutputFormat(raw)` tries `mimeToOutputFormat` first, then checks the trimmed lowercase value for `png`, `jpeg`, `jpg`, or `webp`. Otherwise raise `Unsupported output_format '<raw>'. Expected 'png', 'jpeg', or 'webp'.` with param `output_format`.

`readOpenAIParams(operation, params, options)` follows this exact order.

1. Require a string `prompt`. If missing or empty after trimming, raise `prompt must be a non-empty string.`.
2. Read `n` as an integer. For values below 1 raise `n must be a positive integer.`. Default to 1.
3. Trim and lowercase `response_format`. Accept `b64_json` or `url`, otherwise raise `Unsupported response_format '<original value>'.`.
4. Read `stream` as a boolean, default false.
5. Ignore `size` if empty after trimming. Case-insensitive `auto` yields `"auto"`. Otherwise require `parsePixelDimensions` to succeed or raise `Unsupported image size '<original value>'. Expected 'auto' or '<width>x<height>'.` (the text `<width>x<height>` is literal).
6. `background`.
7. `output_format`.
8. Read `output_compression` as an integer. Outside 0–100 raise `output_compression must be an integer between 0 and 100.`.
9. Read `quality` as a string. Treat a trimmed lowercase value of `auto` as absent. Otherwise use the trimmed value, preserving empty strings.

Each error uses the corresponding field name as param. The `request` key order is `operation`, `hasMask`?, `n`, `size`?, `background`?, `outputFormat`?, `outputCompression`?, `responseFormat`?. The `echo` key order is `background`? (omit `auto`), `outputFormat`?, `size`? (original trimmed text, omit `auto`), `quality`?. Ignore other parameters.

## 9. Writing OpenAI requests

`OPENAI_STANDARD_SIZES` contains `1024x1024`, `1536x1024`, and `1024x1536`. `openAIStandardSizeForDimensions(width, height)` returns `1024x1024` for equal dimensions, `1536x1024` for width greater than height, and `1024x1536` otherwise.

`resolveOpenAISizeFromCanonical(request)` preserves `auto` for an explicit auto size. If `raw` exactly matches a standard size (case-sensitive), use raw. Otherwise map by dimensions. Without size, map by aspectRatio. If both are missing return `undefined`.

`sharedOpenAIImageParameters(request, prompt)` returns `{prompt, n, size?, background?, output_format?, output_compression?}`. The prompt passes through without trimming or validation. Emit `output_compression` only when `outputFormat` is `jpeg` or `webp`, silently dropping it otherwise. Ignore `hasMask` and `responseFormat`.

`writeOpenAIImagesGenerationsPayload(request, prompt)` returns the object above. `writeOpenAIImagesEditsRequest(request, prompt, uploadedImages)` returns `{images: [{type:"upload", file}], parameters: <object above>}` without `mask`.

## 10. OpenAI events

### openAIImagesResultToProtocolFrames(result, operation)

Convert a non-streaming result to events. Treat non-array `data` as empty. Collect nonempty string `b64_json` values and return null if none exist. Emit one event frame per image followed by a done frame. Event keys in order are `type` (`image_generation.completed` or `image_edit.completed` for edits), `b64_json`, `created_at` (the result’s original `created`, preserving its raw token and omitted when missing because its value is undefined), `background`?, `output_format`?, `size`?, `quality`? (emit when present, including null), and `usage`? (last image only).

### readOpenAIImagesEvents(frames)

Process frames individually and emit as they arrive.

1. Stop reading at `done`.
2. For `isOpenAIImagesErrorEvent` emit `{type:"error", error: openaiChatCompletionsErrorFromEvent(event)}` without status and terminate.
3. For a partial event with nonempty string `b64_json` emit `partial-image`. Set `index` to the safe integer from `partial_image_index` or 0 if unreadable.
4. For a completed event with nonempty string `b64_json` emit `image`. Replace current usage when `usage` is a JSON object and `canonicalUsageFromOpenAI` returns a value other than `undefined`.
5. Ignore other events.

Set image `mimeType` to `outputFormatToMime(output_format)` or `image/png` for a non-string output format.

At the end, if no `image` was ever emitted, emit `{type:"error", status:502, error:{message:"Image upstream stream ended without a completed image.", type:"server_error", code:"bad_gateway"}}`. Otherwise emit a usage record if available.

`canonicalUsageFromOpenAI(usage)` uses `readFiniteJsonNumber` to read `input_tokens`, `output_tokens`, `total_tokens`, `input_tokens_details.{text_tokens, image_tokens}`, and `output_tokens_details.{text_tokens, image_tokens}`. Omit unreadable fields and return `undefined` if all are absent.

### writeOpenAIImagesEvents(records, {operation, echo?, created?})

`created` defaults to the current Unix time in seconds rounded down at the first pull. Event names start with `image_generation` or `image_edit` for edits.

- For `partial-image` immediately emit `{type:"<prefix>.partial_image", partial_image_index, b64_json, created_at, background?, output_format?, size?, quality?}`.
- Buffer `image` and `usage`, retaining the last usage record.
- For `error` emit `{type:"error", error: openaiChatCompletionsErrorFromIR(error)}` followed by done and stop reading the source. Discard buffered images and ignore status.
- If the stream ends without images, emit `{type:"error", error:{message:"Translated image result did not contain inline image data.", type:"server_error", code:"bad_gateway"}}` followed by done.
- Otherwise emit `{type:"<prefix>.completed", b64_json, created_at, background?, output_format?, size?, quality?, usage?}` for each image, including usage only on the last. Then emit done.

Set `output_format` to `mimeToOutputFormat(image.mimeType)`. For an unrecognized value use `echo.outputFormat` or omit the field if unavailable. The other three fields come from echo.

`openAIUsageFromCanonical(usage)` uses key order `input_tokens`?, `output_tokens`?, `total_tokens`?, `input_tokens_details`?, `output_tokens_details`?. If either text or image detail exists emit `{text_tokens, image_tokens}` with 0 for the missing count. Return `undefined` if there are no keys.

## 11. Error bodies

| Function | Behavior |
|---|---|
| `readGeminiGenerateContentImageError(body)` | Equivalent to `readGeminiGenerateContentErrorBody` |
| `writeGeminiGenerateContentImageError(error, status)` | Let r be `geminiGenerateContentErrorFromIR(error, status)` and return `{status: r.code, body: {error: r}}` |
| `readOpenAIImagesError(body)` | Equivalent to `readOpenAIChatCompletionsErrorBody` |
| `writeOpenAIImagesError(error, status)` | `{status, body: {error: openaiChatCompletionsErrorFromIR(error)}}` |

## 12. routes.ts and index.ts

`geminiToOpenAIError` combines `readGeminiGenerateContentImageError` with `writeOpenAIImagesError`. `openAIToGeminiError` combines `readOpenAIImagesError` with `writeGeminiGenerateContentImageError`. Both use `composeImageErrorTranslator`.

| Function | Behavior |
|---|---|
| `parseGeminiGenerateContentImageRequest(payload)` | Read a Gemini request and return `{type:"ok", value}` or an input error |
| `parseOpenAIImagesEditsForGeminiGenerateContent(request)` | Read an edits request and immediately run the compatibility checks in section 5 so the caller can reject it before loading images |
| `routeOpenAIImagesGenerationsViaGeminiGenerateContent(payload, {created?}?)` | Read and write without images, returning a trip or an input error |
| `routeOpenAIImagesEditsViaGeminiGenerateContent(parsed, resolvedImages, {created?}?)` | Write using the parsed request and loaded images, returning a trip or an input error |
| `routeCanonicalImageViaOpenAIImagesGenerations(request, prompt, {modelVersion})` | Always return a trip |
| `routeCanonicalImageViaOpenAIImagesEdits(request, prompt, uploadedImages, {modelVersion})` | Always return a trip |

A trip is `{type:"trip", target, error, events}`. For the first two routes, `error` is `geminiToOpenAIError` and `events(frames)` pipes `readGeminiGenerateContentImageEvents` into `writeOpenAIImagesEvents` with operations `generate` and `edit` respectively, passing `echo` and `created`. For the last two routes, `error` is `openAIToGeminiError` and `events` pipes `readOpenAIImagesEvents` into `writeGeminiGenerateContentImageEvents`.

`events` is lazy. The source iterator closes when the consumer stops early, an error record occurs, or `done` arrives. Source exceptions propagate unchanged without producing error records.

`index.ts` exports types `CanonicalInlineImage` and `ParsedOpenAIImagesRequest`, function `openAIImagesResultToProtocolFrames`, and the six functions in the table above.

## 13. Unvalidated input

Gemini payloads bypass schema validation. Type mismatches throw V8 `TypeError` exceptions that propagate directly without conversion to input errors.

| Input | Message |
|---|---|
| Null payload | `Cannot read properties of null (reading 'tools')` |
| Non-string `imageSize` other than null | `imageSize.trim is not a function` |
| Non-string `aspectRatio` other than null | `rawRatio.trim is not a function` |
| Null `background` | `Cannot read properties of null (reading 'toUpperCase')` |
| Other non-string `background` | `raw.toUpperCase is not a function` |
| Non-string output `mimeType` other than null | `header.charCodeAt is not a function` |
| `contents` or `parts` is an object | `object is not iterable (cannot read property Symbol(Symbol.iterator))` |
| `contents` or `parts` is a number n | `number <n> is not iterable (cannot read property Symbol(Symbol.iterator))` |
| A null entry in `contents` | `Cannot read properties of null (reading 'role')` |
| Null `inlineData` in contents | `Cannot read properties of null (reading 'mimeType')` |

A null part is exceptional because the error occurs inside `readPartKindOrThrow` and becomes the input error `Cannot read properties of null (reading 'text')`. A string part enumerates its indices, yielding `Gemini generateContent part has no recognized content. Keys present: 0, 1, 2.`. Strings are iterable, so `contents:"ab"` is treated as two entries without `parts` and succeeds. A string `systemInstruction` lacks `parts` and is ignored.

In response events, null `inlineData` throws `Cannot read properties of null (reading 'mimeType')`. Null `usageMetadata` throws `Cannot read properties of null (reading 'promptTokenCount')` after image records have already been emitted. A null details entry throws `Cannot read properties of null (reading 'tokenCount')`. For `openAIImagesResultToProtocolFrames` a null data entry throws `Cannot read properties of null (reading 'b64_json')`.

## 14. Vectors and platform behavior

Directory `internal/translate/images/testdata/vectors/` contains one file per symbol. The following markers supplement those in `README.md`.

| Marker | Meaning |
|---|---|
| `{"$lazyText":[chunk,…]}` | `LazyText` as in `libs-protocols-misc.md` section 1 |
| In `args`, `{"$stream":[…], "$error"?}` | Async iterable input. `$error` means throw the error after yielding all elements |
| `pulled` | Number of elements pulled from the source |
| `pulledAt[i]` | Number of elements pulled by the time result i is emitted, used to check laziness and buffering |
| `closed` | The source iterator has finished or been closed |
| `error.failure` | The `TranslateInputException` field `failure` |

In route vectors, `result` is `{type:"trip", target}` or an input error. Each `events[]` entry contains independent frames and their output. Each `errors[]` entry is `{status, body, result}`. A `result` of `{"$undefined":true}` means the translator returned `undefined`. Generation fixes the current time at 1700000000999 milliseconds.

Required JavaScript behavior includes `trim`, full Unicode case conversion, ASCII `\d`, number-to-string conversion, `Math.log`, UTF-16 `slice`, lone surrogate escaping by `JSON.stringify`, and async generator close propagation.
