WITH renamed_endpoints (old, new) AS (
  VALUES
    ('chatCompletions', 'openaiChatCompletions'),
    ('responses', 'openaiResponses'),
    ('messages', 'anthropicMessages'),
    ('completions', 'openaiCompletions'),
    ('embeddings', 'openaiEmbeddings'),
    ('imagesGenerations', 'openaiImagesGenerations'),
    ('imagesEdits', 'openaiImagesEdits'),
    ('audioTranscriptions', 'openaiAudioTranscriptions')
),
  -- Read hexadecimal integers from JSONB before SQLite 3.54 renders them as 9.0e999.
  configs AS MATERIALIZED (
    SELECT rowid AS source_id, CASE WHEN instr(lower(config_json), '0x') THEN (
      WITH RECURSIVE
        fields AS (
          SELECT id, type, fullkey, row_number() OVER (PARTITION BY parent, key ORDER BY id) AS occurrence,
            lower(CAST(substr(jsonb(json), id + 1,
              lead(id, 1, length(jsonb(json))) OVER (ORDER BY id) - id) AS TEXT)) AS raw
          FROM jsonb_tree(config_json)
        ),
        tokens AS (
          SELECT id, fullkey, ltrim(substr(raw, length(rtrim(raw, '0123456789abcdef')) + 1), '0') AS digits,
            substr(rtrim(raw, '0123456789abcdef'), -3) AS prefix
          FROM fields WHERE type = 'integer' AND occurrence = 1
        ),
        numbers (id, path, rest, sign, value) AS (
          SELECT id, fullkey, CASE WHEN length(digits) = 16 THEN '' ELSE digits END, CASE WHEN prefix = '-0x' THEN -1 ELSE 1 END, CASE WHEN length(digits) = 16 THEN CAST(json('0x' || digits) AS REAL) ELSE 0.0 END
          FROM tokens WHERE substr(prefix, -2) = '0x'
            AND (length(digits) > 16 OR (length(digits) = 16 AND digits >= '8000000000000000'))
          UNION ALL
          SELECT id, path, substr(rest, 2), sign, value * 16 + (instr('0123456789abcdef', substr(rest, 1, 1)) - 1)
          FROM numbers WHERE rest <> ''
        ),
        replacements AS (
          SELECT row_number() OVER (ORDER BY id) AS n, path, printf('%!.17g', sign * value) AS decimal
          FROM numbers WHERE rest = '' AND value <= 1.7976931348623157e308
        ),
        docs (step, doc) AS (
          SELECT 0, jsonb(config_json)
          UNION ALL
          SELECT n, jsonb_set(doc, path, json(decimal))
          FROM docs JOIN replacements ON n = step + 1
        )
      SELECT doc FROM docs ORDER BY step DESC LIMIT 1
    ) ELSE config_json END AS doc
    FROM upstreams
    WHERE json_type(config_json, '$.models') = 'array' AND json_array_length(config_json, '$.models') > 0
  )
UPDATE upstreams
SET config_json = json_set(configs.doc, '$.models', json((
  SELECT json_group_array(
    json(CASE
      WHEN json_type(model, '$.endpoints') = 'object' THEN json_set(
        json_remove(model, '$.endpoints'),
        '$.endpoints', json((
          SELECT json_group_object(
            COALESCE((SELECT new FROM renamed_endpoints WHERE old = endpoint.key), endpoint.key),
            json(endpoint.value) ORDER BY endpoint.id
          )
          FROM json_each(model, '$.endpoints') AS endpoint
        ))
      )
      ELSE model
    END) ORDER BY position
  )
  FROM (
    SELECT entry.key AS position, entry.value AS model
    FROM json_each(configs.doc, '$.models') AS entry
  )
)))
FROM configs WHERE configs.source_id = upstreams.rowid;

