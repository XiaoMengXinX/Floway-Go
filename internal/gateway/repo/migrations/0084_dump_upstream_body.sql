ALTER TABLE dump_records ADD COLUMN response_upstream_body_descriptor TEXT;

DROP TRIGGER dump_records_validate_spilled_files;
DROP TRIGGER dump_records_adopt_spilled_files;
DROP TRIGGER dump_records_retire_spilled_files;

-- A dump body is either staged beforehand or written to the path derived from its record.
CREATE TRIGGER dump_records_validate_spilled_files
BEFORE INSERT ON dump_records
BEGIN
  SELECT RAISE(ABORT, 'Dump request body file key must be text')
  WHERE NEW.request_body_descriptor IS NOT NULL AND json_type(NEW.request_body_descriptor, '$.key') IS NOT 'text';
  SELECT RAISE(ABORT, 'Dump response body file key must be text')
  WHERE NEW.response_body_descriptor IS NOT NULL AND json_type(NEW.response_body_descriptor, '$.key') IS NOT 'text';
  SELECT RAISE(ABORT, 'Dump upstream response body file key must be text')
  WHERE NEW.response_upstream_body_descriptor IS NOT NULL AND json_type(NEW.response_upstream_body_descriptor, '$.key') IS NOT 'text';
  SELECT RAISE(ABORT, 'Dump request body file was not staged')
  WHERE NEW.request_body_descriptor IS NOT NULL
    AND NOT EXISTS (
      SELECT 1 FROM spilled_files
      WHERE file_key = json_extract(NEW.request_body_descriptor, '$.key')
        AND owner_kind = 'dump-request'
        AND owner_key = json_array(NEW.key_id, NEW.id)
        AND state = 'staged'
        AND claim_token IS NULL
    )
    AND NOT (
      json_extract(NEW.request_body_descriptor, '$.key') =
        'dumps/v1/' || NEW.key_id || '/' || strftime('%Y%m%d%H', NEW.created_at / 1000, 'unixepoch') || '/' || NEW.id || '.req.gz'
      AND NOT EXISTS (
        SELECT 1 FROM spilled_files
        WHERE file_key = json_extract(NEW.request_body_descriptor, '$.key') AND claim_token IS NOT NULL
      )
    );
  SELECT RAISE(ABORT, 'Dump response body file was not staged')
  WHERE NEW.response_body_descriptor IS NOT NULL
    AND NOT EXISTS (
      SELECT 1 FROM spilled_files
      WHERE file_key = json_extract(NEW.response_body_descriptor, '$.key')
        AND owner_kind = 'dump-response'
        AND owner_key = json_array(NEW.key_id, NEW.id)
        AND state = 'staged'
        AND claim_token IS NULL
    )
    AND NOT (
      json_extract(NEW.response_body_descriptor, '$.key') =
        'dumps/v1/' || NEW.key_id || '/' || strftime('%Y%m%d%H', NEW.created_at / 1000, 'unixepoch') || '/' || NEW.id || '.resp.gz'
      AND NOT EXISTS (
        SELECT 1 FROM spilled_files
        WHERE file_key = json_extract(NEW.response_body_descriptor, '$.key') AND claim_token IS NOT NULL
      )
    );
  SELECT RAISE(ABORT, 'Dump upstream response body file was not staged')
  WHERE NEW.response_upstream_body_descriptor IS NOT NULL
    AND NOT EXISTS (
      SELECT 1 FROM spilled_files
      WHERE file_key = json_extract(NEW.response_upstream_body_descriptor, '$.key')
        AND owner_kind = 'dump-response-upstream'
        AND owner_key = json_array(NEW.key_id, NEW.id)
        AND state = 'staged'
        AND claim_token IS NULL
    )
    AND NOT (
      json_extract(NEW.response_upstream_body_descriptor, '$.key') =
        'dumps/v1/' || NEW.key_id || '/' || strftime('%Y%m%d%H', NEW.created_at / 1000, 'unixepoch') || '/' || NEW.id || '.resp.up.gz'
      AND NOT EXISTS (
        SELECT 1 FROM spilled_files
        WHERE file_key = json_extract(NEW.response_upstream_body_descriptor, '$.key') AND claim_token IS NOT NULL
      )
    );
END;

CREATE TRIGGER dump_records_adopt_spilled_files
AFTER INSERT ON dump_records
BEGIN
  UPDATE spilled_files
  SET state = 'owned', collect_after = NULL
  WHERE state = 'staged' AND claim_token IS NULL AND file_key IN (
    json_extract(NEW.request_body_descriptor, '$.key'),
    json_extract(NEW.response_body_descriptor, '$.key'),
    json_extract(NEW.response_upstream_body_descriptor, '$.key')
  );
  INSERT INTO spilled_files (file_key, owner_kind, owner_key, state)
  SELECT file_key, owner_kind, json_array(NEW.key_id, NEW.id), 'owned'
  FROM (
    SELECT
      'dump-request' AS owner_kind,
      json_extract(NEW.request_body_descriptor, '$.key') AS file_key,
      'dumps/v1/' || NEW.key_id || '/' || strftime('%Y%m%d%H', NEW.created_at / 1000, 'unixepoch') || '/' || NEW.id || '.req.gz' AS expected_key
    UNION ALL
    SELECT
      'dump-response',
      json_extract(NEW.response_body_descriptor, '$.key'),
      'dumps/v1/' || NEW.key_id || '/' || strftime('%Y%m%d%H', NEW.created_at / 1000, 'unixepoch') || '/' || NEW.id || '.resp.gz'
    UNION ALL
    SELECT
      'dump-response-upstream',
      json_extract(NEW.response_upstream_body_descriptor, '$.key'),
      'dumps/v1/' || NEW.key_id || '/' || strftime('%Y%m%d%H', NEW.created_at / 1000, 'unixepoch') || '/' || NEW.id || '.resp.up.gz'
  )
  WHERE file_key = expected_key
  ON CONFLICT (file_key) DO UPDATE
  SET owner_kind = excluded.owner_kind, owner_key = excluded.owner_key, state = 'owned', collect_after = NULL
  WHERE claim_token IS NULL;
END;

CREATE TRIGGER dump_records_retire_spilled_files
AFTER DELETE ON dump_records
BEGIN
  INSERT INTO spilled_files (file_key, owner_kind, owner_key, state, collect_after)
  SELECT json_extract(descriptor, '$.key'), owner_kind, json_array(OLD.key_id, OLD.id), 'retired', 0
  FROM (
    SELECT 'dump-request' AS owner_kind, OLD.request_body_descriptor AS descriptor
    UNION ALL
    SELECT 'dump-response', OLD.response_body_descriptor
    UNION ALL
    SELECT 'dump-response-upstream', OLD.response_upstream_body_descriptor
  )
  WHERE descriptor IS NOT NULL
  ON CONFLICT (file_key) DO UPDATE SET state = 'retired', collect_after = 0;
END;
