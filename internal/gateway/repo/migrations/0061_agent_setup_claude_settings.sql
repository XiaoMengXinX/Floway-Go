UPDATE agent_setup
SET configuration_json = json_insert(configuration_json, '$.claudeCode.cleanupPeriodDays', NULL)
WHERE json_type(configuration_json, '$.claudeCode.cleanupPeriodDays') IS NULL;

UPDATE agent_setup
SET configuration_json = json_insert(configuration_json, '$.claudeCode.optOutAiAttribution', json('false'))
WHERE json_type(configuration_json, '$.claudeCode.optOutAiAttribution') IS NULL;
