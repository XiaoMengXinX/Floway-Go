# gateway-repo-migrations: 0066 through 0124

See [gateway-repo-migrations.md](gateway-repo-migrations.md) for notation, JSON semantics, and vector formats. Subsection headings are filenames in the ledger.

## 0066_expiration_sweeps.sql

| New table | Columns |
|---|---|
| `expiration_sweeps` | `domain T!`, `key_id T!`, `due_at I!`, `revision I!=0`, `claim_token T`, `claimed_at I`, PRIMARY KEY(`domain`,`key_id`), CHECK: `claim_token` and `claimed_at` are both NULL or both non-NULL |
| `cleanup_backfills` | `source T PK`, `next_rowid I!=0`, `complete I!=0 ∈{0,1}` |

Insert three rows in `cleanup_backfills` with `source` set to `responses_items`, `responses_snapshots`, and `dump_records` respectively. Use defaults for the rest. This migration does not schedule existing data.

| Index | Definition |
|---|---|
| `idx_expiration_sweeps_due` | `expiration_sweeps`(`due_at`,`key_id`,`domain`) |
| `idx_expiration_sweeps_claim` U | `expiration_sweeps`(`claim_token`) WHERE `claim_token IS NOT NULL` |
| `idx_spilled_files_claim` | `spilled_files`(`claim_token`) WHERE `claim_token IS NOT NULL` |

### Scheduling operations

Subsequent triggers use two operations:

- **Schedule earlier(domain, key, due)**: Insert a missing row with `revision=0`. For an existing row, only if claimed (`claim_token` non-NULL) or the new due time is earlier, set `due_at=min(old,new)` and increment `revision` by 1.
- **Schedule immediately(domain, key)**: Insert a missing row with `due_at=0` and `revision=0`. Otherwise set `due_at=0` and increment `revision` by 1. Leave claim fields unchanged.

### Responses expiration triggers

| Trigger | Timing |
|---|---|
| `responses_items_schedule_expiration_insert` | AFTER INSERT ON `responses_items` |
| `responses_items_schedule_expiration_update` | AFTER UPDATE OF `refreshed_at` ON `responses_items` |
| `responses_snapshots_schedule_expiration_insert` | AFTER INSERT ON `responses_snapshots` |
| `responses_snapshots_schedule_expiration_update` | AFTER UPDATE OF `refreshed_at` ON `responses_snapshots` |

