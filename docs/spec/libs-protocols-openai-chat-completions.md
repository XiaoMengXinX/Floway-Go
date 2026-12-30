# libs/protocols/openai-chat-completions

For the vector scenario format, `num`, open enums, error message extraction, shared stream decoding behavior, string concatenation and SSE serialization, see sections 1 and 2 of `libs-protocols-misc.md`. Vectors live in `internal/protocols/openaichatcompletions/testdata/vectors/`.

Dependencies from `common` include `captureExtras`, `decodeTargetStreamFrames`, `abortedProtocolStreamError`, `streamOk`, `streamErr`, `openaiErrorPayloadMessage`, `isOpenAIUsageOnlyEventShape` and `sseFrame`. Dependencies from `json-shared` include `isJsonNumber`, `isJsonObject`, `jsonNumberText`, `readFiniteJsonNumber`, `readSafeJsonInteger` and `requireNonNegativeSafeJsonInteger`.

## 1. errors.ts

| Symbol | Behavior |
|---|---|
| `openaiChatCompletionsErrorPayloadMessage(value)` | Equivalent to `openaiErrorPayloadMessage(value)` |
| `isOpenAIChatCompletionsErrorEvent(event)` | True if the preceding function returns a non-null value |

## 2. history.ts

`toOpenAIChatCompletionsInputAssistantMessage(outputTurn)` converts an output message into an assistant message for replay on the next turn. It returns a new object and leaves the input unchanged.

- Copy all fields except `audio` in order.
- If the input has its own `audio` key, append `audio` last. Preserve null. Otherwise keep only `{id}` and discard `data`, `expires_at` and `transcript`. A missing `audio.id` yields an empty object.
- Omit `audio` if absent.

## 3. stream.ts

`decodeOpenAIChatCompletionsStream(frames, {signal?, expectedChoices = 1})`

1. Yield an error event and stop.
2. For other events, if `choices` is an array, inspect each JSON object element. Mark its index complete if `isOpenAIChatCompletionsTerminalFinishReason(finish_reason)` holds and `index` is a safe integer in `[0, expectedChoices)` (including integral raw tokens such as `0.0`). Then yield the event. Tolerate missing or non-array `choices` and non-object elements.
3. On `[DONE]`, end normally regardless of completion.
4. At EOF, end normally if the number of distinct completed indices equals `expectedChoices`. This takes precedence over checking for abort. Otherwise yield aborted if aborted, or incomplete with the message `OpenAI Chat Completions stream ended before all choices finished.`.

Keep reading the source after all choices finish because the usage chunk follows them. Report subsequent transport errors as usual. When `expectedChoices` is zero, EOF always ends normally.

## 4. reassemble.ts

### `isOpenAIChatCompletionsTerminalFinishReason(reason)`

Returns true for nonempty strings. Some relays use `""` for an unset value, so empty strings, null, missing values and non-strings return false.

### Entry points

| Symbol | Behavior |
|---|---|
| `createOpenAIChatCompletionsEventAccumulator()` | Returns `{accept(chunk), result()}`. Call `result` any number of times at any point |
| `reassembleOpenAIChatCompletionsEvents(chunks)` | Calls `accept` for each chunk and returns `result()` when the source ends |

### Known keys

Accumulate unlisted fields according to `captureExtras` to preserve unknown extensions in the result.

| Constant | Keys |
|---|---|
| `KNOWN_CHUNK_KEYS` | `id object created model choices usage system_fingerprint service_tier` |
| `KNOWN_CHOICE_KEYS` | `index delta finish_reason logprobs` |
| `KNOWN_DELTA_KEYS` | `audio function_call content role reasoning_text reasoning_opaque reasoning_items reasoning_details refusal tool_calls` |
| `KNOWN_TOOL_CALL_KEYS` | `index id type function custom` |

`captureExtras` in brief (see the common specification for the full definition) ignores null and missing values, concatenates pairs of strings, merges two object arrays by nonnegative safe integer `index` and shallow-merges two objects. Otherwise the later value wins. This applies to `reasoning_content`, `reasoning`, `annotations`, `thinking_blocks`, `provider_specific_fields` and others.

