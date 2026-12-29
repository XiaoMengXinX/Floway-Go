WITH
  capabilities (path, name) AS (
    VALUES
      ('/chat/completions', 'chatCompletions'),
      ('/v1/chat/completions', 'chatCompletions'),
      ('/responses', 'responses'),
      ('/v1/responses', 'responses'),
      ('/messages', 'messages'),
      ('/v1/messages', 'messages'),
      ('/embeddings', 'embeddings'),
      ('/v1/embeddings', 'embeddings'),
      ('/images/generations', 'imagesGenerations'),
      ('/v1/images/generations', 'imagesGenerations'),
      ('/images/edits', 'imagesEdits'),
      ('/v1/images/edits', 'imagesEdits')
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
    WHERE provider IN ('azure', 'custom')
      AND json_type(config_json, '$.models') = 'array'
      AND json_array_length(config_json, '$.models') > 0
  )
UPDATE upstreams
SET config_json = json_set(configs.doc, '$.models', json((
  SELECT json_group_array(
    json(json_set(
      json_remove(model.value, '$.supportedEndpoints'),
      '$.endpoints', json((
        SELECT json_group_object(name, json('{}') ORDER BY position)
        FROM (
          SELECT capabilities.name, min(endpoint.id) AS position
          FROM json_each(json_extract(model.value, '$.supportedEndpoints')) AS endpoint
          JOIN capabilities ON capabilities.path = endpoint.value
          GROUP BY capabilities.name
        )
      ))
    )) ORDER BY model.key
  )
  FROM json_each(configs.doc, '$.models') AS model
)))
FROM configs WHERE configs.source_id = upstreams.rowid;

WITH
  capabilities (path, name) AS (
    VALUES
      ('/chat/completions', 'chatCompletions'),
      ('/v1/chat/completions', 'chatCompletions'),
      ('/responses', 'responses'),
      ('/v1/responses', 'responses'),
      ('/messages', 'messages'),
      ('/v1/messages', 'messages')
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
    WHERE provider = 'custom' AND json_type(config_json, '$.supportedEndpoints') = 'array'
  )
UPDATE upstreams
SET config_json = json_set(json_remove(configs.doc, '$.supportedEndpoints'), '$.endpoints', json((
  SELECT json_group_object(name, json('{}') ORDER BY position)
  FROM (
    SELECT capabilities.name, min(endpoint.key) AS position
    FROM json_each(configs.doc, '$.supportedEndpoints') AS endpoint
    JOIN capabilities ON capabilities.path = endpoint.value
    GROUP BY capabilities.name
  )
)))
FROM configs WHERE configs.source_id = upstreams.rowid;
