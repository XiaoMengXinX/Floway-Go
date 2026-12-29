# gateway-repo-migrations: 0001 through 0065

See [gateway-repo-migrations.md](gateway-repo-migrations.md) for notation, JSON semantics, and vector formats. Subsection headings are filenames in the ledger. “No data transformation” means existing rows either gain columns with DEFAULT values or remain unchanged.

## 0001_init.sql

| Table | Columns |
|---|---|
| `api_keys` | `id T PK`, `name T!`, `key T! UNIQUE`, `created_at T!`, `last_used_at T` |
| `github_accounts` | `user_id I PK`, `token T!`, `login T!`, `name T`, `avatar_url T` |
| `config` | `key T PK`, `value T!` |
| `usage` | `key_id T!`, `model T!`, `hour T!`, `requests I!=0`, `input_tokens I!=0`, `output_tokens I!=0`, PRIMARY KEY(`key_id`,`model`,`hour`) |

Index: `idx_usage_hour` ON `usage`(`hour`).

## 0002_add_account_type.sql

`github_accounts` gains `account_type T!='individual'`.

## 0003_add_cache_tokens.sql

`usage` gains `cache_read_tokens I!=0`, `cache_creation_tokens I!=0`.

## 0004_add_search_usage.sql

New table `search_usage`: `provider T! ∈{tavily,microsoft-grounding}`, `key_id T!`, `hour T!`, `requests I!=0`, PRIMARY KEY(`provider`,`key_id`,`hour`). Index `idx_search_usage_hour`(`hour`).

## 0005_account_pool_backoffs.sql

New table `account_model_backoffs`: `account_id I!`, `model T!`, `status I!`, `expires_at I!`, PRIMARY KEY(`account_id`,`model`). Index `idx_account_model_backoffs_expires_at`(`expires_at`).

Data: If `config` lacks `github_account_order` and `github_accounts` is nonempty, insert that key with a JSON integer array of all `user_id` values. Put the account matching the `active_github_account` setting first (SQLite CAST to INTEGER converts `30abc` to 30), then sort the others by ascending `user_id`. Keep the `active_github_account` row.

## 0006_performance_telemetry.sql

Two new tables share these columns in order: `hour T!`, `metric_scope T! ∈{request_total,upstream_success}`, `key_id T!`, `model T!`, `source_api T!` and `target_api T!` (both `∈{messages,responses,chat-completions}`), `stream I! ∈{0,1}`, `runtime_location T!='unknown'`.

| Table | Remaining columns | PRIMARY KEY |
|---|---|---|
| `performance_summary` | `requests I!=0`, `errors I!=0`, `total_ms_sum I!=0` | All shared columns in the order above |
| `performance_latency_buckets` | `lower_ms I!`, `upper_ms I!`, `count I!=0` | All shared columns followed by `lower_ms`, `upper_ms` |

Index: `idx_performance_summary_hour`(`hour`), `idx_performance_latency_buckets_hour`(`hour`).

## 0007_performance_query_indexes.sql

| Index | Columns |
|---|---|
| `idx_performance_summary_scope_hour` | `metric_scope`,`hour` |
| `idx_performance_summary_key_scope_hour` | `key_id`,`metric_scope`,`hour` |
| `idx_performance_latency_buckets_scope_hour` | `metric_scope`,`hour` |
| `idx_performance_latency_buckets_key_scope_hour` | `key_id`,`metric_scope`,`hour` |

## 0008_add_upstream_configs.sql

New table `upstream_configs` (if absent): `id T PK`, `name T!`, `base_url T!`, `bearer_token T!`, `supported_endpoints T!`, `enabled I!=1`, `sort_order I!=0`, `created_at T!`, `enabled_fixes T!='[]'`, `path_overrides T`. Index `idx_upstream_configs_sort`(`sort_order`,`created_at`). An existing index of that name raises `index idx_upstream_configs_sort already exists`.

## 0009_provider_accounting_identity.sql

Rebuild `usage`, `performance_summary`, and `performance_latency_buckets`. After `model` insert `upstream T` with `model_key T!` immediately following it. Replace the PRIMARY KEY with a unique expression index. In both performance tables, expand the allowed values of `source_api` and `target_api` to `{messages,responses,chat-completions,gemini,embeddings}`. Preserve all other columns and constraints. Then drop `account_model_backoffs` if present.

Data: For each row, copy the old `model` to `model_key`, set `upstream` to NULL, and derive the new `model` from the old value in three steps:

1. Replace an exact `codex-auto-review` with `gpt-5.4`. For LIKE `claude-%`, replace every `.` with `-`. Leave other values unchanged.
2. For all models, strip the last nine characters if they are `-` followed by eight digits.
3. Remove only the first matching suffix in this order, once, ignoring ASCII case: `-1m-internal`, `-xhigh`, `-high`, `-1m`.

The order is fixed. For example, `claude-opus-4.7-20250929-high` becomes `claude-opus-4-7-20250929` and `-high` becomes the empty string.

| Index | Definition |
|---|---|
| `idx_usage_identity` U | `key_id`,`model`,`COALESCE(upstream, '')`,`model_key`,`hour` |
| `idx_usage_hour` | `hour` |
| `idx_performance_summary_identity` U | `hour`,`metric_scope`,`key_id`,`model`,`COALESCE(upstream, '')`,`model_key`,`source_api`,`target_api`,`stream`,`runtime_location` |
| `idx_performance_latency_buckets_identity` U | As above plus `lower_ms`,`upper_ms` |

Recreate the six ordinary indexes on both performance tables from `0006` and `0007` with their original names and columns.

## 0010_unified_upstreams.sql