### `accept(chunk)`

1. Error events throw `Error` with message `Upstream OpenAI Chat Completions SSE error: <error message>`.
2. Update the envelope.

| Fields | Rule | Default |
|---|---|---|
| `id`, `model` | First truthy value | `""` |
| `created` | First value satisfying `isNonZeroCreated`, preserving the raw token | `0` |
| `system_fingerprint`, `service_tier` | First nonempty string | Omitted |
| `usage` | Last truthy value, replacing the entire field | Omitted |

3. Accumulate chunk extras in the chunk-level object.
4. Iterate over `choices`. Unlike Completions, a missing or non-iterable field throws a native `TypeError`. Process each choice in order.

| Order | Operation |
|---|---|
| 1 | `requireNonNegativeSafeJsonInteger(index, "Chat Completions choice index")`. Invalid values throw `RangeError` with message `Chat Completions choice index must be a non-negative safe integer: <value>` |
| 2 | Retrieve the state for this index or create it with `createChoiceAccumulator`. Accumulate choice extras |
| 3 | Accumulate delta extras. Missing or null `delta` throws a native `TypeError` |
| 4 | Concatenate strings for `content` and `reasoning_text`, overwrite `reasoning_opaque` with strings and concatenate strings for `refusal` (even an empty string establishes presence). Ignore non-strings, including raw numbers |
| 5 | If `reasoning_items` is an array, append each item without deduplication. Ignore non-arrays |
| 6 | Pass non-null `reasoning_details` through `accumulateReasoningDetails` |
| 7 | A non-null `function_call` initializes `{name:"",arguments:""}` on first use. Overwrite `name` whenever present (including empty strings and null). Concatenate `arguments` whenever present (null appends the literal `null` and raw numbers throw `TypeError`). The Go accumulator ignores a null `function_call` and preserves previously collected fragments. The upstream reference throws a native `TypeError` for this case. |
| 8 | For non-null `logprobs`, initialize `{content:null,refusal:null}`. Append each non-null `content` and `refusal` to a fresh array (even an empty array sets it to `[]`). Append strings by code point. Other non-iterables (`{}`, numbers, booleans) throw a native `TypeError` with message `Spread syntax requires ...iterable[Symbol.iterator] to be a function` |
| 9 | `accumulateToolCalls`, `accumulateAudio` |
| 10 | Overwrite when `finish_reason` is a nonempty string |

If an operation throws, previous updates remain in effect. Callers should stop using that accumulator.

### `result()`

Key order is `id, object:"chat.completion", created, model, choices`, optional `system_fingerprint, service_tier, usage`, then spread chunk extras. Process choices through `finalizeChoice` in ascending index order.

| Local symbol | Behavior |
|---|---|
| `createChoiceAccumulator(index)` | content and reasoningText start at `""`, finishReason defaults to `stop`, reasoningItems starts as an empty array, toolCalls as an empty map and extras as an empty object. Other fields are unset |
| `isNonZeroCreated(value)` | `readFiniteJsonNumber` is set and nonzero |
| `finalizeChoice(choice)` | Returns `{index, logprobs, message, finish_reason, ...choice extras}`. `logprobs` defaults to null. Choice extras spread last, so an upstream `message` directly on the choice replaces the synthesized message in place |

`message` keys appear in order as `role:"assistant"`, `content` (empty string becomes null), `refusal` (defaults to null), `audio?`, `function_call?`, `tool_calls?` (if nonempty), `reasoning_text?` (if nonempty), `reasoning_opaque?` (if seen, including an empty string), `reasoning_items?` (if nonempty), `reasoning_details?` (if seen, including an empty array), then spread message extras. Ignore `delta.role`.

### `accumulateToolCalls(choice, value)`

Return if `value` is null or missing. For each fragment, follow these steps.

