CREATE TABLE upstream_responses_state (
  upstream_id TEXT NOT NULL,
  api_key_id TEXT NOT NULL,
  prefix_hash TEXT NOT NULL,
  response_id TEXT NOT NULL,
  parent_prefix_hash TEXT,
  expires_at INTEGER NOT NULL,
  PRIMARY KEY (upstream_id, api_key_id, prefix_hash)
) WITHOUT ROWID;

CREATE INDEX idx_upstream_responses_state_expires ON upstream_responses_state (expires_at);

UPDATE upstreams
SET config_json = json_set(config_json, '$.openaiResponsesRetentionSeconds', 0)
WHERE kind = 'custom' AND json_type(config_json, '$.openaiResponsesRetentionSeconds') IS NULL;
