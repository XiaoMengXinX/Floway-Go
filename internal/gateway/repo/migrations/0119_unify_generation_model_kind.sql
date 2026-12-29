UPDATE upstream_manual_models
SET config_json = json_set(
  config_json, '$.generation', json('{"modalities":{"input":["text","image"],"output":["image"]}}')
)
WHERE kind = 'image' AND CASE
  WHEN json_valid(config_json)
    THEN json_type(config_json, '$.chat') IS NULL AND json_type(config_json, '$.generation') IS NULL
END;

UPDATE upstream_manual_models
SET config_json = json_set(json_remove(config_json, '$.chat'), '$.generation', json(config_json -> '$.chat'))
WHERE CASE WHEN json_valid(config_json) THEN json_type(config_json, '$.chat') = 'object' END;

UPDATE upstream_manual_models
SET
  kind = 'generation',
  config_json = CASE
    WHEN json_valid(config_json) AND json_extract(config_json, '$.kind') IN ('chat', 'image')
      THEN json_set(config_json, '$.kind', 'generation')
    ELSE config_json
  END
WHERE kind IN ('chat', 'image')
  OR CASE WHEN json_valid(config_json) THEN json_extract(config_json, '$.kind') IN ('chat', 'image') END;

-- The chat entry of a model wins over its image entry.
DELETE FROM upstream_models
WHERE kind = 'image' AND EXISTS (
  SELECT 1
  FROM upstream_models AS chat
  WHERE chat.upstream_id = upstream_models.upstream_id
    AND chat.model_id = upstream_models.model_id
    AND chat.kind = 'chat'
);

UPDATE upstream_models
SET model_json = json_set(
  model_json, '$.generation', json('{"modalities":{"input":["text","image"],"output":["image"]}}')
)
WHERE kind = 'image' AND CASE
  WHEN json_valid(model_json)
    THEN json_type(model_json, '$.chat') IS NULL AND json_type(model_json, '$.generation') IS NULL
END;

UPDATE upstream_models
SET model_json = json_set(json_remove(model_json, '$.chat'), '$.generation', json(model_json -> '$.chat'))
WHERE CASE WHEN json_valid(model_json) THEN json_type(model_json, '$.chat') = 'object' END;

UPDATE upstream_models
SET
  kind = 'generation',
  model_json = CASE
    WHEN json_valid(model_json) THEN json_set(model_json, '$.kind', 'generation')
    ELSE model_json
  END
WHERE kind IN ('chat', 'image');

UPDATE model_aliases
SET announced_metadata_json = json_set(json_remove(announced_metadata_json, '$.chat'), '$.generation', json(announced_metadata_json -> '$.chat'))
WHERE CASE WHEN json_valid(announced_metadata_json) THEN json_type(announced_metadata_json, '$.chat') = 'object' END;

UPDATE model_aliases SET kind = 'generation' WHERE kind IN ('chat', 'image');
