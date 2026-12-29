DROP TABLE responses_snapshots;
DROP TABLE responses_items;
DROP TABLE responses_snapshots_pre_0058;
DROP TABLE responses_items_pre_0058;

CREATE TABLE responses_items (
  id TEXT NOT NULL CHECK (length(id) > 0),
  api_key_id TEXT NOT NULL CHECK (length(api_key_id) > 0),
  upstream_id TEXT CHECK (upstream_id IS NULL OR length(upstream_id) > 0),
  upstream_item_id TEXT CHECK (upstream_item_id IS NULL OR length(upstream_item_id) > 0),
  item_type TEXT NOT NULL CHECK (length(item_type) > 0),
  payload_json TEXT NOT NULL CHECK (length(payload_json) > 0),
  content_hash TEXT CHECK (content_hash IS NULL OR length(content_hash) > 0),
  created_at INTEGER NOT NULL
);

CREATE TABLE responses_snapshots (
  id TEXT NOT NULL CHECK (length(id) > 0),
  api_key_id TEXT NOT NULL CHECK (length(api_key_id) > 0),
  item_ids_json TEXT NOT NULL CHECK (length(item_ids_json) > 0),
  created_at INTEGER NOT NULL
);

CREATE UNIQUE INDEX idx_responses_items_id_scope ON responses_items (id, api_key_id);
CREATE INDEX idx_responses_items_content_hash ON responses_items (api_key_id, content_hash);
CREATE INDEX idx_responses_items_created_at ON responses_items (created_at);
CREATE UNIQUE INDEX idx_responses_snapshots_id_scope ON responses_snapshots (id, api_key_id);
CREATE INDEX idx_responses_snapshots_created_at ON responses_snapshots (created_at);
