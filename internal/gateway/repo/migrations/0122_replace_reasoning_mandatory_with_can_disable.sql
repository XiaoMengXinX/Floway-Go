-- A supported effort of "none" becomes the can_disable capability, and reasoning blocks that no longer
-- describe any control are dropped.
UPDATE upstream_manual_models
SET config_json = json_remove(config_json, '$.generation.reasoning.mandatory')
WHERE CASE WHEN json_valid(config_json) THEN json_type(config_json, '$.generation.reasoning.mandatory') IS NOT NULL END;

UPDATE upstream_manual_models
SET config_json = json_set(
  config_json,
  '$.generation.reasoning.can_disable', json('true'),
  '$.generation.reasoning.effort.supported', json((
    SELECT json_group_array(effort.value ORDER BY effort.key)
    FROM json_each(upstream_manual_models.config_json, '$.generation.reasoning.effort.supported') AS effort
    WHERE lower(effort.value) <> 'none'
  ))
)
WHERE CASE WHEN json_valid(config_json) THEN
  json_type(config_json, '$.generation.reasoning.effort.supported') = 'array' AND EXISTS (
    SELECT 1
    FROM json_each(upstream_manual_models.config_json, '$.generation.reasoning.effort.supported') AS effort
    WHERE lower(effort.value) = 'none'
  )
END;

UPDATE upstream_manual_models
SET config_json = CASE json_array_length(config_json, '$.generation.reasoning.effort.supported')
  WHEN 0 THEN json_remove(config_json, '$.generation.reasoning.effort')
  ELSE json_set(
    config_json, '$.generation.reasoning.effort.default', json_extract(config_json, '$.generation.reasoning.effort.supported[0]')
  )
END
WHERE CASE WHEN json_valid(config_json) THEN
  json_type(config_json, '$.generation.reasoning.effort.supported') = 'array' AND (
    json_array_length(config_json, '$.generation.reasoning.effort.supported') = 0
    OR lower(json_extract(config_json, '$.generation.reasoning.effort.default')) = 'none'
  )
END;

UPDATE upstream_manual_models
SET config_json = json_remove(config_json, '$.generation.reasoning')
WHERE CASE WHEN json_valid(config_json) THEN
  json_type(config_json, '$.generation.reasoning') = 'object'
  AND json_type(config_json, '$.generation.reasoning.effort') IS NULL
  AND json_type(config_json, '$.generation.reasoning.budget_tokens') IS NULL
  AND json_type(config_json, '$.generation.reasoning.adaptive') IS NULL
END;

UPDATE upstream_manual_models
SET config_json = json_remove(config_json, '$.generation')
WHERE CASE WHEN json_valid(config_json) THEN json_extract(config_json, '$.generation') = '{}' END;

UPDATE upstream_models
SET model_json = json_remove(model_json, '$.generation.reasoning.mandatory')
WHERE CASE WHEN json_valid(model_json) THEN json_type(model_json, '$.generation.reasoning.mandatory') IS NOT NULL END;

UPDATE upstream_models
SET model_json = json_set(
  model_json,
  '$.generation.reasoning.can_disable', json('true'),
  '$.generation.reasoning.effort.supported', json((
    SELECT json_group_array(effort.value ORDER BY effort.key)
    FROM json_each(upstream_models.model_json, '$.generation.reasoning.effort.supported') AS effort
    WHERE lower(effort.value) <> 'none'
  ))
)
WHERE CASE WHEN json_valid(model_json) THEN
  json_type(model_json, '$.generation.reasoning.effort.supported') = 'array' AND EXISTS (
    SELECT 1
    FROM json_each(upstream_models.model_json, '$.generation.reasoning.effort.supported') AS effort
    WHERE lower(effort.value) = 'none'
  )
END;

UPDATE upstream_models
SET model_json = CASE json_array_length(model_json, '$.generation.reasoning.effort.supported')
  WHEN 0 THEN json_remove(model_json, '$.generation.reasoning.effort')
  ELSE json_set(
    model_json, '$.generation.reasoning.effort.default', json_extract(model_json, '$.generation.reasoning.effort.supported[0]')
  )
