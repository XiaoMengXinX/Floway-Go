UPDATE upstreams
SET config_json = json_set(config_json, '$.supportedEndpoints', json((
  SELECT json_group_array(endpoint.value ORDER BY endpoint.id)
  FROM json_each(json_extract(upstreams.config_json, '$.supportedEndpoints')) AS endpoint
  WHERE endpoint.value NOT IN ('/embeddings', '/v1/embeddings')
)))
WHERE provider = 'custom' AND EXISTS (
  SELECT 1
  FROM json_each(json_extract(upstreams.config_json, '$.supportedEndpoints')) AS endpoint
  WHERE endpoint.value IN ('/embeddings', '/v1/embeddings')
);