New table `upstreams`: `id T PK`, `provider T! ∈{copilot,custom,azure}`, `name T!`, `enabled I!=1 ∈{0,1}`, `sort_order I!=0`, `created_at T!`, `updated_at T!`, `config_json T!`, `enabled_fixes T!='[]'`. Index: `idx_upstreams_sort`(`sort_order`,`created_at`), `idx_upstreams_provider_enabled_sort`(`provider`,`enabled`,`sort_order`,`created_at`).

Drop `upstream_configs` and `github_accounts`.

### Copilot accounts

Each `github_accounts` row becomes an upstream with `provider='copilot'`:

- `id`: `up_` plus `hex(12)`, random per row.
- `sort_order`: Read `config.github_account_order`. Treat invalid JSON as an empty array. Use only JSON integer elements, converting `json_each.value` to INTEGER before matching existing accounts, so `9223372036854775808` matches `9223372036854775807`. For duplicates use the smallest index. The index is `json_each.key` converted to INTEGER, even for objects, so `{"z": 10}` gives account 10 index 0. A direct scalar value equal to an existing account ID (e.g. `10`) yields a NULL index and fails the migration with `NOT NULL constraint failed: __github_account_order.sort_order`. The temporary table and column names are part of the error text. For accounts outside the list, add M to their zero-based position among **all** accounts in ascending `user_id` order. M is one more than the largest assigned list index, or 0 if none was assigned. Gaps are possible. For accounts 10, 20, 30, 40 and list `[30,"20",99,10,30,1.5]`, the result is 30→0, 10→3, 20→5, 40→7.
- `name`: Use `name` if non-NULL and nonempty, otherwise `login`.
- `enabled=1`, `enabled_fixes='[]'`, both `created_at` and `updated_at` set to `now`.
- `config_json` key order: `githubToken`, `accountType`, `user{login,avatar_url,name,id}`. Write SQL NULL as JSON null and `id` as a number.

### Custom upstream

Each `upstream_configs` row becomes an upstream with `provider='custom'`. Preserve `id`, `name`, `enabled`, and `created_at`, set `updated_at` equal to `created_at`, and minify `enabled_fixes` as JSON.

- Add a common offset to `sort_order`. If both Copilot and custom upstreams exist and the smallest custom order does not exceed the largest Copilot order, use `max(copilot) - min(custom) + 1`, otherwise 0.
- `config_json` key order: `baseUrl`, `bearerToken`, `supportedEndpoints` (parsed as JSON). If `path_overrides` is non-NULL, append `pathOverrides` with null-valued keys removed at every depth (`json_patch` semantics).
- Invalid JSON in `supported_endpoints`, `path_overrides`, or `enabled_fixes` fails the migration. An `enabled` value outside 0 or 1 fails CHECK.

### Telemetry

In `usage`, `performance_summary`, and `performance_latency_buckets`, rewrite `upstream` identically:

| Old value (LIKE, ASCII case-insensitive) | New value |
|---|---|
| `openai:X` | `X`, or NULL if X is empty |
| `copilot:N`, account exists after CAST of N to INTEGER | New upstream ID for that account |
| `copilot:N`, account missing | NULL |
| Empty string | NULL |
| Other | Unchanged |

Merge rows with identical identities after rewriting (including rows rewritten to NULL and rows already NULL). Sum counters separately: `usage` has `requests`, `input_tokens`, `output_tokens`, `cache_read_tokens`, `cache_creation_tokens`, summary has `requests`, `errors`, `total_ms_sum`, and buckets have `count`.

Finally delete `config` entries for `github_account_order` and rows satisfying `key >= 'models_cache_v2:' AND key < 'models_cache_v2;'` (binary comparison).

## 0011_drop_models_cache_v2.sql

Again remove rows from `config` in the `models_cache_v2:` range above.

## 0011_usage_cost_snapshot.sql

`usage` gains `cost_json T`.

Process only rows where `upstream` is NULL or references an upstream with `provider='copilot'`. First derive a lookup key from `model_key`:

1. For LIKE `claude-%`, remove the first matching suffix in order: `-1m-internal`, `-xhigh`, `-high`, `-1m`.
2. If still LIKE `claude-%` and ending in `-` followed by eight digits, strip those nine characters.
3. If still LIKE `claude-%`, replace `.` with `-`.

Take the first match from the table, top to bottom. `claude-opus-4-[567]` uses GLOB up to the first NUL. Rows with `%` use LIKE. Other matches are case-sensitive. No match yields NULL. Key order in `cost_json` is `input`, `output`, `cache_read`, `cache_write`. A `-` means omit the key. Write numbers exactly as shown.

