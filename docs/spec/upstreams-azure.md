# upstreams/azure

Azure OpenAI and Azure AI Foundry use a static API key for authentication. There is no token exchange, account state, quota collection or retry. Operators configure all models manually.

Dependencies

- `upstreams/core/shared`: `modelsField`, `nonEmptyStringField`, `isRecord`, `joinBaseAndPath`, `createSnapshotConfigReader`, `publicModelId`, `resolveEffectiveOptions`, `kindForEndpoints`, `requireDecisionTarget`. See `upstreams-core-shared.md`.
- `upstreams/core/runtime`: for all stages and key specifications including `PROTOCOL_OPS` and `UPSTREAM_REQUEST` see `upstreams-core-stages.md`. For `createManageOpenAIResponsesSessionBranch`, `createSendOpenAIResponsesWebSocketStage` and `toWebSocketUrl` see `upstreams-core-responses-session.md`.
- `upstreams/core/control-plane`: `upstreamModelSchema`, `cloneValue`, `hasSecret`, `statelessUpstream`.
- `libs/protocols`: `serializeOpenAIImagesEditsRequest`, `serializeModelPathOpenAIAudioTranscriptionRequest`, `DEFAULT_DECISION_PATHS`, `fillEmptyNamespaceDescriptions`, `toCompactPayloadShape`, `buildOpenAIResponsesWebSocketBody`.
- `libs/translate`: `serializeDecisionRequest`.

JavaScript behavior used here includes WHATWG `URL` parsing, normalization and property assignment, `URLSearchParams` encoding, `encodeURIComponent`, the `trim` whitespace set and object spread key order.

## Vectors

Runtime vectors are in `internal/upstreams/azure/testdata/vectors/` and control plane vectors in `internal/upstreams/azure/controlplane/testdata/vectors/`.

`scenario-<op>.json` follows the format in `upstreams-core-scenarios.md`. `pipeline` names the operation in `azurePipelines`. Random multipart boundaries appear as `<random:N>`. Identical placeholders within a scenario represent identical values. `contentLength` still reflects the actual 32-character boundary.

`constants.json` records `AZURE_DEFAULT_OPTIONS` and static registration fields.

## 1. endpoint.ts

The stored `endpoint` accepts any of these forms. Each operation derives its own URL.

| Form | Example |
|---|---|
| resource root | `https://r.openai.azure.com` |
| Foundry project | `https://r.services.ai.azure.com/api/projects/p` |
| OpenAI v1 | Path ending in `/openai/v1` with any prefix |
| Anthropic | Path exactly equal to `/anthropic`, `/anthropic/v1` or `/anthropic/v1/messages` |

| Symbol | Behavior |
|---|---|
| `AZURE_ENDPOINT_HOST_SUFFIXES` | `.openai.azure.com`, `.services.ai.azure.com` |
| `trimTrailingSlash(value)` | Strip all trailing `/` |
| `isFoundryProjectRootPath(path)` | Match `/^\/api\/projects\/[^/]+$/`. JavaScript `[^/]` matches newlines |
| `isAnthropicBasePath(path)` | The three case-sensitive values in the last row above |
| `isAzureEndpointHost(hostname)` | Ends with a listed suffix and is longer than that suffix |

### optionalHttpUrlField(value, label)

Return undefined for undefined input. Otherwise proceed in order.

1. Apply `nonEmptyStringField(value, label)`, trim, then apply `trimTrailingSlash`.
2. If the text contains `?` or `#`, `URL` cannot parse it, the protocol is neither `http:` nor `https:`, or search or hash is nonempty, report `Malformed {label}: must be an http(s) URL without query or fragment`.

Return the text from step 1 before `URL` normalization. This preserves host case, `..` segments and backslashes.

### azureEndpointField(value, label)

1. Apply `optionalHttpUrlField`. If undefined or empty, report `Malformed {label}: is required`.
2. If the protocol differs from `https:` or `URL.hostname` fails `isAzureEndpointHost`, report `Malformed {label}: must be an https Azure URL on *.openai.azure.com or *.services.ai.azure.com`.
3. If `trimTrailingSlash(URL.pathname)` is nonempty and matches none of the forms above, report `Malformed {label}: must be an Azure resource root, a Foundry project endpoint, an OpenAI v1 URL ending in /openai/v1, an /anthropic URL, an /anthropic/v1 URL, or an /anthropic/v1/messages URL`.

