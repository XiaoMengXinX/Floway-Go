# gateway/data-plane OpenAI Responses routes

This document covers pipeline composition in `gateway/data-plane/src/pipelines/chat/openai-responses`, `lib/*` (excluding session), and `stages/*` (excluding run-hosted-tools). See [gateway-data-plane-responses-session.md](gateway-data-plane-responses-session.md) for state storage, `previous_response_id`, and WebSocket, and [gateway-data-plane-responses-hosted-tools.md](gateway-data-plane-responses-hosted-tools.md) for the hosted tool loop.

See [gateway-data-plane-common.md](gateway-data-plane-common.md) and [gateway-data-plane-hosts.md](gateway-data-plane-hosts.md) for shared stages, pure affinity functions, codecs, metering, and hosts. See [libs-pipeline.md](libs-pipeline.md) for the semantics of `next`, `cancel`, `open`, `moveResources`, and related operations. “Return unchanged” means returning the same object reference.

The Go package is `internal/gateway/dataplane/chat/openairesponses`. Its `testdata/vectors` directory contains vectors in the format described in section 8.

## 1. Pipeline composition

### 1.1 `index.ts`

Both HTTP routes render host errors with `renderOpenAIHostError`. Their `spaces` are `gatewaySpace` and `protocolOpSpaces.openaiResponses`, with request `INBOUND_HTTP_REQUEST` and response `INBOUND_HTTP_RESPONSE`. The table lists stages from outermost to innermost.

| Order | `openaiResponsesRoute` (`gateway:openai-responses`) | `openaiResponsesCompactRoute` (`gateway:openai-responses-compact`) |
|---|---|---|
| 1 | `parseOpenAIResponsesHttpStage` | `parseOpenAIResponsesCompactHttpStage` |
| 2 | `encodeHttpStage` | `encodeHttpStage` |
| 3 | `encodeOpenAIResponsesResponseStage` | `encodeOpenAIResponsesCompactResponseStage` |
| 4 | `createInboundEarlyStreamStage('openaiResponses', {toErrorEvent: operationErrorToOpenAIResponsesErrorEvent})` | None |
| 5 | `collectOpenAIResponsesStreamStage` | `collectOpenAIResponsesCompactStreamStage` |
| 6 | `completeOpenAIResponsesResourceStage` | None |
| 7 | `manageOpenAIResponsesHttpSessionStage` | `manageOpenAIResponsesHttpSessionStage` |
| 8 | `serializeOpenAIResponsesStreamItemsStage` | None |
| 9 | `...openaiResponsesRoutingStages()` | `...openaiResponsesRoutingStages('gateway:openai-responses-compact')` |
| 10 | `openaiResponsesDispatchTail` | `openaiResponsesDispatchTail` |

Response events flow in reverse. The target normalizes upstream events before hosted tool processing, affinity stamping, session persistence, resource completion, and finally collection or encoding. Stored items therefore already carry affinity and match what the client sees.

### 1.2 `dispatch.ts`

- `serializeOpenAIResponsesStreamItemsStage` — `createSerializeStreamItemsStage('openaiResponses')`.
- `openaiResponsesRoutingStages(namePrefix?)` returns an array of six stages. With `namePrefix`, stages marked ★ use `<namePrefix>:<suffix>`. Otherwise they use the factory default.
  1. ★`createResolveCandidatesStage` (suffix `resolve-candidates`) uses `kind: 'generation'`. `supports` requires both `modelSupportsTextOutput(model)` and `openaiResponsesTargetPicker.canServe(model.endpoints)`. Errors are `openaiResponsesMissingModelError` and `openaiResponsesUnsupportedModelError`.
  2. ★`createUnwrapAffinityStage('openaiResponses')` (suffix `unwrap-affinity`) sets `unwrap` to `unwrapOpenAIResponsesAffinity(payload, affinityCodecFor(auth))` and uses `openaiResponsesRoutingUnavailableError` for errors.
  3. `applyTranslationDumpStage`
  4. `runFailoverStage`
  5. ★`createProjectAffinityIngressStage('openaiResponses')` (suffix `project-affinity-ingress`) sets `project` to `projectOpenAIResponsesAffinityIngress`.
  6. `stampOpenAIResponsesAffinityEgressStage`
- `openaiResponsesDispatchTail` (`gateway:openai-responses:dispatch`) takes request `CHAT_OPENAI_RESPONSES_TARGET_REQUEST` and returns response `GATEWAY_CORE_RESPONSE` with optional `upstreamTranslation`. The stages run in order, `shimOpenAIResponsesCompactStage`, `runOpenAIResponsesHostedToolsStage`, `remapOpenAIResponsesPersistentEffortStage`, `shimOpenAIResponsesCollaborationStage`, then `routeOpenAIResponsesTargetStage.to({self: openaiResponsesTarget, anthropicMessages, geminiGenerateContent, openaiChatCompletions})`. The last three mappings point to the respective protocols’ chat targets.

Each failover attempt runs the stages after step 4 once. The compact shim and hosted tool stage can call `next` multiple times on the stages below them. Each call runs persistent effort, collaboration, route-target, and metering again, so each upstream round gets its own usage record.

### 1.3 `target.ts`

`openaiResponsesTarget` (`gateway:openai-responses:target`), request `CHAT_OPENAI_RESPONSES_TARGET_REQUEST`, response `GATEWAY_CORE_RESPONSE`

1. `shimOpenAIResponsesAgentMessageStage`
2. `shimOpenAIResponsesStandaloneToolOutputStage`
3. `shimOpenAIResponsesCustomToolStage`
4. `createRecordMeteringStage('openaiResponses', …)` uses `operation: 'chat'` and `needs: {action}`. It sets `measureStreamingTiming` to `action !== 'compact'`, uses `isFirstOutputToken: isOpenAIResponsesFirstOutputToken`, and sets `isInBandError` when `type` is `error` or `response.failed`. Usage configuration is `usage: openaiResponsesUsageOptions`.
5. `shapeOpenAIResponsesRequestStage`
6. `normalizeOpenAIResponsesUsageStage`
7. `createEnforceStreamCompletenessStage('openaiResponses', {missingTerminalMessage: OPENAI_RESPONSES_MISSING_TERMINAL_MESSAGE, createTracker: createOpenAIResponsesStreamCompletenessTracker})`
8. `createDispatchUpstreamStage('openaiResponses', {unsupportedUpstreamError: openaiUnsupportedUpstreamError('openaiResponses')})`

Other chat protocols also use `openaiResponsesTarget` in route-target.

### 1.4 Input token counts

`POST /v1/responses/input_tokens` and `POST /responses/input_tokens` accept a Responses
request with a required model. Omitted or null input is normalized to an empty input
array. Stored response history and item references are resolved read-only; count
requests do not stage, refresh, or persist Responses state.

The gateway selects a usable native count operation when available, otherwise an
Anthropic or Gemini count target. It preserves affinity, eligible failover and
request preparation, and does not execute hosted tools to count tokens. Native
requests strip `stream` and `store` and exclude the alias service-tier override,
while preserving explicitly supplied canonical fields and extensions. Cross-protocol
translations project to count-appropriate target fields. Translated replies conform
to `{"object":"response.input_tokens","input_tokens":N}`. The route records request
performance but does not bill the reported token count. Anthropic and Gemini
count routes can likewise translate to this Responses count operation when their
native count operation is unavailable on a candidate.

## 2. Request parsing and errors

### 2.1 `lib/parse-http.ts`

`parseOpenAIResponsesJsonBody(body)` returns `{ok: true, modelId, payload}` or `{ok: false, error}`, where `error` is the complete error body.

1. If `body.kind` is not `json` or the value is not a JSON object, use `param: null` and `code: 'invalid_json'`. For kinds `invalid-json`, `invalid-multipart` and `multipart` the message is `OpenAI Responses request body must be valid JSON.`. For `none` and non-object `json` (including arrays and null), use `OpenAI Responses request body must be a JSON object.`.
2. If `canonicalizeOpenAIResponsesPayload(value)` returns `error`, render it with `openaiResponsesInputErrorBody`.
3. Otherwise use `canonical.model` and `canonical.payload`.