| Lookup key | input | output | cache_read | cache_write |
|---|---|---|---|---|
| `claude-opus-4-5`, `-4-6`, `-4-7` | 5 | 25 | 0.5 | 6.25 |
| `claude-sonnet-4`, `claude-sonnet-4-5`, `claude-sonnet-4-6` | 3 | 15 | 0.3 | 3.75 |
| `claude-haiku-4-5` | 1 | 5 | 0.1 | 1.25 |
| `gpt-5.5` | 5 | 30 | 0.5 | - |
| `gpt-5.4-mini` | 0.75 | 4.5 | 0.075 | - |
| `gpt-5.4-nano` | 0.2 | 1.25 | 0.02 | - |
| `gpt-5.4` | 2.5 | 15 | 0.25 | - |
| `gpt-5.2`, `gpt-5.2-codex`, `gpt-5.3`, `gpt-5.3-codex` | 1.75 | 14 | 0.175 | - |
| `gpt-5.1-codex-mini` | 0.25 | 2 | 0.025 | - |
| `gpt-5.1%` | 1.25 | 10 | 0.125 | - |
| `gpt-5-mini` | 0.25 | 2 | 0.025 | - |
| `gpt-41-copilot`, `gpt-4.1%` | 2 | 8 | 0.5 | - |
| `gpt-4o-preview`, `gpt-4-o-preview` | 2.5 | 10 | 1.25 | - |
| `gpt-4o-mini%` | 0.15 | 0.6 | 0.075 | - |
| `gpt-4o`, `gpt-4o-DDDD-DD-DD` (D is a digit) | 2.5 | 10 | 1.25 | - |
| `gpt-4`, `gpt-4-0613` | 30 | 60 | - | - |
| `gpt-4-0125-preview` | 10 | 30 | - | - |
| `gpt-3.5-turbo` | 0.5 | 1.5 | - | - |
| `gpt-3.5-turbo-0613` | 1.5 | 2 | - | - |
| `gemini-2.5-pro` | 1.25 | 10 | 0.125 | - |
| `gemini-3-flash-preview` | 0.5 | 3 | 0.05 | - |
| `gemini-3.1-pro-preview` | 2 | 12 | 0.2 | - |
| `gemini-3.5-flash` | 1.5 | 9 | 0.15 | - |
| `grok-code-fast%` | 0.2 | 1.5 | - | - |
| `goldeneye` | 1.25 | 10 | 0.125 | - |
| `raptor-mini` | 0.25 | 2 | 0.025 | - |
| `minimax-m2.5` | 0.3 | 1.2 | - | - |
| `text-embedding-3-small%` | 0.02 | 0 | - | - |
| `text-embedding-ada-002` | 0.1 | 0 | - | - |

## 0013_flag_overrides.sql

Rename `upstreams.enabled_fixes` to `flag_overrides` using RENAME COLUMN. DEFAULT remains `'[]'`.

Data (skip parsing malformed input):

- JSON array: Turn each string element into a member `{element: true}` in original order. Ignore nonstrings. Duplicates produce duplicate keys.
- JSON object: Unchanged.
- Other (malformed, empty text, scalar, JSON null): Replace with `{}`.

## 0014_azure_deployment_limits_flatten.sql

For every upstream with `provider='azure'`, rebuild `config_json.deployments`. Remove `capabilities` from each element, then use `json_patch` to merge a `limits` object with three fields in order: `max_context_window_tokens`, `max_prompt_tokens`, `max_output_tokens`. Prefer `capabilities.limits.X`, then `limits.X`. If both are null, use null to omit or delete the field. Retain other existing `limits` fields. Elements lacking limits get `limits:{}`. Azure rows with missing or null `deployments` get `deployments:[]`. Numeric and boolean elements become `{"limits":{}}`, null elements stay null. Malformed rows fail the migration.

## 0015_api_key_upstreams.sql

`api_keys` gains `upstream_ids T`.

## 0016_custom_drop_embeddings_endpoint.sql

For rows with `provider='custom'` where `supportedEndpoints` contains `/embeddings` or `/v1/embeddings`, remove both paths and null elements. Preserve order and pass remaining elements through SQL values. The result can be `[]`. For example, `["/embeddings", null, "/chat/completions"]` becomes `["/chat/completions"]`. Do not rewrite other rows.

## 0017_search_usage_action.sql

Rebuild `search_usage`. After `key_id` insert `action T!='search' ∈{search,fetch_page}`. Change PRIMARY KEY to (`provider`,`key_id`,`action`,`hour`). Existing rows get `action='search'`. Recreate `idx_search_usage_hour`.

## 0018_consolidate_deepseek_flag.sql

Merge `deepseek-reasoning-dialect` into `vendor-deepseek` in two places, skipping malformed JSON in both:

1. `flag_overrides` on all upstreams.
2. For `provider='azure'`, `config_json.deployments[].flagOverrides.values`. Rewrite the whole row only if at least one element has a non-null value for that flag.

If true, remove the old key and set `vendor-deepseek: true` (overwrite any existing key in place, even false). For other non-null values only remove the old key. JSON null leaves the old key intact. For `flag_overrides`, `{"deepseek-reasoning-dialect":true,"deepseek-reasoning-dialect":false}` becomes `{"vendor-deepseek":true}`.

## 0019_usage_billing_dimensions.sql

Split `usage` into two tables:

- `usage`: `key_id T!`, `model T!`, `upstream T`, `model_key T!`, `hour T!`, `dimension T! ∈{input,input_cache_read,input_cache_write,input_image,output,output_image}`, `tokens I!=0`, `unit_price R`.
- `usage_requests`: `key_id T!`, `model T!`, `upstream T`, `model_key T!`, `hour T!`, `requests I!=0`.

| Index | Definition |
|---|---|
| `idx_usage_dimension_identity` U | `usage`(`key_id`,`model`,`COALESCE(upstream, '')`,`model_key`,`hour`,`dimension`) |
| `idx_usage_dimension_hour` | `usage`(`hour`) |
| `idx_usage_requests_identity` U | `usage_requests`(`key_id`,`model`,`COALESCE(upstream, '')`,`model_key`,`hour`) |
| `idx_usage_requests_hour` | `usage_requests`(`hour`) |

Each old row produces up to four dimension rows. Write only those with `tokens > 0`:

| dimension | tokens | unit_price (from `cost_json`) |
|---|---|---|
| `input` | `input_tokens - cache_read_tokens - cache_creation_tokens` | `input` |
| `input_cache_read` | `cache_read_tokens` | `cache_read`, falling back to `input` if null |
| `input_cache_write` | `cache_creation_tokens` | `cache_write`, falling back to `input` if null |
| `output` | `output_tokens` | `output` |

