-- Times are Unix milliseconds; uninstall removes scoped data explicitly.
CREATE TABLE plugin_kv (
  plugin_id TEXT NOT NULL CHECK (length(plugin_id) > 0),
  key TEXT NOT NULL CHECK (length(key) > 0),
  value_json TEXT NOT NULL,
  version INTEGER NOT NULL CHECK (version >= 1),
  expires_at INTEGER,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (plugin_id, key)
);
CREATE INDEX idx_plugin_kv_expires_at ON plugin_kv (expires_at, plugin_id, key) WHERE expires_at IS NOT NULL;
CREATE TABLE plugin_files (
  plugin_id TEXT NOT NULL CHECK (length(plugin_id) > 0),
  key TEXT NOT NULL CHECK (length(key) > 0),
  storage_key TEXT NOT NULL CHECK (length(storage_key) > 0),
  content_type TEXT NOT NULL CHECK (length(content_type) > 0),
  size_bytes INTEGER NOT NULL CHECK (size_bytes >= 0),
  expires_at INTEGER,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (plugin_id, key)
);
CREATE INDEX idx_plugin_files_expires_at ON plugin_files (expires_at, plugin_id, key) WHERE expires_at IS NOT NULL;
CREATE INDEX idx_plugin_files_storage_key ON plugin_files (storage_key);
CREATE TRIGGER plugin_files_retire_replaced
AFTER UPDATE OF storage_key ON plugin_files
WHEN OLD.storage_key != NEW.storage_key AND NOT EXISTS (SELECT 1 FROM plugin_files WHERE storage_key = OLD.storage_key)
BEGIN
  INSERT INTO spilled_files (file_key, owner_kind, owner_key, state, collect_after)
  VALUES (OLD.storage_key, 'plugin-file', json_array(OLD.plugin_id, OLD.key), 'retired', 0);
END;
CREATE TRIGGER plugin_files_retire_deleted
AFTER DELETE ON plugin_files
WHEN NOT EXISTS (SELECT 1 FROM plugin_files WHERE storage_key = OLD.storage_key)
BEGIN
  INSERT INTO spilled_files (file_key, owner_kind, owner_key, state, collect_after)
  VALUES (OLD.storage_key, 'plugin-file', json_array(OLD.plugin_id, OLD.key), 'retired', 0);
END;

-- Internal generation fencing for the dormant v2 host contract.
CREATE TABLE plugin_storage_scopes (
  plugin_id TEXT NOT NULL PRIMARY KEY,
  generation TEXT NOT NULL CHECK (length(generation) = 64)
);
INSERT INTO plugin_storage_scopes (plugin_id, generation)
SELECT id, lower(hex(randomblob(32))) FROM plugins
WHERE CASE WHEN json_valid(manifest_json) THEN json_extract(manifest_json, '$.schemaVersion') = 2 ELSE 0 END;
CREATE TRIGGER plugin_storage_scope_insert
AFTER INSERT ON plugins
WHEN CASE WHEN json_valid(NEW.manifest_json) THEN json_extract(NEW.manifest_json, '$.schemaVersion') = 2 ELSE 0 END
BEGIN
  INSERT INTO plugin_storage_scopes (plugin_id, generation) VALUES (NEW.id, lower(hex(randomblob(32))));
END;
CREATE TRIGGER plugin_storage_scope_lifecycle
AFTER UPDATE OF sha256, archive_key, manifest_json, enabled ON plugins
BEGIN
  DELETE FROM plugin_storage_scopes WHERE plugin_id = OLD.id;
  INSERT INTO plugin_storage_scopes (plugin_id, generation)
  SELECT NEW.id, lower(hex(randomblob(32)))
  WHERE CASE WHEN json_valid(NEW.manifest_json) THEN json_extract(NEW.manifest_json, '$.schemaVersion') = 2 ELSE 0 END;
END;
CREATE TRIGGER plugin_storage_scope_evaluation
AFTER UPDATE OF archive_incompatible, server_status ON plugins
WHEN NEW.archive_incompatible != OLD.archive_incompatible
 OR (NEW.server_status IS NOT OLD.server_status AND NEW.server_status IN ('failed','incompatible','not-provided'))
BEGIN
  UPDATE plugin_storage_scopes SET generation = lower(hex(randomblob(32))) WHERE plugin_id = NEW.id;
END;
CREATE TRIGGER plugin_storage_scope_delete
AFTER DELETE ON plugins
BEGIN
  DELETE FROM plugin_storage_scopes WHERE plugin_id = OLD.id;
END;
CREATE TABLE plugin_invocation_leases (
  plugin_id TEXT NOT NULL,
  generation TEXT NOT NULL,
  token TEXT NOT NULL CHECK (length(token) = 64),
  expires_at INTEGER NOT NULL,
  PRIMARY KEY (plugin_id, generation, token)
);
CREATE INDEX idx_plugin_invocation_leases_expires_at ON plugin_invocation_leases (expires_at);
CREATE TRIGGER plugin_storage_scope_pin_delete
BEFORE DELETE ON plugin_storage_scopes
WHEN EXISTS (SELECT 1 FROM plugin_invocation_leases WHERE plugin_id = OLD.plugin_id AND generation = OLD.generation AND expires_at > unixepoch())
BEGIN
  SELECT RAISE(ABORT, 'plugin generation has an active invocation');
END;
CREATE TRIGGER plugin_storage_scope_pin_update
BEFORE UPDATE OF generation ON plugin_storage_scopes
WHEN NEW.generation != OLD.generation AND EXISTS (SELECT 1 FROM plugin_invocation_leases WHERE plugin_id = OLD.plugin_id AND generation = OLD.generation AND expires_at > unixepoch())
BEGIN
  SELECT RAISE(ABORT, 'plugin generation has an active invocation');
END;
