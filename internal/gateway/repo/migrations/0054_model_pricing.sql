-- All tiers of one model share the dimensions with a price in at least one tier.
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
    WHERE json_type(config_json, '$.models') = 'array'
  ),
  base AS MATERIALIZED (
    SELECT configs.source_id AS upstream_rowid, model.key AS model_index,
      json_extract(model.value, '$.cost') AS cost,
      json_remove(json_extract(model.value, '$.cost'), '$.tiers') AS rates
    FROM configs, json_each(configs.doc, '$.models') AS model
    WHERE json_type(model.value, '$.cost') IS NOT NULL
  ),
  cost_entries (upstream_rowid, model_index, entry_index, service_tier, rates) AS (
    SELECT upstream_rowid, model_index, 0, NULL, rates FROM base
    UNION ALL
    SELECT base.upstream_rowid, base.model_index, tier.id, tier.key, json_patch(base.rates, tier.value)
    FROM base, json_each(base.cost, '$.tiers') AS tier
    -- The trimmed characters are ECMAScript whitespace.
    WHERE lower(trim(tier.key, char(
      9, 10, 11, 12, 13, 32, 160, 5760, 8192, 8193, 8194, 8195, 8196, 8197, 8198, 8199, 8200, 8201, 8202,
      8232, 8233, 8239, 8287, 12288, 65279
    ))) NOT IN ('', 'default', 'standard')
  ),
  dimensions (position, name, first_fallback, second_fallback) AS (
    VALUES
      (1, 'input', NULL, NULL),
      (2, 'input_cache_read', 'input', NULL),
      (3, 'input_cache_write', 'input', NULL),
      (4, 'input_cache_write_1h', 'input_cache_write', 'input'),
      (5, 'input_image', 'input', NULL),
      (6, 'output', NULL, NULL),
      (7, 'output_image', 'output', NULL)
  ),
  cost_rates AS MATERIALIZED (
    SELECT upstream_rowid, model_index, entry_index, service_tier, position, name,
      COALESCE(
        json_extract(rates, '$.' || name),
        json_extract(rates, '$.' || first_fallback),
        json_extract(rates, '$.' || second_fallback)
      ) AS rate
    FROM cost_entries, dimensions
  ),
  completed AS (
    SELECT upstream_rowid, model_index, entry_index, service_tier,
      json_group_object(name, COALESCE(rate, 0) ORDER BY position) AS rates
    FROM (
      SELECT *, count(rate) OVER (PARTITION BY upstream_rowid, model_index, position) AS present
      FROM cost_rates
    )
    WHERE present > 0
    GROUP BY upstream_rowid, model_index, entry_index
  ),
  model_pricing AS MATERIALIZED (
    SELECT upstream_rowid, model_index,
      json_group_array(json(CASE
        WHEN service_tier IS NULL THEN json_object('rates', json(rates))
        ELSE json_object('selector', json_object('serviceTier', service_tier), 'rates', json(rates))
      END) ORDER BY entry_index) AS entries
    FROM completed
    GROUP BY upstream_rowid, model_index
  )
UPDATE upstreams
SET config_json = json_set(configs.doc, '$.models', json((
  SELECT json_group_array(
    json(CASE
      WHEN entries IS NULL THEN json_remove(value, '$.cost')
      ELSE json_set(json_remove(value, '$.cost'), '$.pricing', json_object('entries', json(entries)))
    END) ORDER BY position
  )
  FROM (
    SELECT
      entry.key AS position,
      entry.value,
      (
        SELECT entries FROM model_pricing WHERE upstream_rowid = configs.source_id AND model_index = entry.key
      ) AS entries
    FROM json_each(configs.doc, '$.models') AS entry
  )
)))
FROM configs WHERE configs.source_id = upstreams.rowid;
