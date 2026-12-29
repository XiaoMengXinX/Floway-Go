UPDATE upstreams
SET config_json = json_patch(
  json_remove(config_json, '$.bearerToken'), json_object('apiKey', json_extract(config_json, '$.bearerToken'))
)
WHERE provider = 'custom' AND json_type(config_json, '$.bearerToken') IS NOT NULL;

UPDATE upstreams
SET config_json = json_patch(config_json, '{"authStyle":"bearer"}')
WHERE provider = 'custom' AND json_type(config_json, '$.authStyle') IS NULL;
