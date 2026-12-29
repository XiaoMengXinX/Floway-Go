# libs/protocols/src/gemini-generate-content behavior specification

The Go package is `internal/protocols/geminigeneratecontent`. For SSE grammar, `StreamResult`, `ProtocolStreamError`, frame types, `captureExtras`, and the vector extension format, see `libs-protocols-common.md`.

## Dependencies

| Source | Symbols |
|---|---|
| `common` | `decodeTargetStreamFrames`, `streamOk`, `captureExtras`, `sseFrame`, `sseRawFrame`, `isImageMediaType`, `mediaTypeEssence` and types `GoogleRpcErrorResponse`, `BufferedHttpBody`, `DecodedProtocolError`, `ProtocolFrame` |
| `libs/json/shared` | `isJsonObject`, `isJsonNumber`, `requireFiniteJsonNumber`, `requireNonNegativeSafeJsonInteger` and types `MaybeRaw`, `TextValue` |

`requireNonNegativeSafeJsonInteger(value, label)` returns a regular Number and throws `RangeError` with message `<label> must be a non-negative safe integer: <description>` on failure. For `requireFiniteJsonNumber(value, label)` the failure message is `<label> must be a finite number: <description>`. Describe raw numbers using their original text and other objects as `[object Object]` or `[object Array]`. For remaining values use JavaScript `String()`, for example `null`, `undefined`, `-1`. Strings never count as numbers. Describe them by their contents without quotes.

## error.ts

| Symbol | Behavior |
|---|---|
| `isGeminiGenerateContentErrorEvent(event)` | `error` exists and is a JSON object. `error: null`, strings, and Arrays do not qualify as error events. Fields inside `error` are unchecked |
| `isGeminiGenerateContentErrorResponse(value)`, local | Both value and `error` are JSON objects, `error.code` is a Number or raw number, and `error.message` and `error.status` are strings (possibly empty) |
| `decodeGeminiGenerateContentError(body)` | Return null unless `kind` is `json`. For an Array of length exactly one, unwrap one level and use its element. Otherwise use value itself. If the preceding rule holds, return `{error: that object}`, preserving object identity and leaving `code` unchanged. Otherwise return null |

Non-2xx responses from `:streamGenerateContent` wrap errors in single-element Arrays, hence the unwrapping.

## field-keys.ts

| Constant | Members |
|---|---|
| `GEMINI_GENERATE_CONTENT_RESULT_KEYS` | `candidates`, `modelVersion`, `responseId`, `turnToken`, `usageMetadata` |
| `GEMINI_GENERATE_CONTENT_CANDIDATE_KEYS` | `index`, `content`, `finishReason`, `finishMessage`, `safetyRatings`, `logprobsResult` |

These two sets identify fields with special handling during reassembly. All other fields accumulate as extras, including declared fields such as `promptFeedback`, `modelStatus`, `citationMetadata`, `tokenCount`, `groundingMetadata`. Other modules also use both sets.

## modality.ts

| Symbol | Behavior |
|---|---|
| `geminiGenerateContentWantsImageOutput(payload)` | `generationConfig.responseModalities` contains a string whose Unicode uppercase form equals `IMAGE` exactly. Skip trimming and ignore non-string elements. Return false if any level is missing or null. U+0131 uppercases to `I`, so `ımage` also matches |
| `hasGeminiGenerateContentInlineInputImages(payload)` | Any part of any content qualifies if `thought` is not exactly true, `inlineData` exists, and its `mimeType` has an image media type essence. Treat missing or null `contents` and `parts` as empty. Inspect only `inlineData` and ignore `fileData` |

`inlineData: null` counts as present and throws `TypeError`. See “Invalid shapes”.

## part.ts

`GEMINI_GENERATE_CONTENT_PART_FIELD_TO_KIND` (local) is defined in the order below. `GEMINI_GENERATE_CONTENT_PART_DATA_FIELDS` (local) lists its keys in the same order.

| field | kind |
|---|---|
| `text` | `text` |
| `inlineData` | `inline_data` |
| `functionCall` | `function_call` |
| `functionResponse` | `function_response` |
| `fileData` | `file_data` |
| `executableCode` | `executable_code` |
| `codeExecutionResult` | `code_execution_result` |
| `toolCall` | `tool_call` |
| `toolResponse` | `tool_response` |

