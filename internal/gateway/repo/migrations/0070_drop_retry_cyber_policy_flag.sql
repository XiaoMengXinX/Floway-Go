UPDATE upstreams
SET flag_overrides = json_remove(flag_overrides, '$."retry-cyber-policy"')
WHERE CASE
  WHEN json_valid(flag_overrides) THEN json_type(flag_overrides, '$."retry-cyber-policy"') IS NOT NULL
END;

UPDATE upstreams
SET config_json = json_set(config_json, '$.models', json((
  SELECT json_group_array(
    -- An element that does not change is not parsed, so a string holding JSON stays a string.
    CASE
      WHEN json_type(model.value, '$.flagOverrides."retry-cyber-policy"') IS NULL THEN model.value
      ELSE json_remove(model.value, '$.flagOverrides."retry-cyber-policy"')
    END ORDER BY model.key
  )
  FROM json_each(upstreams.config_json, '$.models') AS model
)))
WHERE CASE WHEN json_valid(config_json) THEN
  json_type(config_json, '$.models') = 'array' AND EXISTS (
    SELECT 1
    FROM json_each(upstreams.config_json, '$.models') AS model
    WHERE json_type(model.value, '$.flagOverrides."retry-cyber-policy"') IS NOT NULL
  )
END;
