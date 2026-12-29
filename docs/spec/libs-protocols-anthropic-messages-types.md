# libs/protocols/src/anthropic-messages wire types

This document lists wire declarations from `sdk-stable.ts` and `sdk-beta.ts` and derived types from `index.ts`. These declarations have no runtime behavior. See `libs-protocols-anthropic-messages.md` for runtime functions. Go keeps wire payloads as open objects. Use this reference to check field names, optionality, discriminators, and known enum values.

## Notation

| Notation | Meaning |
|---|---|
| Sources S and B | S denotes the stable Messages API and B denotes beta. Beta type names omit the `Beta` prefix |
| (S) or (B) after a field | Applies only to that source. Different field declarations appear side by side |
| `name?` | Optional field. Fields without `?` should be present on the wire |
| `T\|null` | The entire field can be null. When preceded by ` / `, null is the last alternative |
| ` / ` | Alternatives. Lowercase words are string literals and capitalized words are type names |
| `num` | Number or raw number |
| `callers[]` | Array of `direct`, `code_execution_20250825`, `code_execution_20260120`, and `code_execution_20260521` |
| `Caller` | `DirectCaller`, `ServerToolCaller`, or `ServerToolCaller20260120` |
| `CacheControl` | `CacheControlEphemeral` |
| `X` and `XParam` on the same row | Response and request shapes match. Types referenced in requests also use the corresponding `Param` versions |

All enum values except `type` and `role` are open strings. Preserve unknown values verbatim. Floway combines stable and beta unions, so fields and members from both can appear in one payload.

## Top-level unions

### Content block

Response blocks (`ContentBlock`) by wire `type`:

- Common to stable and beta: `text`, `thinking`, `redacted_thinking`, `tool_use`, `server_tool_use`, `web_search_tool_result`, `web_fetch_tool_result`, `code_execution_tool_result`, `bash_code_execution_tool_result`, `text_editor_code_execution_tool_result`, `tool_search_tool_result`, `container_upload`.
- Beta only: `advisor_tool_result`, `mcp_tool_use`, `mcp_tool_result`, `compaction`, `fallback`, `mcp_tool_listing`.

Request blocks (`ContentBlockParam`) include all of the above plus:

- Shared: `image`, `document`, `search_result`, `tool_result`.
- Beta only: `tool_addition`, `tool_removal`.

Array elements of `tool_result.content` can be `text`, `image`, `search_result`, `document`, `tool_reference`, or `browser_state`.

### Other unions

| Union | Members |
|---|---|
| `StopReason` | `end_turn`, `max_tokens`, `stop_sequence`, `tool_use`, `pause_turn`, `refusal`, `model_context_window_exceeded`, plus `compaction` in beta |
| `TextCitation`, `TextCitationParam` | `char_location`, `page_location`, `content_block_location`, `web_search_result_location`, `search_result_location` |
| `ToolUnion` | Stable: `Tool`, `ToolBash20250124`, four `CodeExecutionTool*` variants, `BrowserToolset20260801`, `MemoryTool20250818`, `ComputerToolset20260801`, `ToolTextEditor20250124`, `ToolTextEditor20250429`, `ToolTextEditor20250728`, three `WebSearchTool*` variants, four `WebFetchTool*` variants, two `ToolSearchTool*` variants. Beta adds `ToolBash20241022`, three `ToolComputerUse*` variants, `ToolTextEditor20241022`, `AdvisorTool20260301`, `MCPToolset` |
| `ResponseToolUnion` (B) | Same as beta `ToolUnion` with `Tool` replaced by `ResponseTool` |

| Alias | Source | Values |
|---|---|---|
| `BashCodeExecutionToolResultErrorCode` | S | `invalid_tool_input`, `unavailable`, `too_many_requests`, `execution_time_exceeded`, `output_file_too_large` |
| `BrowserStateChange` | S+B | `BrowserStateChangeTabOpened`, `BrowserStateChangeDownloadStarted`, `BrowserStateChangeDownloadCompleted`, `BrowserStateChangeDownloadFailed` |
| `CacheMissReason` | S+B | `CacheMissModelChanged`, `CacheMissSystemChanged`, `CacheMissToolsChanged`, `CacheMissMessagesChanged`, `CacheMissPreviousMessageNotFound`, `CacheMissUnavailable` |
| `CodeExecutionToolResultBlockContent` | S+B | `CodeExecutionToolResultError`, `CodeExecutionResultBlock`, `EncryptedCodeExecutionResultBlock` |
| `CodeExecutionToolResultBlockParamContent` | S+B | `CodeExecutionToolResultErrorParam`, `CodeExecutionResultBlockParam`, `EncryptedCodeExecutionResultBlockParam` |
| `CodeExecutionToolResultErrorCode` | S+B | `invalid_tool_input`, `unavailable`, `too_many_requests`, `execution_time_exceeded` |
| `ContentBlockSourceContent` | S+B | `TextBlockParam`, `ImageBlockParam` |
| `FallbacksParam` | B | `FallbackParam[]`, `default` |
| `InputTransformation` | B | `ThinkingDroppedInputTransformation`, `ThinkingMismatchAllowedInputTransformation` |
| `IterationsUsage` | B | Array of `MessageIterationUsage`, `CompactionIterationUsage`, `AdvisorMessageIterationUsage`, `FallbackMessageIterationUsage` |
| `MessageCreateParamsContainer` | S | `ContainerParams`, `string` |
| `Model` | S | `claude-sonnet-5-5`, `claude-fable-5-1`, `claude-opus-5-5`, `claude-mythos-5-1`, `claude-sonnet-5`, `claude-fable-5`, `claude-mythos-5`, `claude-opus-5`, `claude-opus-4-8`, `claude-opus-4-7`, `claude-mythos-preview`, `claude-opus-4-6`, `claude-sonnet-4-6`, `claude-haiku-4-5`, `claude-haiku-4-5-20251001`, `claude-opus-4-5`, `claude-opus-4-5-20251101`, `claude-sonnet-4-5`, `claude-sonnet-4-5-20250929`, or any string |
| `TextEditorCodeExecutionToolResultErrorCode` | S | `invalid_tool_input`, `unavailable`, `too_many_requests`, `execution_time_exceeded`, `file_not_found` |
| `ThinkingConfigParam` | S+B | `ThinkingConfigEnabled`, `ThinkingConfigDisabled`, `ThinkingConfigBetweenTools`, `ThinkingConfigAdaptive` |
| `ThinkingPrefixMismatchBehavior` | B | `error`, `drop_block` |
| `ToolChoice` | S+B | `ToolChoiceAuto`, `ToolChoiceAny`, `ToolChoiceTool`, `ToolChoiceNone` |
| `ToolSearchToolResultErrorCode` | S | `invalid_tool_input`, `unavailable`, `too_many_requests`, `execution_time_exceeded` |
| `WebFetchToolResultErrorCode` | S+B | `invalid_tool_input`, `url_too_long`, `url_not_allowed`, `url_not_in_prior_context`, `url_not_accessible`, `unsupported_content_type`, `too_many_requests`, `max_uses_exceeded`, `unavailable`, `content_too_large` |
| `WebSearchToolResultBlockContent` | S+B | `WebSearchToolResultError`, `WebSearchResultBlock[]` |
| `WebSearchToolResultBlockParamContent` | S+B | `WebSearchResultBlockParam[]`, `WebSearchToolRequestError` |
| `WebSearchToolResultErrorCode` | S+B | `invalid_tool_input`, `unavailable`, `max_uses_exceeded`, `too_many_requests`, `query_too_long`, `request_too_large` |

