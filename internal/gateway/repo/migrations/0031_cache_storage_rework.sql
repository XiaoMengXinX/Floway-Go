CREATE TABLE models_cache (
  upstream_id TEXT PRIMARY KEY REFERENCES upstreams (id) ON DELETE CASCADE,
  fetched_at INTEGER NOT NULL,
  models_json TEXT NOT NULL,
  last_error_json TEXT
);

CREATE TABLE codex_pkce_pending (
  state TEXT PRIMARY KEY,
  verifier TEXT NOT NULL,
  expires_at INTEGER NOT NULL
);

CREATE TABLE search_config (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  provider TEXT NOT NULL,
  tavily_api_key TEXT NOT NULL DEFAULT '',
  microsoft_grounding_api_key TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL
);

CREATE TABLE image_cache (
  key TEXT PRIMARY KEY,
  value BLOB NOT NULL,
  expires_at INTEGER NOT NULL
);

INSERT INTO search_config (id, provider, tavily_api_key, microsoft_grounding_api_key, updated_at)
SELECT
  1,
  json_extract(value, '$.provider'),
  json_extract(value, '$.tavily.apiKey'),
  json_extract(value, '$.microsoftGrounding.apiKey'),
  strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
FROM config
WHERE key = 'search_config';

INSERT INTO search_config (id, provider, updated_at)
SELECT 1, 'disabled', strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE NOT EXISTS (SELECT 1 FROM search_config);

DROP TABLE config;
