UPDATE upstreams
SET config_json = json_set(config_json, '$.ingressHeadersRules', json('[]'))
WHERE provider = 'custom' AND json_type(config_json, '$.ingressHeadersRules') IS NULL;