END
WHERE CASE WHEN json_valid(model_json) THEN
  json_type(model_json, '$.generation.reasoning.effort.supported') = 'array' AND (
    json_array_length(model_json, '$.generation.reasoning.effort.supported') = 0
    OR lower(json_extract(model_json, '$.generation.reasoning.effort.default')) = 'none'
  )
END;

UPDATE upstream_models
SET model_json = json_remove(model_json, '$.generation.reasoning')
WHERE CASE WHEN json_valid(model_json) THEN
  json_type(model_json, '$.generation.reasoning') = 'object'
  AND json_type(model_json, '$.generation.reasoning.effort') IS NULL
  AND json_type(model_json, '$.generation.reasoning.budget_tokens') IS NULL
  AND json_type(model_json, '$.generation.reasoning.adaptive') IS NULL
END;

UPDATE upstream_models
SET model_json = json_remove(model_json, '$.generation')
WHERE CASE WHEN json_valid(model_json) THEN json_extract(model_json, '$.generation') = '{}' END;

UPDATE model_aliases
SET announced_metadata_json = json_remove(announced_metadata_json, '$.generation.reasoning.mandatory')
WHERE CASE WHEN json_valid(announced_metadata_json) THEN json_type(announced_metadata_json, '$.generation.reasoning.mandatory') IS NOT NULL END;

UPDATE model_aliases
SET announced_metadata_json = json_set(
  announced_metadata_json,
  '$.generation.reasoning.can_disable', json('true'),
  '$.generation.reasoning.effort.supported', json((
    SELECT json_group_array(effort.value ORDER BY effort.key)
    FROM json_each(model_aliases.announced_metadata_json, '$.generation.reasoning.effort.supported') AS effort
    WHERE lower(effort.value) <> 'none'
  ))
)
WHERE CASE WHEN json_valid(announced_metadata_json) THEN
  json_type(announced_metadata_json, '$.generation.reasoning.effort.supported') = 'array' AND EXISTS (
    SELECT 1
    FROM json_each(model_aliases.announced_metadata_json, '$.generation.reasoning.effort.supported') AS effort
    WHERE lower(effort.value) = 'none'
  )
END;

UPDATE model_aliases
SET announced_metadata_json = CASE json_array_length(announced_metadata_json, '$.generation.reasoning.effort.supported')
  WHEN 0 THEN json_remove(announced_metadata_json, '$.generation.reasoning.effort')
  ELSE json_set(
    announced_metadata_json, '$.generation.reasoning.effort.default', json_extract(announced_metadata_json, '$.generation.reasoning.effort.supported[0]')
  )
END
WHERE CASE WHEN json_valid(announced_metadata_json) THEN
  json_type(announced_metadata_json, '$.generation.reasoning.effort.supported') = 'array' AND (
    json_array_length(announced_metadata_json, '$.generation.reasoning.effort.supported') = 0
    OR lower(json_extract(announced_metadata_json, '$.generation.reasoning.effort.default')) = 'none'
  )
END;

UPDATE model_aliases
SET announced_metadata_json = json_remove(announced_metadata_json, '$.generation.reasoning')
WHERE CASE WHEN json_valid(announced_metadata_json) THEN
  json_type(announced_metadata_json, '$.generation.reasoning') = 'object'
  AND json_type(announced_metadata_json, '$.generation.reasoning.effort') IS NULL
  AND json_type(announced_metadata_json, '$.generation.reasoning.budget_tokens') IS NULL
  AND json_type(announced_metadata_json, '$.generation.reasoning.adaptive') IS NULL
END;

UPDATE model_aliases
SET announced_metadata_json = json_remove(announced_metadata_json, '$.generation')
WHERE CASE WHEN json_valid(announced_metadata_json) THEN json_extract(announced_metadata_json, '$.generation') = '{}' END;
