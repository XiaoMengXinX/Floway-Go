CREATE TABLE upstreams (
  id TEXT PRIMARY KEY,
  provider TEXT NOT NULL CHECK (provider IN ('copilot', 'custom', 'azure')),
  name TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  sort_order INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  config_json TEXT NOT NULL,
  enabled_fixes TEXT NOT NULL DEFAULT '[]'
);

CREATE INDEX idx_upstreams_sort ON upstreams (sort_order, created_at);
CREATE INDEX idx_upstreams_provider_enabled_sort ON upstreams (provider, enabled, sort_order, created_at);

-- A position is NOT NULL, so an order that is a bare account id aborts the migration with this table's name.
CREATE TABLE __github_account_order (
  user_id INTEGER PRIMARY KEY,
  sort_order INTEGER NOT NULL
);

INSERT INTO __github_account_order (user_id, sort_order)
SELECT account.user_id, min(CAST(entry.key AS INTEGER))
FROM config
CROSS JOIN json_each(CASE WHEN json_valid(config.value) THEN config.value ELSE '[]' END) AS entry
JOIN github_accounts AS account ON account.user_id = CAST(entry.value AS INTEGER)
WHERE config.key = 'github_account_order' AND entry.type = 'integer'
GROUP BY account.user_id;

-- The upstream that replaces each GitHub account, looked up again when telemetry is rewritten.
CREATE TABLE __copilot_upstream_migration (
  user_id INTEGER PRIMARY KEY,
  upstream_id TEXT NOT NULL,
  sort_order INTEGER NOT NULL
);

INSERT INTO __copilot_upstream_migration (user_id, upstream_id, sort_order)
WITH
  numbered AS (
    SELECT user_id, row_number() OVER (ORDER BY user_id) AS position
    FROM github_accounts
  )
SELECT
  numbered.user_id,
  'up_' || lower(hex(randomblob(12))),
  COALESCE(listed.sort_order, COALESCE((SELECT max(sort_order) + 1 FROM __github_account_order), 0) + numbered.position - 1)
FROM numbered
LEFT JOIN __github_account_order AS listed ON listed.user_id = numbered.user_id;

INSERT INTO upstreams (id, provider, name, enabled, sort_order, created_at, updated_at, config_json, enabled_fixes)
SELECT
  mapping.upstream_id,
  'copilot',
  CASE WHEN account.name <> '' THEN account.name ELSE account.login END,
  1,
  mapping.sort_order,
  strftime('%Y-%m-%dT%H:%M:%fZ', 'now'),
  strftime('%Y-%m-%dT%H:%M:%fZ', 'now'),
  json_object(
    'githubToken', account.token,
    'accountType', account.account_type,
    'user', json_object(
      'login', account.login,
      'avatar_url', account.avatar_url,
      'name', account.name,
      'id', account.user_id
    )
  ),
  '[]'
FROM github_accounts AS account
JOIN __copilot_upstream_migration AS mapping ON mapping.user_id = account.user_id;

-- Custom upstreams sort after every Copilot upstream. json_patch drops null path overrides.
CREATE TABLE __custom_sort_offset (amount INTEGER NOT NULL);

INSERT INTO __custom_sort_offset (amount)
WITH
  bounds AS (
    SELECT
      (SELECT max(sort_order) FROM __copilot_upstream_migration) AS copilot_max,
      (SELECT min(sort_order) FROM upstream_configs) AS custom_min
  )
SELECT CASE WHEN custom_min <= copilot_max THEN copilot_max - custom_min + 1 ELSE 0 END AS amount
FROM bounds;

INSERT INTO upstreams (id, provider, name, enabled, sort_order, created_at, updated_at, config_json, enabled_fixes)
SELECT
  id,
  'custom',
  name,
  enabled,
  sort_order + (SELECT amount FROM __custom_sort_offset),
  created_at,
  created_at,
  json_patch(
    json_object(
      'baseUrl', base_url,
      'bearerToken', bearer_token,
      'supportedEndpoints', json(supported_endpoints)
    ),
    CASE WHEN path_overrides IS NULL THEN '{}' ELSE json_object('pathOverrides', json(path_overrides)) END
  ),
  json(enabled_fixes)
