CREATE TABLE account_model_backoffs (
  account_id INTEGER NOT NULL,
  model TEXT NOT NULL,
  status INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  PRIMARY KEY (account_id, model)
);

CREATE INDEX idx_account_model_backoffs_expires_at ON account_model_backoffs (expires_at);

-- Seed the account order with the active account first.
INSERT INTO config (key, value)
SELECT
  'github_account_order',
  json_group_array(
    user_id ORDER BY
      user_id = CAST((SELECT value FROM config WHERE key = 'active_github_account') AS INTEGER) DESC,
      user_id
  )
FROM github_accounts
WHERE NOT EXISTS (SELECT 1 FROM config WHERE key = 'github_account_order')
HAVING count(*) > 0;
