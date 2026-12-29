UPDATE upstreams
SET state_json = json_remove(state_json, '$.copilotToken.sku')
WHERE provider = 'copilot' AND json_extract(state_json, '$.copilotToken.sku') IS NOT NULL;