WITH renamed_endpoints (old, new) AS (
  VALUES
    ('chatCompletions', 'openaiChatCompletions'),
    ('responses', 'openaiResponses'),
    ('messages', 'anthropicMessages'),
    ('completions', 'openaiCompletions'),
    ('embeddings', 'openaiEmbeddings'),
    ('imagesGenerations', 'openaiImagesGenerations'),
    ('imagesEdits', 'openaiImagesEdits'),
    ('audioTranscriptions', 'openaiAudioTranscriptions')
),
  -- Read hexadecimal integers from JSONB before SQLite 3.54 renders them as 9.0e999.
  configs AS MATERIALIZED (
    SELECT rowid AS source_id, CASE WHEN instr(lower(config_json), '0x') THEN (
      WITH RECURSIVE
        fields AS (
          SELECT id, type, fullkey, row_number() OVER (PARTITION BY parent, key ORDER BY id) AS occurrence,
            lower(CAST(substr(jsonb(json), id + 1,
              lead(id, 1, length(jsonb(json))) OVER (ORDER BY id) - id) AS TEXT)) AS raw
          FROM jsonb_tree(config_json)
        ),
        tokens AS (
          SELECT id, fullkey, ltrim(substr(raw, length(rtrim(raw, '0123456789abcdef')) + 1), '0') AS digits,
            substr(rtrim(raw, '0123456789abcdef'), -3) AS prefix
          FROM fields WHERE type = 'integer' AND occurrence = 1
        ),
        numbers (id, path, rest, sign, value) AS (
          SELECT id, fullkey, CASE WHEN length(digits) = 16 THEN '' ELSE digits END, CASE WHEN prefix = '-0x' THEN -1 ELSE 1 END, CASE WHEN length(digits) = 16 THEN CAST(json('0x' || digits) AS REAL) ELSE 0.0 END
          FROM tokens WHERE substr(prefix, -2) = '0x'
            AND (length(digits) > 16 OR (length(digits) = 16 AND digits >= '8000000000000000'))
          UNION ALL
          SELECT id, path, substr(rest, 2), sign, value * 16 + (instr('0123456789abcdef', substr(rest, 1, 1)) - 1)
          FROM numbers WHERE rest <> ''
        ),
        replacements AS (
          SELECT row_number() OVER (ORDER BY id) AS n, path, printf('%!.17g', sign * value) AS decimal
          FROM numbers WHERE rest = '' AND value <= 1.7976931348623157e308
        ),
        docs (step, doc) AS (
          SELECT 0, jsonb(config_json)
          UNION ALL
          SELECT n, jsonb_set(doc, path, json(decimal))
          FROM docs JOIN replacements ON n = step + 1
        )
      SELECT doc FROM docs ORDER BY step DESC LIMIT 1
    ) ELSE config_json END AS doc
    FROM upstreams
    WHERE json_type(config_json, '$.endpoints') = 'object'
  )
UPDATE upstreams
SET config_json = json_set(
  json_remove(configs.doc, '$.endpoints'),
  '$.endpoints', json((
    SELECT json_group_object(
      COALESCE((SELECT new FROM renamed_endpoints WHERE old = endpoint.key), endpoint.key),
      json(endpoint.value) ORDER BY endpoint.id
    )
    FROM json_each(configs.doc, '$.endpoints') AS endpoint
  ))
)
FROM configs WHERE configs.source_id = upstreams.rowid;

WITH renamed_flags (old, new) AS (
  VALUES
    ('messages-web-search-shim', 'anthropic-messages-web-search-shim'),
    ('responses-web-search-shim', 'openai-responses-web-search-shim'),
    ('responses-image-generation-shim', 'openai-responses-image-generation-shim'),
    ('responses-compact-shim', 'openai-responses-compact-shim')
)
UPDATE upstreams
SET flag_overrides = (
  SELECT json_group_object(
    COALESCE((SELECT new FROM renamed_flags WHERE old = flag.key), flag.key),
    json(CASE flag.type WHEN 'true' THEN 'true' WHEN 'false' THEN 'false' ELSE flag.value END) ORDER BY flag.id
  )
  FROM json_each(upstreams.flag_overrides) AS flag
)
WHERE CASE WHEN json_valid(flag_overrides) THEN json_type(flag_overrides) = 'object' END;

WITH renamed_flags (old, new) AS (
  VALUES
    ('messages-web-search-shim', 'anthropic-messages-web-search-shim'),
    ('responses-web-search-shim', 'openai-responses-web-search-shim'),
    ('responses-image-generation-shim', 'openai-responses-image-generation-shim'),
    ('responses-compact-shim', 'openai-responses-compact-shim')
)
UPDATE upstreams
SET config_json = json_set(config_json, '$.models', json((
  SELECT json_group_array(
    json(CASE
      WHEN json_type(model, '$.flagOverrides') = 'object' THEN json_set(
        json_remove(model, '$.flagOverrides'),
        '$.flagOverrides', json((
          SELECT json_group_object(
            COALESCE((SELECT new FROM renamed_flags WHERE old = flag.key), flag.key),
            json(CASE flag.type WHEN 'true' THEN 'true' WHEN 'false' THEN 'false' ELSE flag.value END)
            ORDER BY flag.id
          )
          FROM json_each(model, '$.flagOverrides') AS flag
        ))
      )
      ELSE model
    END) ORDER BY position
  )
  FROM (
    SELECT entry.key AS position, entry.value AS model
    FROM json_each(upstreams.config_json, '$.models') AS entry
  )
)))
WHERE json_type(config_json, '$.models') = 'array' AND json_array_length(config_json, '$.models') > 0;
