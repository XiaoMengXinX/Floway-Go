ALTER TABLE upstreams RENAME COLUMN provider TO kind;

DROP INDEX idx_upstreams_provider_enabled_sort;
CREATE INDEX idx_upstreams_kind_enabled_sort ON upstreams (kind, enabled, sort_order, created_at);

UPDATE upstream_models
SET model_json = json_set(
  json_remove(model_json, '$.providerData'), '$.upstreamData', json(model_json -> '$.providerData')
)
WHERE json_type(model_json, '$.providerData') IS NOT NULL;

ALTER TABLE search_config RENAME COLUMN provider TO backend;
ALTER TABLE search_usage RENAME COLUMN provider TO backend;