NULL `cost_json` yields NULL unit prices. Write old rows with `requests > 0` to `usage_requests`.

## 0020_migrate_azure_pricing_keys.sql

For `provider='azure'` satisfying either `config_json LIKE '%"cache_read"%'` or `config_json LIKE '%"cache_write"%'`, replace literal strings in the original `config_json` text: `"cache_read"` with `"input_cache_read"` and `"cache_write"` with `"input_cache_write"`, including the double quotes. Replace throughout, even in string values, without minifying. Leave rows containing neither token unchanged.

## 0021_unified_model_list.sql

- `provider='azure'` with non-null `deployments`: Remove `deployments` and set `models`. In each element remove `deployment` and set `upstreamModelId` to the original `deployment` value or null if missing. Overwrite an existing `upstreamModelId` in place or append it. Moves of `deployment`, `pathOverrides.models`, and retained `models` are single-value moves, so true becomes 1, for example. Overwrite existing `models`.
- All `provider='custom'` rows: Remove `pathOverrides.models`. Set `modelsFetch` to `{enabled:true, endpoint:original pathOverrides.models or null}`. Set `models` to `[]` if null, otherwise retain it. Keep `pathOverrides` even if empty.

## 0022_upstream_disabled_models.sql

`upstreams` gains `disabled_public_model_ids T!='[]'`.

## 0023_responses_items.sql

New table `responses_items`: `id T! nonempty`, `api_key_id T`, `upstream_id T`, `upstream_item_id T`, `item_type T! nonempty`, `payload_json T`, `encrypted_content_hash T`, `created_at I!`. Table CHECK: `upstream_id` is NULL implies `upstream_item_id` must be NULL.

Index: `idx_responses_items_id_scope` U(`id`,`COALESCE(api_key_id, '')`), `idx_responses_items_api_key_id`(`api_key_id`), `idx_responses_items_created_at`(`created_at`), `idx_responses_items_enc_hash`(`api_key_id`,`encrypted_content_hash`).

## 0024_structured_model_endpoints.sql

Convert path arrays to capability maps with `{}` as every value. Deduplicate mapped keys in order of first occurrence.

| path | Key |
|---|---|
| `/chat/completions`, `/v1/chat/completions` | `chatCompletions` |
| `/responses`, `/v1/responses` | `responses` |
| `/messages`, `/v1/messages` | `messages` |
| `/embeddings`, `/v1/embeddings` | `embeddings` |
| `/images/generations`, `/v1/images/generations` | `imagesGenerations` |
| `/images/edits`, `/v1/images/edits` | `imagesEdits` |

- `provider` equal to `azure` or `custom` with a nonempty `models` array: Remove `supportedEndpoints` from each element and set `endpoints`. A missing list yields `{}`. Map object values if the original is an object.
- `provider='custom'` with a top-level `supportedEndpoints` array: Remove it and set top-level `endpoints` using only the first three mapping rows. Ignore other paths.

Unrecognized paths produce no key.

## 0025_drop_messages_count_tokens.sql

- For `azure` and `custom` with non-null `models`, if an element's `endpoints.messages` is an object, remove its `countTokens`.
- Apply the same rule to the `custom` top-level `endpoints.messages`.

## 0025_responses_item_metadata.sql

`responses_items` gains `origin T!='upstream' ∈{input,upstream,synthetic}`, `refreshed_at I!=0`. Index `idx_responses_items_refreshed_at`(`refreshed_at`).

Trigger `trg_responses_items_refreshed_at_default`: AFTER INSERT, if the new row has `refreshed_at = 0`, set its `refreshed_at` to `created_at`.

Existing rows: If `upstream_id` is NULL, use `origin='synthetic'`, otherwise `'upstream'`. Set `refreshed_at = created_at`.

## 0026_responses_state.sql

`responses_items` gains `content_hash T`, Index `idx_responses_items_content_hash`(`api_key_id`,`content_hash`).

New table `responses_snapshots`: `id T! nonempty`, `api_key_id T`, `item_ids_json T! nonempty`, `created_at I!`, `refreshed_at I!`. Index: `idx_responses_snapshots_id_scope` U(`id`,`COALESCE(api_key_id, '')`), `idx_responses_snapshots_refreshed_at`(`refreshed_at`).

## 0027_codex_provider.sql

Rebuild `upstreams`. Allow `provider` to include `codex`. After `config_json` insert `state_json T`, NULL for existing rows. Column order: `id T PK`, `provider`, `name T!`, `enabled I!=1 ∈{0,1}`, `sort_order I!=0`, `created_at T!`, `updated_at T!`, `config_json T!`, `state_json T`, `flag_overrides T!='[]'`, `disabled_public_model_ids T!='[]'`. Recreate both indexes from `0010`.

## 0028_user_accounts.sql

- New table `users`: `id I PK`, `username T! COLLATE NOCASE`, `password_hash T`, `is_admin I!=0`, `upstream_ids T`, `can_view_global_telemetry I!=0`, `created_at T!`, `deleted_at T`. Index `idx_users_username_active` U(`username`), WHERE `deleted_at IS NULL`, inheriting NOCASE. Insert user `id=1`, `username='admin'`, `is_admin=1`, `can_view_global_telemetry=1`, `created_at=now`, all other values NULL.
- New table `sessions`: `id T PK`, `user_id I!`, `created_at T!`, `last_seen_at T!`. Index `idx_sessions_user`(`user_id`).
- Rebuild `api_keys`: `id T PK`, `user_id I!`, `name T!`, `key T! UNIQUE`, `created_at T!`, `last_used_at T`, `upstream_ids T`, `deleted_at T`. Existing rows: `user_id=1`, `deleted_at=NULL`. Index `idx_api_keys_user`(`user_id`), WHERE `deleted_at IS NULL`.