## Derived Floway types (index.ts)

### TextValue positions

Request types take a type parameter `T`. `T` is a string or `TextValue` (possibly `LazyText`). Only the following positions vary with `T`. All other strings remain plain strings.

| Position | Type |
|---|---|
| Message `content`, payload `system` | T or a list of blocks |
| `text` block's `text`, `thinking` block's `thinking` | T |
| `image` or `document` field `source.data` when source `type` is `base64` or `text` | T |
| `image` or `document` field `source.url` when source `type` is `url` | T |
| `document` field `source.content` when source `type` is `content` | T or a list of blocks. Apply this table recursively within blocks |
| `tool_result`, `mcp_tool_result` field `content` | T or the corresponding nested block list, retaining optionality |
| `search_result.content` | Array of text blocks with T text |
| `compaction.content` | T or null, retaining optionality |

Text stays unchanged when `source.type` is `file` and within `redacted_thinking.data`. HTTP eligibility follows the finite [spill schemas](libs-protocols-common.md#spill-schemas).

### Request

`AnthropicMessagesPayload<T>` combines the stable and beta versions of `MessageCreateParamsBase` with the adjustments below. It excludes `model`. The caller carries the model separately.

| Field | Type |
|---|---|
| `messages` | `AnthropicMessagesMessage<T>[]`, required |
| `max_tokens` | num, required |
| `system?` | T or a list of `text` blocks |
| `metadata?` | `{user_id?: string or null}` |
| `stop_sequences?` | string[] |
| `stream?` | bool |
| `temperature?`, `top_p?`, `top_k?` | num |
| `tools?` | `AnthropicMessagesTool[]` |
| `tool_choice?` | `ToolChoice` |
| `thinking?` | `AnthropicMessagesThinkingConfig`, the beta version of `ThinkingConfigParam` |
| `output_config?` | Beta version of `OutputConfig` |
| `service_tier?` | `auto`, `standard_only`, or another string |
| `speed?` | `standard`, `fast`, another string, or null. `fast` is the standard client signal for requesting Fast Mode. The official wire format requires `anthropic-beta: fast-mode-2026-02-01` |
| Remaining fields | Other optional fields in the `MessageCreateParamsBase` row |

SDK parameters `betas`, `user_profile_id`, and `workspace_id` travel in HTTP headers and are excluded from the body.

| Type | Shape |
|---|---|
| `AnthropicMessagesMessage` | Message with role `user`, `assistant`, or `system`. All include `content` and optional `clear_at` and `output_config`. `messages` allows the `system` role |
| `AnthropicMessagesMetadataEx` | `Metadata` plus arbitrary fields for forwarding to protocols with string metadata maps |
| `AnthropicMessagesDocumentBlockEx` | `document` block with `source` set to `{type: "base64", media_type: any string, data: T}` and optional nullable `cache_control`, `citations`, `context`, `title`. MIME types extend beyond `application/pdf` |
| `AnthropicMessagesToolResultBlockEx` | `tool_result` with the document from the preceding row also allowed in the content list |
| `AnthropicMessagesClientTool` | `name` and `input_schema` required. `type?` is `custom` or null. `description?`, `strict?`, `allowed_callers?: string[]`, `defer_loading?`, `eager_input_streaming?` (nullable), `input_examples?: object[]`, `cache_control?` (nullable) |
| `AnthropicMessagesNativeWebSearchTool` | Three versions of `WebSearchTool*` with `name` widened to any string and `allowed_callers` widened to string[] |
| `AnthropicMessagesNativeTool` | Members of `ToolUnion` except `Tool` and `WebSearchTool*` |
| `AnthropicMessagesTool` | One of the three tool types above |

The remaining exported aliases refer directly to these declarations: `AnthropicMessagesTextBlock`, `AnthropicMessagesTextBlockParam`, `AnthropicMessagesImageBlock` (`ImageBlockParam`), `AnthropicMessagesImageSource`, `AnthropicMessagesSearchResultBlock`, `AnthropicMessagesWebSearchResultBlock`, `AnthropicMessagesToolUseBlock`, `AnthropicMessagesServerToolUseBlock`, `AnthropicMessagesWebSearchToolResultBlock` and its `Param` version, `AnthropicMessagesThinkingBlock`, `AnthropicMessagesRedactedThinkingBlock`, `AnthropicMessagesCacheControl`, `AnthropicMessagesTextCitation`, `AnthropicMessagesTextCitationParam`. The `AnthropicMessagesWebSearchToolResultError` field `error_code` accepts only values from `ANTHROPIC_MESSAGES_WEB_SEARCH_ERROR_CODES`.

### Response

`AnthropicMessagesResult`:

| Field | Type |
|---|---|
| `id`, `model` | string |
| `type`, `role` | `message`, `assistant` |
| `content` | List of response blocks |
| `stop_reason` | `StopReason` (including `compaction`) or null |
| `stop_details` | `AnthropicMessagesRefusalStopDetails` or null. Combines stable `RefusalStopDetails` with three beta fields, all three optional here |
| `stop_sequence` | string or null |
| `container`, `diagnostics` | Corresponding type or null |
| `usage` | `AnthropicMessagesUsage`, see the function specification |
| `context_management?`, `input_transformations?` | Corresponding beta type or null |

| Type | Fields |
|---|---|
| `AnthropicMessagesCountTokensResult` | `input_tokens: num`, open to other fields |
| `AnthropicMessagesCountTokensResultEx` | `input_tokens?: num`, `total_tokens?: num`, open to other fields. GitHub Copilot count_tokens uses `total_tokens` in place of `input_tokens` |

### Stream event

`AnthropicMessagesStreamEventEx` uses `type` as its discriminator:

| `type` | Other fields |
|---|---|
| `message_start` | `message`: `AnthropicMessagesResult` where `content` is an empty Array, `stop_reason` and `stop_sequence` are null, and `diagnostics` may be omitted |
| `content_block_start` | `index: num`, `content_block`: response block |
| `content_block_delta` | `index: num`, `delta`: see the next table |
| `content_block_stop` | `index: num` |
| `message_delta` | `delta: {container, stop_reason, stop_details, stop_sequence}` with each entry nullable, nullable `context_management?` and `input_transformations?`, `usage: AnthropicMessagesUsageDeltaEx` |
| `message_stop`, `ping` | None |
| `error` | `error: {type: string, message: string, provider_specific_fields?: object}` |

| `delta.type` | Other fields |
|---|---|
| `text_delta` | `text: string` |
| `citations_delta` | `citation: TextCitation` |
| `input_json_delta` | `partial_json: string` |
| `thinking_delta` | `thinking: string`, `estimated_tokens?: num or null` |
| `signature_delta` | `signature: string` |
| `compaction_delta` | `content: string or null`, `encrypted_content?: string or null` |

## Declaration details

### Requests, messages, and thinking

| Type | Source | `type` | Other fields |
|---|---|---|---|
| `AllThinkingTurns` | B | `all` |  |
| `CacheControlEphemeral` | S+B | `ephemeral` | `ttl?: 5m / 1h` |
| `ClearThinking20251015Edit` | B | `clear_thinking_20251015` | `keep?: ThinkingTurns / AllThinkingTurns / all` |
| `ClearToolUses20250919Edit` | B | `clear_tool_uses_20250919` | `clear_at_least?: InputTokensClearAtLeast\|null`, `clear_tool_inputs?: bool / string[]\|null`, `exclude_tools?: string[]\|null`, `keep?: ToolUsesKeep`, `trigger?: InputTokensTrigger / ToolUsesTrigger` |
| `Compact20260112Edit` | B | `compact_20260112` | `instructions?: string\|null`, `pause_after_compaction?: bool`, `trigger?: InputTokensTrigger\|null` |
| `CompactionConfig` | B | `summarize` | `instructions?: string\|null` |
| `ContainerParams` | S+B |  | `id?: string\|null`, `skills?: SkillParams[]\|null` |
| `ContextManagementConfig` | B |  | `edits?: (ClearToolUses20250919Edit / ClearThinking20251015Edit / Compact20260112Edit)[]` |
| `DiagnosticsParam` | S+B |  | `previous_message_id?: string\|null` |
| `FallbackCreditTokenParam` | B |  | `token: string`, `mode?: strict / best_effort` |
| `FallbackParam` | B |  | `model: Model`, `max_tokens?: num\|null`, `output_config?: OutputConfig\|null`, `speed?: standard / fast\|null`, `thinking?: ThinkingConfigEnabled / ThinkingConfigDisabled / ThinkingConfigBetweenTools / ThinkingConfigAdaptive\|null`, `[other keys]?: unknown` |
| `InputTokensClearAtLeast` | B | `input_tokens` | `value: num` |
| `InputTokensTrigger` | B | `input_tokens` | `value: num` |
| `JSONOutputFormat` | S+B | `json_schema` | `schema: object` |
| `MessageCreateParamsBase` | S+B |  | `max_tokens: num`, `messages: MessageParam[]`, `model: Model`, `cache_control?: CacheControl\|null`, `container?: MessageCreateParamsContainer\|null (S), container?: ContainerParams / string\|null (B)`, `diagnostics?: DiagnosticsParam\|null`, `inference_geo?: string\|null`, `metadata?: Metadata`, `output_config?: OutputConfig`, `service_tier?: auto / standard_only`, `stop_sequences?: string[]`, `stream?: bool`, `system?: string / TextBlockParam[]`, `temperature?: num`, `thinking?: ThinkingConfigParam`, `tool_choice?: ToolChoice`, `tools?: ToolUnion[]`, `top_k?: num`, `top_p?: num`, `compaction?: CompactionConfig\|null (B)`, `context_management?: ContextManagementConfig\|null (B)`, `fallback_credit_token?: string / FallbackCreditTokenParam\|null (B)`, `fallbacks?: FallbacksParam\|null (B)`, `mcp_servers?: RequestMCPServerURLDefinition[] (B)`, `output_format?: JSONOutputFormat\|null (B)`, `speed?: standard / fast\|null (B)` |
| `MessageParam` | S+B |  | `content: string / ContentBlockParam[]`, `role: user / assistant / system`, `clear_at?: next_user_message / never\|null (B)`, `output_config?: SystemMessageOutputConfig\|null (B)` |
| `Metadata` | S+B |  | `user_id?: string\|null` |
| `OutputConfig` | S+B |  | `effort?: low / medium / high / xhigh / max\|null`, `format?: JSONOutputFormat\|null`, `task_budget?: TokenTaskBudget\|null (B)` |
| `RequestMCPServerToolConfiguration` | B |  | `allowed_tools?: string[]\|null`, `enabled?: bool\|null` |
| `RequestMCPServerURLDefinition` | B | `url` | `name: string`, `url: string`, `authorization_token?: string\|null`, `tool_configuration?: RequestMCPServerToolConfiguration\|null` |
| `SkillParams` | S+B | `anthropic`, `custom` | `skill_id: string`, `version?: string` |
| `SystemMessageOutputConfig` | B |  | `effort?: low / medium / high / xhigh / max\|null` |
| `ThinkingBlockBinding` | B |  | `prefix_mismatch_behavior?: ThinkingPrefixMismatchBehavior\|null` |
| `ThinkingConfigAdaptive` | S+B | `adaptive` | `display?: summarized / omitted\|null (S), display?: summarized / omitted / updates\|null (B)`, `block_binding?: ThinkingBlockBinding\|null (B)` |
| `ThinkingConfigBetweenTools` | S+B | `between_tools` |  |
| `ThinkingConfigDisabled` | S+B | `disabled` |  |
| `ThinkingConfigEnabled` | S+B | `enabled` | `budget_tokens: num`, `display?: summarized / omitted\|null (S), display?: summarized / omitted / updates\|null (B)`, `block_binding?: ThinkingBlockBinding\|null (B)` |
| `ThinkingTurns` | B | `thinking_turns` | `value: num` |
| `TokenTaskBudget` | B | `tokens` | `total: num`, `remaining?: num\|null` |
| `ToolChoiceAny` | S+B | `any` | `disable_parallel_tool_use?: bool` |
| `ToolChoiceAuto` | S+B | `auto` | `disable_parallel_tool_use?: bool` |
| `ToolChoiceNone` | S+B | `none` |  |
| `ToolChoiceTool` | S+B | `tool` | `name: string`, `disable_parallel_tool_use?: bool` |
| `ToolUsesKeep` | B | `tool_uses` | `value: num` |
| `ToolUsesTrigger` | B | `tool_uses` | `value: num` |
| `UserLocation` | S+B | `approximate` | `city?: string\|null`, `country?: string\|null`, `region?: string\|null`, `timezone?: string\|null` |

### Tool declarations

| Type | Source | `type` | Other fields |
|---|---|---|---|
| `AdvisorTool20260301` | B | `advisor_20260301` | `model: Model`, `name: advisor`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `caching?: CacheControl\|null`, `defer_loading?: bool`, `max_tokens?: num\|null`, `max_uses?: num\|null`, `strict?: bool` |
| `BrowserToolset20260801` | S+B | `browser_toolset_20260801` | `cache_control?: CacheControl\|null`, `configs?: BrowserToolsetConfigs\|null` |
| `BrowserToolsetConfigs` | S+B |  | Each key is optional with value `{defer_loading?: bool\|null, enabled?: bool\|null}` or null: `close_tab`, `double_click`, `file_upload`, `find`, `form_input`, `get_page_text`, `hold_key`, `hover`, `javascript_exec`, `key`, `left_click`, `left_click_drag`, `left_mouse_down`, `left_mouse_up`, `list_tabs`, `middle_click`, `mouse_move`, `navigate`, `new_tab`, `read_console`, `read_network`, `read_page`, `right_click`, `screenshot`, `scroll`, `scroll_to`, `switch_tab`, `triple_click`, `type`, `wait`, `zoom` |
| `CodeExecutionTool20250522` | S+B | `code_execution_20250522` | `name: code_execution`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `strict?: bool` |
| `CodeExecutionTool20250825` | S+B | `code_execution_20250825` | `name: code_execution`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `strict?: bool` |
| `CodeExecutionTool20260120` | S+B | `code_execution_20260120` | `name: code_execution`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `strict?: bool` |
| `CodeExecutionTool20260521` | S+B | `code_execution_20260521` | `name: code_execution`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `strict?: bool` |
| `ComputerToolset20260801` | S+B | `computer_toolset_20260801` | `cache_control?: CacheControl\|null`, `configs?: ComputerToolsetConfigs\|null` |
| `ComputerToolsetConfigs` | S+B |  | Each key is optional with value `{defer_loading?: bool\|null, enabled?: bool\|null}` or null: `cursor_position`, `double_click`, `hold_key`, `key`, `left_click`, `left_click_drag`, `left_mouse_down`, `left_mouse_up`, `middle_click`, `mouse_move`, `right_click`, `screenshot`, `scroll`, `triple_click`, `type`, `wait`, `zoom` |
| `Tool.InputSchema` | S+B | `object` | `properties?: unknown\|null`, `required?: string[]\|null`, `[other keys]?: unknown` |
| `MCPTool` | B |  | `input_schema: object`, `name: string`, `description?: string` |
| `MCPToolConfig` | B |  | `defer_loading?: bool`, `enabled?: bool` |
| `MCPToolDefaultConfig` | B |  | `defer_loading?: bool`, `enabled?: bool` |
| `MCPToolParam` | B |  | `input_schema: object`, `name: string`, `description?: string\|null` |
| `MCPToolset` | B | `mcp_toolset` | `mcp_server_name: string`, `cache_control?: CacheControl\|null`, `configs?: map<MCPToolConfig>\|null`, `default_config?: MCPToolDefaultConfig`, `tools?: MCPToolParam[]\|null` |
| `MemoryTool20250818` | S+B | `memory_20250818` | `name: memory`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `input_examples?: object[]`, `strict?: bool` |
| `ResponseTool` | B |  | `input_schema: ResponseToolInputSchema`, `name: string`, `allowed_callers?: callers[]`, `defer_loading?: bool`, `description?: string`, `eager_input_streaming?: bool\|null`, `input_examples?: object[]`, `strict?: bool`, `type?: custom\|null` |
| `ResponseToolInputSchema` | B | `object` | `properties?: object\|null`, `required?: string[]\|null`, `[other keys]?: unknown` |
| `Tool` | S+B |  | `input_schema: Tool.InputSchema`, `name: string`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `description?: string`, `eager_input_streaming?: bool\|null`, `input_examples?: object[]`, `strict?: bool`, `type?: custom\|null` |
| `ToolBash20241022` | B | `bash_20241022` | `name: bash`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `input_examples?: object[]`, `strict?: bool` |
| `ToolBash20250124` | S+B | `bash_20250124` | `name: bash`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `input_examples?: object[]`, `strict?: bool` |
| `ToolComputerUse20241022` | B | `computer_20241022` | `display_height_px: num`, `display_width_px: num`, `name: computer`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `display_number?: num\|null`, `input_examples?: object[]`, `strict?: bool` |
| `ToolComputerUse20250124` | B | `computer_20250124` | `display_height_px: num`, `display_width_px: num`, `name: computer`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `display_number?: num\|null`, `input_examples?: object[]`, `strict?: bool` |
| `ToolComputerUse20251124` | B | `computer_20251124` | `display_height_px: num`, `display_width_px: num`, `name: computer`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `display_number?: num\|null`, `enable_zoom?: bool`, `input_examples?: object[]`, `strict?: bool` |
| `ToolSearchToolBm25_20251119` | S+B | `tool_search_tool_bm25_20251119`, `tool_search_tool_bm25` | `name: tool_search_tool_bm25`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `strict?: bool` |
| `ToolSearchToolRegex20251119` | S+B | `tool_search_tool_regex_20251119`, `tool_search_tool_regex` | `name: tool_search_tool_regex`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `strict?: bool` |
| `ToolTextEditor20241022` | B | `text_editor_20241022` | `name: str_replace_editor`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `input_examples?: object[]`, `strict?: bool` |
| `ToolTextEditor20250124` | S+B | `text_editor_20250124` | `name: str_replace_editor`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `input_examples?: object[]`, `strict?: bool` |
| `ToolTextEditor20250429` | S+B | `text_editor_20250429` | `name: str_replace_based_edit_tool`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `input_examples?: object[]`, `strict?: bool` |
| `ToolTextEditor20250728` | S+B | `text_editor_20250728` | `name: str_replace_based_edit_tool`, `allowed_callers?: callers[]`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `input_examples?: object[]`, `max_characters?: num\|null`, `strict?: bool` |
| `WebFetchTool20250910` | S+B | `web_fetch_20250910` | `name: web_fetch`, `allowed_callers?: callers[]`, `allowed_domains?: string[]\|null`, `blocked_domains?: string[]\|null`, `cache_control?: CacheControl\|null`, `citations?: CitationsConfigParam\|null`, `defer_loading?: bool`, `max_content_tokens?: num\|null`, `max_uses?: num\|null`, `strict?: bool`, `url_sources?: WebFetchURLSources\|null` |
| `WebFetchTool20260209` | S+B | `web_fetch_20260209` | `name: web_fetch`, `allowed_callers?: callers[]`, `allowed_domains?: string[]\|null`, `blocked_domains?: string[]\|null`, `cache_control?: CacheControl\|null`, `citations?: CitationsConfigParam\|null`, `defer_loading?: bool`, `max_content_tokens?: num\|null`, `max_uses?: num\|null`, `strict?: bool`, `url_sources?: WebFetchURLSources\|null` |
| `WebFetchTool20260309` | S+B | `web_fetch_20260309` | `name: web_fetch`, `allowed_callers?: callers[]`, `allowed_domains?: string[]\|null`, `blocked_domains?: string[]\|null`, `cache_control?: CacheControl\|null`, `citations?: CitationsConfigParam\|null`, `defer_loading?: bool`, `max_content_tokens?: num\|null`, `max_uses?: num\|null`, `strict?: bool`, `url_sources?: WebFetchURLSources\|null`, `use_cache?: bool` |
| `WebFetchTool20260318` | S+B | `web_fetch_20260318` | `name: web_fetch`, `allowed_callers?: callers[]`, `allowed_domains?: string[]\|null`, `blocked_domains?: string[]\|null`, `cache_control?: CacheControl\|null`, `citations?: CitationsConfigParam\|null`, `defer_loading?: bool`, `max_content_tokens?: num\|null`, `max_uses?: num\|null`, `response_inclusion?: full / excluded`, `strict?: bool`, `url_sources?: WebFetchURLSources\|null`, `use_cache?: bool` |
| `WebFetchURLSourceAll` | S+B | `all` |  |
| `WebFetchURLSourceExcept` | S+B | `except` | `tools: WebFetchURLSourceToolReference[]` |
| `WebFetchURLSourceNone` | S+B | `none` |  |
| `WebFetchURLSourceOnly` | S+B | `only` | `tools: WebFetchURLSourceToolReference[]` |
| `WebFetchURLSourceToolReference` | S+B | `tool_reference` | `name: string` |
| `WebFetchURLSources` | S+B |  | `client_tool_results?: WebFetchURLSourceAll / WebFetchURLSourceNone / WebFetchURLSourceOnly / WebFetchURLSourceExcept`, `server_tool_results?: WebFetchURLSourceAll / WebFetchURLSourceNone / WebFetchURLSourceOnly / WebFetchURLSourceExcept`, `user_input?: WebFetchURLSourceAll / WebFetchURLSourceNone` |
| `WebSearchTool20250305` | S+B | `web_search_20250305` | `name: web_search`, `allowed_callers?: callers[]`, `allowed_domains?: string[]\|null`, `blocked_domains?: string[]\|null`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `max_uses?: num\|null`, `strict?: bool`, `user_location?: UserLocation\|null` |
| `WebSearchTool20260209` | S+B | `web_search_20260209` | `name: web_search`, `allowed_callers?: callers[]`, `allowed_domains?: string[]\|null`, `blocked_domains?: string[]\|null`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `max_uses?: num\|null`, `strict?: bool`, `user_location?: UserLocation\|null` |
| `WebSearchTool20260318` | S+B | `web_search_20260318` | `name: web_search`, `allowed_callers?: callers[]`, `allowed_domains?: string[]\|null`, `blocked_domains?: string[]\|null`, `cache_control?: CacheControl\|null`, `defer_loading?: bool`, `max_uses?: num\|null`, `response_inclusion?: full / excluded`, `strict?: bool`, `user_location?: UserLocation\|null` |

### Responses and usage

| Type | Source | `type` | Other fields |
|---|---|---|---|
| `AdvisorMessageIterationUsage` | B | `advisor_message` | `cache_creation: CacheCreation\|null`, `cache_creation_input_tokens: num`, `cache_read_input_tokens: num`, `input_tokens: num`, `model: Model`, `output_tokens: num` |
| `CacheCreation` | S+B |  | `ephemeral_1h_input_tokens: num`, `ephemeral_5m_input_tokens: num` |
| `CacheMissMessagesChanged` | S+B | `messages_changed` | `cache_missed_input_tokens: num` |
| `CacheMissModelChanged` | S+B | `model_changed` | `cache_missed_input_tokens: num` |
| `CacheMissPreviousMessageNotFound` | S+B | `previous_message_not_found` |  |
| `CacheMissSystemChanged` | S+B | `system_changed` | `cache_missed_input_tokens: num` |
| `CacheMissToolsChanged` | S+B | `tools_changed` | `cache_missed_input_tokens: num` |
| `CacheMissUnavailable` | S+B | `unavailable` |  |
| `ClearThinking20251015EditResponse` | B | `clear_thinking_20251015` | `cleared_input_tokens: num`, `cleared_thinking_turns: num` |
| `ClearToolUses20250919EditResponse` | B | `clear_tool_uses_20250919` | `cleared_input_tokens: num`, `cleared_tool_uses: num` |
| `CompactionIterationUsage` | B | `compaction` | `cache_creation: CacheCreation\|null`, `cache_creation_input_tokens: num`, `cache_read_input_tokens: num`, `input_tokens: num`, `output_tokens: num` |
| `Container` | S+B |  | `id: string`, `expires_at: string`, `skills: ContainerSkill[]\|null` |
| `ContainerSkill` | S+B | `anthropic`, `custom` | `skill_id: string`, `version: string` |
| `ContextManagementResponse` | B |  | `applied_edits: (ClearToolUses20250919EditResponse / ClearThinking20251015EditResponse)[]` |
| `Diagnostics` | S+B |  | `cache_miss_reason: CacheMissReason\|null` |
| `FallbackCreditNotApplied` | B | `not_applied` | `reason: body_mismatch / continuation_excluded / continuation_only / expired / invalid_target_model / not_enabled / reprice_unavailable / temporarily_unavailable / variant_fields_present / wrong_organization / wrong_platform / wrong_workspace`, `remove_to_redeem?: string[]\|null` |
| `FallbackCreditRedeemed` | B | `redeemed` |  |
| `FallbackCreditUsage` | B |  | `status: FallbackCreditRedeemed / FallbackCreditNotApplied` |
| `FallbackMessageIterationUsage` | B | `fallback_message` | `cache_creation: CacheCreation\|null`, `cache_creation_input_tokens: num`, `cache_read_input_tokens: num`, `input_tokens: num`, `model: Model`, `output_tokens: num` |
| `Message` | S+B | `message` | `id: string`, `container: Container\|null`, `content: ContentBlock[]`, `diagnostics: Diagnostics\|null`, `model: Model`, `role: assistant`, `stop_details: RefusalStopDetails\|null`, `stop_reason: StopReason\|null`, `stop_sequence: string\|null`, `usage: Usage`, `context_management: ContextManagementResponse\|null (B)`, `input_transformations?: InputTransformation[]\|null (B)` |
| `MessageIterationUsage` | B | `message` | `cache_creation: CacheCreation\|null`, `cache_creation_input_tokens: num`, `cache_read_input_tokens: num`, `input_tokens: num`, `model: Model\|null`, `output_tokens: num` |
| `OutputTokensDetails` | S+B |  | `thinking_tokens: num` |
| `RefusalStopDetails` | S+B | `refusal` | `category: cyber / bio / frontier_llm / reasoning_extraction / general_harms\|null`, `explanation: string\|null`, `fallback_credit_token: string\|null (B)`, `fallback_has_prefill_claim: bool\|null (B)`, `recommended_model: string\|null (B)` |
| `ServerToolUsage` | S+B |  | `web_fetch_requests: num`, `web_search_requests: num` |
| `ThinkingDroppedInputTransformation` | B | `thinking_dropped` | `path: string`, `reason: model_binding_mismatch / prefix_binding_mismatch / organization_binding_mismatch / end_user_binding_mismatch` |
| `ThinkingMismatchAllowedInputTransformation` | B | `thinking_mismatch_allowed` | `path: string`, `reason: model_binding_mismatch / prefix_binding_mismatch / organization_binding_mismatch / end_user_binding_mismatch` |
| `Usage` | S+B |  | `cache_creation: CacheCreation\|null`, `cache_creation_input_tokens: num\|null`, `cache_read_input_tokens: num\|null`, `inference_geo: string\|null`, `input_tokens: num`, `output_tokens: num`, `output_tokens_details: OutputTokensDetails\|null`, `server_tool_use: ServerToolUsage\|null`, `service_tier: standard / priority / batch\|null`, `fallback_credit: FallbackCreditUsage\|null (B)`, `iterations: IterationsUsage\|null (B)`, `speed: standard / fast\|null (B)` |

### Citation

| Type | Source | `type` | Other fields |
|---|---|---|---|
| `CitationCharLocation` | S+B | `char_location` | `cited_text: string`, `document_index: num`, `document_title: string\|null`, `end_char_index: num`, `file_id: string\|null`, `start_char_index: num` |
| `CitationCharLocationParam` | S+B | `char_location` | `cited_text: string`, `document_index: num`, `document_title: string\|null`, `end_char_index: num`, `start_char_index: num` |
| `CitationConfig` | B |  | `enabled: bool` |
| `CitationContentBlockLocation` | S+B | `content_block_location` | `cited_text: string`, `document_index: num`, `document_title: string\|null`, `end_block_index: num`, `file_id: string\|null`, `start_block_index: num` |
| `CitationContentBlockLocationParam` | S+B | `content_block_location` | `cited_text: string`, `document_index: num`, `document_title: string\|null`, `end_block_index: num`, `start_block_index: num` |
| `CitationPageLocation` | S+B | `page_location` | `cited_text: string`, `document_index: num`, `document_title: string\|null`, `end_page_number: num`, `file_id: string\|null`, `start_page_number: num` |
| `CitationPageLocationParam` | S+B | `page_location` | `cited_text: string`, `document_index: num`, `document_title: string\|null`, `end_page_number: num`, `start_page_number: num` |
| `CitationSearchResultLocation` | B | `search_result_location` | `cited_text: string`, `end_block_index: num`, `search_result_index: num`, `source: string`, `start_block_index: num`, `title: string\|null` |
| `CitationSearchResultLocationParam` | S+B | `search_result_location` | `cited_text: string`, `end_block_index: num`, `search_result_index: num`, `source: string`, `start_block_index: num`, `title: string\|null` |
| `CitationWebSearchResultLocationParam` | S+B | `web_search_result_location` | `cited_text: string`, `encrypted_index: string`, `title: string\|null`, `url: string` |
| `CitationsConfig` | S |  | `enabled: bool` |
| `CitationsConfigParam` | S+B |  | `enabled?: bool` |
| `CitationsSearchResultLocation` | S | `search_result_location` | `cited_text: string`, `end_block_index: num`, `search_result_index: num`, `source: string`, `start_block_index: num`, `title: string\|null` |
| `CitationsWebSearchResultLocation` | S+B | `web_search_result_location` | `cited_text: string`, `encrypted_index: string`, `title: string\|null`, `url: string` |

### Content blocks and their internal structures

| Type | Source | `type` | Other fields |
|---|---|---|---|
| `AdvisorRedactedResultBlock` | B | `advisor_redacted_result` | `encrypted_content: string`, `stop_reason: string\|null` |
| `AdvisorRedactedResultBlockParam` | B | `advisor_redacted_result` | `encrypted_content: string`, `stop_reason?: string\|null` |
| `AdvisorResultBlock` | B | `advisor_result` | `stop_reason: string\|null`, `text: string` |
| `AdvisorResultBlockParam` | B | `advisor_result` | `text: string`, `stop_reason?: string\|null` |
| `AdvisorToolResultBlock` | B | `advisor_tool_result` | `content: AdvisorToolResultError / AdvisorResultBlock / AdvisorRedactedResultBlock`, `tool_use_id: string` |
| `AdvisorToolResultBlockParam` | B | `advisor_tool_result` | `content: AdvisorToolResultErrorParam / AdvisorResultBlockParam / AdvisorRedactedResultBlockParam`, `tool_use_id: string`, `cache_control?: CacheControl\|null` |
| `AdvisorToolResultError`, `AdvisorToolResultErrorParam` | B | `advisor_tool_result_error` | `error_code: max_uses_exceeded / prompt_too_long / too_many_requests / overloaded / unavailable / execution_time_exceeded / model_not_found` |
| `Base64ImageSource` | S+B | `base64` | `data: string`, `media_type: image/jpeg / image/png / image/gif / image/webp` |
| `Base64PDFSource` | S+B | `base64` | `data: string`, `media_type: application/pdf` |
| `BashCodeExecutionOutputBlock`, `BashCodeExecutionOutputBlockParam` | S+B | `bash_code_execution_output` | `file_id: string` |
| `BashCodeExecutionResultBlock`, `BashCodeExecutionResultBlockParam` | S+B | `bash_code_execution_result` | `content: BashCodeExecutionOutputBlock[]`, `return_code: num`, `stderr: string`, `stdout: string` |
| `BashCodeExecutionToolResultBlock` | S+B | `bash_code_execution_tool_result` | `content: BashCodeExecutionToolResultError / BashCodeExecutionResultBlock`, `tool_use_id: string` |
| `BashCodeExecutionToolResultBlockParam` | S+B | `bash_code_execution_tool_result` | `content: BashCodeExecutionToolResultErrorParam / BashCodeExecutionResultBlockParam`, `tool_use_id: string`, `cache_control?: CacheControl\|null` |
| `BashCodeExecutionToolResultError`, `BashCodeExecutionToolResultErrorParam` | S+B | `bash_code_execution_tool_result_error` | `error_code: BashCodeExecutionToolResultErrorCode` |
| `BrowserStateBlockParam` | S+B | `browser_state` | `tabs: BrowserStateTabEntry[]`, `cache_control?: CacheControl\|null`, `state_changes?: BrowserStateChange[]\|null` |
| `BrowserStateChangeDownloadCompleted` | S+B | `download_completed` | `download_id: string`, `url: string`, `path?: string\|null`, `size_bytes?: num\|null` |
| `BrowserStateChangeDownloadFailed` | S+B | `download_failed` | `download_id: string`, `url: string`, `error?: string\|null` |
| `BrowserStateChangeDownloadStarted` | S+B | `download_started` | `download_id: string`, `url: string` |
| `BrowserStateChangeTabOpened` | S+B | `tab_opened` | `tab_id: string` |
| `BrowserStateTabEntry` | S+B |  | `tab_id: string`, `title: string`, `url: string`, `active?: bool` |
| `CodeExecutionOutputBlock`, `CodeExecutionOutputBlockParam` | S+B | `code_execution_output` | `file_id: string` |
| `CodeExecutionResultBlock`, `CodeExecutionResultBlockParam` | S+B | `code_execution_result` | `content: CodeExecutionOutputBlock[]`, `return_code: num`, `stderr: string`, `stdout: string` |
| `CodeExecutionToolResultBlock` | S+B | `code_execution_tool_result` | `content: CodeExecutionToolResultBlockContent`, `tool_use_id: string` |
| `CodeExecutionToolResultBlockParam` | S+B | `code_execution_tool_result` | `content: CodeExecutionToolResultBlockParamContent`, `tool_use_id: string`, `cache_control?: CacheControl\|null` |
| `CodeExecutionToolResultError`, `CodeExecutionToolResultErrorParam` | S+B | `code_execution_tool_result_error` | `error_code: CodeExecutionToolResultErrorCode` |
| `CompactionBlock` | B | `compaction` | `content: string\|null`, `encrypted_content: string\|null`, `signature?: string\|null`, `tool_changes?: (ResponseToolAdditionBlock / ResponseToolRemovalBlock)[]\|null` |
| `CompactionBlockParam` | B | `compaction` | `cache_control?: CacheControl\|null`, `content?: string\|null`, `encrypted_content?: string\|null`, `signature?: string\|null`, `tool_changes?: (RequestToolAdditionBlock / RequestToolRemovalBlock)[]\|null` |
| `ContainerUploadBlock` | S+B | `container_upload` | `file_id: string` |
| `ContainerUploadBlockParam` | S+B | `container_upload` | `file_id: string`, `cache_control?: CacheControl\|null` |
| `ContentBlockSource` | S+B | `content` | `content: string / ContentBlockSourceContent[]` |
| `DirectCaller` | S+B | `direct` |  |
| `DocumentBlock` | S+B | `document` | `citations: CitationsConfig\|null (S), citations: CitationConfig\|null (B)`, `source: Base64PDFSource / PlainTextSource`, `title: string\|null` |
| `DocumentBlockParam` | S | `document` | `source: Base64PDFSource / PlainTextSource / ContentBlockSource / URLPDFSource / FileDocumentSource`, `cache_control?: CacheControl\|null`, `citations?: CitationsConfigParam\|null`, `context?: string\|null`, `title?: string\|null` |
| `EncryptedCodeExecutionResultBlock`, `EncryptedCodeExecutionResultBlockParam` | S+B | `encrypted_code_execution_result` | `content: CodeExecutionOutputBlock[]`, `encrypted_stdout: string`, `return_code: num`, `stderr: string` |
| `FallbackBlock` | B | `fallback` | `from: FallbackInfo`, `to: FallbackInfo`, `trigger: FallbackRefusalTrigger` |
| `FallbackBlockParam` | B | `fallback` | `from: FallbackInfoParam`, `to: FallbackInfoParam`, `trigger?: unknown` |
| `FallbackInfo`, `FallbackInfoParam` | B |  | `model: Model` |
| `FallbackRefusalTrigger` | B | `refusal` | `category: cyber / bio / frontier_llm / reasoning_extraction / general_harms\|null` |
| `FileDocumentSource` | S+B | `file` | `file_id: string` |
| `FileImageSource` | S+B | `file` | `file_id: string` |
| `ImageBlockParam` | S+B | `image` | `source: Base64ImageSource / URLImageSource / FileImageSource`, `cache_control?: CacheControl\|null`, `transformations?: ImageTransformationsParam\|null` |
| `ImageTransformationsParam` | S+B |  | `oversized_image?: downsize / error` |
| `MCPToolListingBlock`, `MCPToolListingBlockParam` | B | `mcp_tool_listing` | `mcp_server_name: string`, `tools: MCPTool[]` |
| `MCPToolResultBlock` | B | `mcp_tool_result` | `content: string / TextBlock[]`, `is_error: bool`, `tool_use_id: string` |
| `MCPToolUseBlock` | B | `mcp_tool_use` | `id: string`, `input: unknown`, `name: string`, `server_name: string` |
| `MCPToolUseBlockParam` | B | `mcp_tool_use` | `id: string`, `input: unknown`, `name: string`, `server_name: string`, `cache_control?: CacheControl\|null` |
| `PlainTextSource` | S+B | `text` | `data: string`, `media_type: text/plain` |
| `RedactedThinkingBlock`, `RedactedThinkingBlockParam` | S+B | `redacted_thinking` | `data: string` |
| `RequestDocumentBlock` | B | `document` | `source: Base64PDFSource / PlainTextSource / ContentBlockSource / URLPDFSource / FileDocumentSource`, `cache_control?: CacheControl\|null`, `citations?: CitationsConfigParam\|null`, `context?: string\|null`, `title?: string\|null` |
| `RequestMCPToolResultBlockParam` | B | `mcp_tool_result` | `tool_use_id: string`, `cache_control?: CacheControl\|null`, `content?: string / TextBlockParam[]`, `is_error?: bool` |
| `RequestToolAdditionBlock` | B | `tool_addition` | `tool: ToolChangeToolReference / ToolChangeMCPToolReference / ToolChangeMCPToolsetReference / ToolChangeToolDefinitionParam`, `cache_control?: CacheControl\|null` |
| `RequestToolRemovalBlock` | B | `tool_removal` | `tool: ToolChangeToolReference / ToolChangeMCPToolReference / ToolChangeMCPToolsetReference`, `cache_control?: CacheControl\|null` |
| `ResponseToolAdditionBlock` | B | `tool_addition` | `tool: ResponseToolChangeToolReference / ResponseToolChangeMCPToolReference / ResponseToolChangeMCPToolsetReference / ToolChangeToolDefinition` |
| `ResponseToolChangeMCPToolReference` | B | `mcp_tool_reference` | `name: string`, `server_name: string` |
| `ResponseToolChangeMCPToolsetReference` | B | `mcp_toolset_reference` | `server_name: string` |
| `ResponseToolChangeToolReference` | B | `tool_reference` | `name: string` |
| `ResponseToolRemovalBlock` | B | `tool_removal` | `tool: ResponseToolChangeToolReference / ResponseToolChangeMCPToolReference / ResponseToolChangeMCPToolsetReference` |
| `SearchResultBlockParam` | S+B | `search_result` | `content: TextBlockParam[]`, `source: string`, `title: string`, `cache_control?: CacheControl\|null`, `citations?: CitationsConfigParam` |
| `ServerToolCaller` | S+B | `code_execution_20250825` | `tool_id: string` |
| `ServerToolCaller20260120` | S+B | `code_execution_20260120` | `tool_id: string` |
| `ServerToolUseBlock` | S+B | `server_tool_use` | `id: string`, `caller: Caller (S), caller?: Caller (B)`, `input: unknown (S), input: object (B)`, `name: web_search / web_fetch / code_execution / bash_code_execution / text_editor_code_execution / tool_search_tool_regex / tool_search_tool_bm25 (S), name: advisor / web_search / web_fetch / code_execution / bash_code_execution / text_editor_code_execution / tool_search_tool_regex / tool_search_tool_bm25 (B)` |
| `ServerToolUseBlockParam` | S+B | `server_tool_use` | `id: string`, `input: unknown`, `name: web_search / web_fetch / code_execution / bash_code_execution / text_editor_code_execution / tool_search_tool_regex / tool_search_tool_bm25 (S), name: advisor / web_search / web_fetch / code_execution / bash_code_execution / text_editor_code_execution / tool_search_tool_regex / tool_search_tool_bm25 (B)`, `cache_control?: CacheControl\|null`, `caller?: Caller` |
| `TextBlock` | S+B | `text` | `citations: TextCitation[]\|null`, `text: string` |
| `TextBlockParam` | S+B | `text` | `text: string`, `cache_control?: CacheControl\|null`, `citations?: TextCitationParam[]\|null` |
| `TextEditorCodeExecutionCreateResultBlock`, `TextEditorCodeExecutionCreateResultBlockParam` | S+B | `text_editor_code_execution_create_result` | `is_file_update: bool` |
| `TextEditorCodeExecutionStrReplaceResultBlock` | S+B | `text_editor_code_execution_str_replace_result` | `lines: string[]\|null`, `new_lines: num\|null`, `new_start: num\|null`, `old_lines: num\|null`, `old_start: num\|null` |
| `TextEditorCodeExecutionStrReplaceResultBlockParam` | S+B | `text_editor_code_execution_str_replace_result` | `lines?: string[]\|null`, `new_lines?: num\|null`, `new_start?: num\|null`, `old_lines?: num\|null`, `old_start?: num\|null` |
| `TextEditorCodeExecutionToolResultBlock` | S+B | `text_editor_code_execution_tool_result` | `content: TextEditorCodeExecutionToolResultError / TextEditorCodeExecutionViewResultBlock / TextEditorCodeExecutionCreateResultBlock / TextEditorCodeExecutionStrReplaceResultBlock`, `tool_use_id: string` |
| `TextEditorCodeExecutionToolResultBlockParam` | S+B | `text_editor_code_execution_tool_result` | `content: TextEditorCodeExecutionToolResultErrorParam / TextEditorCodeExecutionViewResultBlockParam / TextEditorCodeExecutionCreateResultBlockParam / TextEditorCodeExecutionStrReplaceResultBlockParam`, `tool_use_id: string`, `cache_control?: CacheControl\|null` |
| `TextEditorCodeExecutionToolResultError` | S+B | `text_editor_code_execution_tool_result_error` | `error_code: TextEditorCodeExecutionToolResultErrorCode`, `error_message: string\|null` |
| `TextEditorCodeExecutionToolResultErrorParam` | S+B | `text_editor_code_execution_tool_result_error` | `error_code: TextEditorCodeExecutionToolResultErrorCode`, `error_message?: string\|null` |
| `TextEditorCodeExecutionViewResultBlock` | S+B | `text_editor_code_execution_view_result` | `content: string`, `file_type: text / image / pdf`, `num_lines: num\|null`, `start_line: num\|null`, `total_lines: num\|null` |
| `TextEditorCodeExecutionViewResultBlockParam` | S+B | `text_editor_code_execution_view_result` | `content: string`, `file_type: text / image / pdf`, `num_lines?: num\|null`, `start_line?: num\|null`, `total_lines?: num\|null` |
| `ThinkingBlock`, `ThinkingBlockParam` | S+B | `thinking` | `signature: string`, `thinking: string` |
| `ToolChangeMCPToolReference` | B | `mcp_tool_reference` | `name: string`, `server_name: string` |
| `ToolChangeMCPToolsetReference` | B | `mcp_toolset_reference` | `server_name: string` |
| `ToolChangeToolDefinition` | B | `tool_definition` | `definition: ResponseToolUnion` |
| `ToolChangeToolDefinitionParam` | B | `tool_definition` | `definition: ToolUnion` |
| `ToolChangeToolReference` | B | `tool_reference` | `name: string` |
| `ToolReferenceBlock` | S+B | `tool_reference` | `tool_name: string` |
| `ToolReferenceBlockParam` | S+B | `tool_reference` | `tool_name: string`, `cache_control?: CacheControl\|null` |
| `ToolResultBlockParam` | S+B | `tool_result` | `tool_use_id: string`, `cache_control?: CacheControl\|null`, `content?: string / (TextBlockParam / ImageBlockParam / SearchResultBlockParam / DocumentBlockParam / ToolReferenceBlockParam / BrowserStateBlockParam)[] (S), content?: string / (TextBlockParam / ImageBlockParam / SearchResultBlockParam / RequestDocumentBlock / ToolReferenceBlockParam / BrowserStateBlockParam)[] (B)`, `is_error?: bool`, `toolset_name?: string\|null` |
| `ToolSearchToolResultBlock` | S+B | `tool_search_tool_result` | `content: ToolSearchToolResultError / ToolSearchToolSearchResultBlock`, `tool_use_id: string` |
| `ToolSearchToolResultBlockParam` | S+B | `tool_search_tool_result` | `content: ToolSearchToolResultErrorParam / ToolSearchToolSearchResultBlockParam`, `tool_use_id: string`, `cache_control?: CacheControl\|null` |
| `ToolSearchToolResultError` | S+B | `tool_search_tool_result_error` | `error_code: ToolSearchToolResultErrorCode`, `error_message: string\|null` |
| `ToolSearchToolResultErrorParam` | S+B | `tool_search_tool_result_error` | `error_code: ToolSearchToolResultErrorCode`, `error_message?: string\|null` |
| `ToolSearchToolSearchResultBlock`, `ToolSearchToolSearchResultBlockParam` | S+B | `tool_search_tool_search_result` | `tool_references: ToolReferenceBlock[]` |
| `ToolUseBlock` | S+B | `tool_use` | `id: string`, `caller: Caller (S), caller?: Caller (B)`, `input: unknown`, `name: string`, `toolset_name?: string\|null` |
| `ToolUseBlockParam` | S+B | `tool_use` | `id: string`, `input: unknown`, `name: string`, `cache_control?: CacheControl\|null`, `caller?: Caller`, `toolset_name?: string\|null` |
| `URLImageSource` | S+B | `url` | `url: string` |
| `URLPDFSource` | S+B | `url` | `url: string` |
| `WebFetchBlock` | S+B | `web_fetch_result` | `content: DocumentBlock`, `retrieved_at: string\|null`, `url: string` |
| `WebFetchBlockParam` | S+B | `web_fetch_result` | `content: DocumentBlockParam (S), content: RequestDocumentBlock (B)`, `url: string`, `retrieved_at?: string\|null` |
| `WebFetchToolResultBlock` | S+B | `web_fetch_tool_result` | `caller: Caller (S), caller?: Caller (B)`, `content: WebFetchToolResultErrorBlock / WebFetchBlock`, `tool_use_id: string` |
| `WebFetchToolResultBlockParam` | S+B | `web_fetch_tool_result` | `content: WebFetchToolResultErrorBlockParam / WebFetchBlockParam`, `tool_use_id: string`, `cache_control?: CacheControl\|null`, `caller?: Caller` |
| `WebFetchToolResultErrorBlock`, `WebFetchToolResultErrorBlockParam` | S+B | `web_fetch_tool_result_error` | `error_code: WebFetchToolResultErrorCode` |
| `WebSearchResultBlock` | S+B | `web_search_result` | `encrypted_content: string`, `page_age: string\|null`, `title: string`, `url: string` |
| `WebSearchResultBlockParam` | S+B | `web_search_result` | `encrypted_content: string`, `title: string`, `url: string`, `page_age?: string\|null` |
| `WebSearchToolRequestError` | S+B | `web_search_tool_result_error` | `error_code: WebSearchToolResultErrorCode` |
| `WebSearchToolResultBlock` | S+B | `web_search_tool_result` | `caller: Caller (S), caller?: Caller (B)`, `content: WebSearchToolResultBlockContent`, `tool_use_id: string` |
| `WebSearchToolResultBlockParam` | S+B | `web_search_tool_result` | `content: WebSearchToolResultBlockParamContent`, `tool_use_id: string`, `cache_control?: CacheControl\|null`, `caller?: Caller` |
| `WebSearchToolResultError` | S+B | `web_search_tool_result_error` | `error_code: WebSearchToolResultErrorCode` |