A field is present if its value differs from `undefined`. Null and empty strings count as present.

- `hasGeminiGenerateContentPartData(part)`: At least one data field is present.
- `geminiGenerateContentPartKind(part)`:
  - Exactly one: Return its kind.
  - Multiple: Throw `Error` with message `Gemini generateContent part sets conflicting content fields: <fields>.`, joining fields in table order with `, `.
  - None, but `thoughtSignature` is present (even null): Return null for a signature-only part.
  - Neither: Throw `Error` with message `Gemini generateContent part has no recognized content. Keys present: <keys>.`, joining the part's own keys in enumeration order with `, `. Use `(none)` when there are no keys.

## stream.ts

`DecodeGeminiGenerateContentStreamOptions` contains only optional `signal`.

`decodeGeminiGenerateContentStream(frames, options?)` decodes with `decodeTargetStreamFrames` using `protocol: "Gemini generateContent"`, `onRawFrame: true`, and the supplied signal, without `malformedJsonEventName`.

| Decoding result | Behavior |
|---|---|
| Failure | Yield it and terminate |
| `done` | Terminate without yielding |
| `sse-json` or `sse-raw` | Yield `{ok: true, value: data}`. Terminate if `isGeminiGenerateContentTerminalEvent` is true |

`finishReason` leaves the stream open because more candidates or `usageMetadata` may follow. Normal EOF is possible without an upstream `[DONE]`. The completeness check belongs to to-result.ts. Early termination closes the source and stops reading.

Example error message: `Malformed upstream Gemini generateContent SSE JSON: {broken`.

## to-result.ts

| Symbol | Behavior |
|---|---|
| `GEMINI_GENERATE_CONTENT_MISSING_TERMINAL_MESSAGE` | `Gemini generateContent stream ended without a terminal event.` |
| `isGeminiGenerateContentPromptBlockReason(reason)` | A string other than the empty string, `BLOCK_REASON_UNSPECIFIED`, or `BLOCKED_REASON_UNSPECIFIED` |
| `isGeminiGenerateContentTerminalEvent(event)` | An error event or an event whose `promptFeedback.blockReason` satisfies the preceding rule. Null `promptFeedback` returns false. `finishReason` does not qualify |

### createGeminiGenerateContentCandidateCompletion()

Returns an independent state object with two sets of indices, observed and finished.

- `observe(event)`: Leave state unchanged if the event lacks the `candidates` key or its value is null. Otherwise process candidates in order. Default a missing index to 0 and validate a present index with `requireNonNegativeSafeJsonInteger` using label `Gemini candidate index`. Add the index to observed. If `finishReason` is terminal, also add it to finished. Earlier candidates remain in effect on validation failure.
- `isComplete()`: True when observed is nonempty and every observed index is in finished. Entries remain in finished permanently. A new unfinished index makes the result false again.

### collectGeminiGenerateContentProtocolEventsToResult(frames)

`geminiGenerateContentEventsUntilTerminal` (local) works with the reassembler, processing each frame as follows:

1. `done`: Stop reading and check completeness.
2. `event`: First pass the event to the reassembler's `accept`, then check whether it is terminal. If so, stop reading and return the result directly, skipping the completeness check. Otherwise pass it to the completion tracker's `observe`.

An error event throws in `accept`, so the caller receives an exception. At source end or after `done`, incomplete state throws `Error` with the missing terminal constant as its message. Zero candidates also counts as incomplete. A prompt block still returns partial results if unfinished candidates preceded it. Any early stop or failure closes the source. Source exceptions propagate unchanged.

## reassemble.ts

| Symbol | Behavior |
|---|---|
| `isGeminiGenerateContentTerminalFinishReason(reason)` | A string other than the empty string or `FINISH_REASON_UNSPECIFIED`. Unknown values count as terminal |
| `isMergeableTextPart(part)`, local | `text` is a string and the only allowed own keys are `text` and `thought` with value exactly false |

### appendGeminiGenerateContentPart(parts, part)