Validate the normalized `URL` and return the original unnormalized text. Ports and userinfo are allowed and retained in derived URLs.

### URL derivation

All functions below parse the endpoint with `URL`, so output hosts are lowercase and default ports are omitted.

| Function | Result |
|---|---|
| `azureOpenAiV1BaseUrl(endpoint)` | Keep paths ending in `/openai/v1`. Use `{path}/openai/v1` for Foundry projects and `/openai/v1` otherwise (including Anthropic). Strip trailing `/` |
| `azureResourceRootUrl(endpoint)` | Clear the path and strip trailing `/` |
| `azureAnthropicBaseUrl(endpoint)` | Replace the host suffix `.openai.azure.com` with `.services.ai.azure.com` when present. Always use path `/anthropic` |
| `azureOpenAiV1Url(endpoint, path, query?)` | `joinBaseAndPath(azureOpenAiV1BaseUrl(endpoint), path)`. Return directly for an empty or missing query. Otherwise append the entries of `URLSearchParams(query)` in order to `searchParams` and return `href`, retaining any query in the path |
| `azureDeploymentScopedOpenAIAudioTranscriptionUrl(endpoint, deployment)` | Use path `/openai/deployments/{encodeURIComponent(deployment)}/audio/transcriptions`, discard the original path, query and fragment, and set the query to `api-version=2025-04-01-preview` |

When `deployment` is `..`, `URL` removes that segment under path normalization rules. A lone surrogate throws `URIError`: `URI malformed`.

## 2. config.ts

`AzureUpstreamConfig` is `{endpoint, apiKey}`. Both fields are strings.

| Function | Behavior |
|---|---|
| `parseAzureUpstreamConfig(config)` | For non-objects report `Malformed azure upstream config: config must be an object`. Validate `endpoint` (`azureEndpointField` with label `azure upstream config: endpoint`), then `apiKey` (`nonEmptyStringField` with label `azure upstream config: apiKey`). Leave `apiKey` untrimmed. Drop unknown keys |
| `assertAzureUpstreamRecord(record)` | On kind mismatch report `Error`, `Expected azure upstream record, got {kind}`. Return a shallow copy of the record with the parsed config |
| `parseAzureConfigFromSnapshot(snapshot)` | `createSnapshotConfigReader("azure", parseAzureUpstreamConfig)`. On kind mismatch use `TypeError` with the same text |
| `validateAzureManualModels(value)` | See below |

`validateAzureManualModels` calls `modelsField(value, "azure")` first, then checks in order.

| Condition | Message |
|---|---|
| Empty list | `Malformed azure upstream config: models must be a non-empty array` |
| Any model has `kind` equal to `rerank` | `Malformed azure upstream config: rerank models require a custom upstream` |
| Any model has `kind` equal to `decision` and includes `decisionTarget` | `Malformed azure upstream config: decision target is not configurable on this upstream` |

These checks use the declared `kind` regardless of the kind inferred from endpoints.

## 3. defaults.ts, models.ts, registration.ts

Possible values of `AZURE_DEFAULT_OPTIONS`

| Value | Option |
|---|---|
| `standard` | `vendorDialect` |
| `auto` | `usageCachedTokensAccounting` |
| `cancel` | `onClientDisconnect` |
| `preserve` | `instructionRole`, `openaiResponsesStore` |
| `keep` | `inlineSystem` |
| `native` | `openaiChatCompletionsCustomTools`, `openaiResponsesCustomTools`, `openaiResponsesAgentMessages`, `openaiResponsesStandaloneToolOutput` |
| `shim` | `openaiResponsesCompaction`, `openaiResponsesWebSearch`, `openaiResponsesImageGeneration`, `openaiResponsesCollaboration`, `anthropicMessagesWebSearch`, `geminiGenerateContentWebSearch`, `geminiGenerateContentUrlContext` |
| false | `stripPromptCacheKey`, `emptyToolsToolChoiceNone` |
| true | `openaiResponsesNullUnresolvedFunctionCallNamespace`, `anthropicMessagesStripBillingAttribution` |
| `{preset: "off"}` | `openaiResponsesPersistentEffort` |

### projectAzureModels(record, manualModels)

Apply `assertAzureUpstreamRecord(record)` first, then convert each entry in order.

