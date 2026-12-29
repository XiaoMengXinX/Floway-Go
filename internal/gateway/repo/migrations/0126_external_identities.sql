CREATE TABLE external_identities (
  issuer TEXT NOT NULL,
  subject TEXT NOT NULL,
  user_id INTEGER NOT NULL UNIQUE,
  provider_username TEXT NOT NULL,
  id_token_claims_json TEXT NOT NULL,
  created_at TEXT NOT NULL,
  PRIMARY KEY (issuer, subject)
);

ALTER TABLE sessions ADD COLUMN expires_at TEXT;
CREATE INDEX idx_sessions_expires ON sessions (expires_at) WHERE expires_at IS NOT NULL;

CREATE TABLE single_sign_on_settings (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
  provider_name TEXT NOT NULL,
  issuer TEXT NOT NULL,
  client_id TEXT NOT NULL,
  client_secret TEXT NOT NULL,
  public_origin TEXT NOT NULL,
  scopes TEXT NOT NULL,
  default_group_ids_json TEXT NOT NULL,
  session_ttl_hours INTEGER NOT NULL,
  updated_at TEXT NOT NULL
);

INSERT INTO single_sign_on_settings VALUES (
  1, 0, 'SSO', '', '', '', '', 'openid profile email', '[]', 168,
  strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
);
