UPDATE upstreams
SET flag_overrides = json_set(
  json_remove(flag_overrides, '$."demote-interleaved-system-to-user"'),
  '$."rewrite-mid-conv-system-to-user"',
  json(CASE json_extract(flag_overrides, '$."demote-interleaved-system-to-user"') WHEN 1 THEN 'true' ELSE 'false' END)
)
WHERE CASE
  WHEN json_valid(flag_overrides) THEN json_type(flag_overrides, '$."demote-interleaved-system-to-user"') IS NOT NULL
END;

UPDATE upstreams
SET flag_overrides = json_set(
  json_remove(flag_overrides, '$."demote-developer-to-system"'),
  '$."rewrite-developer-to-system"',
  json(CASE json_extract(flag_overrides, '$."demote-developer-to-system"') WHEN 1 THEN 'true' ELSE 'false' END)
)
WHERE CASE
  WHEN json_valid(flag_overrides) THEN json_type(flag_overrides, '$."demote-developer-to-system"') IS NOT NULL
END;

UPDATE upstreams
SET flag_overrides = json_set(
  json_remove(flag_overrides, '$."promote-system-to-developer"'),
  '$."rewrite-system-to-developer"',
  json(CASE json_extract(flag_overrides, '$."promote-system-to-developer"') WHEN 1 THEN 'true' ELSE 'false' END)
)
WHERE CASE
  WHEN json_valid(flag_overrides) THEN json_type(flag_overrides, '$."promote-system-to-developer"') IS NOT NULL
END;

-- An element that does not change is not parsed, so a string holding JSON stays a string.
UPDATE upstreams
SET config_json = json_set(config_json, '$.models', json((
  SELECT json_group_array(
    CASE
      WHEN json_type(model, '$.flagOverrides."demote-interleaved-system-to-user"') IS NULL THEN model
      ELSE json_set(
        json_remove(model, '$.flagOverrides."demote-interleaved-system-to-user"'),
        '$.flagOverrides."rewrite-mid-conv-system-to-user"',
        json(CASE json_extract(model, '$.flagOverrides."demote-interleaved-system-to-user"') WHEN 1 THEN 'true' ELSE 'false' END)
      )
    END ORDER BY position
  )
  FROM (
    SELECT entry.key AS position, entry.value AS model
    FROM json_each(upstreams.config_json, '$.models') AS entry
  )
)))
WHERE CASE WHEN json_valid(config_json) THEN
  json_type(config_json, '$.models') = 'array' AND EXISTS (
    SELECT 1
    FROM json_each(upstreams.config_json, '$.models') AS entry
    WHERE json_type(entry.value, '$.flagOverrides."demote-interleaved-system-to-user"') IS NOT NULL
  )
END;

UPDATE upstreams
SET config_json = json_set(config_json, '$.models', json((
  SELECT json_group_array(
    CASE
      WHEN json_type(model, '$.flagOverrides."demote-developer-to-system"') IS NULL THEN model
      ELSE json_set(
        json_remove(model, '$.flagOverrides."demote-developer-to-system"'),
        '$.flagOverrides."rewrite-developer-to-system"',
        json(CASE json_extract(model, '$.flagOverrides."demote-developer-to-system"') WHEN 1 THEN 'true' ELSE 'false' END)
      )
    END ORDER BY position
  )
  FROM (
    SELECT entry.key AS position, entry.value AS model
    FROM json_each(upstreams.config_json, '$.models') AS entry
  )
)))
WHERE CASE WHEN json_valid(config_json) THEN
  json_type(config_json, '$.models') = 'array' AND EXISTS (
    SELECT 1
    FROM json_each(upstreams.config_json, '$.models') AS entry
    WHERE json_type(entry.value, '$.flagOverrides."demote-developer-to-system"') IS NOT NULL
  )
END;

UPDATE upstreams
SET config_json = json_set(config_json, '$.models', json((
  SELECT json_group_array(
    CASE
      WHEN json_type(model, '$.flagOverrides."promote-system-to-developer"') IS NULL THEN model
      ELSE json_set(
        json_remove(model, '$.flagOverrides."promote-system-to-developer"'),
        '$.flagOverrides."rewrite-system-to-developer"',
        json(CASE json_extract(model, '$.flagOverrides."promote-system-to-developer"') WHEN 1 THEN 'true' ELSE 'false' END)
      )
    END ORDER BY position
  )
  FROM (
    SELECT entry.key AS position, entry.value AS model
    FROM json_each(upstreams.config_json, '$.models') AS entry
  )
)))
WHERE CASE WHEN json_valid(config_json) THEN
  json_type(config_json, '$.models') = 'array' AND EXISTS (
    SELECT 1
    FROM json_each(upstreams.config_json, '$.models') AS entry
    WHERE json_type(entry.value, '$.flagOverrides."promote-system-to-developer"') IS NOT NULL
  )
END;

-- Cached models refill on demand.
UPDATE upstreams
SET models_cache_json = NULL
WHERE models_cache_json LIKE '%demote-interleaved-system-to-user%'
  OR models_cache_json LIKE '%demote-developer-to-system%'
  OR models_cache_json LIKE '%promote-system-to-developer%';
