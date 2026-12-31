-- Unix milliseconds. Plugin lifecycle methods prune rows explicitly.
CREATE TABLE plugin_scheduled_jobs (
  plugin_id TEXT NOT NULL CHECK (length(plugin_id) > 0),
  job_id TEXT NOT NULL CHECK (length(job_id) > 0),
  last_run_at INTEGER CHECK (last_run_at IS NULL OR last_run_at >= 0),
  locked_until INTEGER CHECK (locked_until IS NULL OR locked_until >= 0),
  lock_token TEXT CHECK (lock_token IS NULL OR length(lock_token) > 0),
  last_error TEXT,
  CHECK ((locked_until IS NULL) = (lock_token IS NULL)),
  PRIMARY KEY (plugin_id, job_id)
);

-- Keep the installed row and its storage/job state in one SQLite statement.
-- Scope deletion may abort when an invocation pins the generation; all
-- trigger effects then roll back together, including blob retirement.
CREATE TRIGGER plugin_delete_scoped_state
AFTER DELETE ON plugins
BEGIN
  DELETE FROM plugin_kv WHERE plugin_id = OLD.id;
  DELETE FROM plugin_files WHERE plugin_id = OLD.id;
  DELETE FROM plugin_scheduled_jobs WHERE plugin_id = OLD.id;
END;
