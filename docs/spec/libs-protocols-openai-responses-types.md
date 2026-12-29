# libs/protocols/openai-responses wire types

This file describes the data shapes declared by `index.ts`, `compact.ts`, `client-resource.ts` and `sdk*.ts`. There is no runtime code.

Notation

- `?` means optional, `|null` allows null and `a/b/c` denotes string literals. Fields without a type are strings. `num` denotes a regular number or a raw token. `[]` denotes an array.
- All enums are open (see section 2 of `libs-protocols-misc.md`). Only `type` and `role` discriminate unions. Unknown fields pass through unchanged.
- Text fields marked **T** may be strings or `LazyText` in internal payloads. Unmarked text fields are always strings.
- `status3` accepts in_progress/completed/incomplete. `caller` accepts `{type:"direct"}` or `{type:"program",caller_id}` and may be null. `breakpoint` denotes `prompt_cache_breakpoint?: {mode: explicit}|null`.
- `meta` denotes the `internal_chat_message_metadata_passthrough?` object Codex attaches to history items.

## 1. Request payload

`OpenAIResponsesPayload` corresponds to the official `ResponseCreateParams` with `model` removed and `presence_penalty`, `frequency_penalty` and the WebSocket-only `generate?: bool|null` added (false means warm-up only). The gateway uses `OpenAIResponsesPayloadEx`.

| Fields (optional except `input`) | Type |
|---|---|
| `input` | **T** or item[] |
| `instructions` | **T**\|null |
| `previous_response_id`, `prompt_cache_key`, `safety_identifier` | string\|null |
| `user` | string |
| `temperature`, `top_p`, `max_output_tokens`, `max_tool_calls`, `top_logprobs`, `presence_penalty`, `frequency_penalty` | num\|null |
| `stream`, `store`, `parallel_tool_calls`, `background`, `generate` | bool\|null |
| `tools`, `tool_choice` | See section 4, \|null |
| `metadata` | `{[k]: string}`\|null |
| `reasoning` | `{effort?, summary?: auto/concise/detailed, generate_summary?, mode?: standard/pro, context?: auto/current_turn/all_turns}`\|null. All nested fields allow null. Known effort values are none/minimal/low/medium/high/xhigh/max |
| `include` | string[]\|null. Known values include `file_search_call.results`, `web_search_call.results`, `web_search_call.action.sources`, `message.input_image.image_url`, `computer_call_output.output.image_url`, `code_interpreter_call.outputs`, `reasoning.encrypted_content` and `message.output_text.logprobs` |
| `text` | `{format?, verbosity?: low/medium/high\|null}`\|null. format is `{type:"text"}`, `{type:"json_object"}`, `{type:"json_schema",name,schema,description?,strict?: bool\|null}` or null (json_schema is flat, unlike Chat Completions) |
| `prompt_cache_options` | `{mode?: implicit/explicit, ttl?: 30m, prewarm?: bool, comparison_response_id?: string\|null}` |
| `prompt_cache_retention` | in_memory/24h\|null |
| `service_tier` | auto/default/flex/scale/priority/fast/ultrafast\|null |
| `truncation` | auto/disabled\|null |
| `access_programs` | `{cyber?: standard/daybreak_blue/daybreak_red}` |
| `context_management` | `{type, compact_threshold?: num\|null}[]`\|null |
| `conversation` | string or `{id}`\|null |
| `moderation` | `{model, policy?: {input?: {mode: score/block}\|null, output?: same as input}\|null}`\|null |
| `prompt` | `{id, version?: string\|null, variables?: {[k]: string or input_text/input_image/input_file part}\|null}`\|null |
| `stream_options` | `{include_obfuscation?: bool}`\|null |

`OpenAIResponsesRequestPayloadEx` is the client boundary form. It also includes `model?`, makes `input` optional and permits untyped `EasyInputMessage` with **T** or part-array content (`role`, `content`, `phase?`, `type?`). In `CanonicalOpenAIResponsesPayload`, `input` is always an array of items with `type` and there is no `model`.

`OpenAIResponsesCompactPayloadEx` includes `input?`, `instructions?`, `previous_response_id?`, `prompt_cache_key?`, `prompt_cache_options?`, `prompt_cache_retention?`, `service_tier?` and `store?`, all nullable. The gateway uses `store` solely to decide whether to persist and never forwards it. In `CanonicalOpenAIResponsesCompactPayload`, `input` is an array of canonical items.