| Field | Value |
|---|---|
| `id` | `publicModelId(model)` |
| `upstreamModelId` | Original value (Azure deployment name) |
| `limits` | Shallow copy, defaulting to `{}` |
| `display_name` | Include if present, including an empty string |
| `pricing` | Include if present |
| `generation` | Include only when the inferred kind is `generation` and the model has this field |
| `kind` | `kindForEndpoints(endpoints)`, ignoring the declared kind |
| `endpoints` | Original reference |
| `upstreamData` | `{upstreamModelId}` |
| `options` | `resolveEffectiveOptions(AZURE_DEFAULT_OPTIONS, [record.optionOverrides, model.optionOverrides])` |
| `opaqueBlobCompatibilityScope` | Model value, defaulting to `{bindToUpstream: true}` |
| `decisionTarget` | Only for inferred kind `decision`, always `{protocol: "typesafe-systemone"}` |

The result omits `optionOverrides`.

### azureUpstreamRegistration

`kind` is `azure`, `catalogMode` is `local-manual`, `defaultOptions` is `AZURE_DEFAULT_OPTIONS` and `pipelines` is `azurePipelines`. Both `azureUpstreamRegistration.getModels(record, {manualModels})` and `projectManualModels` call `projectAzureModels`, defaulting `manualModels` to `[]`. Neither uses the fetcher or repo. There are no scheduled tasks.

## 4. pipelines/lib/headers.ts

Only the following headers go outbound. Client headers are never forwarded.

| Function | Result in order |
|---|---|
| `openAIHeaders(config, bodyKind = "json")` | `api-key` (Secret), when `bodyKind` is `json` add `content-type: application/json` |
| `anthropicHeaders(config)` | `x-api-key` (Secret), `anthropic-version: 2023-06-01` (`ANTHROPIC_VERSION`), `content-type: application/json` |

Multipart `content-type` is supplied by `serializeHttpRequestBody`.

## 5. pipelines/index.ts

`buildAzureHttpRequest(op, build)` wraps `createBuildHttpRequestStage` under the name `azure:{slug}:build-http-request`. It parses the snapshot config and calls `build(input, config)`. A parse failure throws out of the entire run before connecting.

`azurePipelines` has 10 operations named `azure:{slug}`. Azure omits `geminiGenerateContent`, `geminiGenerateContentCountTokens`, `rerank` and `alphaSearch`.

Except for `openaiResponses`, the stages run in order from build through `attachAnthropicBetaHeaderStage` (both Anthropic operations only), `createDecodeProtocolResponseStage(op)`, `readHttpResponseStage` and `sendHttpStage`. All requests use POST.

| op | URL | header | body |
|---|---|---|---|
| `openaiCompletions` | v1 `/completions` | OpenAI | `{...payload, model}` |
| `openaiChatCompletions` | v1 `/chat/completions` | OpenAI | `{...payload, stream: true, model}` |
| `anthropicMessages` | `{anthropicBase}/v1/messages` | Anthropic | `{...payload, stream: true, model}` |
| `anthropicMessagesCountTokens` | `{anthropicBase}/v1/messages/count_tokens` | Anthropic | `{...payload, model}` |
| `openaiEmbeddings` | v1 `/embeddings` | OpenAI | `{...payload, model}` |
| `openaiImagesGenerations` | v1 `/images/generations?api-version=preview` | OpenAI | `{...payload, model}` |
| `openaiImagesEdits` | v1 `/images/edits?api-version=preview` | OpenAI by body kind | `serializeOpenAIImagesEditsRequest(payload, model)` |
| `openaiAudioTranscriptions` | deployment URL | OpenAI by body kind | `serializeModelPathOpenAIAudioTranscriptionRequest(payload)` without `model` |
| `openaiAudioSpeech` | `/openai/v1/audio/speech` | OpenAI JSON | JSON with the upstream model ID |
| `decision` | `joinBaseAndPath(azureResourceRootUrl(endpoint), path)` | OpenAI | `serializeDecisionRequest(protocol, model, payload)` |

