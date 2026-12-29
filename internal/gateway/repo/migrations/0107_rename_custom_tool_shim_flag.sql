UPDATE upstreams
SET flag_overrides = json_set(
  json_remove(flag_overrides, '$."openai-responses-custom-tool-shim"'),
  '$."custom-tool-shim"',
  json(CASE json_extract(flag_overrides, '$."openai-responses-custom-tool-shim"') WHEN 1 THEN 'true' ELSE 'false' END)
)
WHERE json_type(flag_overrides, '$."openai-responses-custom-tool-shim"') IS NOT NULL;

UPDATE upstream_manual_models
SET config_json = json_set(
  json_remove(config_json, '$.flagOverrides."openai-responses-custom-tool-shim"'),
  '$.flagOverrides."custom-tool-shim"',
  json(CASE json_extract(config_json, '$.flagOverrides."openai-responses-custom-tool-shim"') WHEN 1 THEN 'true' ELSE 'false' END)
)
WHERE json_type(config_json, '$.flagOverrides."openai-responses-custom-tool-shim"') IS NOT NULL;

UPDATE upstream_models
SET model_json = json_set(model_json, '$.enabledFlags', json((
  SELECT json_group_array(
    CASE flag.value WHEN 'openai-responses-custom-tool-shim' THEN 'custom-tool-shim' ELSE flag.value END
    ORDER BY flag.id
  )
  FROM json_each(json_extract(upstream_models.model_json, '$.enabledFlags')) AS flag
)))
WHERE EXISTS (
  SELECT 1
  FROM json_each(json_extract(upstream_models.model_json, '$.enabledFlags')) AS flag
  WHERE flag.value = 'openai-responses-custom-tool-shim'
);

UPDATE upstream_models
SET model_json = json_set(
  json_remove(model_json, '$.flagOverrides."openai-responses-custom-tool-shim"'),
  '$.flagOverrides."custom-tool-shim"',
  json(CASE json_extract(model_json, '$.flagOverrides."openai-responses-custom-tool-shim"') WHEN 1 THEN 'true' ELSE 'false' END)
)
WHERE json_type(model_json, '$.flagOverrides."openai-responses-custom-tool-shim"') IS NOT NULL;

-- These kinds also need the shim on Chat Completions, where it is on unless overridden.
UPDATE upstream_models
SET model_json = json_insert(model_json, '$.enabledFlags[#]', 'custom-tool-shim')
FROM upstreams
WHERE upstreams.id = upstream_models.upstream_id
  AND upstreams.kind IN ('custom', 'ollama', 'vertex')
  AND NOT EXISTS (
    SELECT 1
    FROM json_each(json_extract(upstream_models.model_json, '$.enabledFlags')) AS flag
    WHERE flag.value = 'custom-tool-shim'
  )
  AND COALESCE(
    CASE upstream_models.source WHEN 'manual' THEN (
      SELECT json_extract(manual.config_json, '$.flagOverrides."custom-tool-shim"')
      FROM upstream_manual_models AS manual
      WHERE manual.upstream_id = upstream_models.upstream_id
        AND manual.public_model_id = upstream_models.model_id
        AND manual.kind = upstream_models.kind
      LIMIT 1
    ) END,
    json_extract(upstreams.flag_overrides, '$."custom-tool-shim"'),
    1
  ) = 1;

-- Copilot models that only speak Chat Completions always need it.
UPDATE upstream_models
SET model_json = json_set(model_json, '$.flagOverrides."custom-tool-shim"', json('true'))
WHERE source = 'auto'
  AND upstream_id IN (SELECT id FROM upstreams WHERE kind = 'copilot')
  AND json_type(model_json, '$.endpoints.openaiChatCompletions') IS NOT NULL
  AND json_type(model_json, '$.endpoints.openaiResponses') IS NULL;

UPDATE upstream_models
SET model_json = json_insert(model_json, '$.enabledFlags[#]', 'custom-tool-shim')
WHERE source = 'auto'
  AND upstream_id IN (SELECT id FROM upstreams WHERE kind = 'copilot')
  AND json_type(model_json, '$.endpoints.openaiChatCompletions') IS NOT NULL
  AND json_type(model_json, '$.endpoints.openaiResponses') IS NULL
  AND NOT EXISTS (
    SELECT 1
    FROM json_each(json_extract(upstream_models.model_json, '$.enabledFlags')) AS flag
    WHERE flag.value = 'custom-tool-shim'
  );