1. Apply `requireNonNegativeSafeJsonInteger(index, "Chat Completions tool call index")` with the same error message format as above.
2. Start with `id:"" name:"" arguments:"" type:"function" extras:{}`.
3. Overwrite `id` and `type` whenever present (including empty strings and null). Overwrite `function.name` and `custom.name` when present unless the value is an empty string. **Null also overwrites**, leaving `name` null in the result. Concatenate `function.arguments` and `custom.input` into the same arguments buffer whenever present. Null appends the literal `null` and raw numbers throw `TypeError` even for a single chunk. Assign `name` directly, preserving raw number text. Ignore null `function` and `custom` objects.
4. Write other keys to extras. Later values win, **including null**, bypassing `captureExtras`. As an exception, shallow-merge `provider_specific_fields` when both values are JSON objects.
5. If the current `extra_content.google.thought_signature` is a nonempty string and no signature has been recorded, record it. Keep only the first.

### `finalizedToolCalls(choice)`

Sort by ascending index. Each item starts with extras, followed by `id`, `type` and the payload. If `type` equals `custom` exactly, emit `custom:{name,input}`. For any other value emit `type:"function"` and `function:{name,arguments}`. Omit the index.

If a signature was recorded and the final `extra_content` is a JSON object, restore the first signature at `extra_content.google.thought_signature` (if `google` is not an object, create one and append it last). A non-object `extra_content` loses the signature.

### `accumulateReasoningDetails(current, incoming)`

A non-array `incoming` becomes the current value directly. If `current` is not an array, start with an empty list. Compare each detail with **the last list item**. Merge only when all the following conditions hold. Otherwise append.

- Both are JSON objects with strictly equal `type` values of `reasoning.text` or `reasoning.summary`. Never merge `reasoning.encrypted`.
- For each of `id`, `index` and `format` where both values are non-null, `sameReasoningDetailKey` holds.
- On each side the content field (`text` for text, `summary` for summary) is null, missing or a string.

Shallow-merge with newer values taking precedence, then apply these adjustments.

- If the old content is a string, append the new content if it is a string. Otherwise keep the old content. If the old content is empty and the new content is a string, use the new content.
- For `id`, `index` and `format`, restore the old non-null value when the new value is null or missing.
- For `reasoning.text`, retain the old `signature` if it is a nonempty string. Skip this step for summaries.

`sameReasoningDetailKey(key, left, right)` returns true for strict equality. If `key` is `index` and both values are JSON numbers, compare integer values if both parse as safe integers. Otherwise compare `jsonNumberText`. All other cases return false. Thus `0` and `0.0` match, raw `0.50` and `0.5` differ, and `0` and `"0"` differ.

### Audio

| Symbol | Behavior |
|---|---|
| `accumulateAudio(choice, delta)` | Return for null or missing input. Otherwise initialize the audio object. Overwrite `id` and `expires_at` whenever present (including null). Concatenate `data` and `transcript` whenever present. Null appends the literal `null` and raw numbers throw `TypeError` |
| `completeAudio(audio)` | If any of `id`, `data`, `transcript` or `expires_at` is missing, throw `TypeError` with message `Upstream Chat Completions audio ended without its complete metadata.`. Check at `result()`. Keys follow first-write order |

## 5. to-result.ts

| Symbol | Behavior |
|---|---|
| `openaiChatCompletionsEventsUntilDone(frames)` | Yield the event from each event frame. On a done frame, stop immediately and close the source |
| `collectOpenAIChatCompletionsProtocolEventsToResult(frames)` | Apply `reassembleOpenAIChatCompletionsEvents` to the preceding function's output |

## 6. to-sse.ts

`openaiChatCompletionsProtocolFrameToSSEFrame(frame, {includeUsageChunk})`

- A done frame returns `{type:"sse",data:"[DONE]"}`.
- Return null when `includeUsageChunk` is false and `isOpenAIUsageOnlyEventShape(event)` holds. This requires non-null `usage` and an array `choices` in which every element lacks content. A nonempty `text` string, a non-null `finish_reason` other than the empty string, or any key in `delta` counts as content.
- Otherwise return `{type:"sse",data:JSON.stringify(event)}` without an `event` name.

## 7. Types

In this notation `?` marks optional fields, `T|null` allows null and `a/b/c` denotes string literals. `TText` is `string` or `string|LazyText`. The generic parameter controls which text fields accept LazyText. `breakpoint?` means `prompt_cache_breakpoint?: {mode: explicit}`.

