-- Dropping upstreams would cascade into the backoffs, so both are rebuilt from copies.
CREATE TABLE _migration_0102_proxy_upstream_backoffs AS
SELECT proxy_id, upstream_id, fail_count, expires_at, last_error, last_error_at FROM proxy_upstream_backoffs;

DROP TABLE proxy_upstream_backoffs;

CREATE TABLE _migration_0102_upstream_sources AS
SELECT
  id, provider, name, enabled, sort_order, created_at, updated_at, config_json, state_json,
  flag_overrides, disabled_public_model_ids, proxy_fallback_list_json,
  model_prefix_json, models_cache_json, hue, config_version, usage_refresh_interval_minutes,
  CASE WHEN json_valid(models_cache_json) THEN models_cache_json END AS cache,
  CASE
    WHEN provider IN ('custom', 'azure', 'ollama') AND json_valid(config_json) THEN config_json
  END AS manual_config
FROM upstreams;

CREATE TABLE upstreams_new (
  id TEXT PRIMARY KEY,
  provider TEXT NOT NULL
    CHECK (provider IN ('copilot', 'custom', 'azure', 'chatgpt', 'claude-code', 'kimi-code', 'ollama')),
  name TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  sort_order INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  config_json TEXT NOT NULL,
  state_json TEXT,
  flag_overrides TEXT NOT NULL DEFAULT '{}',
  disabled_public_model_ids TEXT NOT NULL DEFAULT '[]',
  proxy_fallback_list_json TEXT NOT NULL DEFAULT '[]',
  model_prefix TEXT,
  model_prefix_addressable TEXT CHECK (model_prefix_addressable IN ('unprefixed', 'prefixed', 'both')),
  model_prefix_listed TEXT CHECK (model_prefix_listed IN ('none', 'unprefixed', 'prefixed', 'both')),
  models_cache_revision INTEGER,
  models_cache_fetched_at INTEGER CHECK (models_cache_fetched_at IS NULL OR models_cache_fetched_at > 0),
  models_cache_error_message TEXT,
  models_cache_error_at INTEGER,
  models_cache_failure_count INTEGER NOT NULL DEFAULT 0
    CHECK (typeof(models_cache_failure_count) = 'integer' AND models_cache_failure_count >= 0),
  hue INTEGER NOT NULL CHECK (hue >= 0 AND hue < 360),
  version INTEGER NOT NULL DEFAULT 1 CHECK (typeof(version) = 'integer' AND version >= 1),
  usage_refresh_interval_minutes INTEGER NOT NULL DEFAULT 0 CHECK (usage_refresh_interval_minutes >= 0),
  -- Every listed form of a prefixed model must be addressable.
  CHECK (
    (model_prefix IS NULL AND model_prefix_addressable IS NULL AND model_prefix_listed IS NULL)
    OR (
      model_prefix IS NOT NULL
      AND model_prefix_addressable IS NOT NULL
      AND model_prefix_listed IS NOT NULL
      AND (
        model_prefix_listed = 'none'
        OR model_prefix_addressable = 'both'
        OR model_prefix_listed = model_prefix_addressable
      )
    )
  ),
  CHECK (
    (models_cache_error_message IS NULL AND models_cache_error_at IS NULL AND models_cache_failure_count = 0)
    OR (models_cache_error_message IS NOT NULL AND models_cache_error_at IS NOT NULL AND models_cache_failure_count > 0)
  )
);

INSERT INTO upstreams_new
SELECT
  id, provider, name, enabled, sort_order, created_at, updated_at,
  CASE WHEN manual_config IS NULL THEN config_json ELSE json_remove(config_json, '$.models') END,
  state_json, flag_overrides, disabled_public_model_ids, proxy_fallback_list_json,
  json_extract(model_prefix_json, '$.prefix'),
  CASE
    WHEN model_prefix_json IS NULL THEN NULL
    WHEN addressable_prefixed AND addressable_unprefixed THEN 'both'
    WHEN addressable_prefixed THEN 'prefixed'
    ELSE 'unprefixed'
  END,
  CASE
    WHEN model_prefix_json IS NULL THEN NULL
    WHEN listed_prefixed AND listed_unprefixed THEN 'both'
    WHEN listed_prefixed THEN 'prefixed'
    WHEN listed_unprefixed THEN 'unprefixed'
    ELSE 'none'
  END,
  CASE json_type(cache, '$.revision') WHEN 'integer' THEN CAST(json_extract(cache, '$.revision') AS INTEGER) END,
  CASE
    WHEN json_type(cache, '$.fetchedAt') IN ('integer', 'real') AND json_extract(cache, '$.fetchedAt') >= 1
      THEN CAST(json_extract(cache, '$.fetchedAt') AS INTEGER)
  END,
  CASE WHEN has_error THEN json_extract(cache, '$.lastError.message') END,
  CASE WHEN has_error THEN CAST(json_extract(cache, '$.lastError.at') AS INTEGER) END,
  CASE
    WHEN has_error THEN max(1, CAST(COALESCE(json_extract(cache, '$.lastError.failureCount'), 1) AS INTEGER))
    ELSE 0
  END,
  hue, config_version, usage_refresh_interval_minutes