## 2. Content part

| type | Fields | Used in |
|---|---|---|
| `input_text` | `text` **T**, breakpoint | input message, tool output |
| `output_text` (input) | Same as `input_text`. Codex replays it on any role | input message |
| `output_text` (on output) | `text`, `annotations[]`, `logprobs?[]` | output message |
| `refusal` | `refusal` (**T** on input) | assistant message |
| `input_image` | `image_url?` **T**\|null, `file_id?`\|null, `detail?` low/high/auto/original\|null (defaults to auto), breakpoint | input message, tool output |
| `input_file` | `file_data?`, `file_url?` **T**\|null, `file_id?`, `filename?`\|null, `detail?` auto/low/high, breakpoint | input message, tool output |
| `input_audio` | Exactly one of `audio_url` **T** or `file_id`, plus breakpoint. Codex extension | input message, tool output, agent message |
| `reasoning_text` | `text` **T** | reasoning `content` |
| `summary_text` | `text` **T** | reasoning `summary` |

annotation union

| type | Fields |
|---|---|
| `url_citation` | `url`, `title`, `start_index` num, `end_index` num |
| `file_citation` | `file_id`, `filename`, `index` num |
| `container_file_citation` | `container_id`, `file_id`, `filename`, `start_index` num, `end_index` num |
| `file_path` | `file_id`, `index` num |

Logprob shapes

| Type | Fields |
|---|---|
| `OpenAIResponsesLogprob` (standard output item) | `token`, `bytes` num[], `logprob` num, `top_logprobs` `{token,bytes,logprob}[]` |
| `OpenAIResponsesStreamLogprob` (standard SSE) | `token`, `logprob`, `top_logprobs?` `{token?,logprob?}[]`, without bytes |
| `…StreamLogprobEx`, `…OutputLogprobEx` | Also allow `bytes?` num[]\|null for lossless conversion from Chat Completions |

## 3. Item

The Input column denotes `CanonicalOpenAIResponsesInputItem` and Output denotes `OpenAIResponsesOutputItemEx`. By default `id` is optional on input (also nullable for many types) and expected on output.

