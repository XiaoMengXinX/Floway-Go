CREATE TABLE responses_upstream_links (
  api_key_id TEXT NOT NULL CHECK (length(api_key_id) > 0),
  downstream_response_id TEXT NOT NULL CHECK (length(downstream_response_id) > 0),
  upstream_id TEXT NOT NULL CHECK (length(upstream_id) > 0),
  upstream_session_key TEXT NOT NULL CHECK (length(upstream_session_key) > 0),
  upstream_model_id TEXT NOT NULL CHECK (length(upstream_model_id) > 0),
  upstream_response_id TEXT NOT NULL CHECK (length(upstream_response_id) > 0),
  expires_at INTEGER NOT NULL,
  PRIMARY KEY (api_key_id, downstream_response_id),
  FOREIGN KEY (api_key_id) REFERENCES api_keys (id) ON DELETE CASCADE,
  FOREIGN KEY (upstream_id) REFERENCES upstreams (id) ON DELETE CASCADE,
  FOREIGN KEY (downstream_response_id, api_key_id) REFERENCES responses_snapshots (id, api_key_id) ON DELETE CASCADE
) WITHOUT ROWID;

CREATE INDEX idx_responses_upstream_links_expires ON responses_upstream_links (expires_at);
CREATE INDEX idx_responses_upstream_links_upstream ON responses_upstream_links (upstream_id);
CREATE INDEX idx_upstream_responses_state_response
  ON upstream_responses_state (upstream_id, api_key_id, response_id);