If the last and incoming parts both satisfy `isMergeableTextPart`, append the incoming text to the last part in place, leaving other fields unchanged. Otherwise append a shallow copy of the incoming part. Return the resulting content index, equal to the final length minus one.

Text parts with `thought: true` remain separate, one entry per chunk. Parts carrying `thoughtSignature` (even null) stay separate from both neighbors. When merging into a part without `thought`, the incoming `thought: false` is lost. Conversely, an existing `thought: false` stays in place.

### mergeGeminiGenerateContentLogprobsResult(earlier, later)

If later is `undefined`, return earlier itself without validation. Otherwise return a new object with keys in this order:

| Key | Inclusion condition | Value |
|---|---|---|
| `chosenCandidates` | Either side has the key | Concatenate earlier then later, treating null as empty |
| `topCandidates` | Same as above | Same as above |
| `logProbabilitySum` | Either side is present and non-null | Sum both sides, counting missing or null as 0 |

Use IEEE-754 addition, validating earlier before later with label `Gemini logprobsResult.logProbabilitySum`. The result is a regular Number and loses the original raw number spelling, for example `1.50` becomes `1.5`. Discard other fields. Apply the same process even with only one side.

### createGeminiGenerateContentEventAccumulator()

Returns `GeminiGenerateContentEventAccumulator` containing `accept(event)`, `candidate(index)`, `result()`.

`CandidateAccumulator` holds a `candidate` object (initially just `index`), optional `content`, and `extras`. The accumulator also holds a result fields object and result extras.

`accept(event)`:

1. Error event: Throw `Error` with message `<error.status>: <error.message>` and the full event as cause. State stays unchanged. Missing status or message renders as `undefined`. A raw number throws `TypeError`.
2. Process each entry of `candidates` in order, treating missing or null as empty:
   1. Default a missing index to 0. Validate a present index with label `Gemini candidate index`. Find or create state by index.
   2. When `content` is present, create `{parts: []}` on first use. Overwrite `role` when present (even null). Add each entry of `parts` using `appendGeminiGenerateContentPart`. Discard other content fields.
   3. Copy fields other than `content`, `finishReason`, `logprobsResult` directly over the candidate, including null and `index`. The output therefore keeps the most recent index spelling, for example `1e0`.
   4. Merge `logprobsResult` as described above. Write the result only if it differs from `undefined`.
   5. When `finishReason` is present, write it if the new value is terminal or the current value is nonterminal. Later terminal values supersede earlier ones. Nonterminal values (including null and empty strings) can replace only nonterminal values.
   6. Use `GEMINI_GENERATE_CONTENT_CANDIDATE_KEYS` as the known keys and accumulate remaining fields with `captureExtras`.
3. Copy event fields except `candidates` over the result fields, including nulls.
4. Accumulate result extras using `GEMINI_GENERATE_CONTENT_RESULT_KEYS` as the known keys.

A failure midway retains earlier candidates and completed steps for the current candidate. Steps 3 and 4 are skipped.

`candidate(index)` returns the result of `finalizeCandidate` (local) or `undefined` if absent. `finalizeCandidate` overlays extras onto the candidate and returns that object. `result()` copies result fields into a new object, sets `candidates` in ascending index order if any candidates exist, then overlays result extras. With zero candidates, omit the `candidates` key.

The resulting merge semantics are:

| Field | Result across chunks |
|---|---|
| `modelVersion`, `responseId`, `turnToken`, `usageMetadata`, `finishMessage`, `safetyRatings` | Last received value, including null. Replace `usageMetadata` as a whole without merging individual fields |
| Other fields | `captureExtras` rules: concatenate strings, shallow-merge objects, and preserve existing non-null values on incoming null |
| Unknown fields received only as null | Keep null, for example `error: null` |

Key order: A candidate starts with `index`, then keys in first-write order. Within a chunk write `content`, ordinary fields (wire order), `logprobsResult`, `finishReason`. Content uses `parts`, `role`. Result fields follow first arrival order with `candidates` last.

Returned objects reference live internal state. Subsequent `accept` calls change previously returned candidates, content, and parts. Callers needing stable snapshots should copy or serialize immediately after reading. Part objects are shallow copies sharing nested values with the event.

