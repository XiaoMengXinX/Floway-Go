UPDATE upstreams
SET flag_overrides = json_set(
  json_remove(flag_overrides, '$."deepseek-reasoning-dialect"'), '$."vendor-deepseek"', json('true')
)
WHERE CASE WHEN json_valid(flag_overrides) THEN json_extract(flag_overrides, '$."deepseek-reasoning-dialect"') = 1 END;

-- Also drops a second member of the same name that the enabled one left behind.
UPDATE upstreams
SET flag_overrides = json_remove(flag_overrides, '$."deepseek-reasoning-dialect"')
WHERE CASE
  WHEN json_valid(flag_overrides) THEN json_extract(flag_overrides, '$."deepseek-reasoning-dialect"') IS NOT NULL
END;

-- An element that does not change is not parsed, so a string holding JSON stays a string.
UPDATE upstreams
SET config_json = json_set(config_json, '$.deployments', json((
  SELECT json_group_array(
    CASE
      WHEN json_extract(value, '$.flagOverrides.values."deepseek-reasoning-dialect"') IS NULL THEN value
      WHEN json_extract(value, '$.flagOverrides.values."deepseek-reasoning-dialect"') = 1 THEN json_set(
        json_remove(value, '$.flagOverrides.values."deepseek-reasoning-dialect"'), '$.flagOverrides.values."vendor-deepseek"', json('true')
      )
      ELSE json_remove(value, '$.flagOverrides.values."deepseek-reasoning-dialect"')
    END ORDER BY id
  )
  FROM json_each(json_extract(upstreams.config_json, '$.deployments'))
)))
WHERE provider = 'azure' AND EXISTS (
  SELECT 1
  FROM json_each(CASE WHEN json_valid(config_json) THEN json_extract(config_json, '$.deployments') END)
  WHERE json_extract(value, '$.flagOverrides.values."deepseek-reasoning-dialect"') IS NOT NULL
);
