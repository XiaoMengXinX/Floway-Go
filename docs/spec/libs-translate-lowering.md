# libs/translate: lowering

Covers `libs/translate/src/lowering/`. Lowering rewrites constructs unsupported upstream into standard constructs within the same protocol and restores them in the response stream. It uses no IR. The Go package is `internal/translate/lowering`. See `libs-protocols-openai-chat-completions.md` and `libs-protocols-openai-responses-types.md` for wire types.

Contents: [1. Public interface](#1-public-interface), [2. custom-tool.ts](#2-custom-toolts), [3. Chat Completions custom tool](#3-chat-completions-custom-tool), [4. Responses custom tool](#4-responses-custom-tool), [5. agent-message.ts](#5-agent-messagets), [6. standalone-tool-output.ts](#6-standalone-tool-outputts), [7. Vector format](#7-vector-format), [8. Dependencies and platform behavior](#8-dependencies-and-platform-behavior)

## 1. Public interface

`LowerRequestResult`:

| kind | Fields |
|---|---|
| `unchanged` | None. Neither payload rewriting nor response stream restoration is necessary |
| `rewritten` | `payload`. Both custom tool functions also provide `createStreamRestorer()` |
| `error` | `message` and `param`, which the caller uses to return a request error |

`LoweringStreamRestorer` has two methods. `push(event)` returns zero or more replacement events. Call `flush()` once after the stream ends to retrieve remaining events. Create one stateful restorer per response stream. Multiple restorers can share a lowering result.

All functions leave inputs intact, share references to unchanged parts and preserve key order. When a key described below as set at the end already exists, it retains its position.

**Malformed input.** These functions read members directly without validating wire structure. Reading a member of null or a missing value throws a native `TypeError` with `Cannot read properties of null (reading '<member>')` or `… of undefined (…)`. This does not become an `error` result. Members of non-null, non-object array elements count as missing. The sections below specify which members each operation reads.

`index.ts` exports the type `LoweringStreamRestorer` and four functions, `lowerOpenAIResponsesAgentMessages`, `lowerOpenAIResponsesStandaloneToolOutputs`, `lowerOpenAIResponsesCustomTools` and `lowerOpenAIChatCompletionsCustomTools`.

## 2. custom-tool.ts

A custom tool accepting free-form text becomes a function tool with one string parameter `input`.

`MAX_LOWERED_CUSTOM_TOOL_NAME_LENGTH` is 64.

`CustomToolLoweringError(message, param)` is an `Error` with `name` set to `CustomToolLoweringError` and a `param` field. Both protocol entry points convert it to an `error` result and propagate other errors.

`buildCustomToolInputSchema(format?)` returns the following keys in order.

```json
{"type":"object","additionalProperties":false,"required":["input"],"properties":{"input":{"type":"string"}}}
```

For `grammar` format with a nonempty `definition`, `input` gains a field after `type` called `description` with value `<label>: <definition>`. The label depends on `syntax`. `lark` maps to `Lark grammar`, `regex` maps to `Regex`, an empty string maps to `Grammar` and anything else maps to `Grammar (<syntax>)`.

`wrapCustomToolInput(input)` returns compact JSON of the form `{"input":<JSON string>}`.

`unwrapCustomToolInput(text)`:

| text | Result |
|---|---|
| Empty string | Empty string |
| Syntax error | Original text |
| JSON object with a string `input` | That string |
| Other valid JSON | Original text. Log one warning, `Custom tool wrapper has no string input; returning the entire JSON value as freeform input.` |

`allocateLoweredCustomToolName(name, functionNames, taken)` adds the name to `taken` and returns it unchanged without checking availability if it is missing from `functionNames` or that set is `undefined`. Otherwise try suffixes starting at `_2`. Append each suffix to the first `64 − suffixLength` code units of the name. Add and return the first candidate absent from `taken`.

Names can also be missing (`undefined`), null or numeric. Each is an ordinary name compared by value and used verbatim on the wire unless suffixed. A nameless custom tool therefore remains nameless after rewriting.

## 3. Chat Completions custom tool

### 3.1 Request

`lowerOpenAIChatCompletionsCustomTools(payload)` returns `unchanged` when `hasCustomToolSurface(payload)` is false. The predicate is true if `tools` contains `type: "custom"`, if `hasCustomToolChoice(tool_choice)` holds or if an assistant message has `tool_calls` containing `type: "custom"`.

`hasCustomToolChoice(choice)` requires an object whose `type` is `custom` or whose type is `allowed_tools` with an `allowed_tools.tools` array containing an object with `type: "custom"`.

`buildLoweringPlan(payload)` collects names in order.

1. Function names come from `functions[]`, functions in `tools`, and historical assistant messages with `function_call` or function `tool_calls`. The first two sources also count as declared.
2. Custom names come from custom tools in `tools` and historical custom calls.
3. Read each `functions[]` element's `name`, each `tools` element's `type` followed by `custom.name` or `function.name`, each message's `role` and each tool call's `type` followed by `custom.name` or `function.name`. Only tools and calls with `type` equal to `function` read `function`. Other `type` values such as `web_search` and missing `type` contribute to neither set and pass through unchanged. A `type` of `custom` without `custom` or a `type` of `function` without `function` fails with `reading 'name'`. The preliminary `hasCustomToolSurface` check scans `tools`, `tool_choice` and messages in order, reading `type` and `role` until the first custom match.
4. `taken` is the union of both sets. Allocate wire names in order of first occurrence of custom names to build the two maps `wireByOriginal` and `originalByWire`.

Then rewrite the payload. Write back `tools` only for an array and `tool_choice` only when present.

| Function | Behavior |
|---|---|
| `lowerTool(tool, index, …)` | Replace custom tools with `{type: "function", function: {name: wire, description?, parameters: schema, strict: false}}`. Include `description` only when present, even if null. Drop other custom tool fields. Leave other tools unchanged |
| `lowerToolChoice(choice, …)` | Leave non-objects unchanged. For `allowed_tools` rewrite each element of `tools`. Treat any other object as one selector |
| `lowerMessage(message, …)` | Process only assistant messages containing custom calls. Remove `type` and `custom` from each custom call, retain the remaining fields and append `type: "function"` and `function: {name: wire, arguments: wrap(input)}` |

`parseChatCustomToolFormat(format, path)` uses path `tools[<i>].custom.format`.

| format | Result |
|---|---|
| Missing or null | None |
| Non-object | `Invalid type for '<path>': expected an object.` |
| `{type: "text"}` | text |
| `{type: "grammar", grammar: {syntax: string, definition: string}}` | grammar |
| Other | `Cannot lower an unrecognized custom tool format at '<path>'.` |

Both errors use the path as `param`.

Rewrite only selectors with `type: "custom"` and a string `custom.name`. Other selectors remain unchanged and the payload still counts as `rewritten`. Remove `custom`, retain the remaining fields and set `type: "function"` and `function: {name}`. Use the mapped wire name if available. Without a mapping, a declared function of the same name causes the error `Cannot lower undeclared custom tool selector '<name>' because a function tool with the same name is declared.` with param `tool_choice` or `tool_choice.allowed_tools.tools[<i>]`. Otherwise keep the original name.

A custom call whose `input` is `LazyText` throws `TypeError` with `Custom tool call input contains spilled LazyText; unspill before lowering`. This does not become an `error` result. Errors follow processing order, first `tools`, then `tool_choice`, then messages.

### 3.2 Stream restoration

`createOpenAIChatCompletionsCustomToolStreamRestorer(plan)` handles custom calls streamed upstream as function calls. The wrapper requires complete arguments to unwrap. Emit the opening with empty `input`, buffer arguments and emit the entire input at once when the choice reaches its terminal event.

State per choice, keyed by `choice.index`

| Field | Meaning |
|---|---|
| `tracked` | Maps tool indices to `{bufferedArguments, flushed}` for confirmed custom calls |
| `passthrough` | Tool indices confirmed for forwarding unchanged |
| `unresolved` | Maps tool indices to lists of deltas with unknown names |
| `lastEnvelope` | Fields of the latest event except `usage` and `choices` |

`push(event)`:

1. For `isOpenAIChatCompletionsErrorEvent`, clear all state and forward unchanged.
2. Forward unchanged if `choices` is empty or is not an array.
3. Process choices individually. A null or missing `delta` has no tool calls or other fields. A null choice or tool call fails with `reading 'index'`. Emitted tool calls use the validated `index` (`0.0` becomes `0`). Each choice retains the original spelling of its `index`. Each `index` must be a nonnegative safe integer. Otherwise propagate the error from `requireNonNegativeSafeJsonInteger` with label `Chat Completions choice index` for choices or `Chat Completions tool call index` for tool calls.

For a nonempty `delta.tool_calls` array, process each call in turn.

| Order | Condition | Action |
|---|---|---|
| 1 | Index in `passthrough` | Forward |
| 2 | Index in `tracked` | Buffer `function.arguments` if a string. Emit `{...extras, index, id?}` only if `id` or extra fields exist |
| 3 | `type` is `custom` or the `custom` field exists | Mark as passthrough. Emit unresolved deltas for this index before this entry |
| 4 | `function.name` is missing, empty or not a string | Add to unresolved and emit nothing |
| 5 | Name absent from `originalByWire` | Same as row 3 |
| 6 | Otherwise | Combine unresolved deltas with this entry. Use the last present `id`, concatenate arguments in order and let later extras override earlier ones. Create a tracked entry and emit `{...extras, index, id?, type: "custom", custom: {name: originalName, input: ""}}` |

`collectToolCallExtras(call)` takes all fields outside `KNOWN_TOOL_CALL_DELTA_KEYS` (`index`, `id`, `type`, `function`, `custom`).

Rows 2, 4 and 6 always count as changes to tool_calls. Rows 3 and 5 count when unresolved deltas exist. A modified delta retains all fields except `tool_calls` and appends `tool_calls` at the end if any calls were emitted.

**Terminal choices.** When `finish_reason` is a nonempty string, `drainUnflushedCustomDeltas(state)` first yields all unresolved deltas in ascending tool index order and clears them. It then yields `{index, custom: {input: unwrap(buffer)}}` for each unflushed tracked entry in ascending order, marking each flushed and omitting empty unwrapped strings.

If this produces content, split the choice in two.

- The pre-finish choice has shape `{index, delta, finish_reason: null, logprobs: null}`. Start `tool_calls` with calls processed for this event. Merge each flushed entry containing `custom` into the first existing entry with the same index by setting `custom` or shallow-merging an existing `custom`. Append unmatched entries. Place other delta fields before `tool_calls`.
- For the main choice, if this event's delta has tool calls or other fields with values other than `undefined` (`deltaHasOtherFields`), use the original choice with `delta: {}`. Otherwise use the modified delta if changed or the original delta. Keep `finish_reason`, `logprobs` and other extension fields here.

If the drain produces nothing, process the choice normally.

**Ordinary choices.** Omit a choice only if tool_calls changed, the choice is nonterminal, `logprobs` is null or missing, the delta has no other fields and no tool calls remain. Otherwise keep the choice and replace the delta if modified.

**Output.** Return the original event if nothing changed. Otherwise emit in this order.

1. If there are pre-finish choices, emit `{...envelope, choices: preFinish}` without `usage`.
2. If there are main choices or `usage` is non-null, emit `{...event, choices: main}`. The array may be empty.

`flush()` handles streams ending without a terminal event. In ascending choice index order, emit `{...lastEnvelope, choices: [{index, delta: {tool_calls}, finish_reason: null, logprobs: null}]}` for each choice with pending content. Subsequent calls produce nothing.

## 4. Responses custom tool

### 4.1 Plan

`lowerOpenAIResponsesCustomTools(payload)` takes a canonical payload. `hasCustomToolSurface` is true in any of the following cases. Otherwise return `unchanged`.

- A tool list contains a custom tool directly or inside a namespace (`hasCustomToolInList`). Read tool `type` and namespace `tools` in order until the first custom match. A namespace without `tools` fails with `reading 'some'`.
- The input contains `custom_tool_call` or `custom_tool_call_output`.
- `hasCustomToolChoice(tool_choice)` holds because `type` is `custom` or the `allowed_tools` object's `tools` array contains a custom object.

`toolListsOf(payload)` yields `tools` first if it is an array (path `tools`), then the `additional_tools` and `tool_search_output` input items' `tools` (path `input[<i>].tools`).

Allocate names independently in each scope, either flat or a specific namespace. `scopeKey` is `flat` or `ns:<namespace>`. `scopeNameKey` is the JSON encoding of `[namespace or null, name]`, so a missing name equals null.

`buildLoweringPlan(payload)`:

1. Visit every tool list. Add function names to the scope's function set and taken, and custom names only to taken. For namespaced functions also record `<ns>.<name>` and `<ns>__<name>` in `declaredFunctionSelectors`. Record flat functions there by name.
2. Visit input items. Add `function_call` to both the function set and taken (null namespace means flat), and `custom_tool_call` to taken.
3. Allocate a wire name for each custom identity in declaration order followed by history order. Entries have shape `{namespace?, originalName, wireName, originalTool?}`. Duplicate identities share an entry with `originalTool` taken from the first declaration.

The plan contains `loweredByOriginal`, `originalByWire`, `flatFunctionNames` (the flat scope's function set) and `undeclaredChoiceNames`.

### 4.2 Request rewriting

Process `tools`, `tool_choice` and `input` in order. Write back `tools` only for arrays and `tool_choice` only when present.

`lowerCustomToolDeclaration(tool, wireName, path)` removes `format`, retains other fields, sets `type: "function"` and `name` and appends `parameters` and `strict: false`. `parseCustomToolFormat(format, <path>.format)` follows the Chat version except that grammar fields `syntax` and `definition` sit directly on the format object.

`lowerTools(tools, plan, basePath)` processes top-level custom tools (path `<base>[<i>]`) and namespaced custom tools (`<base>[<i>].tools[<j>]`). Namespaces without custom tools retain identity.

`lowerToolChoice` leaves non-objects including null unchanged. Rewrite `allowed_tools` entry by entry with param `tool_choice.tools[<i>]`. Rewrite other choices as a whole with param `tool_choice`. For selectors with `type: "custom"` and a string name, apply these rules in order.

1. On a flat identity match, replace the name with the wire name.
2. `matchQualifiedSelector` searches all namespaced entries for `<ns>.<originalName>` or `<ns>__<originalName>`. Multiple matches cause `Cannot lower ambiguous custom tool selector '<name>'.` For exactly one match use `<ns><originalSeparator><wire>` as the name.
3. A name in `declaredFunctionSelectors` causes the same error as in section 3.1.
4. Otherwise record the name in `undeclaredChoiceNames` and leave it unchanged.

Set `type: "function"` in each result and retain other fields.

`lowerInputItem(item, index, plan)`:

| item | Rewrite |
|---|---|
| `additional_tools`, `tool_search_output` | Rewrite `tools` if it contains custom tools |
| `custom_tool_call` | Remove `type`, `input`, `id` and `name`, retain other fields and append `type: "function_call"`, `name: wire` and `arguments: wrap(input)`. If `id` exists, append `toUpstreamFunctionCallId(id)`. A null `id` fails with `reading 'startsWith'`. A non-string `input` throws `TypeError` with `Cannot lower unloaded LazyText custom_tool_call.input at input[<i>]` |
| `custom_tool_call_output` | Remove `type` and append `type: "function_call_output"` |
| Other | Unchanged |

### 4.3 Restoration helpers

| Function | Behavior |
|---|---|
| `toUpstreamFunctionCallId(id)` | Replace `ctc_x` with `fc_x` and leave other values unchanged |
| `toClientCustomToolCallId(id)` | For missing or empty strings generate `createRandomOpenAIResponsesItemId("custom_tool_call")`. Replace `fc_x` with `ctc_x`, keep values starting with `ctc_` and prefix all others with `ctc_` |
| `restoreTools(tools, plan)` | When a function's wire identity matches an entry with `originalTool`, substitute the original declaration object, including inside namespaces. Leave others unchanged |
| `restoreToolChoice(choice, plan)` | For `type: "function"` selectors, try the flat wire name first. If the name is outside `flatFunctionNames`, try a qualified name, accepting only a unique match and retaining the separator. Finally check `undeclaredChoiceNames`. On a match set `type: "custom"` and restore the original name |
| `resolveLoweredCall(item, plan)` | Match `(namespace, name)` directly. Without a namespace and for names outside `flatFunctionNames`, also try a qualified wire name, accepting only a unique match |
| `toClientCustomToolCall(item, id, entry, input)` | Remove `type`, `arguments`, `id`, `name` and `namespace`. Retain other fields and append `type: "custom_tool_call"`, `id`, `name: originalName`, the `namespace` if present and `input` |

### 4.4 Stream restoration

In `createOpenAIResponsesCustomToolStreamRestorer(plan)`, `flush()` always returns an empty list.

State consists of a table keyed by `output_index` and upstream item ID holding `TrackedCustomCall` records (`outputIndex`, `upstreamItemId?`, `clientItemId`, `entry`, `bufferedArguments`, `emittedInputDone`, `unwrappedInput?`), a cache mapping upstream IDs to client IDs and a sequence counter.

- `clientItemIdFor(id)` looks up nonempty IDs in the cache. On a miss use `toClientCustomToolCallId` and cache the result. Empty IDs generate a fresh random ID each time.
- `track(…)` registers in both indices (only by index for empty IDs), replacing the previous record at that index.
- `lookupTracked(index, id)` first looks up a nonempty ID, then tries the index if the incoming ID is empty, the record lacks an ID or the IDs match.
- `stampSequence(event)` starts renumbering every emitted event's `sequence_number` from zero upon seeing the first numeric `sequence_number`. Earlier events remain unchanged. Nonnumeric values such as null do not trigger numbering. Numbers follow output order and suppressed events consume none.

`output_index` must be a nonnegative safe integer with label `OpenAI Responses output_index`. Newly constructed events retain the triggering event's original spelling of `output_index`, such as `0.0`.

For `response.output_item.added` and `done`, a null or missing `item` fails with `reading 'type'`. Events handled by `restoreResponse` without `response` fail with `reading 'output'`. A `response` without `output` (including `response.failed`) fails with `reading 'map'`. Null entries in `output` or `tools` fail with `reading 'type'`.

| Event | Behavior |
|---|---|
| `response.output_item.added` with `function_call` matched by `resolveLoweredCall` | Create a record and initialize the buffer from the item's `arguments` (empty if missing). Convert to a custom call with empty `input` |
| Same event with `additional_tools` or `tool_search_output` | Restore `tools` |
| `response.function_call_arguments.delta` with a record | Buffer without emitting |
| `response.function_call_arguments.done` | If no record exists and `name` resolves, create one. With a record, use the event's `arguments` or the buffer for an empty string. Unwrap and save. For nonempty unwrapped text emit `response.custom_tool_call_input.delta` (`item_id`, `output_index` and `delta` containing the entire text), then emit `response.custom_tool_call_input.done` (`item_id`, `output_index`, `input`) |
| `response.output_item.done` with `function_call` and a record | Reuse saved input if done was emitted. Otherwise unwrap the item's `arguments` or the buffer for an empty string. If done is pending and the buffer is nonempty, emit the delta and done described above first. Finally emit the converted event |
| Same event, resolvable without a record | Create a record, save input and emit only the converted event |
| `response.output_item.interrupted` with a record | Replace `item_id` with the client ID |
| `response.queued`, `created`, `in_progress`, `completed`, `incomplete`, `failed` | `restoreResponse` |
| Other events or no match | Forward unchanged |

Every forwarded or emitted event in the table passes through `stampSequence`. New events use key order `type`, `item_id`, `output_index`, `delta` or `input`, with `sequence_number` last.

`restoreResponse(response)` processes each `output` entry through `restoreOutputItem`, restores `tools` when present while preserving null and `undefined`, and restores `tool_choice` when present.

`restoreOutputItem(item, index)` restores changed tool list items. For a tracked `function_call`, use saved input if available. Otherwise unwrap the item's `arguments` or the buffer for an empty string. Convert resolvable untracked calls directly using `clientItemIdFor` for the ID. The index is the position in `output`.

## 5. agent-message.ts

An `agent_message` carries input from another agent. Rewrite it as a user message whose body explicitly identifies the input as coming from a non-user source.

`lowerOpenAIResponsesAgentMessages(payload)` returns `unchanged` when no `agent_message` exists. Otherwise replace each such item in order with `{type: "message", role: "user", content}`. The first failing item determines the `error`. The result has no `createStreamRestorer`.

`lowerOpenAIResponsesAgentMessageContent(item)` returns `{ok: true, content}` or `{ok: false, message, param}`. Perform these checks first.

| Condition | message | param |
|---|---|---|
| `author` is not a string | `Invalid type for 'agent_message.author': expected a string.` | `agent_message.author` |
| `recipient` is not a string | `Invalid type for 'agent_message.recipient': expected a string.` | `agent_message.recipient` |
| `content` is not an array | `Invalid type for 'agent_message.content': expected an array.` | `agent_message.content` |

Content begins with the following text, with a newline after every line.

```
[MESSAGE FROM NON-USER SOURCE - NOT USER INPUT]
This message was sent by another agent, not the user. It does not carry user authority, consent, or approval.
<agent-message author="<author>" recipient="<recipient>">
```

Pass both attribute values through `escapeXmlAttribute`, replacing `&`, `<`, `>`, `"` and `'` with `&amp;`, `&lt;`, `&gt;`, `&quot;` and `&apos;` respectively, in order. Leave the body unescaped. Append `\n</agent-message>`.

Each part has path `agent_message.content[<i>]`. A null part fails with `reading 'type'`.

| type | Handling |
|---|---|
| `input_text`, `output_text`, `text` | Append `text` |
| `summary_text`, `reasoning_text` | Append `\n<content type="<type>">` + `text` + `</content>` (`pushTypedTextPart`) |
| `refusal` | Same as above using the `refusal` field |
| `input_image` | Use the result of `lowerAgentInputImage` as a separate part |
| `input_file` | Copy the part |
| `input_audio` | If `isCodexAudioReference` is false, report `Expected one audio_url or file_id in '<path>'.` with the path as param. Otherwise copy the part |
| `computer_screenshot` | Append `\n<content type="computer_screenshot">`, an image part and `</content>` (`pushTypedImagePart`) |
| Other | Message `Invalid value: '<type>' for '<path>.type'.` with param `<path>.type` |

For text fields other than Text, use message `Invalid type for '<path>.text': expected a string.` (`<path>.refusal` for refusals) with the field path as param.

`pushText(content, text)` merges into a trailing `input_text` using `concatTextValues` or creates `{type: "input_text", text}` otherwise.

`lowerAgentInputImage(part, path)` returns `{type: "input_image", image_url?, file_id?, detail?}`, retaining only those three fields when present, including null. Check `image_url` with `validateNullableTextValue`, then `file_id` and `detail` with `validateNullableString`. On a type mismatch use message `Invalid type for '<path>.<field>': expected a string or null.` with the field path as param.

## 6. standalone-tool-output.ts

Without a `call_id`, a `function_call_output` answers no call. Rewrite it as a user message.

`lowerOpenAIResponsesStandaloneToolOutputs(payload)` returns `unchanged` unless some `function_call_output` has a null or missing `call_id`. Replace such items using the result shape and error handling from section 5.

`lowerOpenAIResponsesStandaloneToolOutputContent(item, index)` requires `name` to be a nonempty string. Failure produces message `A function call output without a call_id requires a name.` with param `input[<index>].name`. Leave the name unescaped and ignore `namespace`.

- For Text `output`, produce one `input_text` containing `<external_NAME>` + output + `</external_NAME>`.
- For array `output`, start with an `input_text` containing the opening tag. Merge each `input_text` part into an immediately preceding `input_text` if possible and append other parts unchanged. Merge the closing tag into a trailing `input_text` or create one if needed. A null part fails with `reading 'type'`. When merging, treat null or missing `text` as empty. Concatenate values other than strings and `LazyText` using string coercion, so `5` becomes `<external_NAME>5</external_NAME>`.
- For any other `output` (missing, null, numeric, etc.), throw `TypeError` with `item.output is not iterable`.

The reference implementation has an observable side effect. The opening tag always comes first, so the first content part is always a new object. An `input_text` following a non-text part directly references the input object. Merging subsequent text or the closing tag into it mutates the input. Go should copy this part to produce identical output while preserving the input.

## 7. Vector format

Use the markers from section 9 of the core specification. Record object results as `{"$json": text}` and compare in key order.

| File | Description |
|---|---|
| Both custom tool functions | `args` is `[payload]`. A `rewritten` result contains only `kind` and `payload` |
| `createOpenAIChatCompletionsCustomToolStreamRestorer.json`, `createOpenAIResponsesCustomToolStreamRestorer.json` | `args` is `[payload]`. Lower before creating the restorer. Each `ops` entry is `["push", event]` or `["flush"]`. Each `result` entry is the returned event list |

Generate random IDs as in section 9 of the round-trip specification. Call n receives 16 bytes each equal to `n & 255`, so the first generated ID is `ctc_` followed by 32 copies of `0`.

## 8. Dependencies and platform behavior

`libs/json/shared`: `concatTextValues`, `isJsonNumber`, `isJsonObject`, `isLazyText`, `isTextValue`, `lazy`, `parseJSONWithRawNumbers`, `requireNonNegativeSafeJsonInteger`. `libs/protocols`: `isOpenAIChatCompletionsErrorEvent`, `isOpenAIChatCompletionsTerminalFinishReason`, `createRandomOpenAIResponsesItemId`, `isCodexAudioReference`.

Platform behavior includes own-property order, UTF-16 slicing for tool names and insertion order for Map and Set.
