DELETE FROM dump_records WHERE json_extract(response_upstream_body_descriptor, '$.type') = 'capture';

CREATE TABLE dump_record_blobs (
  key_id TEXT NOT NULL CHECK (length(key_id) > 0),
  record_id TEXT NOT NULL CHECK (length(record_id) > 0),
  blob_index INTEGER NOT NULL CHECK (blob_index >= 0),
  file_key TEXT NOT NULL UNIQUE CHECK (length(file_key) > 0),
  PRIMARY KEY (key_id, record_id, blob_index)
) WITHOUT ROWID;

CREATE TRIGGER dump_record_blobs_validate_insert
BEFORE INSERT ON dump_record_blobs
BEGIN
  SELECT RAISE(ABORT, 'Dump blob file was not staged for this record')
  WHERE NOT EXISTS (
    SELECT 1 FROM spilled_files
    WHERE file_key = NEW.file_key
      AND owner_kind = 'dump-blob'
      AND owner_key = json_array(NEW.key_id, NEW.record_id, NEW.blob_index)
      AND state = 'staged'
      AND claim_token IS NULL
  );
END;

CREATE TRIGGER dump_record_blobs_adopt_insert
AFTER INSERT ON dump_record_blobs
BEGIN
  UPDATE spilled_files
  SET state = 'owned', collect_after = NULL
  WHERE file_key = NEW.file_key
    AND owner_kind = 'dump-blob'
    AND owner_key = json_array(NEW.key_id, NEW.record_id, NEW.blob_index)
    AND state = 'staged'
    AND claim_token IS NULL;
END;

CREATE TRIGGER dump_record_blobs_validate_delete
BEFORE DELETE ON dump_record_blobs
BEGIN
  SELECT RAISE(ABORT, 'Owned dump blob file is missing')
  WHERE NOT EXISTS (
    SELECT 1 FROM spilled_files
    WHERE file_key = OLD.file_key
      AND owner_kind = 'dump-blob'
      AND owner_key = json_array(OLD.key_id, OLD.record_id, OLD.blob_index)
      AND state = 'owned'
  );
END;

CREATE TRIGGER dump_record_blobs_retire_delete
AFTER DELETE ON dump_record_blobs
BEGIN
  UPDATE spilled_files
  SET state = 'retired', collect_after = 0
  WHERE file_key = OLD.file_key AND state = 'owned';
END;

CREATE TRIGGER dump_records_delete_blobs
AFTER DELETE ON dump_records
BEGIN
  DELETE FROM dump_record_blobs WHERE key_id = OLD.key_id AND record_id = OLD.id;
END;