## 0029_drop_performance_source_target_api.sql

Rebuild both performance tables without `source_api` and `target_api`, preserving other columns and constraints. Group by remaining identity columns and sum counters. Grouping distinguishes NULL and empty-string `upstream`, but the unique index treats them as equal, so coexistence fails the migration with a UNIQUE error.

Recreate `idx_performance_summary_identity` and `idx_performance_latency_buckets_identity` without those two columns. Recreate the other six ordinary indexes unchanged.

## 0030_proxies.sql

- New table `proxies`: `id T PK`, `name T!`, `url T!`, `dial_timeout_seconds I`, `created_at T!`, `updated_at T!`.
- New table `proxy_upstream_backoffs`: `proxy_id T!`, `upstream_id T!`, `fail_count I!=0`, `expires_at I!`, `last_error T`, `last_error_at I`, PRIMARY KEY(`proxy_id`,`upstream_id`).
- `upstreams` gains `proxy_fallback_list_json T!='[]'`.

## 0031_cache_storage_rework.sql

| New table | Columns |
|---|---|
| `models_cache` | `upstream_id T PK REFERENCES upstreams(id) ON DELETE CASCADE`, `fetched_at I!`, `models_json T!`, `last_error_json T` |
| `codex_pkce_pending` | `state T PK`, `verifier T!`, `expires_at I!` |
| `search_config` | `id I PK` with CHECK `id = 1`, `provider T!`, `tavily_api_key T!=''`, `microsoft_grounding_api_key T!=''`, `updated_at T!` |
| `image_cache` | `key T PK`, `value B!`, `expires_at I!` |

Data: If `config` contains `search_config`, write the `id=1` row using `provider`, `tavily.apiKey`, `microsoftGrounding.apiKey`, `updated_at=now`. Any null fails NOT NULL. If absent, write a row with `provider='disabled'` and both keys empty strings. Finally drop the entire `config` table, discarding other settings.

## 0032_image_cache_refresh_tracking.sql

`image_cache` gains `last_refreshed_at I!=0`.

## 0033_proxy_fallback_entries.sql

For rows where `proxy_fallback_list_json` contains at least one string, wrap every element in `{"id": element}`, including nonstrings (objects nest under `id`). Elements pass through SQL values, e.g. `["p1",{"id":"p2"},true]` becomes `[{"id":"p1"},{"id":{"id":"p2"}},{"id":1}]`. Leave rows without strings unchanged.

## 0034_ollama_provider.sql

Rebuild `upstreams`. Extend `provider` to allow `ollama`. Use the columns from `0027` plus `proxy_fallback_list_json T!='[]'` and recreate both indexes. The cascade empties `models_cache`.

## 0035_usage_input_cache_write_1h.sql

Rebuild `usage`. Extend `dimension` to allow `input_cache_write_1h` and recreate both indexes.

## 0036_usage_tier_column.sql

Rebuild `usage` and `usage_requests`. After `hour` insert `tier T`, NULL for existing rows.

- `idx_usage_dimension_identity` U(`key_id`,`model`,`COALESCE(upstream, '')`,`model_key`,`hour`,`COALESCE(tier, '')`,`dimension`)
- `idx_usage_requests_identity` U(`key_id`,`model`,`COALESCE(upstream, '')`,`model_key`,`hour`,`COALESCE(tier, '')`)
- Recreate both `hour` indexes unchanged.

## 0037_copilot_drop_legacy_state_shape.sql

Only for `provider='copilot'`: Remove `config_json.accountType` if non-null. If `state_json` is non-NULL, `copilotToken` is non-null, and `copilotToken.baseUrl` is null, remove `copilotToken`.

## 0038_claude_code_provider.sql

Rebuild `upstreams`. Extend `provider` to allow `claude-code`. Otherwise follow `0034`. The cascade empties `models_cache`.

## 0039_drop_codex_pkce_pending.sql

Drop `codex_pkce_pending` if present.

## 0040_api_key_dump_retention.sql

`api_keys` gains `dump_retention_seconds I`.

## 0041_dump_records.sql

New table `dump_records`: `key_id T!`, `id T!`, `created_at I!` (Unix milliseconds), `upstream_id T`, `meta_json T!`, `request_headers_json T!`, `response_headers_json T`, `request_body_descriptor T`, `response_body_descriptor T`, PRIMARY KEY(`key_id`,`id`). Index `idx_dump_records_key_created`(`key_id`,`created_at` DESC).

## 0042_custom_apikey_rename.sql

Only for `provider='custom'`, in two steps:

1. If `bearerToken` exists, remove it and write its value to `apiKey` (overwrite in place if present). Use `json_patch` semantics. JSON null leaves no `apiKey` and deletes any existing `apiKey`. Objects lose null members and merge with existing objects, e.g. `{"apiKey":{"b":2},"bearerToken":{"a":1}}` yields `{"b":2,"a":1}`. Preserve nulls elsewhere in `config_json`.
2. If `authStyle` is absent, use `json_patch` to append `"authStyle":"bearer"`. An original array or scalar yields `{"authStyle":"bearer"}`. JSON null counts as present and stays unchanged.

## 0043_jina_provider.sql

`search_config` gains `jina_api_key T!=''`. Rebuild `search_usage` with `provider` allowing `{tavily,microsoft-grounding,jina}`. Otherwise follow `0017`.

## 0044_custom_pathoverrides_slash_keys.sql

For `provider='custom'`, rename `pathOverrides` keys in the following order, processing each only if the old key exists:

`completions`→`/completions`, `chat_completions`→`/chat/completions`, `responses`→`/responses`, `messages`→`/messages`, `embeddings`→`/embeddings`, `images_generations`→`/images/generations`, `images_edits`→`/images/edits`.

