ALTER TABLE upstreams ADD COLUMN models_cache_json TEXT;

UPDATE upstreams
SET models_cache_json = json_object(
  'revision', cache.revision,
  'fetchedAt', cache.fetched_at,
  'models', json(cache.models_json),
  'lastError', json(COALESCE(cache.last_error_json, 'null'))
)
FROM models_cache AS cache
WHERE cache.upstream_id = upstreams.id;

DROP TABLE models_cache;