### 2.2 `stages/parse-http.ts`, `stages/parse-compact-http.ts`

| | `parseOpenAIResponsesHttpStage` | `parseOpenAIResponsesCompactHttpStage` |
|---|---|---|
| name | `gateway:openai-responses:parse-http` | `gateway:openai-responses-compact:parse-http` |
| needs and consumes | `inbound.http.url`, `inbound.http.method`, `inbound.http.body` | Same as left |
| provides | `modelId`, `payload`, `stream`, `action` | `modelId`, `payload`, `action` |
| `action` | `'generate'` | `'compact'` |
| `stream` | `payload.stream === true` | Not provided |
| shortCircuit | `inbound.http.response` | Same as left |

On failure, call `dump?.error('gateway')`, then return `jsonErrorHttpResponse(400, error)` without calling downstream. Preserve `inbound.http.headers`. Leave `payload.stream` in the payload for downstream translation and upstream handling.

### 2.3 `lib/errors.ts`

`OpenAIResponsesInputErrorDetails = {message, param?: string | null, code?: string | null, errorType?}`.

| Symbol | Behavior |
|---|---|
| `openaiResponsesInputErrorBody(d)` | `{error: {message, type: errorType ?? 'invalid_request_error', param, code}}`. If `param` is undefined, use `'input'`. Preserve null. If `code` is undefined, use null. |
| `openaiResponsesInputError(d)` | `protocolError(400, …)` |
| `openaiResponsesMissingModelError(id)` | `localApiError(404, "Model <id> is not available on any configured upstream.")` |
| `openaiResponsesUnsupportedModelError(id)` | `localApiError(400, "Model <id> does not support the /responses endpoint.")` |
| `openaiResponsesRoutingUnavailableError(message)` | `localApiError(400, message, {param: 'input', code: 'responses_item_routing_unavailable'})` |
| `wrapNonJsonOpenAIResponsesError(text, status)` | Set `t` to `server_error` for status ≥ 500 and `invalid_request_error` otherwise. Return `{error: {type: t, code: t, message, param: null}}`. If text is empty, use `OpenAI Responses request failed with status <status>.` as the message. Do not trim. |

`openaiResponsesStreamErrorMessage(error)`

- `aborted` uses the reason’s message if it is an Error, otherwise `OpenAI Responses stream aborted`.
- `transport` handles a nested `aborted` as above. Otherwise use the nested Error’s message.
- `parse`, `incomplete` — `error.message`.

`operationErrorToOpenAIResponsesErrorEvent(error)` first renders with `renderOperationErrorResponse(error, {wrapNonJson: wrapNonJsonOpenAIResponsesError})`, then proceeds as follows.

1. Initialize `code` to `http_<status>`, `message` to the empty string, and `nested` to null.
2. If the rendered value and its `error` are objects, set `code` to the first string among `error.code` and `error.type`, keeping the initial value if neither qualifies. Set `message` from `error.message` if it is a string. Set `nested = {...error, code}`.
3. If the rendered value is an object, `error` is not an object, and `message` is a string, set `code` from `value.code` if it is a string. Set `message` to the message string.
4. If `message` is empty, use `bufferedBodyText(body)`, falling back to `HTTP <status>` if still empty.
5. Set `failure` to `{...nested, message}` or `{code, message}`. Return `{type: 'error', sequence_number: 0, code, message, param: null, error: failure}`.

### 2.4 `lib/items.ts`

| Symbol | Behavior |
|---|---|
| `OPENAI_RESPONSES_REASONING_INCLUDED_HEADER`, `OPENAI_RESPONSES_REASONING_INCLUDED_VALUE` | `x-reasoning-included`, `true`. This tells Codex that usage includes historical encrypted reasoning. |
| `createOpenAIResponsesResponseId()` | `resp_` followed by 16 random bytes in lowercase hex. Each client response has one ID regardless of the number of upstream rounds. |
| `createOpenAIResponsesStorageKey()` | `stored_` followed by 16 random bytes in lowercase hex for input items without an ID |
| `openaiResponsesItemId(item)` | Return `id` if it is a nonempty string, otherwise null. |
| `normalizeAssistantInputText(input)` | Apply `normalizeAssistantItem` to each item. Return the original array if nothing changes. |
| `normalizeAssistantItem(item)` | Handle only items with `type: 'message'` and `role: 'assistant'`. Return the original item if content is unchanged. |
| `normalizeAssistantContentBlocks(content)` | Pass non-arrays through. Change blocks with `type: 'input_text'` to `output_text`, preserving other fields and order. Return the original array if nothing matches. |

Some upstreams produce assistant messages with `input_text` content during compaction but reject them as input, hence this normalization.

## 3. Request shaping

### 3.1 `stages/shape-request.ts`

`shapeOpenAIResponsesRequestStage` (`gateway:openai-responses:shape-request`) needs `candidate`, `model`, `payload`, and `action` and provides `payload`. It uses no services and cannot fail. Operations run in this order.

1. `normalizeAssistantInputText(payload.input)`
2. `normalizeOpenAIResponsesEmptyToolsToolChoice`
3. `stripOpenAIResponsesPromptCacheKey`
4. If `candidate.rules !== undefined`, call `applyRulesToOpenAIResponses(payload, rules)`.
5. `nullOpenAIResponsesUnresolvedFunctionCallNamespace`
6. `applyOpenAIResponsesRoleCompatibility`
7. `normalizeOpenAIResponsesVendorQwen`
8. If `action` is `compact`, remove both `store` and `stream` if either key exists. For other actions, call `forceOpenAIResponsesStoreFalse`.

