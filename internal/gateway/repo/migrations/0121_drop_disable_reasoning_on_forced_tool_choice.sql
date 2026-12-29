UPDATE upstreams
SET option_overrides = json_remove(option_overrides, '$.disableReasoningOnForcedToolChoice')
WHERE CASE
  WHEN json_valid(option_overrides) THEN json_type(option_overrides, '$.disableReasoningOnForcedToolChoice') IS NOT NULL
END;

UPDATE upstream_manual_models
SET config_json = CASE json_remove(config_json -> '$.optionOverrides', '$.disableReasoningOnForcedToolChoice')
  WHEN '{}' THEN json_remove(config_json, '$.optionOverrides')
  ELSE json_remove(config_json, '$.optionOverrides.disableReasoningOnForcedToolChoice')
END
WHERE CASE
  WHEN json_valid(config_json) THEN json_type(config_json, '$.optionOverrides.disableReasoningOnForcedToolChoice') IS NOT NULL
END;

UPDATE upstream_models
SET model_json = json_remove(model_json, '$.options.disableReasoningOnForcedToolChoice')
WHERE CASE
  WHEN json_valid(model_json) THEN json_type(model_json, '$.options.disableReasoningOnForcedToolChoice') IS NOT NULL
END;

UPDATE upstream_models
SET model_json = CASE json_remove(model_json -> '$.optionOverrides', '$.disableReasoningOnForcedToolChoice')
  WHEN '{}' THEN json_remove(model_json, '$.optionOverrides')
  ELSE json_remove(model_json, '$.optionOverrides.disableReasoningOnForcedToolChoice')
END
WHERE CASE
  WHEN json_valid(model_json) THEN json_type(model_json, '$.optionOverrides.disableReasoningOnForcedToolChoice') IS NOT NULL
END;
