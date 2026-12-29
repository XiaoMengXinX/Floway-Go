UPDATE agent_setup
SET configuration_json = json_insert(configuration_json, '$.claudeCode.disableArtifact', json('false'))
WHERE json_type(configuration_json, '$.claudeCode.disableArtifact') IS NULL;
