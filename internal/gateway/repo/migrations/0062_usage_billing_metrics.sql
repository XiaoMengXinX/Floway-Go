CREATE TABLE usage_new (
  key_id TEXT NOT NULL,
  model TEXT NOT NULL,
  upstream TEXT,
  model_key TEXT NOT NULL,
  hour TEXT NOT NULL,
  pricing_selector TEXT NOT NULL DEFAULT '{}'
    CHECK (json_valid(pricing_selector) AND json_type(pricing_selector) = 'object'),
  metric TEXT NOT NULL CHECK (length(metric) > 0),
  quantity TEXT NOT NULL CHECK (length(quantity) > 0),
  unit_price TEXT
);

-- Find the shortest decimal that reads back as the stored price.
WITH RECURSIVE
  precisions (digits) AS (
    SELECT 1 UNION ALL SELECT digits + 1 FROM precisions WHERE digits < 17
  ),
  usage_prices AS MATERIALIZED (
    SELECT price, (
      SELECT printf('%!.*g', digits, price)
      FROM precisions
      WHERE CAST(printf('%!.*g', digits, price) AS REAL) = price
      ORDER BY digits LIMIT 1
    ) AS decimal
    FROM (SELECT DISTINCT unit_price AS price FROM usage WHERE unit_price IS NOT NULL)
  ),
  split AS (
    SELECT price, substr(decimal, 1, instr(lower(decimal) || 'e', 'e') - 1) AS significand,
      CAST(substr(decimal, instr(lower(decimal) || 'e', 'e') + 1) AS INTEGER) AS exponent
    FROM usage_prices
  ),
  shifted_decimals AS (
    SELECT price, rtrim(replace(significand, '.', ''), '0') AS digits,
      instr(significand || '.', '.') - 1 + exponent - 6 AS point
    FROM split
  )
INSERT INTO usage_new
SELECT key_id, model, upstream, model_key, hour, pricing_selector,
  CASE WHEN dimension IN (
    'input', 'input_cache_read', 'input_cache_write', 'input_cache_write_1h', 'input_image', 'output', 'output_image'
  ) THEN dimension || '_tokens' END,
  CASE WHEN typeof(tokens) = 'integer' AND tokens >= 0 THEN CAST(tokens AS TEXT) ELSE json('invalid quantity') END,
  CASE
    WHEN unit_price IS NULL THEN NULL
    WHEN typeof(unit_price) NOT IN ('integer', 'real') OR unit_price < 0 OR unit_price > 1.7976931348623157e308
      THEN json('invalid price')
    ELSE (
      -- printf writes a zero even at width zero, including both boundaries of the digits.
      SELECT CASE
        WHEN digits = '' THEN '0'
        WHEN point <= 0 THEN '0.' || printf('%0*d', -point, 0) || digits
        WHEN point < length(digits) THEN substr(digits, 1, point) || '.' || substr(digits, point + 1)
        ELSE digits || printf('%0*d', point - length(digits), 0)
      END
      FROM shifted_decimals WHERE price = usage.unit_price
    )
  END
FROM usage;

DROP TABLE usage;
ALTER TABLE usage_new RENAME TO usage;

CREATE UNIQUE INDEX idx_usage_metric_identity
  ON usage (key_id, model, COALESCE(upstream, ''), model_key, hour, pricing_selector, metric);
CREATE INDEX idx_usage_metric_hour ON usage (hour);