An own key named `__proto__` is lost at the top level of both candidate and result.

### reassembleGeminiGenerateContentEvents(events)

Call `accept` for each event and finally return `result()`. Skip completeness checks. Empty input returns `{}`. Close the source on failure.

## to-sse.ts

`geminiGenerateContentProtocolFrameToSSEFrame(frame)`: `done` returns null. Otherwise serialize the event as compact JSON. Return `sseRawFrame` for error events and `sseFrame` without an event name for other events. After `serializeSseFrame` the raw frame has no newline, matching upstreams that write bare JSON errors at stream end.

## Invalid shapes

The following inputs violate the declared types and cause the reference implementation to fail with V8 `TypeError`:

| Input | Message |
|---|---|
| `accept(null)` | `Cannot use 'in' operator to search for 'error' in null` |
| During `accept`, `error.status` or `error.message` is a raw number | `Cannot convert object to primitive value` |
| Null candidate | `Cannot read properties of null (reading 'index')` |
| `content: null` | `Cannot read properties of null (reading 'role')` |
| During `accept`, `parts` contains null and the previous part satisfies `isMergeableTextPart` | `Cannot read properties of null (reading 'text')` |
| `logprobsResult: null` | `Cannot read properties of null (reading 'chosenCandidates')` |
| Null part during input image detection | `Cannot read properties of null (reading 'thought')` |
| `inlineData: null` during input image detection | `Cannot read properties of null (reading 'mimeType')` |
| `inlineData.mimeType` is a number | `header.charCodeAt is not a function` |

The `accept` cases above also retain state from before the failure. If the previous part is absent or cannot merge, a null part appends as `{}` without error.

## Wire types (index.ts)

Notation: `?` marks optional fields. `T` denotes `TextValue`, which can be a string or `LazyText` on requests. `num` means Number or raw number. `dur`, `time`, `int64` are wire values represented as strings. All enums accept unknown strings.

### Request

| Type | Fields |
|---|---|
| `GeminiGenerateContentPayload` | `contents: Content[]`, `systemInstruction?: Content`, `tools?: ToolGroup[]`, `toolConfig?`, `generationConfig?`, `safetySettings?: {category, threshold}[]`, `cachedContent?: string`, `serviceTier?: string`, `labels?: map<string>`, `store?: bool` |
| `GeminiCountTokensPayload` | `contents?: Content[]`, `generateContentRequest?: Payload plus model: string` |
| `GeminiGenerateContentContent` | `role?: user / model / other`, `parts?: Part[]` |
| `GeminiGenerateContentToolConfig` | `functionCallingConfig?: {mode?, allowedFunctionNames?: string[]}`, `retrievalConfig?: {latLng?: {latitude?: num, longitude?: num}, languageCode?}`, `includeServerSideToolInvocations?: bool` |
| function calling `mode` | `MODE_UNSPECIFIED`, `AUTO`, `NONE`, `ANY`, `VALIDATED` |
| `GeminiGenerateContentThinkingConfig` | `thinkingBudget?: num`, `thinkingLevel?`, `includeThoughts?: bool` |
| `thinkingLevel` | `THINKING_LEVEL_UNSPECIFIED`, `MINIMAL`, `LOW`, `MEDIUM`, `HIGH`, `XHIGH`, `EXTRA_HIGH`, `MAX` |

`GeminiGenerateContentPart` consists of metadata and at most one data field. A part without data fields is valid, for example one containing only `thoughtSignature`.

| Part metadata | Type |
|---|---|
| `thought?` | bool |
| `thoughtSignature?` | string |
| `videoMetadata?` | `{startOffset?: dur, endOffset?: dur, fps?: num}` |
| `partMetadata?` | object |
| `mediaResolution?` | `{level?: string}` |
| `mediaProcessing?` | string |
| `speechMetadata?` | `{speaker?, style?}` |
| `audioTranscription?` | `{text, speakerLabel?, words?: {word, startOffset?, endOffset?}[]}` |