| type | Main fields | Input | Output |
|---|---|---|---|
| `message` | `role` user/system/developer/assistant, `content` **T** or part[], `status?` status3, `phase?` commentary/final_answer\|null, meta. On output `role` is assistant, `id` and `status` are required and content contains only `output_text` and `refusal` | Yes | Yes |
| `reasoning` | `summary[]`, `content?[]`, `encrypted_content?` string\|null (signed according to `(account,id)`, must be replayed verbatim), `status?`, input `id?`\|null, meta | Yes | Yes |
| `function_call` | `call_id`, `name`, `arguments`, `namespace?` (nullable on input), `status?` status3 (required on output), `async?` bool, `caller?`, `encrypted_function_args?` string[]\|null, meta | Yes | Yes |
| `function_call_output` | `output` **T** or part[], `call_id?`\|null (absence indicates standalone output with the tool identified by `name`), `name?`, `namespace?`\|null, `caller?`, `status?`\|null, meta | Yes | Yes |
| `custom_tool_call` | `call_id`, `name`, `input` **T**, `namespace?`, `async?`, `caller?`, `status?`, meta | Yes | Yes |
| `custom_tool_call_output` | `call_id`, `output` **T** or part[], `caller?`, `status?`, meta | Yes | Yes |
| `item_reference` | `id` | Yes | No |
| `configuration_update` | `id?`\|null, `reasoning?: {effort?}` | Yes | No |
| `web_search_call` | `action?`, `status` in_progress/searching/completed/failed/incomplete, meta. Output also includes `results?[]`. Input has `id?` and `status?` and forbids `results` | Yes | Yes |
| `file_search_call` | `id`, `queries` string[], `status` in_progress/searching/completed/incomplete/failed, `results?` `{attributes?, file_id?, filename?, score? num, text? T}[]`\|null | Yes | Yes |
| `computer_call` | `id`, `call_id`, `status` and exactly one form, either modern `actions[]` (must omit `pending_safety_checks`) or legacy `action` with `pending_safety_checks` `{id,code?,message?}[]` | Yes | Yes |
| `computer_call_output` | `call_id`, `output: {type:"computer_screenshot", file_id?, image_url? T}`, `acknowledged_safety_checks?`, `status?` (output also allows failed), `created_by?` | Yes | Yes |
| `tool_search_call` | `arguments` any, `call_id?`\|null, `execution?` server/client, `status?`, `created_by?`, meta | Yes | Yes |
| `tool_search_output` | `tools[]`, `call_id?`\|null, `execution?`, `status?`, `created_by?`, meta | Yes | Yes |
| `additional_tools` | `tools[]`, `role` developer on input. Output also allows unknown/user/assistant/system/critic/discriminator/tool | Yes | Yes |
| `program` | `id`, `call_id`, `fingerprint`, `code` **T** | Yes | Yes |
| `program_output` | `id`, `call_id`, `result` **T**, `status` completed/incomplete | Yes | Yes |
| `agent_message` | `author`, `recipient`, `content[]` (see below), `agent?: {agent_name}`, meta | Yes | Yes |
| `multi_agent_call` | `action` spawn_agent/interrupt_agent/list_agents/send_message/followup_task/wait_agent, `arguments`, `call_id`, `agent?` | Yes | Yes |
| `multi_agent_call_output` | `action` as above, `call_id`, `output` `{type:"output_text", text T, annotations?}[]`, `agent?` | Yes | Yes |
| `compaction`, `compaction_summary`, `context_compaction` | `encrypted_content?`\|null, `created_by?`, meta, input also accepts an additional `metadata?` object | Yes | Yes |
| `compaction_trigger` | None | Yes | No |
| `image_generation_call` | `id`, `result` **T**\|null, `status` in_progress/completed/generating/failed, optional nullable fields (`action` generate/edit/auto, `background` transparent/opaque/auto, `output_format` png/webp/jpeg, `quality` low/medium/high/xhigh/max/auto, `size`, `revised_prompt` **T**), `error?: {type,code\|null,message,param\|null,moderation_details?: {categories: string[], moderation_stage: input/output/unknown}}`, meta | Yes | Yes |
| `code_interpreter_call` | `id`, `container_id`, `code` **T**\|null, `outputs` `({type:"logs",logs T}\|{type:"image",url T})[]`\|null, `status` in_progress/completed/incomplete/interpreting/failed | Yes | Yes |
| `local_shell_call` | `id`, `call_id`, `action: {type:"exec", command: string[], env: {[k]: string}, timeout_ms?, user?, working_directory?}`, `status`, meta | Yes | Yes |
| `local_shell_call_output` | `call_id`, `output` **T** (opaque text), `status?` | Yes | Yes |
| `shell_call` | `call_id`, `action: {commands: string[], max_output_length?, timeout_ms?: num\|null}`, `environment?` `{type:"local",skills?}` or `{type:"container_reference",container_id}`\|null, `caller?`, `status?`, `created_by?` | Yes | Yes |
| `shell_call_output` | `call_id`, `output` `{stdout T, stderr T, outcome: {type:"exit",exit_code num}\|{type:"timeout"}, created_by?}[]`, `max_output_length?`\|null, `caller?`, `status?`, `created_by?` | Yes | Yes |
| `apply_patch_call` | `call_id`, `operation` `{type:"create_file"/"update_file", path, diff T}` or `{type:"delete_file", path}`, `status` in_progress/completed, `caller?`, `created_by?` | Yes | Yes |
| `apply_patch_call_output` | `call_id`, `status` completed/failed, `output?` **T**\|null, `caller?`, `created_by?` | Yes | Yes |
| `mcp_call` | `id`, `server_label`, `name`, `arguments`, `output?` **T**\|null, `error?` (see below), `approval_request_id?`\|null, `status?` in_progress/completed/incomplete/calling/failed | Yes | Yes |
| `mcp_list_tools` | `id`, `server_label`, `tools` `{name, input_schema, description?, annotations?}[]`, `error?` **T**\|null | Yes | Yes |
| `mcp_approval_request` | `id`, `server_label`, `name`, `arguments` | Yes | Yes |
| `mcp_approval_response` | `approval_request_id`, `approve` bool, `reason?`\|null | Yes | Yes |

Additional unions