### Request `OpenAIChatCompletionsPayload`

Excludes `model` (removed at the boundary and restored by upstream). Only `messages` is required. All other fields are optional.

| Fields | Type |
|---|---|
| `messages` | `Message[]` |
| `tools` | `Tool[]` |
| `tool_choice` | `ToolChoice` |
| `functions` | Array of `{name, description?, parameters?, strict?}` |
| `function_call` | none/auto or `{name}` |
| `prediction` | `{type:"content", content: TText \| TextPart[]}`\|null |
| `audio` | `{format: wav/aac/mp3/flac/opus/pcm16, voice: string \| {id}}`\|null |
| `frequency_penalty`, `presence_penalty`, `temperature`, `top_p`, `max_completion_tokens`, `max_tokens`, `n`, `seed`, `top_logprobs` | num\|null |
| `logit_bias` | `{[token]: num}`\|null |
| `logprobs`, `store`, `stream` | bool\|null |
| `parallel_tool_calls` | bool |
| `metadata` | `{[k]: string}`\|null |
| `modalities` | Array of text/audio\|null |
| `moderation` | `{model, policy?: {input?: {mode: score/block}\|null, output?: same as input}\|null}`\|null |
| `prompt_cache_key`, `safety_identifier` | string\|null |
| `prompt_cache_options` | `{mode?: implicit/explicit, ttl?: 30m}` |
| `prompt_cache_retention` | in_memory/24h\|null |
| `reasoning_effort` | none/minimal/low/medium/high/xhigh/max\|null |
| `response_format` | `{type:"text"}`, `{type:"json_object"}` or `{type:"json_schema", json_schema:{name, description?, schema?, strict?: bool\|null}}` |
| `service_tier` | auto/default/flex/scale/priority/fast\|null |
| `stop` | string, string[]\|null |
| `stream_options` | `{include_usage?, include_obfuscation?}`\|null |
| `user` | string |
| `verbosity` | low/medium/high\|null |
| `web_search_options` | `{search_context_size?: low/medium/high, user_location?: {type:"approximate", approximate:{city?,country?,region?,timezone?}}\|null}` |

`OpenAIChatCompletionsPayloadEx` also allows extension fields on assistant messages, null `prompt_cache_options` and `user`, and `stream_options` with a boolean `continuous_usage_stats?`.

### Message

| role | Fields |
|---|---|
| `system`, `developer` | `content: TText \| TextPart[]`, `name?` |
| `user` | `content: TText \| UserPart[]`, `name?` |
| `assistant` | `content?: TText \| (TextPart\|RefusalPart)[] \| null`, `refusal?: TText\|null`, `tool_calls?`, `function_call?: {name,arguments}\|null`, `audio?: {id}\|null`, `name?` |
| `tool` | `content: TText \| TextPart[]`, `tool_call_id` |
| `function` | `content: TText\|null`, `name` |

| part `type` | Fields |
|---|---|
| `text` | `text: TText`, `breakpoint?` |
| `image_url` | `image_url: {url: TText, detail?: auto/low/high/original}`, `breakpoint?` |
| `input_audio` | `input_audio: {data: TText, format: wav/mp3}`, `breakpoint?` |
| `file` | `file: {file_data?: TText, file_id?, filename?}`, `breakpoint?` |
| `refusal` | `refusal: TText` |

UserPart is text, image_url, input_audio or file.

Assistant extensions (`OpenAIChatCompletionsAssistantExtensions`, all optional) appear only on assistant messages, output messages and deltas. Arbitrary fields are also allowed.

| Fields | Type | Source |
|---|---|---|
| `reasoning_text`, `reasoning_opaque` | TText\|null, string\|null | Copilot |
| `reasoning_content` | TText\|null | DeepSeek and compatible providers |
| `reasoning`, `reasoning_details` | TText\|null, any | OpenRouter |
| `reasoning_items`, `thinking_blocks`, `provider_specific_fields` | any | LiteLLM |

