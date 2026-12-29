UPDATE upstreams
SET config_json = json_remove(config_json, '$.accountType')
WHERE provider = 'copilot' AND json_extract(config_json, '$.accountType') IS NOT NULL;

UPDATE upstreams
SET state_json = json_remove(state_json, '$.copilotToken')
WHERE provider = 'copilot'
  AND json_extract(state_json, '$.copilotToken') IS NOT NULL
  AND json_extract(state_json, '$.copilotToken.baseUrl') IS NULL;
