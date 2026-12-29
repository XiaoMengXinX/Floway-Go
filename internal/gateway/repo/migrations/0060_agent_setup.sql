-- All times are in Unix milliseconds.
CREATE TABLE agent_setup (
  token TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL,
  configuration_json TEXT NOT NULL,
  configuration_revision INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE INDEX idx_agent_setup_user_latest
  ON agent_setup (user_id, updated_at DESC, created_at DESC, token DESC);

CREATE TRIGGER agent_setup_sweep_expired
AFTER INSERT ON agent_setup
BEGIN
  DELETE FROM agent_setup
  WHERE user_id = NEW.user_id AND token <> NEW.token AND expires_at <= NEW.created_at;
END;