Overwrite an existing new key in place or append it. Again use `json_patch` semantics. JSON null as the old value deletes both keys. Objects lose null members and merge with existing objects. Other keys remain unchanged.

## 0045_upstream_model_prefix.sql

`upstreams` gains `model_prefix_json T`.

## 0046_model_aliases.sql

New table `model_aliases`: `name T PK`, `kind T! ∈{chat,embedding,image}`, `selection T! ∈{random,first-available}`, `display_name T`, `visible_in_models_list I!=1 ∈{0,1}`, `targets T!`, `announced_metadata_json T`, `sort_order I!=0`, `created_at T!`, `updated_at T!`. Index `idx_model_aliases_sort`(`sort_order`,`created_at`).

## 0047_codex_account_openai_device_id.sql

For `provider='codex'` rows with non-NULL `state_json` and null `accounts[0].openaiDeviceId`, set that field to a random lowercase UUIDv4 with version digit 4 and variant digit `8`, `9`, `a`, or `b`. Generate independently per row. If `accounts` is empty or missing, create the first account with just that field.

## 0048_codex_quota_snapshot_active_limit_map.sql

For `provider='codex'` rows where `accounts[0].quotaSnapshot` is an object with numeric `fetchedAt` and object `data`, replace `quotaSnapshot` with a single-key object `{KEY: {"data": original data, "fetchedAt": original fetchedAt}}`. Discard other fields of the old object.

KEY is `data.active_limit` trimmed of surrounding U+0020. If the field is not a string or the result is empty, `__proto__`, `constructor`, or `prototype`, use `unknown`. Preserve the contents of `data` and pass `fetchedAt` through SQL.

## 0049_flatten_model_flag_overrides.sql

Skip malformed JSON. If `models` is an array with at least one element containing `flagOverrides.enabled`, process each element:

| `flagOverrides.enabled` | Result |
|---|---|
| True | Replace `flagOverrides` with `flagOverrides.values`. Missing `values` becomes JSON null. Scalars pass through SQL |
| Equal to 0 (false) | Remove `flagOverrides` |
| Other or absent | Unchanged |

## 0050_perf_ttft_tpot.sql

Drop `performance_latency_buckets`, `performance_buckets`, and `performance_summary` if present. Create the following tables.

Shared columns: `hour T!`, `key_id T!`, `model T!`, `upstream T!`, `operation T! ∈{chat,text_completion,embeddings,image_generation,image_edit}`, `runtime_location T!='unknown'`.

| Table | Remaining columns | PRIMARY KEY |
|---|---|---|
| `performance_summary` | `requests`, `ttft_samples_ok`, `errors_with_output`, `errors_no_output`, `neutral`, `tpot_samples`, `ttft_ms_sum`, `tpot_us_sum`, all `I!=0` | Shared columns |
| `performance_buckets` | `metric T! ∈{ttft_ms,tpot_us}`, `lower I!`, `upper I`, `count I!=0` | Shared columns plus `metric`,`lower` |

Index: `idx_performance_summary_hour`(`hour`), `idx_performance_buckets_hour`(`hour`).

## 0051_upstream_color.sql

`upstreams` gains `color T`.

## 0052_models_cache_revision.sql

`models_cache` gains `revision I!=0`.

## 0053_usage_pricing_selector.sql

Rebuild `usage` and `usage_requests`. Use `pricing_selector T!='{}'` in place of `tier` at the same position. CHECK requires valid JSON of object type. Convert NULL and empty strings to `{}` and other values to `{"serviceTier": original value}` without trimming.

- `idx_usage_dimension_identity` U(`key_id`,`model`,`COALESCE(upstream, '')`,`model_key`,`hour`,`pricing_selector`,`dimension`)
- `idx_usage_requests_identity` U(`key_id`,`model`,`COALESCE(upstream, '')`,`model_key`,`hour`,`pricing_selector`)
- Recreate both `hour` indexes unchanged.

## 0054_model_pricing.sql

For all providers, rewrite and minify the entire row whenever `models` is an array. Preserve elements lacking `cost`. For elements with `cost`, remove `cost` and append `pricing` if needed.

1. Fixed dimension order: `input`, `input_cache_read`, `input_cache_write`, `input_cache_write_1h`, `input_image`, `output`, `output_image`.
2. Remove `tiers` from `cost` to obtain base rates. Effective rates for each tier are `json_patch(base rates, tier value)`, so null in a tier removes the corresponding item.
3. Trim surrounding ECMAScript whitespace (U+0009 through U+000D, U+0020, U+00A0, U+1680, U+2000 through U+200A, U+2028, U+2029, U+202F, U+205F, U+3000, U+FEFF) from tier names and compare after ASCII lowercasing. Discard empty names, `default`, and `standard`. Preserve the original names and order of retained tiers. When `tiers` is an array, names are integer indexes written as `"serviceTier":0`. A string (including `"x"` or a string containing JSON) acts like absent `tiers`. A null or numeric tier value makes all rates in that entry 0.
4. Complete each effective rate set as follows:

| dimension | Lookup order |
|---|---|
| `input`, `output` | Own value |
| `input_cache_read`, `input_cache_write`, `input_image` | Own value, `input` |
| `input_cache_write_1h` | Own value, `input_cache_write`, `input` |
| `output_image` | Own value, `output` |

5. The shared set comprises dimensions with a value in the base or any retained tier. If empty, only remove `cost` and omit `pricing`.
6. Otherwise write `pricing: {entries:[base, ...tier]}`. The base entry is `{rates}` and each tier entry is `{selector:{serviceTier: name}, rates}`. Each `rates` lists every shared dimension in fixed order, using 0 for missing values.

