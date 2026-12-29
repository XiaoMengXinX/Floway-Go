CREATE TABLE users_new (
  id INTEGER PRIMARY KEY,
  username TEXT NOT NULL COLLATE NOCASE,
  password_hash TEXT,
  is_admin INTEGER NOT NULL DEFAULT 0,
  upstream_ids TEXT,
  created_at TEXT NOT NULL,
  deleted_at TEXT
);

INSERT INTO users_new
SELECT id, username, password_hash, is_admin, upstream_ids, created_at, deleted_at FROM users;

DROP TABLE users;
ALTER TABLE users_new RENAME TO users;

CREATE UNIQUE INDEX idx_users_username_active ON users (username) WHERE deleted_at IS NULL;
