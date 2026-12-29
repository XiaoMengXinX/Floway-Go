CREATE TABLE client_settings (
  scope TEXT NOT NULL CHECK (scope IN ('global', 'user', 'key')),
  scope_id TEXT NOT NULL,
  settings_json TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (scope, scope_id),
  CHECK (
    (scope = 'global' AND scope_id = 'global')
    OR (scope IN ('user', 'key') AND length(scope_id) > 0)
  )
);

-- json_patch leaves out the settings that are null.
INSERT INTO client_settings (scope, scope_id, settings_json, updated_at)
SELECT
  'key',
  id,
  json_patch('{}', json_object(
    'randomizeUpstreams', json(CASE randomize_upstreams WHEN 1 THEN 'true' ELSE 'null' END),
    'openaiResponsesRetentionSeconds',
    CASE WHEN deleted_at IS NULL AND responses_retention_seconds > 0 THEN responses_retention_seconds END
  )),
  strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
FROM api_keys
WHERE randomize_upstreams = 1 OR (deleted_at IS NULL AND responses_retention_seconds > 0);

-- A rename fails while a trigger of another table refers to the dropped api_keys.
DROP TRIGGER responses_items_schedule_expiration_insert;
DROP TRIGGER responses_items_schedule_expiration_update;
DROP TRIGGER responses_snapshots_schedule_expiration_insert;
DROP TRIGGER responses_snapshots_schedule_expiration_update;
DROP TRIGGER dump_records_schedule_expiration;

CREATE TABLE api_keys_new (
  id TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  key TEXT NOT NULL UNIQUE,
  enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  created_at TEXT NOT NULL,
  last_used_at TEXT,
  upstream_ids TEXT,
  deleted_at TEXT,
  dump_retention_seconds INTEGER,
  server_secret TEXT NOT NULL CHECK (length(server_secret) = 64 AND server_secret NOT GLOB '*[^0-9a-f]*')
);

INSERT INTO api_keys_new
SELECT
  id, user_id, name, key, enabled, created_at, last_used_at, upstream_ids, deleted_at, dump_retention_seconds,
  server_secret
FROM api_keys;

DROP TABLE api_keys;
ALTER TABLE api_keys_new RENAME TO api_keys;

CREATE INDEX idx_api_keys_user ON api_keys (user_id) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX idx_api_keys_server_secret ON api_keys (server_secret);
CREATE INDEX idx_api_keys_user_all ON api_keys (user_id, id);

-- The retention of a key is its own setting, else its user's, else the global one.
CREATE TRIGGER responses_items_schedule_expiration_insert
AFTER INSERT ON responses_items
BEGIN
  INSERT INTO expiration_sweeps (domain, key_id, due_at)
  VALUES ('responses', NEW.api_key_id, COALESCE((
    SELECT NEW.refreshed_at + retention * 1000 + 86400000 + 1
    FROM (
      SELECT CAST(COALESCE(
        (
          SELECT json_extract(settings_json, '$.openaiResponsesRetentionSeconds')
          FROM client_settings
          WHERE scope = 'key' AND scope_id = api_keys.id
        ),
        (
          SELECT json_extract(settings_json, '$.openaiResponsesRetentionSeconds')
          FROM client_settings
          WHERE scope = 'user' AND scope_id = CAST(api_keys.user_id AS TEXT)
        ),
        (
          SELECT json_extract(settings_json, '$.openaiResponsesRetentionSeconds')
          FROM client_settings
          WHERE scope = 'global'
        )
      ) AS INTEGER) AS retention
      FROM api_keys
      WHERE id = NEW.api_key_id AND deleted_at IS NULL
    )
    WHERE retention > 0
  ), 0))
  ON CONFLICT (domain, key_id) DO UPDATE
  SET due_at = min(due_at, excluded.due_at), revision = revision + 1
  WHERE claim_token IS NOT NULL OR excluded.due_at < due_at;
END;

CREATE TRIGGER responses_items_schedule_expiration_update
AFTER UPDATE OF refreshed_at ON responses_items
BEGIN
  INSERT INTO expiration_sweeps (domain, key_id, due_at)
  VALUES ('responses', NEW.api_key_id, COALESCE((
    SELECT NEW.refreshed_at + retention * 1000 + 86400000 + 1
    FROM (
      SELECT CAST(COALESCE(
        (
          SELECT json_extract(settings_json, '$.openaiResponsesRetentionSeconds')
          FROM client_settings
          WHERE scope = 'key' AND scope_id = api_keys.id
        ),
        (
          SELECT json_extract(settings_json, '$.openaiResponsesRetentionSeconds')
          FROM client_settings
          WHERE scope = 'user' AND scope_id = CAST(api_keys.user_id AS TEXT)
        ),
        (
          SELECT json_extract(settings_json, '$.openaiResponsesRetentionSeconds')
          FROM client_settings
          WHERE scope = 'global'
        )
      ) AS INTEGER) AS retention
      FROM api_keys
      WHERE id = NEW.api_key_id AND deleted_at IS NULL
    )
    WHERE retention > 0
  ), 0))
  ON CONFLICT (domain, key_id) DO UPDATE
  SET due_at = min(due_at, excluded.due_at), revision = revision + 1
  WHERE claim_token IS NOT NULL OR excluded.due_at < due_at;
