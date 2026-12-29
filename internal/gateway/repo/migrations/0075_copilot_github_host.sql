UPDATE upstreams
SET config_json = json_set(config_json, '$.githubHost', 'github.com')
WHERE provider = 'copilot' AND json_type(config_json, '$.githubHost') IS NULL;