- Web search `action` includes `{type:"search", query?, queries?: string[], sources?: {type:"url",url}[]}`, `{type:"open_page", url?: string|null}` and `{type:"find_in_page", pattern, url}`. On `output_item.added`, upstream may omit `action`.
- Web search `results` is an open union of `{type:"text_result", url, title, snippet, ref_id?, …}` or `{type:"image_result", image_url, source_website_url, thumbnail_url?, caption?, …}`.
- computer action `click` (`button` left/right/wheel/back/forward, `x`, `y`, `keys?`), `double_click` (`x`, `y`, `keys`\|null), `drag` (`path` `{x,y}[]`, `keys?`), `keypress` (`keys` string[]), `move` (`x`, `y`, `keys?`), `screenshot`, `scroll` (`x`, `y`, `scroll_x`, `scroll_y`, `keys?`), `type` (`text`), `wait`. Coordinates are num.
- MCP call error accepts a string (legacy), `{type:"mcp_protocol_error"/"http_error", code num, message}` or `{type:"mcp_tool_execution_error", content}`.
- agent message content `input_text`, `output_text`, `text`, `summary_text`, `reasoning_text`, `refusal`, `input_image`, `input_file`, `input_audio`, `{type:"computer_screenshot", detail?, file_id|null, image_url|null T, breakpoint}`, `{type:"encrypted_content", encrypted_content}`.

`OpenAIResponsesStoredItem` is the union of input and output items. `GeneratedOpenAIResponsesItemType` covers the seven types accepted by `createRandomOpenAIResponsesItemId`.

## 4. Tools and tool_choice

`callers` denotes `allowed_callers?`, an array of direct/programmatic values or null (array\|null).

| type | Fields |
|---|---|
| `function` | `name`, `parameters?` object\|null, `strict?` bool\|null, `description?`\|null, `output_schema?` object\|null, `async?`, `defer_loading?` bool, callers. Requests may omit `parameters` and `strict`. Responses use explicit null. Treat both forms identically |
| `custom` | `name`, `description?`, `format?` `{type:"text"}` or `{type:"grammar", definition, syntax: lark/regex}`, `async?`, `defer_loading?`, callers |
| `namespace` | `name`, `description` (required, empty string allowed), `tools` array of function or custom |
| `web_search`, `web_search_2025_08_26`, `web_search_preview`, `web_search_preview_2025_03_11` | `search_context_size?` low/medium/high, `user_location?` `{type?: approximate, city?, region?, country?, timezone?}`\|null, `filters?` `{allowed_domains?, blocked_domains?: string[]\|null}`\|null, `external_web_access?` bool or cached/indexed/live, `indexed_web_access?` bool, `search_content_types?` text/image[], `image_settings?` `{max_results? num, caption? bool}`, `return_token_budget?` default/unlimited, `allowed_callers?` direct/shell/code_interpreter[] |
| `image_generation` | All optional, `action` generate/edit/auto, `background`, `input_fidelity` high/low\|null, `input_image_mask` `{file_id?, image_url? T}`, `model`, `moderation` auto/low, `output_compression`, `partial_images` num, `output_format` png/webp/jpeg, `quality`, `size` |
| `tool_search` | `description?`\|null, `execution?` server/client, `parameters?` any |
| `programmatic_tool_calling`, `computer`, `local_shell` | None |
| `mcp` | `server_label`, optional `server_url`, `server_description`, `connector_id`, `tunnel_id`, `authorization`, `headers?` map\|null, `allowed_tools?` string[] or `{read_only?, tool_names?}`\|null, `require_approval?` always/never or `{always?, never?}` (each `{read_only?, tool_names?}`)\|null, `defer_loading?`, callers |
| `code_interpreter` | `container` string or `{type:"auto", file_ids?, memory_limit?: 1g/4g/16g/64g, network_policy?}`, callers |
| `computer_use_preview` | `display_width`, `display_height` num, `environment` windows/mac/linux/ubuntu/browser |
| `file_search` | `vector_store_ids` string[], `filters?`\|null, `max_num_results?` num, `ranking_options?` `{ranker?, score_threshold?, hybrid_search?: {embedding_weight, text_weight}}` |
| `shell` | `environment?` accepts `{type:"container_auto", file_ids?, memory_limit?, network_policy?, skills?}`, `{type:"local", skills?}` or `{type:"container_reference", container_id}`\|null, callers |
| `apply_patch` | callers |

