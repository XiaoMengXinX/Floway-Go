UPDATE upstreams
SET config_json = replace(
  replace(config_json, '"cache_read"', '"input_cache_read"'), '"cache_write"', '"input_cache_write"'
)
WHERE provider = 'azure'
  AND (config_json LIKE '%"cache_read"%' OR config_json LIKE '%"cache_write"%');
