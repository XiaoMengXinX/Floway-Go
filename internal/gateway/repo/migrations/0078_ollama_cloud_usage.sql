UPDATE upstreams
SET config_json = json_set(config_json, '$.cloudUsage', json(CASE
  WHEN json_extract(config_json, '$.baseUrl') LIKE 'http://ollama.com/%'
    OR json_extract(config_json, '$.baseUrl') LIKE 'https://ollama.com/%'
    OR json_extract(config_json, '$.baseUrl') IN ('http://ollama.com', 'https://ollama.com')
    THEN 'true'
  ELSE 'false'
END))
WHERE provider = 'ollama' AND json_type(config_json, '$.cloudUsage') IS NULL;
