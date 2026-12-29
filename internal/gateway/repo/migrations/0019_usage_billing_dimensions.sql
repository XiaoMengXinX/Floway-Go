CREATE TABLE usage_dimensions (
  key_id TEXT NOT NULL,
  model TEXT NOT NULL,
  upstream TEXT,
  model_key TEXT NOT NULL,
  hour TEXT NOT NULL,
  dimension TEXT NOT NULL CHECK (dimension IN (
    'input', 'input_cache_read', 'input_cache_write', 'input_image', 'output', 'output_image'
  )),
  tokens INTEGER NOT NULL DEFAULT 0,
  unit_price REAL
);

INSERT INTO usage_dimensions (key_id, model, upstream, model_key, hour, dimension, tokens, unit_price)
SELECT key_id, model, upstream, model_key, hour, dimension, tokens, unit_price
FROM (
  SELECT
    key_id, model, upstream, model_key, hour,
    'input' AS dimension,
    input_tokens - cache_read_tokens - cache_creation_tokens AS tokens,
    json_extract(cost_json, '$.input') AS unit_price
  FROM usage
  UNION ALL
  SELECT
    key_id, model, upstream, model_key, hour,
    'input_cache_read',
    cache_read_tokens,
    COALESCE(json_extract(cost_json, '$.cache_read'), json_extract(cost_json, '$.input'))
  FROM usage
  UNION ALL
  SELECT
    key_id, model, upstream, model_key, hour,
    'input_cache_write',
    cache_creation_tokens,
    COALESCE(json_extract(cost_json, '$.cache_write'), json_extract(cost_json, '$.input'))
  FROM usage
  UNION ALL
  SELECT
    key_id, model, upstream, model_key, hour,
    'output',
    output_tokens,
    json_extract(cost_json, '$.output')
  FROM usage
)
WHERE tokens > 0;

CREATE TABLE usage_requests (
  key_id TEXT NOT NULL,
  model TEXT NOT NULL,
  upstream TEXT,
  model_key TEXT NOT NULL,
  hour TEXT NOT NULL,
  requests INTEGER NOT NULL DEFAULT 0
);

INSERT INTO usage_requests (key_id, model, upstream, model_key, hour, requests)
SELECT key_id, model, upstream, model_key, hour, requests FROM usage WHERE requests > 0;

DROP TABLE usage;
ALTER TABLE usage_dimensions RENAME TO usage;

CREATE UNIQUE INDEX idx_usage_dimension_identity
  ON usage (key_id, model, COALESCE(upstream, ''), model_key, hour, dimension);
CREATE INDEX idx_usage_dimension_hour ON usage (hour);
CREATE UNIQUE INDEX idx_usage_requests_identity
  ON usage_requests (key_id, model, COALESCE(upstream, ''), model_key, hour);
CREATE INDEX idx_usage_requests_hour ON usage_requests (hour);
