UPDATE upstreams
SET option_overrides = json_remove(option_overrides, '$.streamItemSerialization')
WHERE CASE
  WHEN json_valid(option_overrides) THEN json_type(option_overrides, '$.streamItemSerialization') IS NOT NULL
END;

UPDATE upstream_manual_models
SET config_json = CASE json_remove(config_json -> '$.optionOverrides', '$.streamItemSerialization')
  WHEN '{}' THEN json_remove(config_json, '$.optionOverrides')
  ELSE json_remove(config_json, '$.optionOverrides.streamItemSerialization')
END
WHERE CASE
  WHEN json_valid(config_json) THEN json_type(config_json, '$.optionOverrides.streamItemSerialization') IS NOT NULL
END;

UPDATE upstream_models
SET model_json = json_remove(model_json, '$.options.streamItemSerialization')
WHERE CASE
  WHEN json_valid(model_json) THEN json_type(model_json, '$.options.streamItemSerialization') IS NOT NULL
END;

UPDATE upstream_models
SET model_json = CASE json_remove(model_json -> '$.optionOverrides', '$.streamItemSerialization')
  WHEN '{}' THEN json_remove(model_json, '$.optionOverrides')
  ELSE json_remove(model_json, '$.optionOverrides.streamItemSerialization')
END
WHERE CASE
  WHEN json_valid(model_json) THEN json_type(model_json, '$.optionOverrides.streamItemSerialization') IS NOT NULL
END;