Parse string `cost` as JSON text. `"x"` fails the migration. Rates pass through SQL and use SQLite number formatting. Write objects or arrays as strings containing their JSON text. Discard unknown rate keys.

## 0055_direct_transport_fallbacks.sql

If at least one element in `proxy_fallback_list_json` has `id` equal to `direct`, change `id` on those elements to `direct_fetch`. Leave the rest unchanged.

## 0056_search_alpha_passthrough.sql

`search_config` gains `passthrough_openai_search I!=0 ∈{0,1}`, `alpha_search_upstream_id T!=''`, `alpha_search_model T!=''`.

## 0057_api_key_server_secret.sql

Rebuild `api_keys`, appending `server_secret T!`. CHECK requires length 64 and only `0-9a-f`. Column order: `id`, `user_id`, `name`, `key`, `created_at`, `last_used_at`, `upstream_ids`, `deleted_at`, `dump_retention_seconds I`, `server_secret`. Give each existing row, including deleted ones, an independent `hex(32)`.

Index: `idx_api_keys_user` (as in `0028`), `idx_api_keys_server_secret` U(`server_secret`).

## 0058_responses_full_state.sql

Rename `responses_snapshots` and `responses_items` to `responses_snapshots_pre_0058` and `responses_items_pre_0058` respectively. Rows, index names, and triggers stay with the renamed tables. Create empty tables:

- `responses_items`: `id T!`, `api_key_id T!`, `item_type T!`, `payload_json T!` (all four nonempty), `content_hash T` (NULL or nonempty), `created_at I!`.
- `responses_snapshots`: `id T!`, `api_key_id T!`, `item_ids_json T!` (all nonempty), `created_at I!`.

Index: `idx_responses_items_v2_id_scope` U(`id`,`api_key_id`), `idx_responses_items_v2_content_hash`(`api_key_id`,`content_hash`), `idx_responses_items_v2_created_at`(`created_at`), `idx_responses_snapshots_v2_id_scope` U(`id`,`api_key_id`), `idx_responses_snapshots_v2_created_at`(`created_at`).

## 0059_responses_item_origins.sql

Drop all four tables above and their data, then create:

- `responses_items`: As in `0058`, but after `api_key_id` insert `upstream_id T` and `upstream_item_id T`, each NULL or nonempty.
- `responses_snapshots`: as in `0058`.

Index: `idx_responses_items_id_scope` U(`id`,`api_key_id`), `idx_responses_items_content_hash`(`api_key_id`,`content_hash`), `idx_responses_items_created_at`(`created_at`), `idx_responses_snapshots_id_scope` U(`id`,`api_key_id`), `idx_responses_snapshots_created_at`(`created_at`).

## 0060_agent_setup.sql

New table `agent_setup`: `token T PK`, `user_id I!`, `configuration_json T!`, `configuration_revision I!`, `expires_at I!`, `created_at I!`, `updated_at I!` (timestamps in Unix milliseconds). Index `idx_agent_setup_user_latest`(`user_id`,`updated_at` DESC,`created_at` DESC,`token` DESC).

Trigger `agent_setup_sweep_expired`: AFTER INSERT, delete rows with the same `user_id`, a different `token`, and `expires_at <= NEW.created_at`.

## 0061_agent_setup_claude_settings.sql

For each `agent_setup.configuration_json`, set `claudeCode.cleanupPeriodDays` to null if absent and `claudeCode.optOutAiAttribution` to false if absent. Create missing `claudeCode`. Preserve existing values including null. If both fields exist, preserve the entire original text.

## 0062_usage_billing_metrics.sql

Rebuild `usage`: `key_id T!`, `model T!`, `upstream T`, `model_key T!`, `hour T!`, `pricing_selector` (as in `0053`), `metric T! nonempty`, `quantity T! nonempty`, `unit_price T`. Index: `idx_usage_metric_identity` U(`key_id`,`model`,`COALESCE(upstream, '')`,`model_key`,`hour`,`pricing_selector`,`metric`), `idx_usage_metric_hour`(`hour`). Empty `models_cache`.

Map dimensions to metrics by appending `_tokens` to the dimension name: `input_tokens`, `input_cache_read_tokens`, `input_cache_write_tokens`, `input_cache_write_1h_tokens`, `input_image_tokens`, `output_tokens`, `output_image_tokens`.

### usage rows

- `quantity`: Decimal text of `tokens`. Fail if `tokens` is not INTEGER or is negative.
- `unit_price`: Preserve NULL. Convert numeric values from per million tokens to per token by shifting the decimal point six places left. Fail on nonnumeric or negative values.

First get the shortest decimal that round-trips to the same REAL unit price. Format with `%!.*g` at precisions 1 through 17 in order and take the first equal round trip.

Output rules apply to both unit prices and model rates below. Let D be the digits after removing the decimal point and trailing zeros (keep leading zeros, so D for 0.1 is `01`). Let P be the shifted decimal point position in D, calculated as original integer digit count + exponent - 6:

| Condition | Output |
|---|---|
| Value is 0 | `0` |
| P < 0 | `0.`, -P copies of `0`, D |
| P = 0 | `0.0`, D |
| 0 < P < length of D | First P digits of D, `.`, remaining digits |
| P = length of D | D, `0` |
| P > length of D | D, (P - length of D) copies of `0` |

When P equals 0 or the length of D, the reference writes an extra `0`, yielding one tenth or ten times the mathematical value. For example, 100000 per million yields `0.01`, 1000000 yields `10`, and 12000000 yields `120`. Go must reproduce these strings stored in existing databases. Other cases are exact, e.g. 5 yields `0.000005`, 0.3 yields `0.0000003`, 1500000 yields `1.5`, and 10000000 yields `10`.

