UPDATE agent_setup
SET configuration_json = json_insert(configuration_json, '$.claudeCode.defaultFableModel', NULL)
WHERE json_type(configuration_json, '$.claudeCode.defaultFableModel') IS NULL;