`reasoning_items` entries are `{type:"reasoning", id?, summary?: {type:"summary_text", text}[]}`. Encrypted details are `{type:"reasoning.encrypted", data: string, ...}`.

### Tool

| Type | Structure |
|---|---|
| function tool | `{type:"function", function:{name, description?, parameters? object, strict?: bool\|null}}` |
| custom tool | `{type:"custom", custom:{name, description?, format?}}` with format `{type:"text"}` or `{type:"grammar", grammar:{definition, syntax: lark/regex}}` |
| ToolChoice | none/auto/required, `{type:"function",function:{name}}`, `{type:"custom",custom:{name}}`, `{type:"allowed_tools",allowed_tools:{mode: auto/required, tools: object[]}}` |
| function tool call | `{id, type:"function", function:{name, arguments}}` |
| custom tool call | `{id, type:"custom", custom:{name, input: TText}}` |
| ToolCallEx | Both above plus `extra_content?` (Gemini signature at `google.thought_signature`) and `provider_specific_fields?` |

The grammar has one more level of `grammar` nesting than the Responses custom tool format.

### Non-streaming result `OpenAIChatCompletionsResult`

| Fields | Type |
|---|---|
| `id`, `model` | string |
| `object` | `chat.completion` |
| `created` | num |
| `choices[]` | `{index: num, finish_reason: stop/length/tool_calls/content_filter/function_call, logprobs: Logprobs\|null, message}` |
| `metadata?` | map\|null |
| `moderation?` | `{input, output}`\|null, each `{type:"moderation_results", model, results[]}` or `{type:"error", code, message}` |
| `service_tier?` | Same as request |
| `system_fingerprint?` | string\|null |
| `usage?` | See below |

Output messages contain `role:"assistant"`, `content` and `refusal` string\|null (both required), `annotations?` `{type:"url_citation", url_citation:{start_index,end_index: num, title, url}}[]`, `audio?` `{id, data, expires_at: num, transcript}`\|null, `function_call?` `{name,arguments}`\|null and `tool_calls?`. `ResultEx` allows unknown fields on choices, messages and the top-level object.

`moderation_results.results[]` entries have the shape `{type:"moderation_result", model, flagged: bool, categories:{[k]:bool}, category_scores:{[k]:num}, category_applied_input_types:{[k]:(text/image)[]}}`.

Logprobs contain `{content: Token[]\|null, refusal: Token[]\|null}`, where Token is `{token, bytes: num[]\|null, logprob: num, top_logprobs: {token, bytes, logprob}[]}`.

Usage contains `prompt_tokens`, `completion_tokens`, `total_tokens` num, `prompt_tokens_details?` `{audio_tokens?, cached_tokens?, cache_write_tokens?, image_tokens?, text_tokens?}` and `completion_tokens_details?` `{accepted_prediction_tokens?, rejected_prediction_tokens?, audio_tokens?, reasoning_tokens?, text_tokens?}`. In `UsageEx`, `prompt_tokens_details` also has the nonstandard alias `cache_creation_input_tokens?`. `prompt_tokens` includes cache reads and writes. `completion_tokens` includes reasoning.

### Streaming events `OpenAIChatCompletionsStreamEvent`

Top-level fields include `id`, `model` string, `object` `chat.completion.chunk`, `created` num and `choices[]`. Optional fields include `moderation`, `obfuscation` string, `service_tier`, `system_fingerprint` string\|null and `usage` \|null.

Each choice contains `index` num, `delta`, `finish_reason?` as above\|null and `logprobs?` \|null.

All delta fields are optional. They include `role` developer/system/user/assistant/tool, `content` and `refusal` string\|null, `function_call` `{name?,arguments?}`, `tool_calls` `{index: num, id?, type?: function/custom, function?:{name?,arguments?}, custom?:{name?,input?}}[]` and `audio` Partial audio\|null. Assistant deltas also accept assistant extensions and `annotations`. Tool call deltas accept `extra_content`, `provider_specific_fields` and arbitrary fields.

Error events and error payloads have the same shape as in Completions, `{error: {message?, type?, code?: string|num|null, param?, provider_specific_fields?, …} | string}`. `StreamEventEx` is their union.