| Part data field | Type |
|---|---|
| `text` | T |
| `inlineData` | `{mimeType: string, data: T, displayName?}` with base64 data |
| `fileData` | `{fileUri: T, mimeType?, displayName?}` |
| `functionCall` | `{name, args?: object, id?}` |
| `functionResponse` | `{name, response: object, id?, parts?: {inlineData: {mimeType, data: T, displayName?}}[], willContinue?: bool, scheduling?}` |
| `executableCode` | `{language, code, id?}` |
| `codeExecutionResult` | `{outcome, output?, id?}` |
| `toolCall` | `{toolType, id?, toolName?, args?: object}` |
| `toolResponse` | `{toolType, id?, response?: object}` |

`GeminiGenerateContentGenerationConfig`, all fields optional:

| Field | Type |
|---|---|
| `temperature`, `topP`, `topK`, `maxOutputTokens`, `candidateCount`, `presencePenalty`, `frequencyPenalty`, `seed`, `logprobs` | num |
| `stopSequences`, `responseModalities` | string[] |
| `responseMimeType`, `mediaResolution` | string |
| `responseLogprobs`, `enableAffectiveDialog`, `enableEnhancedCivicAnswers` | bool |
| `responseSchema` | Schema |
| `responseJsonSchema` | Arbitrary JSON |
| `thinkingConfig` | ThinkingConfig |
| `imageConfig` | `{aspectRatio?, imageSize?, background?, imageOutputOptions?: {mimeType?, compressionQuality?: num}}` |
| `speechConfig` | `{languageCode?, voiceConfig?: Voice, multiSpeakerVoiceConfig?: {speakerVoiceConfigs: {speaker, voiceConfig: Voice}[]}}` where Voice is `{voice?, prebuiltVoiceConfig?: {voiceName?}}` |
| `translationConfig` | `{targetLanguageCode, echoTargetLanguage?: bool}` |
| `audioTranscriptionConfig` | `{languageCodes?: string[], adaptationPhrases?: string[], customVocabulary?: string[], wordTimestamp?: bool, diarization?: bool, mode?, languageHints?: {languageCodes: string[]}, languageAuto?: {}}` |
| `responseFormat` | `{text?: {mimeType?, schema?: any}, image?: {mimeType?, delivery?, aspectRatio?, imageSize?}, audio?: {mimeType?, sampleRate?: num, bitRate?: num, delivery?}}` |

`GeminiGenerateContentSchema`: `type: string` is required. Optional fields: `format`, `title`, `description`, `pattern` are strings, `nullable` is bool, `enum`, `required`, `propertyOrdering` are string[], `properties` is a Schema map, `items` is Schema, `anyOf` is Schema[], `minimum`, `maximum` are num, `default`, `example` accept arbitrary values, and `minItems`, `maxItems`, `minLength`, `maxLength`, `minProperties`, `maxProperties` are int64 strings.

`GeminiGenerateContentToolGroup`, each key optional. A group may contain several:

| Key | Type |
|---|---|
| `functionDeclarations` | `{name, description?, parameters?: Schema, parametersJsonSchema?: any, response?: Schema, responseJsonSchema?: any, behavior?}[]` |
| `googleSearch` | `{timeRangeFilter?: {startTime?: time, endTime?: time}, searchTypes?: {imageSearch?: {}, webSearch?: {}}, excludeDomains?: string[]}` |
| `googleSearchRetrieval` | `{dynamicRetrievalConfig?: {mode?, dynamicThreshold?: num}}` |
| `codeExecution`, `urlContext` | `{}` |
| `computerUse` | `{environment, excludedPredefinedFunctions?: string[], disabledSafetyPolicies?: string[], enablePromptInjectionDetection?: bool}` |
| `fileSearch` | `{fileSearchStoreNames: string[], topK?: num, metadataFilter?}` |
| `mcpServers` | `{name?, streamableHttpTransport?: {url?, headers?: map<string>, timeout?: dur, sseReadTimeout?: dur, terminateOnClose?: bool}}[]` |
| `googleMaps` | `{enableWidget?: bool}` |

### Response

`GeminiGenerateContentStreamEvent` is `GeminiGenerateContentResult` or `GoogleRpcErrorResponse`.

