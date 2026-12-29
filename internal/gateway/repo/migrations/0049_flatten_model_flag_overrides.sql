UPDATE upstreams
SET config_json = json_set(config_json, '$.models', json((
  SELECT json_group_array(
    -- An element that does not change is not parsed, so a string holding JSON stays a string.
    CASE json_extract(model.value, '$.flagOverrides.enabled')
      WHEN 1 THEN json_set(model.value, '$.flagOverrides', json_extract(model.value, '$.flagOverrides.values'))
      WHEN 0 THEN json_remove(model.value, '$.flagOverrides')
      ELSE model.value
    END ORDER BY model.key
  )
  FROM json_each(upstreams.config_json, '$.models') AS model
)))
WHERE CASE WHEN json_valid(config_json) THEN
  json_type(config_json, '$.models') = 'array' AND EXISTS (
    SELECT 1
    FROM json_each(upstreams.config_json, '$.models') AS model
    WHERE json_type(model.value, '$.flagOverrides.enabled') IS NOT NULL
  )
END;
