UPDATE upstreams
SET flag_overrides = json_remove(flag_overrides, '$."vendor-kimi"')
WHERE CASE WHEN json_valid(flag_overrides) THEN json_type(flag_overrides, '$."vendor-kimi"') IS NOT NULL END;

UPDATE upstream_manual_models
SET config_json = json_remove(config_json, '$.flagOverrides."vendor-kimi"')
WHERE CASE
  WHEN json_valid(config_json) THEN json_type(config_json, '$.flagOverrides."vendor-kimi"') IS NOT NULL
END;

UPDATE upstream_models
SET model_json = json_set(model_json, '$.enabledFlags', json((
  SELECT json_group_array(flag.value ORDER BY flag.key)
  FROM json_each(upstream_models.model_json, '$.enabledFlags') AS flag
  WHERE flag.value <> 'vendor-kimi'
)))
WHERE CASE WHEN json_valid(model_json) THEN
  json_type(model_json, '$.enabledFlags') = 'array' AND EXISTS (
    SELECT 1
    FROM json_each(upstream_models.model_json, '$.enabledFlags') AS flag
    WHERE flag.value = 'vendor-kimi'
  )
END;

UPDATE upstream_models
SET model_json = json_remove(model_json, '$.flagOverrides."vendor-kimi"')
WHERE CASE
  WHEN json_valid(model_json) THEN json_type(model_json, '$.flagOverrides."vendor-kimi"') IS NOT NULL
END;