### Model rates

For all upstreams with a `models` array, rewrite elements containing `pricing`. Keep only `pricing`'s `entries` and discard other fields. Rename each entry's `rates` keys to metric names in original order and convert values to strings shifted by the same rules. Preserve other entry fields. Unknown rates produce no keys. Preserve elements without `pricing`. Missing or null `entries` yields `[]`. Missing `rates` or null or numeric `rates` yields `rates:{}`. Duplicate keys in `rates` all use the first value.

Shift the original decimal text of JSON numbers directly without passing through REAL, so `12345678901234567890.123456789` yields `12345678901234.567890123456789`. `-0` and all forms of zero yield `0`.

Fail if any of the following holds:

- The value is not a JSON number, is negative, or exceeds `1.7976931348623157e308`.
- The original text exceeds 512 characters or the absolute written exponent exceeds 400.
- More than 100 significant digits remain after stripping leading and trailing zeros.
- P exceeds 400, the length of D minus P exceeds 400, or the mathematically calculated output exceeds 512 characters.

All these numeric validation failures raise `malformed JSON` and roll back the entire migration. Read raw numbers with `rates -> rate.key`, evaluating even unknown keys. `$x` and the empty string raise `bad JSON path: '$x'` and `bad JSON path: ''` respectively, with full rollback.

## 0063_model_alias_kind.sql

Rebuild `model_aliases`. Change the CHECK on `kind` to nonempty, preserve everything else, and recreate `idx_model_aliases_sort`.

## 0064_performance_operation.sql

Rebuild `performance_summary` and `performance_buckets`. Change the CHECK on `operation` to nonempty, preserve everything else, and recreate both `hour` indexes.

## 0065_responses_state.sql

Rebuild `api_keys`, appending `responses_retention_seconds I!=0`. CHECK requires 0 or a multiple of 86400 from 86400 through 315360000 inclusive. Existing rows get 0. Recreate both indexes from `0057`.

Drop the old `responses_snapshots` and `responses_items` with their data and create:

- `spilled_files`: `file_key T PK nonempty`, `owner_kind T! nonempty`, `owner_key T! nonempty`, `state T! ∈{staged,owned,retired}`, `collect_after I`, `claim_token T`, `claimed_at I`. CHECK: `state` is `owned` if and only if `collect_after` is NULL; `claim_token` and `claimed_at` are both NULL or both non-NULL; when `owned`, `claim_token` must be NULL.
- `responses_items`: `id T!`, `api_key_id T!`, `payload_json T!`, `item_hash T!`, `payload_hash T!` (all nonempty), `payload_file_key T`, `refreshed_at I!` (nonnegative multiple of 86400000). Column order: `id`, `api_key_id`, `payload_json`, `item_hash`, `payload_hash`, `payload_file_key`, `refreshed_at`.
- `responses_snapshots`: `id T!`, `api_key_id T!`, `item_ids_json T!` (all nonempty), `refreshed_at I!` (as above).

| Index | Definition |
|---|---|
| `idx_spilled_files_owned_owner` U | `spilled_files`(`owner_kind`,`owner_key`) WHERE `state = 'owned'` |
| `idx_spilled_files_collectible` | `spilled_files`(`collect_after`,`file_key`) WHERE `state != 'owned'` |
| `idx_responses_items_id_scope` U | `responses_items`(`id`,`api_key_id`) |
| `idx_responses_items_item_hash` | `responses_items`(`api_key_id`,`item_hash`,`refreshed_at` DESC) |
| `idx_responses_items_key_refresh` | `responses_items`(`api_key_id`,`refreshed_at`) |
| `idx_responses_items_payload_file` U | `responses_items`(`payload_file_key`) WHERE `payload_file_key IS NOT NULL` |
| `idx_responses_snapshots_id_scope` U | `responses_snapshots`(`id`,`api_key_id`) |
| `idx_responses_snapshots_key_refresh` | `responses_snapshots`(`api_key_id`,`refreshed_at`) |

### Payload file triggers

All triggers are on `responses_items`. A “matching staged file” is a `spilled_files` row whose `file_key` equals the referenced key, with `owner_kind='responses-item'`, `owner_key` equal to the minified JSON array `[api_key_id,id]`, `state='staged'`, and NULL `claim_token`. A “matching owned file” uses the same conditions except for `state='owned'` and ignores the claim.

| Trigger | Timing and condition | Behavior |
|---|---|---|
| `responses_items_validate_payload_insert` | BEFORE INSERT, new `payload_file_key` non-NULL | ABORT if no matching staged file: `Responses payload file was not staged for this item` |
| `responses_items_adopt_payload_insert` | AFTER INSERT, same condition | Matching staged file becomes `owned` with `collect_after=NULL` |
| `responses_items_validate_payload_update` | BEFORE UPDATE OF `payload_file_key`, new and old values differ (NULL-safe comparison) | If old value is non-NULL with no matching owned file: `Owned Responses payload file is missing`. Then if new value is non-NULL with no matching staged file: `Replacement Responses payload file was not staged for this item` |
| `responses_items_replace_payload` | AFTER UPDATE OF `payload_file_key`, same condition | If owned, old file becomes `retired` with `collect_after=0`. Then adopt new file as owned per insert rules |
| `responses_items_validate_payload_delete` | BEFORE DELETE, old `payload_file_key` non-NULL | ABORT if no matching owned file: `Owned Responses payload file is missing` |
| `responses_items_retire_payload` | AFTER DELETE, same condition | If owned, old file becomes `retired` with `collect_after=0` |