FROM (
  SELECT
    *,
    EXISTS (SELECT 1 FROM json_each(model_prefix_json, '$.addressable') WHERE value = 'prefixed')
      AS addressable_prefixed,
    EXISTS (SELECT 1 FROM json_each(model_prefix_json, '$.addressable') WHERE value = 'unprefixed')
      AS addressable_unprefixed,
    EXISTS (SELECT 1 FROM json_each(model_prefix_json, '$.listed') WHERE value = 'prefixed') AS listed_prefixed,
    EXISTS (SELECT 1 FROM json_each(model_prefix_json, '$.listed') WHERE value = 'unprefixed') AS listed_unprefixed,
    json_type(cache, '$.lastError') = 'object'
      AND json_type(cache, '$.lastError.message') = 'text'
      AND json_type(cache, '$.lastError.at') IN ('integer', 'real') AS has_error
  FROM _migration_0102_upstream_sources
);

DROP TABLE upstreams;
ALTER TABLE upstreams_new RENAME TO upstreams;

CREATE INDEX idx_upstreams_sort ON upstreams (sort_order, created_at);
CREATE INDEX idx_upstreams_provider_enabled_sort ON upstreams (provider, enabled, sort_order, created_at);
CREATE INDEX idx_upstreams_model_prefix ON upstreams (model_prefix) WHERE model_prefix IS NOT NULL;

CREATE TABLE proxy_upstream_backoffs (
  proxy_id TEXT NOT NULL REFERENCES proxies (id) ON DELETE CASCADE,
  upstream_id TEXT NOT NULL REFERENCES upstreams (id) ON DELETE CASCADE,
  fail_count INTEGER NOT NULL DEFAULT 0,
  expires_at INTEGER NOT NULL,
  last_error TEXT,
  last_error_at INTEGER,
  PRIMARY KEY (proxy_id, upstream_id)
);

INSERT INTO proxy_upstream_backoffs SELECT * FROM _migration_0102_proxy_upstream_backoffs;

CREATE INDEX idx_proxy_upstream_backoffs_upstream ON proxy_upstream_backoffs (upstream_id);

CREATE TABLE upstream_models (
  upstream_id TEXT NOT NULL REFERENCES upstreams (id) ON DELETE CASCADE,
  model_id TEXT NOT NULL,
  upstream_model_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  source TEXT NOT NULL CHECK (source IN ('manual', 'auto')),
  disabled INTEGER NOT NULL DEFAULT 0 CHECK (disabled IN (0, 1)),
  model_json TEXT NOT NULL,
  PRIMARY KEY (upstream_id, model_id, kind)
);

CREATE INDEX idx_upstream_models_model_id ON upstream_models (model_id, disabled, kind);
CREATE INDEX idx_upstream_models_upstream_active ON upstream_models (upstream_id, disabled, model_id);

CREATE TABLE upstream_manual_models (
  upstream_id TEXT NOT NULL REFERENCES upstreams (id) ON DELETE CASCADE,
  position INTEGER NOT NULL CHECK (typeof(position) = 'integer' AND position >= 0),
  upstream_model_id TEXT NOT NULL,
  public_model_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  config_json TEXT NOT NULL,
  PRIMARY KEY (upstream_id, position)
);

-- OR IGNORE keeps the first of two equal keys and also skips the models of an upstream without an id.
INSERT OR IGNORE INTO upstream_models (upstream_id, model_id, upstream_model_id, kind, source, disabled, model_json)
SELECT
  previous.id,
  model.value ->> '$.id',
  model.value ->> '$.upstreamModelId',
  model.value ->> '$.kind',
  CASE
    WHEN previous.provider = 'azure' THEN 'manual'
    WHEN json_type(previous.manual_config, '$.models') = 'array' AND EXISTS (
      SELECT 1
      FROM json_each(previous.manual_config, '$.models') AS manual
      WHERE json_extract(manual.value, '$.upstreamModelId')
        = json_extract(model.value, '$.upstreamModelId')
    ) THEN 'manual'
    ELSE 'auto'
  END,
  EXISTS (
    SELECT 1
    FROM json_each(CASE
      WHEN json_valid(previous.disabled_public_model_ids) THEN previous.disabled_public_model_ids ELSE '[]'
    END) AS disabled
    WHERE typeof(disabled.key) = 'integer'
      AND disabled.value = json_extract(model.value, '$.id')
  ),
  model.value
FROM _migration_0102_upstream_sources AS previous, json_each(previous.cache, '$.models') AS model
WHERE json_type(previous.cache, '$.fetchedAt') IN ('integer', 'real')
  AND json_extract(previous.cache, '$.fetchedAt') >= 1
  AND json_type(previous.cache, '$.models') = 'array'
  AND json_type(model.value, '$.id') = 'text'
  AND json_extract(model.value, '$.id') <> ''
  AND json_type(model.value, '$.upstreamModelId') = 'text'
  AND json_type(model.value, '$.kind') = 'text'
ORDER BY previous.id, model.key;

INSERT INTO upstream_manual_models (upstream_id, position, upstream_model_id, public_model_id, kind, config_json)
SELECT
  previous.id,
  model.key,
  model.value ->> '$.upstreamModelId',
  CASE
    WHEN json_type(model.value, '$.publicModelId') = 'text' AND trim(model.value ->> '$.publicModelId') <> ''
      THEN trim(model.value ->> '$.publicModelId')
    ELSE model.value ->> '$.upstreamModelId'
  END,
  COALESCE(model.value ->> '$.kind', 'chat'),
  model.value
FROM _migration_0102_upstream_sources AS previous, json_each(previous.manual_config, '$.models') AS model
WHERE json_type(previous.manual_config, '$.models') = 'array'
  AND json_type(model.value, '$.upstreamModelId') = 'text'
ORDER BY previous.rowid, model.key;

DROP TABLE _migration_0102_proxy_upstream_backoffs;
DROP TABLE _migration_0102_upstream_sources;