FROM upstream_configs;

-- Reload telemetry after each rewrite, including rows created by triggers.
CREATE TABLE __usage_upstream_rewrite AS
SELECT
  key_id, model, NULLIF(CASE
    WHEN upstream LIKE 'openai:%' THEN substr(upstream, 8)
    WHEN upstream LIKE 'copilot:%' THEN (
      SELECT upstream_id FROM __copilot_upstream_migration WHERE user_id = CAST(substr(usage.upstream, 9) AS INTEGER)
    )
    ELSE upstream
  END, '') AS new_upstream,
  model_key, hour,
  sum(requests) AS requests,
  sum(input_tokens) AS input_tokens,
  sum(output_tokens) AS output_tokens,
  sum(cache_read_tokens) AS cache_read_tokens,
  sum(cache_creation_tokens) AS cache_creation_tokens
FROM usage
GROUP BY key_id, model, 3, model_key, hour;

DELETE FROM usage;
INSERT INTO usage (
  key_id, model, upstream, model_key, hour, requests, input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens
)
SELECT * FROM __usage_upstream_rewrite;
DROP TABLE __usage_upstream_rewrite;

CREATE TABLE __performance_summary_upstream_rewrite AS
SELECT
  hour, metric_scope, key_id, model,
  NULLIF(CASE
    WHEN upstream LIKE 'openai:%' THEN substr(upstream, 8)
    WHEN upstream LIKE 'copilot:%' THEN (
      SELECT upstream_id FROM __copilot_upstream_migration WHERE user_id = CAST(substr(performance_summary.upstream, 9) AS INTEGER)
    )
    ELSE upstream
  END, '') AS new_upstream,
  model_key, source_api, target_api, stream, runtime_location,
  sum(requests) AS requests,
  sum(errors) AS errors,
  sum(total_ms_sum) AS total_ms_sum
FROM performance_summary
GROUP BY
  hour, metric_scope, key_id, model, 5, model_key, source_api, target_api, stream, runtime_location;

DELETE FROM performance_summary;
INSERT INTO performance_summary (
  hour, metric_scope, key_id, model, upstream, model_key, source_api, target_api, stream, runtime_location,
  requests, errors, total_ms_sum
)
SELECT * FROM __performance_summary_upstream_rewrite;
DROP TABLE __performance_summary_upstream_rewrite;

CREATE TABLE __performance_latency_upstream_rewrite AS
SELECT
  hour, metric_scope, key_id, model,
  NULLIF(CASE
    WHEN upstream LIKE 'openai:%' THEN substr(upstream, 8)
    WHEN upstream LIKE 'copilot:%' THEN (
      SELECT upstream_id FROM __copilot_upstream_migration WHERE user_id = CAST(substr(performance_latency_buckets.upstream, 9) AS INTEGER)
    )
    ELSE upstream
  END, '') AS new_upstream,
  model_key, source_api, target_api, stream, runtime_location, lower_ms, upper_ms,
  sum(count) AS count
FROM performance_latency_buckets
GROUP BY
  hour, metric_scope, key_id, model, 5, model_key, source_api, target_api, stream, runtime_location,
  lower_ms, upper_ms;

DELETE FROM performance_latency_buckets;
INSERT INTO performance_latency_buckets (
  hour, metric_scope, key_id, model, upstream, model_key, source_api, target_api, stream, runtime_location,
  lower_ms, upper_ms, count
)
SELECT * FROM __performance_latency_upstream_rewrite;
DROP TABLE __performance_latency_upstream_rewrite;

DELETE FROM config
WHERE key = 'github_account_order' OR (key >= 'models_cache_v2:' AND key < 'models_cache_v2;');

DROP TABLE __custom_sort_offset;
DROP TABLE __copilot_upstream_migration;
DROP TABLE __github_account_order;
DROP TABLE upstream_configs;
DROP TABLE github_accounts;