END;

CREATE TRIGGER responses_snapshots_schedule_expiration_insert
AFTER INSERT ON responses_snapshots
BEGIN
  INSERT INTO expiration_sweeps (domain, key_id, due_at)
  VALUES ('responses', NEW.api_key_id, COALESCE((
    SELECT NEW.refreshed_at + retention * 1000 + 86400000 + 1
    FROM (
      SELECT CAST(COALESCE(
        (
          SELECT json_extract(settings_json, '$.openaiResponsesRetentionSeconds')
          FROM client_settings
          WHERE scope = 'key' AND scope_id = api_keys.id
        ),
        (
          SELECT json_extract(settings_json, '$.openaiResponsesRetentionSeconds')
          FROM client_settings
          WHERE scope = 'user' AND scope_id = CAST(api_keys.user_id AS TEXT)
        ),
        (
          SELECT json_extract(settings_json, '$.openaiResponsesRetentionSeconds')
          FROM client_settings
          WHERE scope = 'global'
        )
      ) AS INTEGER) AS retention
      FROM api_keys
      WHERE id = NEW.api_key_id AND deleted_at IS NULL
    )
    WHERE retention > 0
  ), 0))
  ON CONFLICT (domain, key_id) DO UPDATE
  SET due_at = min(due_at, excluded.due_at), revision = revision + 1
  WHERE claim_token IS NOT NULL OR excluded.due_at < due_at;
END;

CREATE TRIGGER responses_snapshots_schedule_expiration_update
AFTER UPDATE OF refreshed_at ON responses_snapshots
BEGIN
  INSERT INTO expiration_sweeps (domain, key_id, due_at)
  VALUES ('responses', NEW.api_key_id, COALESCE((
    SELECT NEW.refreshed_at + retention * 1000 + 86400000 + 1
    FROM (
      SELECT CAST(COALESCE(
        (
          SELECT json_extract(settings_json, '$.openaiResponsesRetentionSeconds')
          FROM client_settings
          WHERE scope = 'key' AND scope_id = api_keys.id
        ),
        (
          SELECT json_extract(settings_json, '$.openaiResponsesRetentionSeconds')
          FROM client_settings
          WHERE scope = 'user' AND scope_id = CAST(api_keys.user_id AS TEXT)
        ),
        (
          SELECT json_extract(settings_json, '$.openaiResponsesRetentionSeconds')
          FROM client_settings
          WHERE scope = 'global'
        )
      ) AS INTEGER) AS retention
      FROM api_keys
      WHERE id = NEW.api_key_id AND deleted_at IS NULL
    )
    WHERE retention > 0
  ), 0))
  ON CONFLICT (domain, key_id) DO UPDATE
  SET due_at = min(due_at, excluded.due_at), revision = revision + 1
  WHERE claim_token IS NOT NULL OR excluded.due_at < due_at;
END;

CREATE TRIGGER dump_records_schedule_expiration
AFTER INSERT ON dump_records
BEGIN
  INSERT INTO expiration_sweeps (domain, key_id, due_at)
  VALUES ('dumps', NEW.key_id, COALESCE((
    SELECT NEW.created_at + dump_retention_seconds * 1000 + 1
    FROM api_keys
    WHERE id = NEW.key_id AND deleted_at IS NULL AND dump_retention_seconds IS NOT NULL
  ), 0))
  ON CONFLICT (domain, key_id) DO UPDATE
  SET due_at = min(due_at, excluded.due_at), revision = revision + 1
  WHERE claim_token IS NOT NULL OR excluded.due_at < due_at;
END;

CREATE TRIGGER api_keys_schedule_responses_expiration_update
AFTER UPDATE OF deleted_at ON api_keys
WHEN OLD.deleted_at IS NOT NEW.deleted_at
BEGIN
  INSERT INTO expiration_sweeps (domain, key_id, due_at)
  SELECT 'responses', NEW.id, 0
  WHERE EXISTS (SELECT 1 FROM responses_items WHERE api_key_id = NEW.id)
    OR EXISTS (SELECT 1 FROM responses_snapshots WHERE api_key_id = NEW.id)
  ON CONFLICT (domain, key_id) DO UPDATE SET due_at = 0, revision = revision + 1;
