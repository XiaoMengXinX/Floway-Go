ALTER TABLE upstreams ADD COLUMN config_version INTEGER NOT NULL DEFAULT 1
  CHECK (typeof(config_version) = 'integer' AND config_version >= 1);

UPDATE upstreams
SET models_cache_json = json_set(models_cache_json, '$.lastError.failureCount', 1)
WHERE json_extract(models_cache_json, '$.revision') = 12
  AND json_type(models_cache_json, '$.lastError') = 'object';