- `network_policy` accepts `{type:"disabled"}` or `{type:"allowlist", allowed_domains, domain_secrets?: {domain,name,value}[]}`.
- A skill is `{type:"skill_reference", skill_id, version?}` or `{type:"inline", name, description, source:{type:"base64", media_type:"application/zip", data}}`. In a local environment a skill is `{name, description, path}`.
- A filter is `{type: eq/ne/gt/gte/lt/lte/in/nin, key, value}` or `{type: and/or, filters[]}`.

`OpenAIResponsesHostedTool` (executable via a gateway shim) covers the four web search variants, `image_generation` and `tool_search`.

`tool_choice` accepts none/auto/required, `{type:"function"/"custom", name}`, `{type:"mcp", server_label, name?}`, `{type:"allowed_tools", mode: auto/required, tools: object[]}` and hosted forms containing only `type`. These include `file_search`, all four web search variants, `computer`, `computer_use_preview`, `computer_use`, `image_generation`, `code_interpreter`, `mcp`, `tool_search`, `programmatic_tool_calling`, `apply_patch` and `shell`.

## 5. Result

`OpenAIResponsesResultEx` accommodates both sparse upstream results and snapshots during conversion. Required fields include `id`, `object`, `model`, `output[]`, `status` queued/completed/incomplete/failed/in_progress/cancelled, `incomplete_details` `{reason?}`\|null and `error`\|null.

- `incomplete_details.reason` max_output_tokens/max_messages/content_filter/steered.
- `error` (`OpenAIResponsesErrorEx`) `code`, `message`, `type?`, `misalignment?` `{detailed_explanation?, error_type?, steer?: {message}}`, `provider_specific_fields?` object. Official `code` values include server_error, rate_limit_exceeded, invalid_prompt, data_residency_mismatch, bio_policy, misalignment_policy_violation, vector_store_timeout, invalid_image, invalid_image_format, invalid_base64_image, invalid_image_url, image_too_large, image_too_small, image_parse_error, image_content_policy_violation, invalid_image_mode, image_file_too_large, unsupported_image_media_type, empty_image_file, failed_to_download_image, image_file_not_found.

All remaining fields are optional.

| Fields | Type |
|---|---|
| `created_at`, `completed_at` | num in Unix seconds. The latter allows null and is null until termination |
| `usage` | (see below), \|null |
| `tools`, `tool_choice`, `text`, `reasoning`, `truncation`, `service_tier`, `metadata` | Same as request |
| `instructions` | string or item[]\|null |
| `previous_response_id`, `safety_identifier`, `prompt_cache_key` | string\|null |
| `temperature`, `top_p`, `presence_penalty`, `frequency_penalty`, `top_logprobs`, `max_output_tokens`, `max_tool_calls` | num\|null |
| `parallel_tool_calls`, `store`, `background` | bool. `store` indicates whether the response can be retrieved again |
| `access_programs`, `conversation`, `moderation`, `prompt`, `prompt_cache_options`, `prompt_cache_retention`, `user` | Official echoed fields |
| `prompt_cache_diagnostics` | `{type:"cache_miss", reason, cache_missed_tokens num, comparison_reusable_tokens?}`, `{type:"cache_hit"}`, `{type:"comparison_response_not_found"}` or `{type:"unavailable"}` |

Usage includes `input_tokens`, `output_tokens` num, `total_tokens?`, `input_tokens_details?` `{cached_tokens, cache_write_tokens?}` (the two are disjoint subsets of `input_tokens`) and `output_tokens_details?` `{reasoning_tokens}` (included in `output_tokens`).

`OpenAIResponsesCompactionResultEx` includes `id`, `object`, `output` (StoredItem[]), `created_at?` and `usage?`. It excludes `status`, `model`, `error` and `incomplete_details`.

### Complete client-facing resource

`ClientResponseResource` additionally requires all mandatory keys to be present.

| Category | Keys |
|---|---|
| Required and non-null | `created_at tools tool_choice truncation parallel_tool_calls text top_p presence_penalty frequency_penalty top_logprobs temperature store background service_tier metadata` |
| Required but nullable | `completed_at previous_response_id instructions reasoning usage max_output_tokens max_tool_calls safety_identifier prompt_cache_key` |

