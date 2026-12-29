ALTER TABLE plugins
  ADD COLUMN archive_incompatible INTEGER NOT NULL DEFAULT 0 CHECK (archive_incompatible IN (0, 1));
ALTER TABLE plugins ADD COLUMN archive_diagnostics_json TEXT;

-- Without a fingerprint the verdict came from the archive audit, not from starting the server.
UPDATE plugins
SET
  archive_incompatible = 1,
  archive_diagnostics_json = server_diagnostics_json,
  server_status = NULL,
  server_diagnostics_json = NULL
WHERE server_status = 'incompatible' AND server_compat_fingerprint IS NULL;
