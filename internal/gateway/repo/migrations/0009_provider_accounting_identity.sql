-- Canonical public name of every recorded model. The raw name moves to model_key.
CREATE TABLE __model_name_source AS
SELECT model FROM usage
UNION SELECT model FROM performance_summary
UNION SELECT model FROM performance_latency_buckets;

CREATE TABLE __model_name_migration (
  raw TEXT PRIMARY KEY,
  name TEXT NOT NULL
);

INSERT INTO __model_name_migration (raw, name)
WITH
  renamed AS (
    SELECT model AS raw, CASE
      WHEN model = 'codex-auto-review' THEN 'gpt-5.4'
      WHEN model LIKE 'claude-%' THEN replace(model, '.', '-')
      ELSE model
    END AS name
    FROM __model_name_source
  ),
  undated AS (
    SELECT raw, CASE
      WHEN name GLOB '*-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]' THEN substr(name, 1, length(name) - 9)
      ELSE name
    END AS name
    FROM renamed
  )
SELECT raw, CASE
  WHEN name LIKE '%-1m-internal' THEN substr(name, 1, length(name) - 12)
  WHEN name LIKE '%-xhigh' THEN substr(name, 1, length(name) - 6)
  WHEN name LIKE '%-high' THEN substr(name, 1, length(name) - 5)
  WHEN name LIKE '%-1m' THEN substr(name, 1, length(name) - 3)
  ELSE name
END
FROM undated;

CREATE TABLE usage_new (
  key_id TEXT NOT NULL,
  model TEXT NOT NULL,
  upstream TEXT,
  model_key TEXT NOT NULL,
  hour TEXT NOT NULL,
  requests INTEGER NOT NULL DEFAULT 0,
  input_tokens INTEGER NOT NULL DEFAULT 0,
  output_tokens INTEGER NOT NULL DEFAULT 0,
  cache_read_tokens INTEGER NOT NULL DEFAULT 0,
  cache_creation_tokens INTEGER NOT NULL DEFAULT 0
);

INSERT INTO usage_new
SELECT
  key_id, (SELECT name FROM __model_name_migration WHERE raw = model), NULL, model, hour,
  requests, input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens
FROM usage;

DROP TABLE usage;
ALTER TABLE usage_new RENAME TO usage;

CREATE UNIQUE INDEX idx_usage_identity ON usage (key_id, model, COALESCE(upstream, ''), model_key, hour);
CREATE INDEX idx_usage_hour ON usage (hour);

CREATE TABLE performance_summary_new (
  hour TEXT NOT NULL,
  metric_scope TEXT NOT NULL CHECK (metric_scope IN ('request_total', 'upstream_success')),
  key_id TEXT NOT NULL,
  model TEXT NOT NULL,
  upstream TEXT,
  model_key TEXT NOT NULL,
  source_api TEXT NOT NULL
    CHECK (source_api IN ('messages', 'responses', 'chat-completions', 'gemini', 'embeddings')),
  target_api TEXT NOT NULL
    CHECK (target_api IN ('messages', 'responses', 'chat-completions', 'gemini', 'embeddings')),
  stream INTEGER NOT NULL CHECK (stream IN (0, 1)),
  runtime_location TEXT NOT NULL DEFAULT 'unknown',
  requests INTEGER NOT NULL DEFAULT 0,
  errors INTEGER NOT NULL DEFAULT 0,
  total_ms_sum INTEGER NOT NULL DEFAULT 0
);

INSERT INTO performance_summary_new
SELECT
  hour, metric_scope, key_id, (SELECT name FROM __model_name_migration WHERE raw = model), NULL, model,
  source_api, target_api, stream, runtime_location, requests, errors, total_ms_sum
FROM performance_summary;

DROP TABLE performance_summary;
ALTER TABLE performance_summary_new RENAME TO performance_summary;

CREATE UNIQUE INDEX idx_performance_summary_identity ON performance_summary (
  hour, metric_scope, key_id, model, COALESCE(upstream, ''), model_key,
  source_api, target_api, stream, runtime_location
);
CREATE INDEX idx_performance_summary_hour ON performance_summary (hour);
CREATE INDEX idx_performance_summary_scope_hour ON performance_summary (metric_scope, hour);
CREATE INDEX idx_performance_summary_key_scope_hour ON performance_summary (key_id, metric_scope, hour);

CREATE TABLE performance_latency_buckets_new (
  hour TEXT NOT NULL,
  metric_scope TEXT NOT NULL CHECK (metric_scope IN ('request_total', 'upstream_success')),
  key_id TEXT NOT NULL,
  model TEXT NOT NULL,
  upstream TEXT,
  model_key TEXT NOT NULL,
  source_api TEXT NOT NULL
    CHECK (source_api IN ('messages', 'responses', 'chat-completions', 'gemini', 'embeddings')),
  target_api TEXT NOT NULL
    CHECK (target_api IN ('messages', 'responses', 'chat-completions', 'gemini', 'embeddings')),
  stream INTEGER NOT NULL CHECK (stream IN (0, 1)),
  runtime_location TEXT NOT NULL DEFAULT 'unknown',
  lower_ms INTEGER NOT NULL,
  upper_ms INTEGER NOT NULL,
  count INTEGER NOT NULL DEFAULT 0
);

INSERT INTO performance_latency_buckets_new
SELECT
  hour, metric_scope, key_id, (SELECT name FROM __model_name_migration WHERE raw = model), NULL, model,
  source_api, target_api, stream, runtime_location, lower_ms, upper_ms, count
FROM performance_latency_buckets;

DROP TABLE performance_latency_buckets;
ALTER TABLE performance_latency_buckets_new RENAME TO performance_latency_buckets;

CREATE UNIQUE INDEX idx_performance_latency_buckets_identity ON performance_latency_buckets (
  hour, metric_scope, key_id, model, COALESCE(upstream, ''), model_key,
  source_api, target_api, stream, runtime_location, lower_ms, upper_ms
);
CREATE INDEX idx_performance_latency_buckets_hour ON performance_latency_buckets (hour);
CREATE INDEX idx_performance_latency_buckets_scope_hour ON performance_latency_buckets (metric_scope, hour);
CREATE INDEX idx_performance_latency_buckets_key_scope_hour
  ON performance_latency_buckets (key_id, metric_scope, hour);

DROP TABLE __model_name_migration;
DROP TABLE __model_name_source;
DROP TABLE IF EXISTS account_model_backoffs;