| Type | Fields, all optional |
|---|---|
| `GeminiGenerateContentResult` | `candidates: Candidate[]`, `usageMetadata`, `modelVersion`, `responseId`, `turnToken`, `promptFeedback: {blockReason?, blockReasonMessage?, safetyRatings?}`, `modelStatus: {retirementTime?: time, message?, modelStage?}` |
| `GeminiGenerateContentCandidate` | `index: num` (may be omitted on the wire when zero), `content`, `finishReason`, `finishMessage`, `safetyRatings: SafetyRating[]`, `tokenCount: num`, `avgLogprobs: num`, `citationMetadata: {citationSources?: {startIndex?: num, endIndex?: num, uri?, license?}[]}`, `logprobsResult`, `groundingMetadata`, `groundingAttributions`, `urlContextMetadata: {urlMetadata?: {retrievedUrl?, urlRetrievalStatus?}[]}` |
| `logprobsResult` | `chosenCandidates: LP[]`, `topCandidates: {candidates?: LP[]}[]`, `logProbabilitySum: num` where LP is `{token?, tokenId?: num, logProbability?: num}` |
| `groundingAttributions[]` | `sourceId: {groundingPassage?: {passageId?, partIndex?: num}, semanticRetrieverChunk?: {source?, chunk?}}`, `content: Content` |
| `GeminiGenerateContentUsageMetadata` | num: `promptTokenCount`, `candidatesTokenCount`, `totalTokenCount`, `cachedContentTokenCount`, `thoughtsTokenCount`, `toolUsePromptTokenCount`, `{modality?, tokenCount?: num}[]`: `promptTokensDetails`, `cacheTokensDetails`, `candidatesTokensDetails`, `toolUsePromptTokensDetails`, string: `serviceTier` |
| `GeminiGenerateContentGroundingMetadata` | `webSearchQueries: string[]`, `imageSearchQueries: string[]`, `searchEntryPoint: {renderedContent?, sdkBlob?}`, `groundingChunks`, `groundingSupports`, `retrievalMetadata: {googleSearchDynamicRetrievalScore?: num}`, `googleMapsWidgetContextToken` |
| `groundingSupports[]` | `groundingChunkIndices: num[]`, `confidenceScores: num[]`, `renderedParts: num[]`, `segment: {partIndex?: num, startIndex?: num, endIndex?: num, text?}` |
| `groundingChunks[].web` | `uri`, `title`, `domain` |
| `groundingChunks[].retrievedContext` | `uri`, `title`, `text`, `fileSearchStore`, `mediaId`, `pageNumber: num`, `customMetadata: {key?, stringValue?, numericValue?: num, stringListValue?: {values?: string[]}}[]` |
| `groundingChunks[].maps` | `uri`, `title`, `text`, `placeId`, `placeAnswerSources: {reviewSnippets?: {reviewId?, title?, googleMapsUri?}[]}` |
| `groundingChunks[].image` | `imageUri`, `sourceUri`, `domain`, `title` |

`SafetyRating` is `{category, probability, blocked?: bool}` with the first two fields required. `GeminiGenerateContentCountTokensResult` requires `totalTokens: num`, allows optional `cachedContentTokenCount?: num`, `promptTokensDetails?`, `cacheTokensDetails?`, and is open to other fields.

Known `finishReason` values: `FINISH_REASON_UNSPECIFIED`, `STOP`, `MAX_TOKENS`, `SAFETY`, `RECITATION`, `LANGUAGE`, `OTHER`, `BLOCKLIST`, `PROHIBITED_CONTENT`, `SPII`, `MALFORMED_FUNCTION_CALL`, `IMAGE_SAFETY`, `IMAGE_PROHIBITED_CONTENT`, `IMAGE_OTHER`, `NO_IMAGE`, `IMAGE_RECITATION`, `UNEXPECTED_TOOL_CALL`, `TOO_MANY_TOOL_CALLS`, `MISSING_THOUGHT_SIGNATURE`, `MALFORMED_RESPONSE`, `ESCALATION`, `PUP_LIMITED_DISABLED`.

`labels`, `googleSearch.excludeDomains`, `groundingChunks[].web.domain` are extensions shared with Vertex AI. The rest follow the Developer API v1beta wire format.