END;

CREATE TRIGGER api_keys_schedule_responses_expiration_delete
AFTER DELETE ON api_keys
BEGIN
  INSERT INTO expiration_sweeps (domain, key_id, due_at)
  SELECT 'responses', OLD.id, 0
  WHERE EXISTS (SELECT 1 FROM responses_items WHERE api_key_id = OLD.id)
    OR EXISTS (SELECT 1 FROM responses_snapshots WHERE api_key_id = OLD.id)
  ON CONFLICT (domain, key_id) DO UPDATE SET due_at = 0, revision = revision + 1;
END;

CREATE TRIGGER api_keys_schedule_dumps_expiration_update
AFTER UPDATE OF dump_retention_seconds, deleted_at ON api_keys
WHEN OLD.dump_retention_seconds IS NOT NEW.dump_retention_seconds OR OLD.deleted_at IS NOT NEW.deleted_at
BEGIN
  INSERT INTO expiration_sweeps (domain, key_id, due_at)
  SELECT 'dumps', NEW.id, 0
  WHERE EXISTS (SELECT 1 FROM dump_records WHERE key_id = NEW.id)
  ON CONFLICT (domain, key_id) DO UPDATE SET due_at = 0, revision = revision + 1;
END;

CREATE TRIGGER api_keys_schedule_dumps_expiration_delete
AFTER DELETE ON api_keys
BEGIN
  INSERT INTO expiration_sweeps (domain, key_id, due_at)
  SELECT 'dumps', OLD.id, 0
  WHERE EXISTS (SELECT 1 FROM dump_records WHERE key_id = OLD.id)
  ON CONFLICT (domain, key_id) DO UPDATE SET due_at = 0, revision = revision + 1;
END;

CREATE TRIGGER client_settings_schedule_responses_expiration_insert
AFTER INSERT ON client_settings
WHEN json_extract(NEW.settings_json, '$.openaiResponsesRetentionSeconds') IS NOT NULL
BEGIN
  INSERT INTO expiration_sweeps (domain, key_id, due_at)
  SELECT 'responses', api_key_id, 0
  FROM (SELECT api_key_id FROM responses_items UNION SELECT api_key_id FROM responses_snapshots)
  WHERE CASE NEW.scope
    WHEN 'global' THEN 1
    WHEN 'user' THEN api_key_id IN (SELECT id FROM api_keys WHERE CAST(user_id AS TEXT) = NEW.scope_id)
    ELSE api_key_id = NEW.scope_id
  END
  ON CONFLICT (domain, key_id) DO UPDATE SET due_at = 0, revision = revision + 1;
END;

CREATE TRIGGER client_settings_schedule_responses_expiration_update
AFTER UPDATE OF settings_json ON client_settings
WHEN json_extract(OLD.settings_json, '$.openaiResponsesRetentionSeconds')
  IS NOT json_extract(NEW.settings_json, '$.openaiResponsesRetentionSeconds')
BEGIN
  INSERT INTO expiration_sweeps (domain, key_id, due_at)
  SELECT 'responses', api_key_id, 0
  FROM (SELECT api_key_id FROM responses_items UNION SELECT api_key_id FROM responses_snapshots)
  WHERE CASE NEW.scope
    WHEN 'global' THEN 1
    WHEN 'user' THEN api_key_id IN (SELECT id FROM api_keys WHERE CAST(user_id AS TEXT) = NEW.scope_id)
    ELSE api_key_id = NEW.scope_id
  END
  ON CONFLICT (domain, key_id) DO UPDATE SET due_at = 0, revision = revision + 1;
END;

CREATE TRIGGER client_settings_schedule_responses_expiration_delete
AFTER DELETE ON client_settings
WHEN json_extract(OLD.settings_json, '$.openaiResponsesRetentionSeconds') IS NOT NULL
BEGIN
  INSERT INTO expiration_sweeps (domain, key_id, due_at)
  SELECT 'responses', api_key_id, 0
  FROM (SELECT api_key_id FROM responses_items UNION SELECT api_key_id FROM responses_snapshots)
  WHERE CASE OLD.scope
    WHEN 'global' THEN 1
    WHEN 'user' THEN api_key_id IN (SELECT id FROM api_keys WHERE CAST(user_id AS TEXT) = OLD.scope_id)
    ELSE api_key_id = OLD.scope_id
  END
  ON CONFLICT (domain, key_id) DO UPDATE SET due_at = 0, revision = revision + 1;
END;
