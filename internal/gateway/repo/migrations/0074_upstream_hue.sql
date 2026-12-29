CREATE TABLE upstreams_with_hue (
  id TEXT PRIMARY KEY,
  provider TEXT NOT NULL CHECK (provider IN ('copilot', 'custom', 'azure', 'codex', 'claude-code', 'ollama')),
  name TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  sort_order INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  config_json TEXT NOT NULL,
  state_json TEXT,
  flag_overrides TEXT NOT NULL DEFAULT '[]',
  disabled_public_model_ids TEXT NOT NULL DEFAULT '[]',
  proxy_fallback_list_json TEXT NOT NULL DEFAULT '[]',
  model_prefix_json TEXT,
  models_cache_json TEXT,
  hue INTEGER NOT NULL CHECK (hue >= 0 AND hue < 360)
);

-- A #rrggbb color keeps its OKLab hue, a preset keeps the hue of its swatch, and anything else gets the
-- default of its provider.
INSERT INTO upstreams_with_hue
WITH
  digits AS (
    SELECT
      rowid AS source_rowid,
      instr('0123456789abcdef', lower(substr(color, 2, 1))) - 1 AS r1,
      instr('0123456789abcdef', lower(substr(color, 3, 1))) - 1 AS r2,
      instr('0123456789abcdef', lower(substr(color, 4, 1))) - 1 AS g1,
      instr('0123456789abcdef', lower(substr(color, 5, 1))) - 1 AS g2,
      instr('0123456789abcdef', lower(substr(color, 6, 1))) - 1 AS b1,
      instr('0123456789abcdef', lower(substr(color, 7, 1))) - 1 AS b2
    FROM upstreams
    WHERE color LIKE '#______'
  ),
  channels AS (
    SELECT source_rowid, (r1 * 16 + r2) / 255.0 AS r, (g1 * 16 + g2) / 255.0 AS g, (b1 * 16 + b2) / 255.0 AS b
    FROM digits
  ),
  linear AS (
    SELECT
      source_rowid,
      CASE WHEN r <= 0.04045 THEN r / 12.92 ELSE pow((r + 0.055) / 1.055, 2.4) END AS r,
      CASE WHEN g <= 0.04045 THEN g / 12.92 ELSE pow((g + 0.055) / 1.055, 2.4) END AS g,
      CASE WHEN b <= 0.04045 THEN b / 12.92 ELSE pow((b + 0.055) / 1.055, 2.4) END AS b
    FROM channels
  ),
  cones AS (
    SELECT
      source_rowid,
      pow(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b, 1.0 / 3.0) AS l,
      pow(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b, 1.0 / 3.0) AS m,
      pow(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b, 1.0 / 3.0) AS s
    FROM linear
  ),
  opponents AS (
    SELECT
      source_rowid,
      1.9779984951 * l - 2.4285922050 * m + 0.4505937099 * s AS a,
      0.0259040371 * l + 0.7827717662 * m - 0.8086757660 * s AS b
    FROM cones
  ),
  hues AS (
    SELECT source_rowid, CASE
      WHEN a IS NULL OR b IS NULL THEN NULL
      -- A gray has no hue of its own.
      WHEN sqrt(a * a + b * b) < 1e-6 THEN abs(random() % 360)
      WHEN atan2(b, a) < 0 THEN CAST(round(degrees(atan2(b, a)) + 360) AS INTEGER) % 360
      ELSE CAST(round(degrees(atan2(b, a))) AS INTEGER) % 360
    END AS hue
    FROM opponents
  )
SELECT
  id, provider, name, enabled, sort_order, created_at, updated_at, config_json, state_json, flag_overrides,
  disabled_public_model_ids, proxy_fallback_list_json, model_prefix_json, models_cache_json,
  COALESCE(
    (SELECT hue FROM hues WHERE hues.source_rowid = upstreams.rowid),
    CASE color
      WHEN 'amber' THEN 93
      WHEN 'emerald' THEN 152
      WHEN 'cyan' THEN 209
      WHEN 'violet' THEN 294
      WHEN 'rose' THEN 25
      WHEN 'orange' THEN 64
    END,
    CASE provider
      WHEN 'custom' THEN 93
      WHEN 'azure' THEN 152
      WHEN 'copilot' THEN 209
      WHEN 'codex' THEN 294
      WHEN 'claude-code' THEN 64
      WHEN 'ollama' THEN 25
    END
  )
FROM upstreams;

DROP TABLE upstreams;
ALTER TABLE upstreams_with_hue RENAME TO upstreams;

CREATE INDEX idx_upstreams_sort ON upstreams (sort_order, created_at);
CREATE INDEX idx_upstreams_provider_enabled_sort ON upstreams (provider, enabled, sort_order, created_at);
