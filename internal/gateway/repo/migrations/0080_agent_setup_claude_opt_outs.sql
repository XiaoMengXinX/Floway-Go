UPDATE agent_setup
SET configuration_json = json_insert(configuration_json, '$.claudeCode.disableAutoMemory', json('false'))
WHERE json_type(configuration_json, '$.claudeCode.disableAutoMemory') IS NULL;

UPDATE agent_setup
SET configuration_json = json_insert(configuration_json, '$.claudeCode.disableAgentView', json('false'))
WHERE json_type(configuration_json, '$.claudeCode.disableAgentView') IS NULL;
