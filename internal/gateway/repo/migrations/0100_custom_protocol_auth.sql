WITH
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
    WHERE provider = 'custom' AND (
      json_type(config_json, '$.authStyle') IS NOT NULL
      OR json_type(config_json, '$.apiKey') IS NULL
      OR json_type(config_json, '$.modelsFetch') IS NULL
      OR json_type(config_json, '$.modelsFetch.authStyle') IS NULL
    )
  )
UPDATE upstreams
SET
  config_version = config_version + 1,
  config_json = json_remove(
    json_set(
      configs.doc,
      '$.apiKey', COALESCE(json_extract(configs.doc, '$.apiKey'), ''),
      '$.modelsFetch', json_object(
        'enabled', json(CASE json_type(configs.doc, '$.modelsFetch.enabled') WHEN 'true' THEN 'true' ELSE 'false' END),
        'authStyle', CASE
          WHEN json_extract(configs.doc, '$.modelsFetch.authStyle') IN ('x-api-key', 'anthropic')
            OR json_extract(configs.doc, '$.authStyle') = 'anthropic'
            THEN 'x-api-key'
          ELSE 'bearer'
        END,
        'endpoint', json_extract(configs.doc, '$.modelsFetch.endpoint')
      )
    ),
    '$.authStyle'
  )
FROM configs WHERE configs.source_id = upstreams.rowid;
