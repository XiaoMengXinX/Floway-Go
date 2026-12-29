ALTER TABLE users ADD COLUMN email TEXT COLLATE NOCASE;

CREATE UNIQUE INDEX idx_users_email_active ON users(email)
WHERE deleted_at IS NULL AND email IS NOT NULL;