In addition, `text` must have the `format` key. Non-null `reasoning` must have `effort` and `summary` keys (nullable). Non-null `usage` must have `input_tokens_details` and `output_tokens_details`. A function tool must have `description`, `parameters` and `strict` keys (nullable).

`ClientOpenAIResponsesCompaction` requires `id`, `object:"response.compaction"`, `output`, `created_at` and `usage` (non-null with both details). `status?` is optional.

`ClientOpenAIResponsesStreamEvent` follows the next section with every `response` set to `ClientResponseResource`.

## 6. Stream events

Every event also has `sequence_number?` num, always present after decoding. `oi`=`output_index`, `ci`=`content_index` and `si`=`summary_index` are all num. The table omits the `response.` prefix except for `error`.

| type | Fields |
|---|---|
| `queued`, `created`, `in_progress`, `completed`, `incomplete`, `failed` | `response` |
| `output_item.added`, `output_item.done` | `oi`, `item` |
| `output_item.interrupted` | `response_id`, `item_id`, `oi`. Codex WebSocket abort discards items added but not yet done |
| `content_part.added`, `content_part.done` | `item_id`, `oi`, `ci`, `part` (output_text, refusal or reasoning_text) |
| `output_text.delta` / `.done` | `item_id`, `oi`, `ci`, `delta` / `text`, `logprobs?` |
| `output_text.annotation.added` | `item_id`, `oi`, `ci`, `annotation_index` num, `annotation`\|null |
| `refusal.delta` / `.done` | `item_id`, `oi`, `ci`, `delta` / `refusal` |
| `reasoning_summary_part.added` / `.done` | `item_id`, `oi`, `si`, `part` (summary_text), done also includes `status?` |
| `reasoning_summary_text.delta` / `.done` | `item_id`, `oi`, `si`, `delta` / `text` |
| `reasoning_text.delta` / `.done` | `item_id`, `oi`, `ci`, `delta` / `text`. OpenAI spelling |
| `reasoning.delta` / `.done` | Same as above. delta also includes `obfuscation?`. Open Responses spelling |
| `function_call_arguments.delta` / `.done` | `item_id`, `oi`, `delta` / `arguments`, done also includes `name?` |
| `custom_tool_call_input.delta` / `.done` | `item_id`, `oi`, `delta` / `input` |
| `mcp_call_arguments.delta` / `.done` | `item_id`, `oi`, `delta` / `arguments` |
| `code_interpreter_call_code.delta` / `.done` | `item_id`, `oi`, `delta` / `code` |
| `web_search_call.in_progress/searching/completed` | `item_id`, `oi` |
| `file_search_call.in_progress/searching/completed` | Same as above |
| `code_interpreter_call.in_progress/interpreting/completed` | Same as above |
| `mcp_call.in_progress/completed/failed`, `mcp_list_tools.in_progress/completed/failed` | Same as above |
| `image_generation_call.in_progress/generating/completed` | Same as above |
| `image_generation_call.partial_image` | `item_id`, `oi`, `partial_image_index` num, `partial_image_b64`, optional `background`, `output_format`, `quality`, `size` |
| `shell_call_command.added` / `.delta` / `.done` | `oi`, `command_index` num, `command` / `delta` / `command`, without `item_id`. delta also includes `obfuscation?` |
| `shell_call_output_content.delta` / `.done` | `item_id`, `oi`, `command_index`, `delta: {stdout?, stderr?}` / `output[]` (stdout, stderr, outcome) |
| `apply_patch_call_operation_diff.delta` / `.done` | `item_id`, `oi`, `delta` / `diff`, delta also includes `obfuscation?` |
| `compaction.compacting` | `item_id`, `oi` |
| `audio.delta`, `audio.transcript.delta` | `delta` |
| `audio.done`, `audio.transcript.done` | None |
| `error` | Two forms. Flat `message`, `code?`, `param?`\|null, `provider_specific_fields?` with optional nested `error`, or nested `error: {message, type?, code?, param?, headers?: {[k]: string}, provider_specific_fields?}` alone |

`ParsedOpenAIResponsesEventFrame` is `{event, raw}`. `raw` preserves the original upstream text for error diagnostics.