- “v1” means `azureOpenAiV1Url`. `model` is `model.upstreamModelId`.
- Overwrite existing `stream` and `model` in the payload in their original key positions. Append missing keys in order, `stream` then `model`.
- `AZURE_IMAGES_QUERY` is `api-version=preview`.
- `decision` first runs `requireDecisionTarget(model)` and throws if there is no target. Use `decisionTarget.path` as the path, defaulting to `DEFAULT_DECISION_PATHS[protocol]`. Models produced by `projectAzureModels` lack `path`, so the actual URL is `{resource root}/v1/systemone`. The baseline source comment says `/providers/microsoft/v1/systemone`. The code determines the result.

### openaiResponses

```
azure:openai-responses:normalize-payload
  └─ manage-session branch
       ├─ ws   ► sendOpenAIResponsesWebSocket
       └─ http ► build ► decodeOpenAIResponses ► readHttpResponse ► sendHttp
```

`azureNormalizeOpenAIResponsesPayloadStage` applies `fillEmptyNamespaceDescriptions` to the payload for generate and compact over both HTTP and WebSocket.

Session branch parameters for name `azure:openai-responses:manage-session`

| Parameter | Value |
|---|---|
| `resolveRetentionSeconds` | When `model.options.openaiResponsesStore` is `force-false` use 0, otherwise `AZURE_OPENAI_RESPONSES_RETENTION_SECONDS` (2592000 or 30 days) |
| `resolveScopeKey` | `azureOpenAiV1Url(endpoint, "/responses")`. Resumption survives API key changes and expires on endpoint changes |
| `resolveWebSocketEnabled` | true |

HTTP branch named `azure:openai-responses:http`

| action | URL | body |
|---|---|---|
| `generate` | v1 `/responses` | `{...payload, stream: true, model}` |
| `compact` | v1 `/responses/compact` | `{...toCompactPayloadShape(payload), model}` |

The decoder is `createDecodeOpenAIResponsesStage()` with no options.

WebSocket branch named `azure:openai-responses:ws` with stage `azure:openai-responses:send-ws`

- The URL is `toWebSocketUrl(azureOpenAiV1Url(endpoint, "/responses"))`.
- Headers are `openAIHeaders(config, "none")`, containing only `api-key`.
- The message is `buildOpenAIResponsesWebSocketBody(payload, model)`.
- `supportsGracefulInterrupt` is false. Azure does not acknowledge `response.interrupt`, so interruption becomes cancellation immediately.
- Message size is unlimited. There is no control event handler.

### Errors and retries

401, 429 and 5xx responses become `OperationError` unchanged with all response headers. Azure neither refreshes credentials nor retries. See `upstreams-core-responses-session.md` for resumption fallback within the session branch. Error bodies outside the protocol (such as `{"statusCode": 401, "message": …}`) remain `raw`.

## 6. control-plane/src/index.ts

`azureControlPlaneRegistration` sets `kind` to `azure` and `runtime` to `azureUpstreamRegistration`. There are no dedicated routes, state handling, `mergeConfigPatch` or `normalizeImportConfig`.

| Field | Contents |
|---|---|
| `createBodyFields.config` | `azureConfigSchema` requires a nonempty string `endpoint` and accepts `apiKey?` as an exact optional string that may be empty. Drop unknown keys |
| `createBodyFields.manual_models` | `azureManualModelsSchema` requires an array of `upstreamModelSchema` with at least one entry or reports `manual_models must be a non-empty array`. Any entry declaring `kind: "rerank"` triggers `rerank models require a custom upstream`. This refinement checks only the declared `kind` |
| `normalizeConfig(record)` | `assertAzureUpstreamRecord(record).config` |
| `validateManualModels` | `validateAzureManualModels` |

The schema checks shape only. `normalizeConfig` validates the URL rules and requires a nonempty API key.

| Serializer | Fields appended after `base` |
|---|---|
| `serializeRedacted(base, upstream, manualModels)` | `kind`, `config: {endpoint, apiKeySet}`, `manual_models`, `state` |
| `serializeFull(…)` | `kind`, `config: {endpoint, apiKey}`, `manual_models`, `state` |
| `serializeBlueprint(base)` | `kind`, `config: {endpoint: "", apiKey: ""}`, `manual_models: []`, `state: null` |

`apiKeySet` is `hasSecret(apiKey)`. `manual_models` is deep-copied via `cloneValue`. `state` is `statelessUpstream(upstream)` and throws for non-null state. The first two run `assertAzureUpstreamRecord` first, so invalid stored config prevents serialization.