-- Each key selects the first matching rate, even when it occurs more than once.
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
  per_token_prices AS MATERIALIZED (
    SELECT configs.source_id AS upstream_rowid, model.key AS model_index, entry.id AS entry_index,
      rate.id AS position, rate.key AS dimension,
      (
        WITH model_rates AS MATERIALIZED (
          SELECT
            CASE
              WHEN rate.type NOT IN ('integer', 'real') THEN json('invalid rate')
              WHEN instr(lower(CAST(rate.json AS TEXT)), '0x') > 0 THEN (
                -- JSONB stores the original hexadecimal spelling. The next id bounds the
                -- token independently of the encoded length of an escaped object key.
                WITH RECURSIVE
                  fields AS (
                    SELECT id, key, substr(jsonb(json), id + 1,
                      lead(id, 1, length(jsonb(json))) OVER (ORDER BY id) - id) AS field
                    FROM jsonb_each(rate.json)
                  ),
                  tokens AS (
                    SELECT id, ltrim(substr(raw, length(rtrim(raw, '0123456789abcdef')) + 1), '0') AS digits,
                      substr(rtrim(raw, '0123456789abcdef'), -3) AS prefix
                    FROM (SELECT id, lower(CAST(field AS TEXT)) AS raw FROM fields WHERE key = rate.key)
                  ),
                  numbers (id, rest, value) AS (
                    SELECT id, CASE WHEN length(digits) = 16 THEN '' ELSE digits END, CASE WHEN length(digits) = 16 THEN CAST(json('0x' || digits) AS REAL) ELSE 0.0 END FROM tokens
                    WHERE substr(prefix, -2) = '0x' AND prefix <> '-0x'
                      AND (length(digits) > 16 OR (length(digits) = 16 AND digits >= '8000000000000000'))
                    UNION ALL
                    SELECT id, substr(rest, 2), value * 16 + (instr('0123456789abcdef', substr(rest, 1, 1)) - 1)
                    FROM numbers WHERE rest <> ''
                  ),
                  decoded AS (SELECT id, value FROM numbers WHERE rest = '')
                SELECT CASE
                  WHEN COALESCE((SELECT value FROM decoded WHERE id = rate.id), rate.value)
                    NOT BETWEEN 0 AND 1.7976931348623157e308 THEN json('invalid rate')
                  WHEN (rate.key = '$' OR (rate.json -> rate.key) = (rate.json -> rate.fullkey))
                    AND first.value IS NOT NULL THEN printf('%!.17g', first.value)
                  ELSE rate.json -> rate.key
                END
                FROM (SELECT min(id) AS id FROM tokens) LEFT JOIN decoded AS first USING (id)
              )
              WHEN rate.value < 0 OR rate.value > 1.7976931348623157e308 THEN json('invalid rate')
              ELSE rate.json -> rate.key
            END AS decimal
        ),
        split AS (
          SELECT *, ltrim(substr(decimal, 1, instr(lower(decimal) || 'e', 'e') - 1), '-') AS significand,
            CAST(substr(decimal, instr(lower(decimal) || 'e', 'e') + 1) AS INTEGER) AS exponent
          FROM model_rates
        ),
        shifted_decimals AS (
          SELECT *, rtrim(replace(significand, '.', ''), '0') AS digits,
            instr(significand || '.', '.') - 1 + exponent - 6 AS point
          FROM split
        )
        SELECT
          CASE WHEN length(decimal) > 512 OR abs(exponent) > 400
            OR length(ltrim(digits, '0')) > 100 OR point > 400 OR length(digits) - point > 400
            OR CASE
              WHEN point <= 0 THEN length(digits) - point + 2
              WHEN point < length(digits) THEN length(digits) + 1
              ELSE point
            END > 512 THEN json('invalid rate')
          ELSE CASE WHEN substr(decimal, 1, 1) = '-' AND digits <> '' THEN '-' ELSE '' END || CASE
            WHEN digits = '' THEN '0'
            WHEN point <= 0 THEN '0.' || printf('%0*d', -point, 0) || digits
            WHEN point < length(digits) THEN substr(digits, 1, point) || '.' || substr(digits, point + 1)
            ELSE digits || printf('%0*d', point - length(digits), 0)
          END END
        FROM shifted_decimals
      ) AS price
    FROM configs,
      jsonb_each(configs.doc, '$.models') AS model,
      jsonb_each(jsonb_extract(model.value, '$.pricing.entries')) AS entry,
      jsonb_each(jsonb_extract(entry.value, '$.rates')) AS rate
  )
UPDATE upstreams
SET config_json = json_set(configs.doc, '$.models', json((
  SELECT json_group_array(
    json(CASE
      WHEN json_type(model, '$.pricing') IS NULL THEN model
      ELSE json_set(model, '$.pricing', json_object('entries', json((
        SELECT json_group_array(
          json(json_set(
            entry.value,
            '$.rates', json((
              SELECT json_group_object(dimension || '_tokens', price ORDER BY position)
              FROM per_token_prices
              WHERE upstream_rowid = configs.source_id
                AND model_index = models.position
                AND entry_index = entry.id
                AND dimension IN (
                  'input', 'input_cache_read', 'input_cache_write', 'input_cache_write_1h', 'input_image',
                  'output', 'output_image'
                )
            ))
          )) ORDER BY entry.id
        )
        FROM jsonb_each(jsonb_extract(model, '$.pricing.entries')) AS entry
      ))))
    END) ORDER BY position
  )
  FROM (
    SELECT item.key AS position, item.value AS model
    FROM jsonb_each(configs.doc, '$.models') AS item
  ) AS models
)))
FROM configs WHERE configs.source_id = upstreams.rowid;

DELETE FROM models_cache;