For `vendorDialect: "deepseek"`, preserve `reasoning` (including `effort: "none"`) and any existing `thinking` field. DeepSeek request and stream normalization applies to [Chat Completions](gateway-data-plane-chat-completions.md#52-deepseek-and-qwen).

Pass the original request downstream if the payload is unchanged.

### 3.2 `lib/shape.ts`

`openaiResponsesTargetPicker = chatTargetPicker(['openaiResponses', 'anthropicMessages', 'openaiChatCompletions', 'geminiGenerateContent'])`. Compact uses the same order because the compact shim switches non-Responses targets to generate.

The following functions all have signature `(payload, options) → payload` and return the payload unchanged when their conditions do not hold.

| Symbol | Condition | Result |
|---|---|---|
| `normalizeOpenAIResponsesEmptyToolsToolChoice` | `options.emptyToolsToolChoiceNone` is true, `tools` is an empty array, and `collectOpenAIResponsesTools(payload)` is also empty | `tool_choice: 'none'` |
| `stripOpenAIResponsesPromptCacheKey` | `options.stripPromptCacheKey` is true and `prompt_cache_key !== undefined` | Remove the key |
| `normalizeOpenAIResponsesVendorQwen` | `vendorDialect === 'qwen'` and `reasoning?.effort === 'none'` | Remove `reasoning` and append `enable_thinking: false` |
| `forceOpenAIResponsesStoreFalse` | `openaiResponsesStore === 'force-false'` and `store !== false` | `store: false` (append if absent) |

`applyOpenAIResponsesRoleCompatibility` depends on `instructionRole` (`preserve`, `system`, `developer`, or `user`) and `inlineSystem === 'rewrite-all'`.

- For `preserve` without `rewrite-all`, return unchanged.
- For `user`, ignore `inlineSystem`.
  1. Set `top` to nonempty `payload.instructions` (a string or `LazyText`), otherwise undefined.
  2. Set `needsEmpty` if `top` exists or the first input is not a message with role `user` (including empty input).
  3. Change all messages with role `system` or `developer` to `user`. If `top` exists, prepend `{type: 'message', role: 'user', content: top}`.
  4. Return unchanged unless `top` exists, both `needsEmpty` and `instructions !== ''` hold, or a role changed.
  5. Return `{...payload, input}`. If `needsEmpty`, also set `instructions: ''`.
- Otherwise process each message. For `developer`, change `system` to `developer`. For `system`, change `developer` to `system`. Use the rewritten roles to identify the initial run of `system` messages. The first item of any type that is not a system message ends the run. With `rewrite-all`, change subsequent `system` messages to `user`. Return unchanged if nothing changes.

`nullOpenAIResponsesUnresolvedFunctionCallNamespace` runs only when `options.openaiResponsesNullUnresolvedFunctionCallNamespace` is true. It maintains two sets. Initialize `default` with the names in `payload.tools` of type `function` or `custom`. Start `namespaced` empty. Traverse input in order.

- For `additional_tools` and `tool_search_output`, add `function` and `custom` names to `default` and `namespace` member names to `namespaced`. Exclude namespaces from `payload.tools`.
- For `function_call` with `namespace === undefined` and a name in `namespaced` but absent from `default`, add `namespace: null`. Only preceding declarations count.

### 3.3 `lib/persistent-effort.ts` and `stages/remap-persistent-effort.ts`

Codex sends the `Persistent` effort as `"disabled"` on the wire.

| Symbol | Value or behavior |
|---|---|
| `CODEX_PERSISTENT_WIRE_EFFORT` | `disabled` |
| `META_OR_PERSISTENT_EFFORTS` | `ultra`, `persistent`, `disabled` |
| `NON_THINKING_OR_META_EFFORTS` | The three values above plus `none` |
| `readChatGPTSupportsDisabledReasoning(kind, upstreamData)` | Return undefined if kind differs from `chatgpt`, data is not an object, or the `supportsDisabledReasoning` key is absent. Throw `TypeError('Invalid supportsDisabledReasoning flag')` for a non-boolean value. Otherwise return the value. |
| `modelSupportsNativePersistent(kind, model)` | Requires `endpoints.openaiResponses` and either a true result from the preceding function or an effort `supported` list containing `disabled` or `persistent`. Skip reading upstreamData when the endpoint is absent. |
| `stripReasoningEffort(payload)` | Return unchanged if effort is absent. If removing effort leaves `reasoning` empty, remove the entire `reasoning` object. |
| `modelDefaultWireEffort(model)` | Return the effort `default`, or undefined if it belongs to `META_OR_PERSISTENT_EFFORTS`. `none` is a valid return value. |
| `modelHighestThinkingEffort(model)` | The last value in `supported` outside `NON_THINKING_OR_META_EFFORTS`. The list runs from lowest to highest. |

`remapPersistentReasoningEffort(payload, upstreamKind, model)` applies the first matching rule.

1. If `reasoning?.effort !== 'disabled'`, return unchanged.
2. If supported natively, return unchanged.
3. If `options.openaiResponsesPersistentEffort` is undefined (legacy model cache rows), return unchanged.
4. For `{preset}`, return unchanged for `off`. For `default` use `modelDefaultWireEffort`. For other presets use `modelHighestThinkingEffort`, falling back to the default. If no value is available, call `stripReasoningEffort`. Otherwise replace effort.
5. For `{value}`, return unchanged if trimming leaves an empty string. Otherwise replace effort with the trimmed value.

`remapOpenAIResponsesPersistentEffortStage` (`gateway:openai-responses:remap-persistent-effort`) needs `upstream`, `model`, and `payload` and provides `payload`. It calls the function above with `upstream.kind` and passes the original request through if unchanged.

### 3.4 Semantic shims within the target

All three stages need `model` and `payload`, provide `payload`, and can shortCircuit `response`. If the corresponding option differs from `shim`, call `next` directly. See [libs-translate-lowering.md](libs-translate-lowering.md) for lowering functions. An `error` result short-circuits with `openaiResponsesInputError({message, param})`. An `unchanged` result passes the original request through. Other results pass the new payload.

| stage | name | option | lowering |
|---|---|---|---|
| `shimOpenAIResponsesAgentMessageStage` | `gateway:openai-responses:shim-agent-message` | `openaiResponsesAgentMessages` | `lowerOpenAIResponsesAgentMessages` |
| `shimOpenAIResponsesStandaloneToolOutputStage` | `gateway:openai-responses:shim-standalone-tool-output` | `openaiResponsesStandaloneToolOutput` | `lowerOpenAIResponsesStandaloneToolOutputs` |
| `shimOpenAIResponsesCustomToolStage` | `gateway:openai-responses:shim-custom-tool` | `openaiResponsesCustomTools` | `lowerOpenAIResponsesCustomTools` |

The custom tool stage also performs these steps.

- First use `unspillLazyFields(payload, fileStore, …)` to read the `custom_tool_call.input` field’s `LazyText` as a string. File errors propagate directly. For `unchanged`, pass the original request with spilled fields intact.
- On success, restore the response body with `restoreLoweredStream(scope, body, rewritten.createStreamRestorer())`. Return failed responses unchanged.

These shims run inside failover, so a short-circuit 400 causes failover to try the next candidate.

## 4. Collaboration shim

`lib/collaboration-shim.ts` and `stages/shim-collaboration.ts` implement this shim. Codex uses encrypted arguments in the `collaboration` namespace on native Responses. For upstreams without this capability, the shim uses a regular namespace with plaintext arguments and marks the returned arguments as plaintext.

### 4.1 Constants and helpers

| Symbol | Value or behavior |
|---|---|
| `CLIENT_NAMESPACE` | `collaboration` |
| `UPSTREAM_NAMESPACE` | `collaboration-optimize` |
| `MESSAGE_ACTIONS` | `spawn_agent`, `send_message`, `followup_task` |
| `toolInventories(payload)` | `[payload.tools, …tools from each additional_tools and tool_search_output]`. Entries may be null or undefined. |
| `hasCollaborationNamespace(payload)` | Any inventory contains a namespace tool named `collaboration`, or a `function_call` or `custom_tool_call` has `namespace` set to `collaboration` |
| `namespaceNames(payload)` | Occupied names, as detailed below |
| `upstreamNamespace(occupied)` | Try `collaboration-optimize`, `collaboration-optimize-2` through `-1000` in order. Return the first free name or throw `Error('Unable to resolve a free collaboration namespace within 1000 attempts')` if all are taken. |
| `stripMessageEncryption(tool)` | For a `function` whose name belongs to `MESSAGE_ACTIONS` and whose `parameters.properties.message` is an object, remove `encrypted` from message. Otherwise return unchanged. |
| `rewriteTools(tools, from, to)` | Rename namespace tools named `from` to `to`. When `from` is `collaboration`, apply `stripMessageEncryption` to members. Leave other tools unchanged. |

`namespaceNames` examines tools and namespace members in every inventory, both call types in input, and object-valued `tool_choice` including its `allowed_tools` case’s `tools`. Each object contributes its string `namespace`, its string `name`, and the first segment of the name split on `/[.]|__/`.

`rewriteIdentity(value, from, to, names, flatNames)`

1. If `namespace` is non-null and differs from `from`, return unchanged.
2. If `namespace === from` and the name belongs to `names`, change only the namespace.
3. If the name is not a string, or `namespace` is null and the name belongs to `flatNames`, return unchanged.
4. Try separators `.` and `__` in order. If the name starts with `from` followed by the separator and the remainder belongs to `names`, rewrite to `{namespace: to, name: remainder}`.
5. If `namespace === from`, change only the namespace. Otherwise return unchanged.

`rewriteToolChoice(choice, from, to, names, flatNames)` returns non-objects unchanged. Rewrite the object itself first. If the resulting `tools` is an array, rewrite each object in it. For each object, apply these rules.

- For `type: 'namespace'` with name `from`, change the name.
- Return unchanged for types other than `function` and `custom` or if the `namespace` key exists with any value.
- Otherwise apply `rewriteIdentity`. If changed, omit `namespace` and set the name to `<to><separator><shortName>`. If the original name starts with `<from>__`, use `__` as the separator, otherwise `.`.

### 4.2 Request processing with `rewriteCollaborationShimPayload(payload, model)`

Returns `{kind: 'unchanged'}`, `{kind: 'error', error}`, or `{kind: 'rewritten', payload, targetNamespace, names}`.

1. Set `targetApi = openaiResponsesTargetPicker.pick(model.endpoints)`. Return unchanged for `openaiResponses` with `openaiResponsesCollaboration !== 'shim'`. Always enable the shim for translated targets.
2. Return unchanged if there is no collaboration namespace.
3. Collect `names` from collaboration namespace members in all inventories and input calls whose `namespace` is `collaboration`. Collect `flatNames` from top-level `function` and `custom` names in all inventories.
4. Set `targetNamespace` for native targets to `upstreamNamespace(namespaceNames(payload))`. For translated targets use `collaboration` because translation flattens and restores namespaces itself.
5. Apply `projectRequestItem` to each input. On the first failure return `openaiResponsesInputError({message, param: 'input', code: 'encrypted_collaboration_history_unsupported'})`.
6. If `tools` is non-null, apply `rewriteTools`. If `tool_choice !== undefined`, apply `rewriteToolChoice`. Set `input` to a new array.

`projectRequestItem(item, target, names, flatNames)`

- For `additional_tools` and `tool_search_output`, rewrite `tools`.
- Return unchanged for items other than the two call types or when `rewriteIdentity` makes no change. For translated targets the namespace stays the same, but step 2 still produces a new object, so subsequent checks run.
- If `custom_tool_call` or the name falls outside `MESSAGE_ACTIONS`, return the rewritten result.
- If `encrypted_function_args` exists and is anything other than an empty array (null, a non-array, or a nonempty array), fail with message `Cannot project encrypted collaboration history '<name>' onto a plaintext upstream`.
- Otherwise remove `encrypted_function_args` and set `namespace: target`.

### 4.3 Response processing

`clientItem(item, target, names)` uses `rewriteTools(tools, target, 'collaboration')` for tool containers. Return unchanged for items other than the two call types or if the identity stays unchanged. For `custom_tool_call`, return the rewritten result. If `function_call` belongs to `MESSAGE_ACTIONS` and `encrypted_function_args` exists and is anything other than an empty array, throw `TypeError("Plaintext collaboration upstream returned encrypted arguments for '<name>'")`. Otherwise set `namespace: 'collaboration'` and, for members of `MESSAGE_ACTIONS`, also set `encrypted_function_args: []`.

`clientResponse(response, target, names)` processes `output` item by item with `clientItem`. Rewrite the own property `tools` if present, preserving null. If `tool_choice !== undefined`, reverse `rewriteToolChoice` with an empty `flatNames` set.

`createClientEventRestorer(target, declaredNames)` returns a stateful `event → event`. `translated` is `target === 'collaboration'`, in which case `names` is an empty set.

The state is a binding table of `{name?, namespace?, encrypted, keys}` keyed by `id:<id>`, `call:<call_id>`, and `index:<output_index>`. All keys for one call point to the same binding.

`bind(value, outputIndex?)`

1. Apply `rewriteIdentity(value, target, target, names, emptySet)` to split `target.tool` and `target__tool` into namespace and name.
2. Derive keys from string values `id` and `item_id` (both treated as `id:`), `call_id`, and the supplied index. Gather distinct existing bindings in key order.
3. Set the new binding’s `encrypted` if the current `encrypted_function_args` exists and differs from an empty array or any prior binding has the flag set.
4. Merge the old bindings in order, then the current value if its `type` is `function_call` or `response.function_call_arguments.done`. Apply `normalize` to each first. For `namespace` and `name`, skip undefined. Throw `TypeError('Conflicting collaboration stream call identity')` for a non-string (including null) or a value conflicting with an existing one.
5. Merge all keys and update the table.
6. If the binding’s namespace differs from `target`, return the result of step 1.
7. If the name belongs to `MESSAGE_ACTIONS` and the binding is encrypted, throw the `TypeError` described at the start of 4.3.
8. Return the result of step 1, setting `namespace` to the target if already present. For `function_call` always set `namespace: target` and the name if known.

`normalize(identity)` returns the value unchanged for translated targets, non-string names, or non-null namespaces. Otherwise search the name from the right for `__`, then `.`. For an index greater than zero, split into `{namespace, name}`. Otherwise return unchanged.

Event handling follows these rules.

| Event | Handling |
|---|---|
| `response.output_item.added`, `.done` | For `function_call` first apply `bind(item, output_index)`. Process the item with `clientItem`. Always return a new event. |
| `response.function_call_arguments.delta`, `.done` | Apply `bind(event, output_index)`, then look up the binding for `id:<item_id>`, falling back to `index:`. Return the original event if the namespace differs from the target. Otherwise change an existing `namespace` to `collaboration`. For `.done` with a name in `MESSAGE_ACTIONS`, add `encrypted_function_args: []`. |
| `queued`, `created`, `in_progress`, `completed`, `incomplete`, `failed` | For `output`, process `function_call` by array index with `bind`, then apply `clientResponse`. |
| Other | Original event |

Read `output_index` with `readSafeJsonInteger`. An invalid value only prevents use of the index key.

`shimOpenAIResponsesCollaborationStage` (`gateway:openai-responses:shim-collaboration`) needs `model` and `payload`, provides `payload`, can short-circuit `response`, and reads and writes `response`. Restore successful response streams item by item. Pass an upstream Err through unchanged and stop. Exceptions during restoration become stream panics.

## 5. Routing to a target

`routeOpenAIResponsesTargetStage` (`gateway:openai-responses:route-target`) is a branch requiring `model` and `payload` in the request. It can short-circuit `response`. `openaiResponsesTargetPicker.pick(model.endpoints)` selects the target.

| target | Behavior |
|---|---|
| `openaiResponses` | `to.self(req)` |
| `anthropicMessages` | `executePairwiseTranslation` with translate set to `routeOpenAIResponsesViaAnthropicMessages`. Add `anthropicBeta: []` to the request. |
| `geminiGenerateContent` | `routeOpenAIResponsesViaGeminiGenerateContent` |
| `openaiChatCompletions` | `routeOpenAIResponsesViaOpenAIChatCompletions` |

Before translation, shallow-copy the payload and set `stream: true`. Render input errors with `openaiResponsesInputError` and short-circuit with 400. Translated events have the same shape as native events, so higher stages treat both alike. Successes and failures both include `upstreamTranslation`.

## 6. Response processing

If the first-output check encounters a `response.completed` event with missing or null `output`, expose `TypeError` directly as `provider_specific_fields.name` without a nested cause in HTTP JSON, SSE and WebSocket errors.

### 6.1 `stages/normalize-usage.ts` and `lib/usage.ts`

`normalizeOpenAIResponsesUsageStage` (`gateway:openai-responses:normalize-usage`) needs `upstream` and `model` and reads and writes `response`. On success, call `rewriteOpenAIResponsesInboundUsageEvent(event, model.options.usageCachedTokensAccounting === 'exclusive', "<upstream.id>/<model.id>")` for each event and pass through the original item if unchanged. Exceptions become stream panics. Because the stage runs below metering, these count as failures.

`rewriteOpenAIResponsesInboundUsageEvent` returns unchanged if the `response` key is absent or `usage` is null, or if `normalizeOpenAIResponsesUsageObject` returns the same object. Otherwise replace `response.usage`.

`normalizeOpenAIResponsesUsageObject(usage, declaredExclusive, identity)`

1. Remove `input_tokens_details.cache_creation_input_tokens !== undefined`. If its value is a finite number and `cache_write_tokens` is not, assign that value to `cache_write_tokens`. Otherwise preserve the original `cache_write_tokens`.
2. If input and output are finite numbers and at least one of `cached_tokens` and `cache_write_tokens` is nonzero (missing values count as zero), call `foldsExclusiveCacheTokens(declaredExclusive, {inputTokens, outputTokens, totalTokens, cacheRead, cacheWrite}, identity)`. If true, add both to `input_tokens` and leave `total_tokens` unchanged. Propagate `RangeError` unchanged.
3. Return the original object if nothing changed.

`sumOpenAIResponsesUsage(left, right)` returns `right ?? undefined` when left is null and left when right is null. Both paths preserve references and skip validation. Otherwise construct a new object in this key order.

- `input_tokens` and `output_tokens` each sum the corresponding validated values.
- Include `total_tokens` only if both sides are non-null.
- Include `input_tokens_details` if either side is non-null. Use the result of `sumTokenDetails`, then set `cached_tokens` (default zero).
- Apply the same rule to `output_tokens_details` with `reasoning_tokens`.

Validate with `requireNonNegativeSafeJsonInteger` using labels `OpenAI Responses usage.total_tokens` (validate left and right before other fields), `usage.input_tokens`, `usage.output_tokens`, `usage.input_tokens_details.cached_tokens`, and `usage.output_tokens_details.reasoning_tokens` in order, each prefixed with `OpenAI Responses `.

`sumTokenDetails(left, right)` uses the union of own keys, left first. For each key, if either side is a finite number, sum the finite numbers, counting the other value as zero if nonfinite. Otherwise recurse if either side is an object. Drop all other keys.

`billableUsageFromOpenAIResponsesResult({usage, service_tier})` returns null for falsy usage. Validate input, output, `cached_tokens` (omit undefined, reject null), and `cache_write_tokens` (default zero for undefined) with labels as above. `splitInclusiveInputTokens(input, cached, cacheWrite)` produces mutually exclusive `input` and `cacheRead`. Return `{input, cacheRead, cacheWrite, cacheWrite1h: 0, output, tier?}`, including `tier` when `billableServiceTier(service_tier)` is non-null.

`billableUsageFromOpenAIResponsesEvent(event)` returns null if `openaiResponsesResultFromStreamEvent` is null. Otherwise follow the preceding rule.

`openaiResponsesUsageOptions.createStreamAccumulator(ctx)` uses `observe` to retain the last non-null billable usage. Validation errors propagate. If `finish` has usage, return one `usageEntryFromTokenUsage`. Otherwise, if `completedNormally`, return `requestOnlyUsageEntry`. In all other cases return an empty array. A disconnected stream remains billable if it already reported usage. There is no `extractFromResult` or `extractFromError`.

`createOpenAIResponsesStreamCompletenessTracker()` considers a stream complete after an event matching `isOpenAIResponsesTerminalEvent` or `isOpenAIResponsesErrorEvent`.

### 6.2 `lib/affinity.ts`

See sections 9.7 and 9.11 of the common spec for shared types and functions. This protocol defines the following opaque slots.

| item | slot | domain |
|---|---|---|
| String `encrypted_content` on any item except a compact shim item | `encrypted_content` | `openai-responses.<type>.encrypted_content` |
| `program` with string `fingerprint` | `fingerprint` | `openai-responses.program.fingerprint` |
| Parts in the array content of `agent_message` matching `type: 'encrypted_content'` with a string value | `content.<i>.encrypted_content` | `openai-responses.agent_message.content.<i>.encrypted_content` |

`canonicalItemType` maps `compaction`, `compaction_summary`, and `context_compaction` to `compaction`. `carrierDomain(type, slot)` constructs the domain. A `LazyText` value does not count as a slot. Storage rules prevent `encrypted_content` and `fingerprint` from spilling.

**Requirements**

- `itemInheritsRequiredTarget(item)` requires an item other than a compact shim item and one of the three compaction types, `program`, or `program_output`.
- `blobRequiresOriginalTarget(item, decoded)` requires `owned` and the presence of `value` for compaction types. Other types follow the preceding function.
- `affinityRequiresOriginalTarget(item, affinity)` applies the same rule to decoded annotations (`originalValue` corresponds to `value`).

Thus compaction carriers without an original value, foreign blobs, `reasoning`, and `agent_message` do not require the original target.

**`unwrapOpenAIResponsesAffinity(payload, codec)`**

1. `opaqueBlobLocations(items, codec)` awaits `codec.unwrap` in item order. Within each item the order is `encrypted_content`, `fingerprint`, then content. Return a list of `{itemIndex, slot, contentIndex?, decoded}`.
2. If no `owned` exists, return the original payload and `ACCEPT_ALL_AFFINITY_ANALYSIS`.
3. Annotate items containing `owned` with `withOpaqueBlobAffinity` keyed by slot name. Annotate content parts directly on the part object under `encrypted_content`. Keep wire values unchanged, leave foreign blobs unannotated, and preserve references to other items.
4. `analyzeOpenAIResponsesRequest(items, locations)` processes items in order, tracking `latestOwnedTarget`.
   - Each owned blob updates it. Add required blobs to `requiredTargets`.
   - For an item requiring inheritance with no blobs of its own, set `inheritedRequiredTarget = latestOwnedTarget`. If present, add it to `requiredTargets`.
   - Create a record for each item with blobs or an inherited target. `synthetic` indicates an owned blob with `syntheticItem`.
5. Return `defineAffinityAnalysis(requiredTargets, evaluate)`.

`evaluateOpenAIResponsesCandidateRanking(analysis, candidate)`

- An unsatisfied inherited target or a required blob projecting to `reject` results in `rejected`.
- For non-synthetic items, `remove` projections accumulate `degrades`.
- If `reasoning` has an incompatible projection, drop the entire item, set `degrades = true`, and exclude it from preferred. Synthetic items also do not count toward preferred but do not count as degrades.
- `preferred` requires every inherited target’s `upstreamId` and `modelId` to match the candidate and all remaining projections to be `preferred`.

**`projectOpenAIResponsesAffinityIngress(payload, target)`**

`hasResponsesItemAffinityAnnotation(item)` checks for annotations on the item itself or any part of `agent_message`. Return unchanged if none exist. For each annotated item, proceed as follows.

1. Drop the item if any annotation is `syntheticItem`.
2. Apply `projectOpaqueBlobForTarget` to top-level slots. On incompatibility with `affinityRequiresOriginalTarget`, throw `Error('Invariant broken: selected candidate does not satisfy required OpenAI Responses affinity slot "<slot>"')`.
3. Drop the item if `reasoning` has an incompatible projection.
4. In a copy stripped of annotations, restore the original value for `preserve` and remove the key for `remove`.
5. For parts of `agent_message`, replace the value for `preserve`, remove the entire part for `remove`, and keep unannotated parts.

**`wrapOpenAIResponsesAffinityEgress(scope, source, {codec, affinity})`**

The first output item always carries affinity. Replayed history thus has an owned target that later items requiring inheritance (such as `program_output` without a blob) can use to select an upstream. A synthetic prefix does not affect candidate ranking. Only carriers with original values or carriers attached to real items favor the original target.

- `opaqueSlots(item)` returns the slots above. `replaceOpaqueSlots(item, replacements)` writes them back, replacing content parts by index.
- `createNaturalItemWrapper(options)` uses `wrapItem(item, outputIndex)` to wrap all slots concurrently, caching promises by `(outputIndex, slot, originalValue)`. Return the original item if there are no slots. `wrapResult(response)` processes each entry of `output` by array index. Caching ensures the same ciphertext for an item in `added`, `done`, and terminal events because each `wrap` uses a random IV.
- `canCarryAffinity(item)` accepts items other than compact shim items with type `reasoning`, any of the three compaction types, `agent_message`, or `program`.
- `addSequenceOffset(event, offset)` returns unchanged for zero offset, absent `sequence_number`, or an unsafe integer. Otherwise add the offset.
- `ensureItemCarrier(item, outputIndex)` returns unchanged if a slot already exists. Otherwise use `codec.wrap(undefined, affinity, domain)` to create a carrier without an original value. For `program` write `fingerprint`. For `agent_message` with array content append `{type: 'encrypted_content', encrypted_content}`, using the original length as the slot index. Otherwise write `encrypted_content`. Cache by `(outputIndex, slot)`. Throw `Error('OpenAI Responses item type <type> cannot carry affinity')` for types incapable of carrying affinity.
- `insertPrefix(originalIndex, sequence)` runs once. Emit a synthetic item with ID `rs_…` and type `reasoning`, first `added` (`{type, id, summary: []}`), then `done` (also including `encrypted_content`, domain `openai-responses.reasoning.encrypted_content`, and `syntheticItem: true`). Both events set `sequence_number` to `sequence + currentOffset` and each increments the offset by one. If upstream omits `sequence_number`, omit the key but still increment the offset.
- After insertion, increment `output_index` by one for events at or above `originalIndex` (validated with `requireNonNegativeSafeJsonInteger(…, 'OpenAI Responses output_index')`). Apply the sequence offset to all events.

`firstItem` holds the first visible item’s `{outputIndex, canCarry}`.

| Event | Handling |
|---|---|
| `output_item.added` | Wrap. If `firstItem` is unset, record it, inserting a prefix first if the item cannot carry affinity. |
| `output_item.done` | As above. If the item is `firstItem` and can carry affinity, apply `ensureItemCarrier`. |
| `response.completed`, `response.incomplete` | Wrap. If `firstItem` is unset, use `output[0]` (index zero). Insert a prefix at zero if the item cannot carry affinity or `output` is empty. Apply `ensureItemCarrier` to the first item. If a prefix exists, insert it into `output` at `originalIndex`. |
| `response.created`, `response.in_progress` | Wrap. If `firstItem` is unset and `output[0]` exists, record it and insert as needed. Add any prefix to `output`. Skip `ensureItemCarrier`. |
| `response.queued`, `response.failed` | Wrap and include any prefix. Do not establish `firstItem`. |
| Other | Shift index and sequence |

If the first item can carry affinity but has no slot, it lacks a carrier at `added` and receives one at `done`. Pass upstream Err through unchanged and stop.

`stampOpenAIResponsesAffinityEgressStage` (`gateway:openai-responses:stamp-affinity-egress`) needs `candidate`, `upstream`, and `model` and reads and writes `response`. On success wrap the stream with `affinityCodecFor(auth)` and `affinityIdentity(upstream, model, candidate.rules)`.

### 6.3 `lib/response-resource.ts` and `stages/complete-response-resource.ts`

Every client-visible response resource includes all keys required by OpenResponses.

| Symbol | Behavior |
|---|---|
| `stated(candidates, fallback)` | First value other than null or undefined, otherwise fallback |
| `observed(candidates)` | First defined value (including null), otherwise null |
| `completeTool(tool)` | For `function`, fill missing `description`, `parameters`, and `strict` with null. Leave other tools unchanged. |
| `completeText(text)` | `{...text, format: text.format ?? {type: 'text'}}` |
| `completeReasoning(r)` | Preserve null. Otherwise fill missing `effort` and `summary` with null. |
| `completeUsage(u)` | Supply `input_tokens_details: {cached_tokens: 0}` and `output_tokens_details: {reasoning_tokens: 0}` if missing. Preserve existing values. |
| `completeUsageOrNull(u)` | null or `completeUsage` |
| `extractResponseResourceRequestDefaults(payload, fileStore)` | Exclude `input` first, then await recursive materialization of all remaining fields, including instructions and tool masks. Preserve key order and propagate read failures. |

`completeResponseResource(upstream, {request, createdAt, stored}, terminal)` returns `{...upstream, …}`. Existing upstream keys retain their positions. Append new keys in the following order.

1. Set `created_at: createdAt`, set `completed_at` to `floor(Date.now() / 1000)` for terminal events and null otherwise, then set `store: stored` and `previous_response_id: request.previous_response_id ?? null`. These override upstream values.
2. Apply `stated([upstream, request], fallback)` to `tools` (`[]`, then `completeTool` per tool), `tool_choice` (`auto`), `truncation` (`disabled`), `parallel_tool_calls` (true), `text` (`{}`, then `completeText`), `top_p` (1), `presence_penalty` (0), `frequency_penalty` (0), `top_logprobs` (0), `temperature` (1), `background` (false), `service_tier` (`default`), and `metadata` (`{}`).
3. Apply `observed([upstream, request])` to `instructions`, `max_output_tokens`, `max_tool_calls`, `safety_identifier`, `prompt_cache_key`, and `reasoning` (then `completeReasoning`).
4. Take `usage` only from upstream, defaulting to null.

Like other fields, `background` passes upstream as supplied and is echoed here in the response on the same connection.

`completeOpenAIResponsesEventResource(event, sources)` completes `queued`, `created`, and `in_progress` with `terminal = false` and `completed`, `incomplete`, and `failed` with true. Return other events unchanged.

`completeOpenAIResponsesResourceStage` (`gateway:openai-responses:complete-response-resource`) needs `payload` and reads and writes `response`. Capture `sources` before calling downstream so the stream does not retain `input`. Set `createdAt = floor(startedAt / 1000)` and `stored = httpSessionWritesState(retentionSeconds, payload.store)`. The stage sits above manage-session and sees the client’s original `previous_response_id`.

### 6.4 `stages/collect-stream.ts`

In `createOpenAIResponsesCollector(dump, {recordFrames = true})`, `push` first checks `recordFrames` and, if enabled, calls `dump?.frame(eventFrame(event))` before forwarding the event to `createOpenAIResponsesEventAccumulator`. `finish` inspects `outcome()`.

| outcome | Result |
|---|---|
| `response` | Success. When `status` is `failed`, call `dump?.failed('OpenAI Responses response.failed')` and still return the resource with an HTTP success status. |
| `error` | Call `dump?.failed(message)` with the top-level event message, falling back to `error.message`. Return `protocolError(openaiResponsesErrorHttpStatus(event), errorEventWithoutSequence(event))`. |
| Other | `Error(OPENAI_RESPONSES_MISSING_TERMINAL_MESSAGE)`, `dump?.failed`, `protocolError(502, openaiInternalErrorPayload(error))` |

- `openaiResponsesErrorHttpStatus(event)` uses `event.error` if it is an object. Otherwise remove `type` and `sequence_number` and pass the remaining fields to `openaiErrorHttpStatus`.
- `errorEventWithoutSequence(event)` removes `sequence_number` and retains `type: 'error'`.
- `renderOpenAIResponsesStreamError(cause)` — `protocolError(502, openaiInternalErrorPayload(cause))`.

`collectOpenAIResponsesStreamStage = createCollectStreamStage('openaiResponses', …)`. `collectOpenAIResponsesCompactStreamStage` (`gateway:openai-responses-compact:collect-stream`) has no `stream` input, always collects, and skips frame recording. On success pass the body to `completeOpenAIResponsesCompaction(body, floor(startedAt / 1000))`. Exceptions propagate as stage panics.

### 6.5 `stages/encode-protocol-response.ts`

Both stages use `createEncodeInboundProtocolResponseStage` with `wrapNonJson` set to `wrapNonJsonOpenAIResponsesError`.

| | name | Other behavior |
|---|---|---|
| `encodeOpenAIResponsesResponseStage` | `gateway:openai-responses:encode-protocol-response` | Set header `x-reasoning-included: true` on successful streaming and non-streaming responses. When `clientSettings.openaiResponsesPingKeepAlive.value` is true use `PING_KEEP_ALIVE_FRAME` as the keepalive frame. Otherwise use the default comment. |
| `encodeOpenAIResponsesCompactResponseStage` | `gateway:openai-responses-compact:encode-protocol-response` | None |

`DONE_FRAME` is `sseFrame('[DONE]')`. `PING_KEEP_ALIVE_FRAME` has event `ping` and data `{"type":"ping"}`.

`createOpenAIResponsesSseHandlers` tracks `announced` (the most recent `response` field), `upstreamFailure`, `nextSequence = 0`, `emittedTerminal`, and an event accumulator. Set `panicLogMessage` to `OpenAI Responses streaming panic`. For each outgoing event call `dump?.frame` before `openaiResponsesProtocolFrameToSSEFrame`.

`onEvent(raw)`

1. Ignore events after emitting a terminal event.
2. If `sequence_number` is undefined, supply `nextSequence`. For a safe integer, set `nextSequence = max(nextSequence, value + 1)`.
3. If the `response` key exists, update `announced`. Feed the event to the accumulator.
4. If `isOpenAIResponsesErrorEvent` matches, record `upstreamFailure` and call `dump?.failed(message)`.
   - If the `error` key exists, read all fields from it and use `{code: error.code ?? 'server_error', message, type?, provider_specific_fields?}`. For a string or `false`, only the default code survives JSON encoding. For `null`, call `onError` with `TypeError: Cannot read properties of null (reading 'code')`.
   - Otherwise, if the `message` key exists, use `{code: code ?? 'server_error', message, provider_specific_fields?}`.
   - Otherwise use `{code: 'server_error', message: 'OpenAI Responses stream error'}`.
5. Emit the event. For a terminal event also emit `[DONE]`. For `response.failed` additionally call `dump?.failed(response.error?.message ?? 'OpenAI Responses response.failed')`.

`onEof` emits nothing if a terminal event has already been sent or `upstreamFailure` is absent (omit `[DONE]` too). Otherwise emit a failure trailer.

If `announced` is absent, the failure trailer contains only `[DONE]`. Otherwise it contains `response.failed` (`{...announced, status: 'failed', output: completedItems, incomplete_details: null, error: failure}` with sequence `nextSequence`) followed by `[DONE]`.

`onError(error)` emits only the failure trailer for an existing `upstreamFailure`. Otherwise use `toInternalDebugError(error)` to produce `failure = {code: 'internal_error', message, provider_specific_fields: {name, stack?, cause}}`, emit `{type: 'error', sequence_number, code, message, param: null, error: failure}`, then emit the failure trailer. This path skips the `emittedTerminal` check.

## 7. Compaction

### 7.1 `lib/compact.ts`

In the portable compaction container, `encrypted_content` is `encodeBase64UrlJson([message])`, an unencrypted array of canonical input items.

| Symbol | Behavior |
|---|---|
| `isShimCompactionPayload(v)` | An array of JSON objects each with a string `type`. An empty array qualifies. |
| `isOpenAIResponsesCompactShimItem(item)` | A compaction-type item whose `encrypted_content` is a string decoding to a value satisfying the preceding rule |
| `encodeShimCompactionPayload(text)` | Encodes `[{type: 'message', role: 'user', content: [{type: 'input_text', text}]}]` |
| `expandShimCompactionItems(payload)` | Replace containers with their items. Keep other items, including undecodable ones. Return the original payload if nothing matches. |
| `containsCompactionTrigger(input)` | An item with `type: 'compaction_trigger'` exists |
| `summaryTextFrom(items)` | For all `message` items concatenate `output_text` text directly regardless of role. |
| `summarizationUserMessage(text)` | A message with role `user` and a single `input_text` block |
| `compactShimFallbackWarning()` | `console.warn('Floway: OpenAI Responses compact shim cache-sharing summarization returned no assistant text; retrying with the legacy system-prompt summarizer')` |
| `buildCompactionEnvelope(cmpId, text, upstream)` | `{...upstream, id: 'resp_compact_shim_<uuid>', object: 'response.compaction', output: [{type: 'compaction', id: cmpId, encrypted_content}]}` with content `encodeShimCompactionPayload(SUMMARY_PREFIX + "\n" + text)` |
| `missingCompactionUsage()` | Throw `UpstreamContractError('OpenAI Responses compaction upstream reported no token usage; the compaction resource requires it', {status: 200, contentType: 'application/json', bodySnippet: ''})`. The host renders it as 502. |
| `completeOpenAIResponsesCompaction(r, createdAt)` | `{...r, object: 'response.compaction', created_at, usage: completeUsage(r.usage ?? missingCompactionUsage())}` |
| `collectOpenAIResponsesStreamToResult(scope, stream)` | Feed the entire stream to the accumulator. On Err stop and throw `operationStreamErrorToError`. Otherwise use `accumulator.result()` (see the protocol spec for errors). Reading to EOF lets metering settle normally. |
| `collectSummaryTurnFromStream` | `{response, text: summaryTextFrom(response.output)}` |
| `syntheticStreamFromResult(scope, result, terminal?)` | Yield `openaiResponsesResultToEvents(result, {genericOutputItems: true, terminal?})` one event at a time. Check for abort before each yield and stop immediately if canceled. |

Compare the fixed strings in vector file `compact-constants.json` byte for byte. They are `SUMMARIZATION_PROMPT`, `CACHE_SHARING_SUMMARIZATION_PROMPT` (the preceding prompt plus a blank line and `Do not call any tools while writing this summary; respond with text only.`), `SUMMARY_PREFIX`, `EXACT_REPEAT_PREFIX`, and `EXACT_REPEAT_SUFFIX`. See the source attribution (openai/codex, Apache-2.0) and include it in `NOTICE`.

`runSimulatedCompaction({originalPayload, scope, runGenerate})`

1. Build history from input excluding `compaction_trigger`. Each call uses payload `{...originalPayload, input, store: false}`, retaining tools, instructions, and other fields for upstream cache hits.
2. First append `summarizationUserMessage(CACHE_SHARING_SUMMARIZATION_PROMPT)` to history. Return an error response as `{kind: 'error', outcome}`. If the trimmed text is nonempty, succeed using the original untrimmed text in the envelope.
3. Otherwise warn and retry with `[system message(SUMMARIZATION_PROMPT), …history, user message('<system-reminder>Produce the handoff summary now per the instructions above.</system-reminder>')]`. If text is still empty, throw `Error('OpenAI Responses compact shim: the summarization turn closed no assistant text to summarize')`.
4. If the retry succeeds, sum usage across both calls and take the head and other fields from the second.
5. Always call `scope.cancel(call)` for each call. The result carries that call’s `upstreamTranslation`. The item ID is `cmp_…`.

`runDecryptCompactionOutput({nativeResult, scope, runReplay})` processes `output` in order. Preserve non-compaction items and items whose `encrypted_content` is not a string. For each eligible compaction item, follow these steps.

1. Use replay payload `{input: [system EXACT_REPEAT_PREFIX, item, system EXACT_REPEAT_SUFFIX], store: false}` with no additional fields.
2. Return error responses immediately, discarding completed results.
3. If text length is zero, throw `Error('OpenAI Responses compact decryption: the replay turn closed no assistant text')`. Do not trim.
4. Accumulate usage. Preserve other item fields and replace `encrypted_content` with `encodeShimCompactionPayload(text)` without adding `SUMMARY_PREFIX`.
5. Cancel the call regardless of outcome.

If there are no compaction items, throw `Error('OpenAI Responses compact decryption: native compaction returned no compaction output item')`. Take `upstreamTranslation` from the last replay that supplies it.

### 7.2 `stages/shim-compact.ts`

`compactResponseSlots()` requires `response` and allows optional `upstreamTranslation` for needs, provides, and shortCircuit. `shimOpenAIResponsesCompactStage` (`gateway:openai-responses:shim-compact`) needs `model`, `payload`, and `action` and provides `payload` and `action`.

1. Always run `expandShimCompactionItems` first.
2. If `action` differs from `compact` and there is no `compaction_trigger`, call `next`.
3. For targets other than `openaiResponses` use mode `shim`. Otherwise use `model.options.openaiResponsesCompaction`.

| Mode | Behavior |
|---|---|
| `native` | With the expanded payload and original `action`, call `next` and return its result unchanged. |
| `shim` | Run `runSimulatedCompaction` with `action: 'generate'` for each call. Return error outcomes directly. On success return a synthetic stream whose terminal event depends on `status`. |
| `native-decrypt` | First make a native call with the original `action`. On error return `response` and `upstreamTranslation`. Collect the full result and cancel the call, then run `runDecryptCompactionOutput` with replay `action` set to `generate`. On success use the native call’s head. If the original `action` was `compact`, force the terminal event to `response.completed`. |

Synthetic stream events `added` and `done` contain identical complete items. Intermediate calls run through every lower stage, bypassing affinity egress and session processing. Only the final compaction item gets stamped and stored. The portable container is not an opaque blob, so stamp-affinity-egress inserts synthetic reasoning before it. The `/responses/compact` result also includes this item.

The upstream layer converts native `/responses/compact` responses to event streams with `openaiResponsesCompactionToEvents`, so this module handles streams exclusively.

## 8. Vectors

All three Responses specs share `internal/gateway/dataplane/chat/openairesponses/testdata/vectors`.

### 8.1 Single-function vectors

`<symbol>.json` follows the [README](README.md) format. A return value of `"unchanged"` means the function returned the original input reference. These files have additional conventions.

| File | args and result |
|---|---|
| `applyOpenAIResponsesRoleCompatibility`, `normalizeOpenAIResponses*`, `forceOpenAIResponsesStoreFalse`, `stripOpenAIResponsesPromptCacheKey`, `nullOpenAIResponsesUnresolvedFunctionCallNamespace` | The second argument lists only relevant options. Others take default values. |
| `openaiResponsesTargetPicker` | `[endpoints]` yields `[canServe, pick result or {name, message}]` |
| `openaiResponsesStreamErrorMessage` | `{"$e": m}` represents `Error(m)` |
| `createClientEventRestorer` | `[events, targetNamespace, declaredNames]` yields a new event, `"same"`, or `{error}` per entry. Stop on error. |
| `createDownstreamSequence` | List of operations. `"take"` calls `take()` and objects invoke `renumber`. |
| `runSimulatedCompaction` | `[summary text per call]` yields each call’s payload, warning arguments, and return value. History contains one user message. |
| `web-search-tool`, `image-generation-tool` | `[declaration, toolName]` yields the canonical declaration and complete function tool |
| `web-search-tool-description` | `[declaration]` yields the canonical declaration and description |
| `websocket-session-memory` | List of operations described below |

Functions requiring the current time use `1800000000999`. Operations in `websocket-session-memory` share a connection session with zero retention. The second element is `<apiKeyId>:<turn>`. Identical values share a store. `now` sets the time, `load` invokes `loadSnapshot`, `loadInput` invokes `loadInputItems(items, items)`, and `item` returns a loaded item or null. `stage`, `persist`, and `commit(responseId, mode, ids)` invoke the corresponding methods. For `evict` the second element is the API key. `stored_*` denotes a random storage key.

### 8.2 Scenarios

`scenario-<topic>.json` runs the complete reference pipeline from `inbound.http.*` or `inbound.ws.messages` through the response. The test override in section 7.3 of the common spec replaces the upstream at the dispatch boundary. All other stages use real implementations. Topics include `http`, `session`, `target`, `compact`, `affinity`, `hosted-loop`, `hosted-web-search`, `hosted-image`, `hosted-image-lazy`, `hosted-edge`, and `websocket`.

Scenario fields are defined below.

| Field | Default | Meaning |
|---|---|---|
| `route` | Required | `responses`, `compact`, or `websocket` |
| `settings` | `{}` | API key–level client settings |
| `upstreams` | One | Insert `{id = up_test_1, kind = custom, models}` in order. Models default to `{id: "gpt-test", upstreamModelId: "<id>-wire", endpoints: {openaiResponses: {}}, limits: {max_output_tokens: 4096, max_context_window_tokens: 128000}, opaqueBlobCompatibilityScope: {bindToUpstream: true}}`. `options` overrides test defaults (native shims, other settings disabled or preserved). |
| `aliases` | None | Model aliases with selection `first-available` |
| `search` | None | `config` overrides web search configuration. `queries` and `images` specify per-query backend replies, while `pages` specifies shared replies. Replies are `{result}`, `{error}`, `{sleepMs}`, or `{wait: "abort"}`. `disabled` means no backend. |
| `fetch` | None | Maps URLs to external image responses `{status, headers, bodyBase64}` or `{error}` |
| `files` | Empty store | fileStore contents mapping keys to base64. In `body`, `{"$lazyText": [chunk]}` becomes `LazyText` after parsing. |
| `failWrites` | None | Repository method `method` fails after `after` successes with `message`. |

The fake clock starts at `1800000000000`. HTTP scenarios jump to the next timer when all work blocks. Only `sleepMs` advances WebSocket scenarios. The API key is `key_pipeline_test` and `serverSecret` is a 64-character `ab…` string. `Math.random` returns zero. imageProcessor returns UTF-8 `webp:<input length>`.

HTTP `turns` entries contain `body` (JSON) or `rawBody` (`InboundHttpRequestBody`), `headers`, `nowMs`, `exchanges`, `abortAfterMs`, `abortAfterFrame` (abort after receiving frame N), and `read` (read only N frames). Turns in a scenario share a repository. WebSocket `steps` entries include `send` (JSON) or `sendText`, `auth` (fail subsequent authentication with `{status, reason, message}`, reset with null), `abort` (disconnect), `close` (end input), and `sleepMs`. Wait for idle after each step before recording.

Consume `exchanges` in upstream call order. `op` defaults to `openaiResponses`. `sleepMs` delays the response. `wait: "abort"` waits for cancellation and returns aborted. `throw: {name, message}` makes the handler throw. `error` specifies an OperationError (`kind`, `status`, `headers`, `body`, or for `transport`, `message` and `type`, with type `transport` indicating `HttpTransportError`). `events` specifies a stream and `result` a scalar. `head` defaults to 200. The following control elements apply inside `events`.

| Element | Meaning |
|---|---|
| `{"$sleepMs": n}` | Wait and yield aborted if canceled while waiting |
| `{"$wait": "abort"}` | Wait for cancellation and yield aborted |
| `{"$wait": "ignoreAbortMs", "ms": n}` | Finish n milliseconds after cancellation |
| `{"$graceful": "accept"｜"reject"｜"ignore"}` | Register a graceful interrupt handler and its response |
| `{"$wait": "interrupt"}` | Wait for handler invocation |
| `{"$err": {kind, message}}` | Yield Err and stop |
| `{"$throw": {name, message}}` | Throw an error |

`expect`

| Field | Contents |
|---|---|
| `status`, `headers` | Response head. Record WebSocket upgrade headers in the first step. |
| `body` | JSON text for non-streaming responses, or `{"kind": "none"}` if there is no body |
| `frames` | SSE frames `{event?, data}`, comments, or `{"$err": …}` terminating the stream |
| `sent` | WebSocket message text |
| `panic`, `streamPanic` | Error thrown by the pipeline or stream. For `panic`, `status` and `body` come from the host renderer. |
| `requests` | Upstream calls `{op, upstreamId, modelId, action?, anthropicBeta?, payload}`. `payload` is the value received at the dispatch boundary. `{"$schemaOf": "web-search-tool.json"}` denotes `parameters` in that file. |
| `usage` | Usage records written |
| `trace` | Event order |

Random values use placeholders numbered by first occurrence within a scenario. `resp_«1»` and similar placeholders denote random IDs. `«blob1»` denotes gateway ciphertext detailed in the scenario’s `blobs`. `affinity` contains the `AffinityCodec.unwrap` result and domain. `sidecar` contains the domain and payload decoded by the sidecar codec. Both can nest. Input placeholders refer to actual values from earlier outputs. Tests should decode with their own codecs and substitute before comparing. `<stack>` denotes stack text.

Compare `frames`, `sent`, and `body` as text, including object key order. Ignore key order for `requests` and `usage`. In `trace`, the relative order of `repo.*` writes, `upstream.*`, `search`, `fetch`, `file.*`, and `frame` (consumer receives frame n) is contractual. Storage precedes the corresponding event and upstream reads occur on demand. Compare `dump.*` entries only relative to one another. Record `ws.sent` when the consumer dequeues the message from the send queue. Ignore its order relative to `turn.persistDump`.