All four call schedule earlier(`responses`, new row's `api_key_id`, due). If the key exists, `deleted_at` is NULL, and retention is positive, due is `refreshed_at + retention seconds * 1000 + 86400000 + 1`, otherwise 0. Retention here is `api_keys.responses_retention_seconds`. `UPDATE OF` fires whenever the statement writes the column, even if the value stays the same.

### Dump trigger

All are on `dump_records`. A descriptor is JSON text with `key` as the file key. The deterministic path is `dumps/v1/{key_id}/{YYYYMMDDHH}/{id}.{suffix}.gz`, using the UTC hour of `created_at / 1000` (integer division).

| Descriptor column | owner_kind | Suffix | Name in errors |
|---|---|---|---|
| `request_body_descriptor` | `dump-request` | `req` | `request` |
| `response_body_descriptor` | `dump-response` | `resp` | `response` |

`owner_key` is the minified JSON array `[key_id,id]`.

`dump_records_validate_spilled_files`, BEFORE INSERT, skipping NULL descriptors:

1. First check that `key` is a string in every descriptor, in column order. Otherwise ABORT: `Dump {name} body file key must be text`.
2. Then check files in column order. Either condition below suffices, otherwise ABORT: `Dump {name} body file was not staged`.
   - A staged, unclaimed row with that key matches both owner_kind and owner_key.
   - The key equals the deterministic path and no claimed row has that key (no row or any unclaimed state is allowed).

An invalid JSON descriptor raises `malformed JSON`.

`dump_records_adopt_spilled_files`, AFTER INSERT:

1. Staged, unclaimed files whose keys appear in this row's descriptors become `owned` with `collect_after=NULL`.
2. For descriptors whose keys equal the deterministic path, also upsert an owned row. Insert if absent. If present and unclaimed, overwrite `owner_kind`, `owner_key`, `state`, and `collect_after`.

`dump_records_retire_spilled_files`, AFTER DELETE: For the key of each non-NULL descriptor, upsert `state='retired'` and `collect_after=0`. Preserve existing owner and claim fields. Insert missing rows with the descriptor's owner. For legacy descriptors `{}`, `null`, or `{"key":null}`, insert one row with `file_key=NULL` per descriptor.

`dump_records_schedule_expiration`, AFTER INSERT: Schedule earlier(`dumps`, `key_id`, due). If the key exists, is undeleted, and `dump_retention_seconds` is non-NULL (possibly 0), due is `created_at + seconds * 1000 + 1`, otherwise 0.

### API key trigger

| Trigger | Timing and condition | Behavior |
|---|---|---|
| `api_keys_schedule_responses_expiration_update` | AFTER UPDATE OF `responses_retention_seconds`,`deleted_at`, either value changes | If the key has rows in `responses_items` or `responses_snapshots`, schedule `responses` immediately |
| `api_keys_schedule_responses_expiration_delete` | AFTER DELETE | as above |
| `api_keys_schedule_dumps_expiration_update` | AFTER UPDATE OF `dump_retention_seconds`,`deleted_at`, either value changes | If the key has rows in `dump_records`, schedule `dumps` immediately |
| `api_keys_schedule_dumps_expiration_delete` | AFTER DELETE | as above |

Change comparisons are NULL-safe.

## 0067_drop_global_telemetry_grant.sql

Rebuild `users` without `can_view_global_telemetry`. Columns: `id`, `username`, `password_hash`, `is_admin`, `upstream_ids`, `created_at`, `deleted_at`. Keep constraints from `0028` and recreate `idx_users_username_active`.

## 0068_agent_setup_fable_model.sql

In `agent_setup.configuration_json`, set `claudeCode.defaultFableModel` to null if absent, creating `claudeCode` if missing. If the field exists, even as null, preserve the entire original text.

## 0069_microsoft_web_iq.sql

- In `search_config`, use RENAME COLUMN to rename `microsoft_grounding_api_key` to `microsoft_web_iq_api_key`. Change `provider` value `microsoft-grounding` to `microsoft-web-iq`.
- Rebuild `search_usage` with `provider` allowing `{tavily,microsoft-web-iq,jina}`. Apply the same rename to existing values and recreate `idx_search_usage_hour`.

## 0070_drop_retry_cyber_policy_flag.sql

Skip malformed JSON. Remove `retry-cyber-policy` wherever present (including JSON null) in `upstreams.flag_overrides` and model array elements' `flagOverrides`. Do not rewrite rows lacking that key.

## 0071_model_alias_id.sql

Rebuild `model_aliases`. Prepend `id T PK` and change `name` to `T! UNIQUE`. Keep other columns and constraints from `0063`. Set each `id` to `alias_` plus `hex(12)`. The temporary name `model_aliases_with_id` appears in the error for a NULL `name`: `NOT NULL constraint failed: model_aliases_with_id.name`. Recreate `idx_model_aliases_sort`.

## 0072_fold_models_cache.sql

`upstreams` gains `models_cache_json T`. For upstreams with a `models_cache` row, write a minified object in key order `revision`, `fetchedAt`, `models` (parse `models_json`), `lastError` (parse `last_error_json`, writing NULL as JSON null). Use NULL for upstreams without a cache row. Malformed cache text fails the migration. Then drop `models_cache`.

## 0073_rewrite_role_flags.sql

| Old flag | New flag |
|---|---|
| `demote-interleaved-system-to-user` | `rewrite-mid-conv-system-to-user` |
| `demote-developer-to-system` | `rewrite-developer-to-system` |
| `promote-system-to-developer` | `rewrite-system-to-developer` |

Process in table order. If an old key exists, remove it and set the new key to true for a true old value and false for everything else (including null and strings). Overwrite existing new keys in place.

1. `upstreams.flag_overrides`, skipping malformed JSON.
2. Model array elements' `flagOverrides`, skipping malformed JSON. Do not rewrite rows lacking old keys.
3. Set the entire `models_cache_json` column to NULL if any old flag name occurs anywhere in its text (LIKE, ASCII case-insensitive).

## 0074_upstream_hue.sql

Rebuild `upstreams` without `color`, appending `hue I!` with CHECK `0 <= hue < 360`. Column order is the 11 columns from `0027` followed by `proxy_fallback_list_json T!='[]'`, `model_prefix_json T`, `models_cache_json T`, `hue`. Allowed `provider` values are `{copilot,custom,azure,codex,claude-code,ollama}`. Recreate both indexes.

Compute `hue` per row. Even rows with NULL `id` use their own `color`. Apply these rules:

1. If `color` matches LIKE `#______` (`#` plus any six characters), use the formula below.
2. Otherwise use case-sensitive preset names: `amber` 93, `emerald` 152, `cyan` 209, `violet` 294, `rose` 25, `orange` 64.
3. For other values (including NULL, unknown names, three-digit hex), use the provider: `custom` 93, `azure` 152, `copilot` 209, `codex` 294, `claude-code` 64, `ollama` 25.

Use IEEE double precision:

1. Take two digits per channel, lowercase each and look it up in `0123456789abcdef`. Count missing characters as -1. Compute `(high*16+low)/255`.
2. Linearize: for `c <= 0.04045` use `c/12.92`, otherwise `pow((c+0.055)/1.055, 2.4)`.
3. Take the dot product of each of the three rows below with linear RGB, then apply `pow(x, 1/3)` to obtain L, M, S.
4. `a = 1.9779984951*L - 2.4285922050*M + 0.4505937099*S`; `b = 0.0259040371*L + 0.7827717662*M - 0.8086757660*S`.
5. If `sqrt(a*a+b*b) < 1e-6`, treat the color as achromatic and choose hue as a uniformly random integer from 0 through 359.
6. Otherwise convert `atan2(b,a)` to degrees, add 360 if negative, round to an integer (ties away from zero), and take the remainder modulo 360.

| | R | G | B |
|---|---|---|---|
| L | 0.4122214708 | 0.5363325363 | 0.0514459929 |
| M | 0.2119034982 | 0.6806995451 | 0.1073969566 |
| S | 0.0883024619 | 0.2817188376 | 0.6299787005 |

If `a` is NULL (SQLite returns NULL for `pow` of a negative base here), fall back to the named hues of steps 2 and 3. For example, `#gggggg` yields 93 on custom.

## 0075_copilot_github_host.sql

For `provider='copilot'`, set missing `config_json.githubHost` to `github.com`. Preserve JSON null.

## 0076_custom_ingress_header_rules.sql

For `provider='custom'`, set missing `config_json.ingressHeadersRules` to `[]`. Preserve JSON null.

## 0077_telemetry_overview_indexes.sql

| Index | Definition |
|---|---|
| `idx_api_keys_user_all` | `api_keys`(`user_id`,`id`) |
| `idx_usage_metric_key_hour` | `usage`(`key_id`,`hour`) |
| `idx_usage_requests_key_hour` | `usage_requests`(`key_id`,`hour`) |
| `idx_performance_summary_key_hour` | `performance_summary`(`key_id`,`hour`) |
| `idx_performance_buckets_key_hour` | `performance_buckets`(`key_id`,`hour`) |

## 0078_ollama_cloud_usage.sql

For `provider='ollama'`, write a boolean if `config_json.cloudUsage` is absent. Use true when `baseUrl` matches LIKE `http://ollama.com/%` or `https://ollama.com/%` (ASCII case-insensitive), or exactly equals `http://ollama.com` or `https://ollama.com` (case-sensitive). Use false otherwise, including when missing.

## 0079_copilot_seat_plan.sql

For `provider='copilot'` with non-null `state_json.copilotToken.sku`, remove `sku`. Preserve JSON null.

## 0080_agent_setup_claude_opt_outs.sql

In `agent_setup.configuration_json`, set `claudeCode.disableAutoMemory` and `claudeCode.disableAgentView` independently to false if missing. If both exist, even as null, preserve the entire original text.

## 0081_scheduled_maintenance.sql

New table `scheduled_maintenance`: `singleton I PK` with CHECK `singleton = 1`, `claim_token T`, `claimed_at I`. CHECK requires the last two columns to be both NULL or both non-NULL. Insert one row with `singleton=1`.

## 0082_expiration_sweep_integrity.sql

Triggers on `expiration_sweeps`:

| Trigger | Timing and condition | ABORT message |
|---|---|---|
| `expiration_sweeps_reject_nonempty_delete` | BEFORE DELETE, `domain='dumps'` and the key still has `dump_records`, or `domain='responses'` and the key still has `responses_items` or `responses_snapshots` | `expiration sweep cannot be removed while stored rows remain` |
| `expiration_sweeps_reject_nonempty_identity_update` | BEFORE UPDATE OF `domain`,`key_id`, either value changes according to `!=`. Setting just one column to NULL triggers that column's NOT NULL constraint | `expiration sweep identity is immutable` |

Data: For each key with `dump_records` insert (`dumps`,key,0). For each key with `responses_items` or `responses_snapshots` insert (`responses`,key,0). Leave existing rows completely unchanged, including `revision`.

## 0083_canonical_protocol_names.sql

Rename endpoint keys as follows. Preserve unlisted keys such as `rerank`:

| Old | New |
|---|---|
| `chatCompletions` | `openaiChatCompletions` |
| `responses` | `openaiResponses` |
| `messages` | `anthropicMessages` |
| `completions` | `openaiCompletions` |
| `embeddings` | `openaiEmbeddings` |
| `imagesGenerations` | `openaiImagesGenerations` |
| `imagesEdits` | `openaiImagesEdits` |
| `audioTranscriptions` | `openaiAudioTranscriptions` |

Flag renames:

| Old | New |
|---|---|
| `messages-web-search-shim` | `anthropic-messages-web-search-shim` |
| `responses-web-search-shim` | `openai-responses-web-search-shim` |
| `responses-image-generation-shim` | `openai-responses-image-generation-shim` |
| `responses-compact-shim` | `openai-responses-compact-shim` |

Process all providers in order:

1. For a nonempty `models` array, rename keys in each element's `endpoints` if it is an object and move that object to the end of the element.
2. If top-level `endpoints` is an object, rename its keys and move it to the end of the document.
3. Rename keys in `flag_overrides` if it is a valid object (skip malformed JSON and other types).
4. For a nonempty `models` array, rename keys in each element's `flagOverrides` if it is an object and move that object to the end of the element.

Preserve member order and values, subject to these edge cases. Flag values true, false, null, numbers, objects, and arrays stay intact. Strings fail the entire migration with `malformed JSON` unless their contents are valid JSON, which is parsed. Endpoint objects stay intact, true and false become 1 and 0, and strings fail in the same way. Leave `models_cache_json` untouched.

## 0084_dump_upstream_body.sql

`dump_records` gains `response_upstream_body_descriptor T`. Recreate the three triggers from `0066`, `dump_records_validate_spilled_files`, `dump_records_adopt_spilled_files`, and `dump_records_retire_spilled_files`, using the same rules with a third descriptor:

| Descriptor column | owner_kind | Suffix | Name in errors |
|---|---|---|---|
| `response_upstream_body_descriptor` | `dump-response-upstream` | `resp.up` | `upstream response` |

## 0085_upstream_config_version.sql

`upstreams` gains `config_version I!=1`. CHECK requires integer storage and a value of at least 1.

In `models_cache_json`, if `revision` equals 12 and `lastError` is an object, set `lastError.failureCount=1`, overwriting any existing value.

## 0086_agent_setup_extensions.sql

In each `agent_setup.configuration_json`, set the following two top-level keys, replacing any existing values entirely:

- `pi`: `{"model":null,"provider":"","thinkingLevel":null,"retry":{"enabled":null,"maxRetries":null}}`
- `omp`: `{"model":null,"provider":"","retry":{"enabled":null,"maxRetries":null}}`

## 0087_upstream_metrics.sql

New table `upstream_metrics`: `upstream_id T!`, `metric_name T! nonempty`, `metric_labels JSON!` (declared type `JSON` gives NUMERIC affinity. CHECK requires a valid JSON object), `bucket I!`, `timestamp I!`, `value R!`, PRIMARY KEY(`upstream_id`,`metric_name`,`metric_labels`,`bucket`). No foreign keys.

Index: `upstream_metrics_time`(`timestamp`), `upstream_metrics_series_time`(`upstream_id`,`metric_name`,`metric_labels`,`timestamp`).

## 0088_ollama_account_usage.sql

For `provider='ollama'` with non-NULL `state_json`, set `usageProbe` to null, overwriting any existing value.

## 0089_upstream_usage_refresh.sql

`upstreams` gains `usage_refresh_interval_minutes I!=0`, CHECK `>= 0`.

## 0090_copilot_quota_unlimited.sql

For `provider='copilot'` where `state_json.quotaSnapshot.data.quotas` is an object, for each member with `entitlement` equal to -1 and `unlimited` not true, set `unlimited: true`. Preserve member order. Values pass through SQL. Parse string members as JSON text, so `"x"` fails the migration. Skip rewriting rows where no member needs changing.

## 0091_groups.sql

- `groups`: `id I PK`, `name T! COLLATE NOCASE`, `hue I!` (CHECK `0 <= hue < 360`), `created_at T!`, `deleted_at T`. Index `idx_groups_name_active` U(`name`) WHERE `deleted_at IS NULL`.
- `group_members`: `group_id I!`, `user_id I!`, `created_at T!`, PRIMARY KEY(`group_id`,`user_id`). Index `idx_group_members_user`(`user_id`,`group_id`).

## 0092_api_key_randomize_upstreams.sql

`api_keys` gains `randomize_upstreams I!=0 ∈{0,1}`.

## 0093_site_settings.sql

New table `site_settings`: `id I PK` with CHECK `id = 1`, `site_name T` (NULL or 1 through 64 code points), `updated_at T!`. Insert (1, NULL, now).

## 0094_user_preferences.sql

New table `user_preferences`: `user_id I PK`, `preferences_json T!`, `updated_at T!`.

## 0096_access_control.sql

New table `access_records`: `id I PK AUTOINCREMENT`, `principal_type T! ∈{user,group}`, `principal_id I!`, `scope_json T!`, `scope_key T!`, `sort_order I!` (CHECK `>= 0`), `values_json T!`, `created_at T!`, `updated_at T!`, UNIQUE(`principal_type`,`principal_id`,`scope_key`).

Generate records for undeleted users with `principal_type='user'`, `principal_id=user ID`, `sort_order=0`, `values_json='{"Model.Use":true}'`, and both timestamps taken from the user's `created_at`:

| `users.upstream_ids` | Records |
|---|---|
| NULL | One record, `scope_json='{"kind":"upstreams"}'`, `scope_key='upstreams'` |
| JSON array | One per element, `scope_json={"kind":"upstream","upstreamId":X}`, `scope_key=["upstream",X]` (minified text). X is the element converted to text, so numeric 5 becomes `"5"` and true becomes `"1"`. Null stays null. Objects and arrays remain JSON rather than strings. For an object use its member values. JSON null acts like `[null]` |
| `[]` | None |

Generate records for all NULL-list users first, then array-list users. Duplicate elements in one user's array cause a UNIQUE error.

API keys: If `upstream_ids` is NULL and the owning user's `upstream_ids` is non-NULL, copy the user's list, likewise converting elements to text in order (including `[]`). Include deleted users. Leave keys unchanged if the owner is missing or the list is NULL.

Rebuild `users` without `upstream_ids` and recreate `idx_users_username_active`.

Renumber all `upstreams` from 0, 1, 2, … in ascending (`sort_order`,`created_at`,`id`) order. Look up the new order by `id` equality. A NULL ID causes `NOT NULL constraint failed: upstreams.sort_order`.

## 0097_agent_setup_disable_artifact.sql

In `agent_setup.configuration_json`, set `claudeCode.disableArtifact` to false if absent. If present, even as null, preserve the entire original text.

## 0098_chatgpt_provider.sql

Rebuild `upstreams`. Allow `provider` values `{copilot,custom,azure,chatgpt,claude-code,ollama}` and change existing `codex` to `chatgpt`. Column order: the 15 columns from `0074` followed by `config_version` and `usage_refresh_interval_minutes`. Keep constraints unchanged. Recreate both indexes.

## 0099_kimi_code_provider.sql

Rebuild `upstreams`, extending `provider` to allow `kimi-code`. Keep everything else unchanged.

## 0100_custom_protocol_auth.sql

Process `provider='custom'` rows meeting at least one condition: `authStyle` present, `apiKey` absent, `modelsFetch` absent, or `modelsFetch.authStyle` absent. Increment `config_version` by 1 after processing:

1. `apiKey`: Set to `""` if missing or JSON null, otherwise preserve the original value (through SQL, so true becomes 1). Even when `authStyle` is `none`, retain existing `apiKey`.
2. Replace `modelsFetch` entirely with a three-key object, discarding all other keys:
   - `enabled`: true only for original JSON true, otherwise false.
   - `authStyle`: If original `modelsFetch.authStyle` is `x-api-key` or `anthropic`, or top-level `authStyle` is `anthropic`, use `x-api-key`, otherwise `bearer`.
   - `endpoint`: Original value (through SQL) or null if missing.
3. Remove top-level `authStyle`.

Other rows remain unchanged. Thus rows with `modelsFetch.authStyle` present, no top-level `authStyle`, and an existing `apiKey` retain legacy values such as `anthropic`.

## 0101_proxy_backoff_references.sql

Rebuild `proxy_upstream_backoffs`: `proxy_id T! REFERENCES proxies(id) ON DELETE CASCADE`, `upstream_id T! REFERENCES upstreams(id) ON DELETE CASCADE`, otherwise unchanged. Keep only rows where both parents exist. Index `idx_proxy_upstream_backoffs_upstream`(`upstream_id`).

## 0102_upstream_models_table.sql

Rebuild `upstreams` and split models into two new tables. Restore `proxy_upstream_backoffs` data, constraints, and indexes after rebuilding. No temporary tables remain.

### upstreams

Column order: `id T PK`, `provider` (as in `0099`), `name T!`, `enabled I!=1 ∈{0,1}`, `sort_order I!=0`, `created_at T!`, `updated_at T!`, `config_json T!`, `state_json T`, `flag_overrides T!='{}'`, `disabled_public_model_ids T!='[]'`, `proxy_fallback_list_json T!='[]'`, `model_prefix T`, `model_prefix_addressable T ∈{unprefixed,prefixed,both}`, `model_prefix_listed T ∈{none,unprefixed,prefixed,both}`, `models_cache_revision I`, `models_cache_fetched_at I` (NULL or positive), `models_cache_error_message T`, `models_cache_error_at I`, `models_cache_failure_count I!=0` (integer at least 0), `hue I!` (0 through 359), `version I!=1` (integer at least 1), `usage_refresh_interval_minutes I!=0` (at least 0).

Table CHECK constraints:

- All three prefix columns are NULL, or all are non-NULL and at least one holds: `listed` is `none`, `addressable` is `both`, or both are equal.
- `error_message` and `error_at` are both NULL with `failure_count = 0`, or both non-NULL with `failure_count > 0`.

Indexes: The original two plus `idx_upstreams_model_prefix`(`model_prefix`) WHERE `model_prefix IS NOT NULL`.

| New column | Source |
|---|---|
| `config_json` | For `custom`, `azure`, and `ollama` with valid JSON, remove `models`. Otherwise unchanged |
| `version` | `config_version` |
| `model_prefix` | `model_prefix_json.prefix` |
| `model_prefix_addressable` | NULL if `model_prefix_json` is NULL. If the `addressable` array contains both `unprefixed` and `prefixed`, use `both`. If only `prefixed`, use `prefixed`. Otherwise use `unprefixed` |
| `model_prefix_listed` | Apply the same rules to the `listed` array, using `none` if neither occurs |
| `models_cache_revision` | Cached `revision`, JSON integer only, otherwise NULL. Values above the 64-bit upper bound become 9223372036854775807 |
| `models_cache_fetched_at` | Cached `fetchedAt` truncated toward zero if numeric and at least 1, otherwise NULL |
| `models_cache_error_message`, `models_cache_error_at` | If `lastError` is an object with string `message` and numeric `at`, use both (truncate `at` toward zero), otherwise NULL |
| `models_cache_failure_count` | If the preceding row is valid, use `max(1, truncated failureCount)`, treating missing or null as 1. Otherwise 0 |

Treat malformed `models_cache_json` as no cache. Malformed `model_prefix_json` or a CHECK violation (e.g. missing `prefix` or `addressable` set to `unprefixed` while `listed` is `prefixed`) fails the migration.

### upstream_models

Columns: `upstream_id T! REFERENCES upstreams(id) ON DELETE CASCADE`, `model_id T!`, `upstream_model_id T!`, `kind T!`, `source T! ∈{manual,auto}`, `disabled I!=0 ∈{0,1}`, `model_json T!`, PRIMARY KEY(`upstream_id`,`model_id`,`kind`). Index: `idx_upstream_models_model_id`(`model_id`,`disabled`,`kind`), `idx_upstream_models_upstream_active`(`upstream_id`,`disabled`,`model_id`).

Use valid old caches with numeric `fetchedAt` of at least 1 and a `models` array. Skip elements unless `id` is a nonempty string and `upstreamModelId` and `kind` are strings. Parse string elements as JSON text, so `"x"` fails the migration. This also applies to string elements in old `config_json.models`. When writing strings to `model_json` or `upstream_manual_models.config_json`, preserve the original string contents, including whitespace and JSON5 syntax. Insert by upstream ID and array index using `INSERT OR IGNORE`. Keep the first duplicate primary key and skip models of upstreams with NULL `id`.

- `source`: For `azure` always use `manual`. For `custom` and `ollama` use `config_json.models` when old `upstreamModelId` is an array containing the same `manual`. Otherwise use `auto`, including when `models` is an object.
- `disabled`: 1 if `id` appears in `disabled_public_model_ids` (a valid array).
- `model_json`: The element itself.

### upstream_manual_models

Columns: `upstream_id T! REFERENCES upstreams(id) ON DELETE CASCADE`, `position I!` (integer at least 0), `upstream_model_id T!`, `public_model_id T!`, `kind T!`, `config_json T!`, PRIMARY KEY(`upstream_id`,`position`).

Use elements from the old `custom`, `azure`, and `ollama` upstreams' `config_json.models` arrays where `upstreamModelId` is a string.

- `position` is the original array index. Skipped elements leave gaps.
- If an upstream with NULL `id` has such an element, the migration fails with `NOT NULL constraint failed: upstream_manual_models.upstream_id`.
- `public_model_id`: If `publicModelId` is a string and remains nonempty after trimming surrounding U+0020, use the trimmed value. Otherwise use `upstreamModelId`.
- `kind`: The element's `kind` or `chat` if null.
- `config_json`: The element itself, unchanged.

## 0103_rename_upstream_kind_and_search_backend.sql

- Rename `upstreams.provider` to `kind`. Replace `idx_upstreams_provider_enabled_sort` with `idx_upstreams_kind_enabled_sort`(`kind`,`enabled`,`sort_order`,`created_at`).
- Rename `search_config.provider` and `search_usage.provider` to `backend`, updating CHECK and primary key names accordingly.
- In `upstream_models.model_json`, if `providerData` exists, remove it and set `upstreamData` to the same JSON value (including null), preserving spellings such as true, `1e3`, and `-0.0`. Overwrite existing `upstreamData` in place.

## 0104_drop_vendor_kimi_flag.sql

Skip malformed JSON and remove flag `vendor-kimi`:

- `upstreams.flag_overrides`;
- `upstream_manual_models.config_json.flagOverrides`;
- Remove that value and null elements from the `upstream_models.model_json.enabledFlags` array. Preserve order and pass remaining elements through SQL, e.g. `["vendor-kimi",null,true,"other"]` becomes `[1,"other"]`.
- `upstream_models.model_json.flagOverrides`.

Keep objects and arrays that become empty.

## 0105_drop_upstream_kind_check.sql

Rebuild `upstreams`. Change the CHECK on `kind` to nonempty. Preserve other columns, CHECK constraints, DEFAULTs, and all three indexes. Fully restore definitions, data, and indexes for `proxy_upstream_backoffs`, `upstream_models`, and `upstream_manual_models`.

## 0106_drop_usage_model_key.sql

Rebuild `usage` and `usage_requests` without `model_key`, preserving other columns and CHECK constraints.

| Index | Definition |
|---|---|
| `idx_usage_metric_identity` U | `usage`(`key_id`,`model`,`COALESCE(upstream, '')`,`hour`,`pricing_selector`,`metric`) |
| `idx_usage_metric_hour`, `idx_usage_metric_key_hour` | `usage`(`hour`), `usage`(`key_id`,`hour`) |
| `idx_usage_requests_identity` U | `usage_requests`(`key_id`,`model`,`COALESCE(upstream, '')`,`hour`,`pricing_selector`) |
| `idx_usage_requests_hour`, `idx_usage_requests_key_hour` | `usage_requests`(`hour`), `usage_requests`(`key_id`,`hour`) |

Group by new identity, combining NULL and empty-string `upstream` into one group with NULL output.

- Single-row `usage` groups: Preserve `quantity` and `unit_price` verbatim, e.g. `007.50`. If `quantity` is `__EXACT_DECIMAL_PENDING__`, still sum it to obtain `0`.
- Multi-row `usage` groups: `quantity` is the exact arbitrary-precision decimal sum of all values, written as a canonical decimal (no redundant leading zeros or trailing fractional zeros, zero written as `0`). Accept forms like `.5` and `5.`. Use the maximum character count after the first decimal point in the group, counting 0 places for values without a point. Align by padding zeros, then sum as INTEGER in groups of nine digits from right to left. Unusual inputs undergo the same calculation. Two `1.0e+1` values yield `0.002`, `-12345678` and `1.2` yield `12345679.2`, and `1.23` and `-123456789` yield `3456790.23`.
- Multi-row `usage` groups' `unit_price`: Among non-NULL prices take the one with the greatest zero-padded rowid text. If all are NULL, use NULL. For rowids -2 and -1, take the price for -2.
- `usage_requests`: Sum `requests`.

Write `usage` in ascending new identity order, assigning rowids to single-row and multi-row groups together.

## 0107_rename_custom_tool_shim_flag.sql

Rename flag `openai-responses-custom-tool-shim` to `custom-tool-shim`. Malformed JSON fails the migration. Execute in order:

1. `upstreams.flag_overrides`, 2. `upstream_manual_models.config_json.flagOverrides`: If the old key exists, remove it and set the new key to true if the old value was true, otherwise false.
3. `upstream_models.model_json.enabledFlags`: Replace old values in place with new ones. Other elements pass through SQL. Convert objects or JSON strings containing the old value to arrays, e.g. `{"z":"openai-responses-custom-tool-shim","a":"y"}` becomes `["custom-tool-shim","y"]`.
4. `upstream_models.model_json.flagOverrides`: Same as step 1.
5. For upstreams with `kind` equal to `custom`, `ollama`, or `vertex`, append the new flag to `upstream_models` rows' `enabledFlags` if absent and the effective setting is true. Resolve in order: for `source='manual'`, the manual model matching the same upstream, `public_model_id`, and `kind` supplies `flagOverrides`, then use upstream `flag_overrides`, then default to true. Use only non-null values from the first two sources. Create missing `enabledFlags` as a singleton array. Leave null and objects lacking the old flag unchanged. A string such as `"x"` fails the migration.
6. For upstreams with `kind='copilot'` and models with `source='auto'`, `endpoints.openaiChatCompletions` present and `endpoints.openaiResponses` absent, set `flagOverrides."custom-tool-shim"` to true, overwriting any existing value.
7. Append the new flag to `enabledFlags` for those same models if absent.

## 0108_api_key_enabled.sql

`api_keys` gains `enabled I!=1 ∈{0,1}`.

## 0109_upstream_options.sql

Convert boolean flags to typed options and rename `upstreams.flag_overrides` to `option_overrides` (DEFAULT remains `'{}'`).

### Single-flag mappings

| Option | Flag | True | False |
|---|---|---|---|
| `anthropicMessagesStripBillingAttribution` | `strip-billing-attribution` | true | false |
| `anthropicMessagesWebSearch` | `anthropic-messages-web-search-shim` | `"shim"` | `"native"` |
| `disableReasoningOnForcedToolChoice` | `disable-reasoning-on-forced-tool-choice` | true | false |
| `emptyToolsToolChoiceNone` | `empty-tools-tool-choice-none` | true | false |
| `inlineSystem` | Combination, see below | | |
| `instructionRole` | Combination, see below | | |
| `openaiChatCompletionsCustomTools` | `custom-tool-shim` | `"shim"` | `"native"` |
| `openaiResponsesAgentMessages` | `openai-responses-agent-message-shim` | `"shim"` | `"native"` |
| `openaiResponsesCollaboration` | `openai-responses-collaboration-shim` | `"shim"` | `"native"` |
| `openaiResponsesCompaction` | Combination, see below | | |
| `openaiResponsesCustomTools` | `custom-tool-shim` | `"shim"` | `"native"` |
| `openaiResponsesImageGeneration` | `openai-responses-image-generation-shim` | `"shim"` | `"native"` |
| `openaiResponsesNullUnresolvedFunctionCallNamespace` | `openai-responses-null-unresolved-function-call-namespace` | true | false |
| `openaiResponsesStandaloneToolOutput` | `openai-responses-standalone-tool-output-shim` | `"shim"` | `"native"` |
| `openaiResponsesStore` | `openai-responses-store-false` | `"force-false"` | `"preserve"` |
| `openaiResponsesWebSearch` | `openai-responses-web-search-shim` | `"shim"` | `"native"` |
| `streamItemSerialization` | `serialize-stream-items` | `"always"` | `"auto"` |
| `stripPromptCacheKey` | `strip-prompt-cache-key` | true | false |
| `usageCachedTokensAccounting` | `usage-exclusive-cached-tokens` | `"exclusive"` | `"auto"` |
| `vendorDialect` | Combination, see below | | |

Order output object members as in the table (alphabetical by option name).

### Combined mappings

When converting overrides, omit the option if none of the group's keys exist. JSON null counts as present. Then take the first true flag from top to bottom:

| Option | Order and result | None true |
|---|---|---|
| `inlineSystem` | `rewrite-mid-conv-system-to-user`→`rewrite-all`; `rewrite-disallowed-mid-conv-system-to-user`→`rewrite-disallowed` | `keep` |
| `instructionRole` | `rewrite-developer-to-system`→`system`; `rewrite-system-to-developer`→`developer` | `preserve` |
| `openaiResponsesCompaction` | `openai-responses-compact-shim`→`shim`; `openai-responses-compact-decrypt`→`native-decrypt` | `native` |
| `vendorDialect` | `vendor-deepseek`→`deepseek`; `vendor-qwen`→`qwen`; `vendor-mistral`→`mistral` | `standard` |

Evaluate each flag using the first non-null value from the current override, upstream `flag_overrides` (original value before rewriting, only for model-level conversions), then the default. Defaults are false with these exceptions:

- `openai-responses-compact-shim` defaults to true.
- `rewrite-disallowed-mid-conv-system-to-user` is true for `kind='claude-code'`.
- `rewrite-system-to-developer` is true for `kind='chatgpt'`.

Thus a custom upstream setting only `openai-responses-compact-decrypt: true` gets `shim` unless compact shim is false at the current or upstream level.

For single-flag overrides, output the True mapping for extracted value 1 and the False mapping for 0. Omit other values (null, strings, other numbers). Discard unknown flags.

### Execution order

1. `upstream_manual_models.config_json`, skipping malformed JSON and requiring an object `flagOverrides`: Remove it. If conversion produces a nonempty result, set `optionOverrides`, overwriting any existing value. Otherwise do not write `optionOverrides` and preserve any existing value.
2. `upstream_models.model_json`, skipping malformed JSON and requiring an array `enabledFlags`: Remove it and set `options` to an object with all 20 options. Use only flag membership in the array, ignoring upstream values and defaults. For combined options use the table priority above, falling back to “None true” if none are present.
3. `upstream_models.model_json` field `flagOverrides`: Same rules as step 1.
4. `upstreams.flag_overrides`, skipping malformed JSON (preserve original text): Convert at this level. Nonobjects and empty results become `{}`.
5. Rename the column.

Step 4 skips malformed upstream `flag_overrides`, but steps 1 and 3 fail the migration whenever they need to read it.

## 0110_upstream_responses_state.sql

New table `upstream_responses_state`, WITHOUT ROWID: `upstream_id T!`, `api_key_id T!`, `prefix_hash T!`, `response_id T!`, `parent_prefix_hash T`, `expires_at I!`, PRIMARY KEY(`upstream_id`,`api_key_id`,`prefix_hash`). No foreign keys. Index `idx_upstream_responses_state_expires`(`expires_at`).

For `kind='custom'`, set missing `config_json.openaiResponsesRetentionSeconds` to 0.

## 0111_client_settings.sql

New table `client_settings`: `scope T! ∈{global,user,key}`, `scope_id T!`, `settings_json T!`, `updated_at T!`, PRIMARY KEY(`scope`,`scope_id`). CHECK: For `scope='global'`, `scope_id` must be `global`. Otherwise `scope_id` must be nonempty.

Data: For each key with `randomize_upstreams=1` or an undeleted key with `responses_retention_seconds>0`, write one row with `scope='key'`, `scope_id=key id`, `updated_at=now`. In order, `settings_json` contains `randomizeUpstreams: true` (when enabled) and `openaiResponsesRetentionSeconds: seconds` (when undeleted and positive).

Rebuild `api_keys` without `randomize_upstreams` and `responses_retention_seconds`. Move `enabled` after `key`. Column order: `id T PK`, `user_id I!`, `name T!`, `key T! UNIQUE`, `enabled I!=1 ∈{0,1}`, `created_at T!`, `last_used_at T`, `upstream_ids T`, `deleted_at T`, `dump_retention_seconds I`, `server_secret T!` (CHECK as in `0057`). Recreate `idx_api_keys_user`, `idx_api_keys_server_secret`, `idx_api_keys_user_all`.

### Trigger

Recreate `dump_records_schedule_expiration` and three triggers on `api_keys` (`..._responses_expiration_delete`, `..._dumps_expiration_update`, `..._dumps_expiration_delete`) with their original behavior. The following changes apply:

- The four responses scheduling triggers (names and timing as in `0066`) now use effective retention. Check key, user (`scope_id` is the decimal text of `user_id`), then global scope. Convert the first non-null `openaiResponsesRetentionSeconds` to INTEGER, defaulting to 0 if absent throughout. A key-level 0 stops further lookup. The due formula stays unchanged.
- Change `api_keys_schedule_responses_expiration_update` to AFTER UPDATE OF `deleted_at`, firing only when the value changes.

New triggers:

| Trigger | Timing and condition |
|---|---|
| `client_settings_schedule_responses_expiration_insert` | AFTER INSERT, new row has non-null `openaiResponsesRetentionSeconds` |
| `client_settings_schedule_responses_expiration_update` | AFTER UPDATE OF `settings_json`, old and new retention values differ (NULL-safe) |
| `client_settings_schedule_responses_expiration_delete` | AFTER DELETE, old retention value is non-null |

All three schedule `responses` immediately for affected keys. Candidates are keys with rows in `responses_items` or `responses_snapshots`. `global` affects every candidate, including keys no longer in `api_keys`. `key` affects only the key matching `scope_id`, regardless of whether it exists in `api_keys`. `user` affects keys matching `api_keys.user_id`.

## 0112_responses_item_blobs.sql

New table `responses_item_blobs`, WITHOUT ROWID: `api_key_id T! nonempty`, `item_id T! nonempty`, `blob_index I!` (at least 0), `file_key T! UNIQUE nonempty`, PRIMARY KEY(`api_key_id`,`item_id`,`blob_index`). No foreign key to `responses_items`.

File matching follows `0065` except that `owner_kind='responses-item-blob'` and `owner_key` is `[api_key_id,item_id,blob_index]` with `blob_index` written as a number.

| Trigger | Timing and condition | Behavior |
|---|---|---|
| `responses_item_blobs_validate_insert` | BEFORE INSERT | ABORT if no matching staged file: `Responses item blob file was not staged for this item` |
| `responses_item_blobs_adopt_insert` | AFTER INSERT | File becomes owned with `collect_after=NULL` |
| `responses_item_blobs_validate_delete` | BEFORE DELETE | ABORT if no matching owned file: `Owned Responses item blob file is missing` |
| `responses_item_blobs_retire_delete` | AFTER DELETE | If owned, file becomes `retired` with `collect_after=0` |
| `responses_items_delete_blobs` | AFTER DELETE ON `responses_items` | Delete all blob rows for the item, firing both delete triggers above |
| `responses_items_replace_blobs` | AFTER UPDATE OF `payload_json`,`payload_hash` ON `responses_items`, either value changes | Delete all blob rows for the old item |

## 0113_responses_upstream_links.sql

New table `responses_upstream_links`, WITHOUT ROWID: `api_key_id T!`, `downstream_response_id T!`, `upstream_id T!`, `upstream_session_key T!`, `upstream_model_id T!`, `upstream_response_id T!` (all six nonempty), `expires_at I!`, PRIMARY KEY(`api_key_id`,`downstream_response_id`). All foreign keys use ON DELETE CASCADE: `api_key_id`→`api_keys(id)`; `upstream_id`→`upstreams(id)`; (`downstream_response_id`,`api_key_id`)→`responses_snapshots(id,api_key_id)`.

Index: `idx_responses_upstream_links_expires`(`expires_at`), `idx_responses_upstream_links_upstream`(`upstream_id`), `idx_upstream_responses_state_response` ON `upstream_responses_state`(`upstream_id`,`api_key_id`,`response_id`).

## 0114_drop_responses_upstream_links.sql

Drop index `idx_upstream_responses_state_response` and table `responses_upstream_links`, ignoring either if absent.

## 0115_rename_access_permissions.sql

In `access_records.values_json`, rename in order: `Upstream.Audit`→`Upstream.View`, `User.Audit`→`User.ViewStats`, `Permission.Audit`→`Permission.View`. When an old key exists, remove it and set the new key to true if the old value was true, otherwise false. Overwrite existing new keys in place. Dots are literal parts of key names.

## 0116_retire_inline_dump_captures.sql

When `response_upstream_body_descriptor` has `type` equal to `capture`, delete the corresponding `dump_records` rows. `dump_records_retire_spilled_files` retires every file referenced by each such row.

## 0117_plugins.sql

New table `plugins`: `id T PK nonempty`, `name T! nonempty`, `version T! nonempty`, `sha256 T! nonempty`, `archive_key T! nonempty`, `manifest_json T!`, `enabled I!=1 ∈{0,1}`, `server_status T` (NULL or `∈{active,incompatible,failed,not-provided}`), `server_diagnostics_json T`, `server_compat_fingerprint T`, `created_at T!`, `updated_at T!`.

## 0118_plugin_archive_audit.sql

`plugins` gains `archive_incompatible I!=0 ∈{0,1}`, `archive_diagnostics_json T`.

For rows with `server_status='incompatible'` and NULL `server_compat_fingerprint`, set `archive_incompatible=1`, copy the original server diagnostics into `archive_diagnostics_json` from `server_diagnostics_json`, then set `server_status` and `server_diagnostics_json` to NULL.

## 0119_unify_generation_model_kind.sql

Merge `chat` and `image` kinds into `generation`. Skip document rewrites for malformed JSON but still update the `kind` column.

The IMAGE default is `{"modalities":{"input":["text","image"],"output":["image"]}}`.

For `upstream_manual_models`, in order:

1. If the `kind` column is `image` and both `chat` and `generation` are absent from the document, set `generation` to the IMAGE default.
2. If document `chat` is an object, remove it and write the same object to `generation`, overwriting any existing value.
3. If the `kind` column is `chat` or `image`, or the document's `kind` is either, set the column to `generation`. If the document's `kind` is either, also change it to `generation`. Do not add missing `kind`.

For `upstream_models`, in order:

1. Delete rows with `kind='image'` if the same upstream and `model_id` already have a row with `kind='chat'`.
2. Apply steps 1 and 2 above to `model_json`.
3. For rows whose `kind` column is `chat` or `image`, set the column to `generation` and the document's `kind` to `generation`, adding the key if missing. An existing `generation` row with the same ID causes a primary key conflict.

`model_aliases`: Likewise move object `announced_metadata_json.chat` to `generation`. Change the `kind` column from `chat` or `image` to `generation`. No default modalities.

Preserve nonobject `chat` values such as null.

## 0120_drop_upstream_stream_item_serialization.sql

Skip malformed JSON and remove option `streamItemSerialization`:

- `upstreams.option_overrides`, retaining `{}` if empty.
- `upstream_manual_models.config_json.optionOverrides`, removing `optionOverrides` if it becomes empty.
- `upstream_models.model_json.options`, retaining it if empty.
- `upstream_models.model_json.optionOverrides`, removing `optionOverrides` if it becomes empty.

Process only rows containing that key. Retain already empty `optionOverrides`.

## 0121_drop_disable_reasoning_on_forced_tool_choice.sql

Same as `0120` for option `disableReasoningOnForcedToolChoice`.

## 0122_replace_reasoning_mandatory_with_can_disable.sql

Apply the same steps separately to three documents, skipping NULL and malformed JSON: `upstream_manual_models.config_json`, `upstream_models.model_json`, `model_aliases.announced_metadata_json`. All paths below are relative to `generation.reasoning`:

1. Remove `mandatory` regardless of value.
2. If `effort.supported` is an array containing `none` (ASCII case-insensitive), set `can_disable=true` and remove all such values and null elements from the array. Preserve order and pass remaining elements through SQL. For example, supported `["none",null,"low"]` and default `none` yield `["low"]` and `low`.
3. If `effort.supported` is an array, remove `effort` if empty. Otherwise, if `effort.default` equals `none` (ASCII case-insensitive), replace it with the first array element (through SQL, so true becomes 1). This step applies independently of step 2, including to initially empty arrays. Do not add a missing `default`.
4. If `reasoning` is an object and `effort`, `budget_tokens`, and `adaptive` are all absent, remove `reasoning` including its `can_disable`. JSON null counts as present.
5. If `generation` is `{}`, remove `generation`, even if originally empty.

## 0123_dump_record_blobs.sql

Delete records whose upstream response descriptor has type `capture`. The parent delete trigger retires their files. Other records retain their descriptors.

`dump_record_blobs` is a WITHOUT ROWID table keyed by `(key_id, record_id, blob_index)`. Both IDs and the globally unique `file_key` must be nonempty. The index starts at zero and may have gaps. The registry owner is `dump-blob` with a compact JSON array of the three key components.

An insert requires an unclaimed staged file with that owner and marks it owned with no collection deadline. Deleting a parent deletes its blob rows. Each child deletion requires the matching owned file and marks it retired with a collection deadline of zero. An ownership mismatch aborts the statement.

## 0124_user_email.sql

Add nullable `email TEXT COLLATE NOCASE` to `users`. Existing users receive NULL. The unique index `idx_users_email_active` applies where `deleted_at IS NULL AND email IS NOT NULL`. Soft deletion releases the address for reuse.
