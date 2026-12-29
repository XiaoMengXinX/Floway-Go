CREATE TABLE usage_new (
  key_id TEXT NOT NULL,
  model TEXT NOT NULL,
  upstream TEXT,
  hour TEXT NOT NULL,
  pricing_selector TEXT NOT NULL DEFAULT '{}'
    CHECK (json_valid(pricing_selector) AND json_type(pricing_selector) = 'object'),
  metric TEXT NOT NULL CHECK (length(metric) > 0),
  quantity TEXT NOT NULL CHECK (length(quantity) > 0),
  unit_price TEXT
);

-- Small unsigned integers sum exactly in a double. Other merged groups
-- use decimal limbs, including the literal pending marker in an old row.
INSERT INTO usage_new
SELECT key_id, model, NULLIF(upstream, ''), hour, pricing_selector, metric,
  CASE
    WHEN count(*) = 1 THEN quantity
    -- length counts BLOB bytes, while GLOB sees the text prefix up to NUL.
    WHEN min(length(quantity) <= 12 AND CAST(quantity AS TEXT) NOT GLOB '*[^0-9]*')
      AND total(quantity) <= 9007199254740991
      THEN CAST(total(quantity) AS INTEGER)
    ELSE '__EXACT_DECIMAL_PENDING__'
  END,
  CASE WHEN count(*) = 1 THEN unit_price ELSE
    substr(max(printf('%020d%s', rowid, unit_price)) FILTER (WHERE unit_price IS NOT NULL), 21)
  END
FROM usage
GROUP BY key_id, model, COALESCE(upstream, ''), hour, pricing_selector, metric
ORDER BY key_id, model, COALESCE(upstream, ''), hour, pricing_selector, metric;

CREATE INDEX _tmp_usage_new_exact_decimal ON usage_new (key_id, model, COALESCE(upstream, ''), hour, pricing_selector, metric)
  WHERE quantity = '__EXACT_DECIMAL_PENDING__';

-- Split before measuring: SQLite length and substr have different
-- boundaries for TEXT containing a NUL and for BLOB quantities.
WITH RECURSIVE
  parts AS MATERIALIZED (
    SELECT pending.rowid AS group_id,
      CASE WHEN instr(u.quantity, '.') = 0 THEN u.quantity
        ELSE substr(u.quantity, 1, instr(u.quantity, '.') - 1) END AS whole,
      CASE WHEN instr(u.quantity, '.') = 0 THEN ''
        ELSE substr(u.quantity, instr(u.quantity, '.') + 1) END AS fraction
    FROM usage_new AS pending
    JOIN usage AS u
      ON pending.key_id = u.key_id AND pending.model = u.model
      AND COALESCE(pending.upstream, '') = COALESCE(u.upstream, '')
      AND pending.hour = u.hour AND pending.pricing_selector = u.pricing_selector AND pending.metric = u.metric
    WHERE pending.quantity = '__EXACT_DECIMAL_PENDING__'
  ),
  sizes AS (
    SELECT group_id, max(length(fraction)) AS scale,
      (max(length(whole)) + max(length(fraction)) + 8) / 9 AS limbs
    FROM parts GROUP BY group_id
  ),
  aligned AS MATERIALIZED (
    SELECT group_id, limbs,
      replace(printf('%*s', limbs * 9 - length(whole) - scale, ''), ' ', '0')
        || whole || fraction || replace(printf('%*s', scale - length(fraction), ''), ' ', '0') AS digits
    FROM parts JOIN sizes USING (group_id)
  ),
  positions (limb) AS (
    SELECT 0 UNION ALL SELECT limb + 1 FROM positions WHERE limb + 1 < (SELECT max(limbs) FROM sizes)
  ),
  limb_sums AS MATERIALIZED (
    SELECT group_id, limb, sum(CAST(substr(digits, (limbs - limb) * 9 - 8, 9) AS INTEGER)) AS total
    FROM aligned JOIN positions ON limb < limbs
    GROUP BY group_id, limb
  ),
  carried (group_id, limb, total) AS (
    SELECT group_id, limb, total FROM limb_sums WHERE limb = 0
    UNION ALL
    SELECT s.group_id, s.limb, s.total + c.total / 1000000000
    FROM carried AS c JOIN limb_sums AS s ON s.group_id = c.group_id AND s.limb = c.limb + 1
  ),
  totals AS (
    SELECT group_id, printf('%d', max(0, max(total / 1000000000) FILTER (WHERE limb = limbs - 1)))
      || group_concat(printf('%09d', total % 1000000000), '' ORDER BY limb DESC) AS digits, scale
    FROM carried JOIN sizes USING (group_id)
    GROUP BY group_id
  ),
  sums AS (
    SELECT group_id, ltrim(substr(digits, 1, length(digits) - scale), '0') AS whole,
      rtrim(substr(digits, length(digits) - scale + 1), '0') AS fraction
    FROM totals
  )
UPDATE usage_new
SET quantity = COALESCE(NULLIF(whole, ''), '0') || CASE fraction WHEN '' THEN '' ELSE '.' || fraction END
FROM sums WHERE usage_new.rowid = sums.group_id;

DROP TABLE usage;
DROP INDEX _tmp_usage_new_exact_decimal;
ALTER TABLE usage_new RENAME TO usage;

CREATE UNIQUE INDEX idx_usage_metric_identity
  ON usage (key_id, model, COALESCE(upstream, ''), hour, pricing_selector, metric);
CREATE INDEX idx_usage_metric_hour ON usage (hour);
CREATE INDEX idx_usage_metric_key_hour ON usage (key_id, hour);

CREATE TABLE usage_requests_new (
  key_id TEXT NOT NULL,
  model TEXT NOT NULL,
  upstream TEXT,
  hour TEXT NOT NULL,
  pricing_selector TEXT NOT NULL DEFAULT '{}'
    CHECK (json_valid(pricing_selector) AND json_type(pricing_selector) = 'object'),
  requests INTEGER NOT NULL DEFAULT 0
);

INSERT INTO usage_requests_new
SELECT key_id, model, NULLIF(upstream, ''), hour, pricing_selector, sum(requests)
FROM usage_requests
GROUP BY key_id, model, COALESCE(upstream, ''), hour, pricing_selector;

DROP TABLE usage_requests;
ALTER TABLE usage_requests_new RENAME TO usage_requests;

CREATE UNIQUE INDEX idx_usage_requests_identity
  ON usage_requests (key_id, model, COALESCE(upstream, ''), hour, pricing_selector);
CREATE INDEX idx_usage_requests_hour ON usage_requests (hour);
CREATE INDEX idx_usage_requests_key_hour ON usage_requests (key_id, hour);
