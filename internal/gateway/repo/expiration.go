package repo

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const SpilledFileStageGraceMS = 3600000

type SpilledFileStore struct{ *database }

func (s *SpilledFileStore) StageInboundPack(ctx context.Context, fileKey, apiKeyID, requestID string, collectAfter int64) error {
	_, err := s.exec(ctx, `INSERT INTO spilled_files(file_key,owner_kind,owner_key,state,collect_after)
 VALUES(?,'inbound-json-pack',json_array(?,?),'staged',?)`, fileKey, apiKeyID, requestID, collectAfter)
	return err
}

func (s *SpilledFileStore) ClaimStagedInboundPack(ctx context.Context, token, fileKey string, now int64) (bool, error) {
	n, err := s.exec(ctx, `UPDATE spilled_files SET claim_token=?,claimed_at=?
 WHERE file_key=? AND owner_kind='inbound-json-pack' AND state='staged' AND claim_token IS NULL`, token, now, fileKey)
	return n != 0, err
}

func (s *SpilledFileStore) ClaimCollectible(ctx context.Context, token string, now, staleClaimedBefore, limit int64) ([]string, error) {
	_, err := s.exec(ctx, `UPDATE spilled_files SET claim_token=?, claimed_at=? WHERE file_key IN (
 SELECT file_key FROM spilled_files WHERE state <> 'owned' AND collect_after<=?
 AND (claim_token IS NULL OR claimed_at<?) ORDER BY collect_after,file_key LIMIT ?)`, token, now, now, staleClaimedBefore, limit)
	if err != nil {
		return nil, err
	}
	return queryAll(ctx, s.database, readColumn[string], "SELECT file_key FROM spilled_files WHERE claim_token=? ORDER BY file_key", token)
}

func (s *SpilledFileStore) Acknowledge(ctx context.Context, token string) (int64, error) {
	return s.exec(ctx, "DELETE FROM spilled_files WHERE claim_token=?", token)
}

type ExpirationSweepStore struct{ *database }
type ExpirationSweepClaim struct {
	Domain, KeyID string
	Revision      int64
}

type ExpirationSweepCompletion struct {
	Kind      string
	NextDueAt *int64
	RetryAt   int64
}

func (s *ExpirationSweepStore) Schedule(ctx context.Context, domain, keyID string, dueAt int64) error {
	_, err := s.exec(ctx, `INSERT INTO expiration_sweeps(domain,key_id,due_at) VALUES(?,?,?)
 ON CONFLICT(domain,key_id) DO UPDATE SET due_at=min(due_at,excluded.due_at),revision=revision+1`, domain, keyID, dueAt)
	return err
}

func (s *ExpirationSweepStore) Claim(ctx context.Context, token string, now, staleClaimedBefore int64) (*ExpirationSweepClaim, error) {
	_, err := s.exec(ctx, `UPDATE expiration_sweeps SET claim_token=?,claimed_at=? WHERE rowid=(
 SELECT rowid FROM expiration_sweeps WHERE due_at<=? AND (claim_token IS NULL OR claimed_at<?)
 ORDER BY due_at,key_id,domain LIMIT 1)`, token, now, now, staleClaimedBefore)
	if err != nil {
		return nil, err
	}
	return first(queryAll(ctx, s.database, func(scan scanFunc) (*ExpirationSweepClaim, error) {
		var c ExpirationSweepClaim
		return &c, scan(&c.Domain, &c.KeyID, &c.Revision)
	}, `SELECT domain,key_id,revision FROM expiration_sweeps WHERE claim_token=?`, token))
}

func (s *ExpirationSweepStore) Complete(ctx context.Context, token string, expectedRevision int64, completion ExpirationSweepCompletion) error {
	const release = "claim_token=NULL,claimed_at=NULL WHERE claim_token=?"
	if completion.Kind == "drained" && completion.NextDueAt == nil {
		if _, err := s.exec(ctx, "DELETE FROM expiration_sweeps WHERE claim_token=? AND revision=?", token, expectedRevision); err != nil {
			return err
		}
		_, err := s.exec(ctx, "UPDATE expiration_sweeps SET "+release, token)
		return err
	}
	if completion.Kind == "partial" {
		_, err := s.exec(ctx, "UPDATE expiration_sweeps SET due_at=?, "+release, completion.RetryAt, token)
		return err
	}
	if completion.NextDueAt == nil {
		return errors.New("expiration sweep completion is missing its next due time")
	}
	_, err := s.exec(ctx, `UPDATE expiration_sweeps SET due_at=CASE WHEN revision=? THEN ? ELSE min(due_at,?) END, `+release, expectedRevision, completion.NextDueAt, completion.NextDueAt, token)
	return err
}

var cleanupSources = map[string]string{"dump_records": "dumps", "responses_items": "responses", "responses_snapshots": "responses"}

func (s *ExpirationSweepStore) BackfillCleanupTracking(ctx context.Context, limit float64) error {
	if limit <= 0 || math.Trunc(limit) != limit || math.IsInf(limit, 0) {
		return fmt.Errorf("Retention cleanup backfill limit must be positive: %s", jsonx.Float(limit))
	}
	type progress struct {
		source string
		cursor int64
	}
	sources, err := queryAll(ctx, s.database, func(scan scanFunc) (progress, error) {
		var p progress
		err := scan(&p.source, &p.cursor)
		return p, err
	}, "SELECT source,next_rowid FROM cleanup_backfills WHERE complete=0 ORDER BY source")
	if err != nil {
		return err
	}
	for i, p := range sources {
		if limit == 0 {
			break
		}
		domain, ok := cleanupSources[p.source]
		if !ok {
			// The source registry also inherits Object.prototype properties.
			switch p.source {
			case "constructor", "__defineGetter__", "__defineSetter__", "hasOwnProperty", "__lookupGetter__", "__lookupSetter__", "isPrototypeOf", "propertyIsEnumerable", "toString", "toLocaleString", "valueOf", "__proto__":
			default:
				return fmt.Errorf("Unknown retention cleanup backfill source: %s", p.source)
			}
		}
		n, err := s.backfillCleanupSource(ctx, p.source, domain, p.cursor, max(1, math.Floor(limit/float64(len(sources)-i))))
		if err != nil {
			return err
		}
		limit -= float64(n)
	}
	return nil
}

type cleanupRow struct {
	rowid       int64
	key, id     string
	descriptors [3]*string
}

func (s *ExpirationSweepStore) backfillCleanupSource(ctx context.Context, source, domain string, cursor int64, limit float64) (int, error) {
	columns := "api_key_id"
	if source == "dump_records" {
		columns = "key_id,id,request_body_descriptor,response_body_descriptor,response_upstream_body_descriptor"
	}
	rows, err := queryAll(ctx, s.database, func(scan scanFunc) (cleanupRow, error) {
		var r cleanupRow
		args := []any{&r.rowid, &r.key}
		if source == "dump_records" {
			args = append(args, &r.id, &r.descriptors[0], &r.descriptors[1], &r.descriptors[2])
		}
		err := scan(args...)
		return r, err
	}, "SELECT rowid,"+columns+" FROM "+source+" WHERE rowid>? ORDER BY rowid LIMIT ?", cursor, limit)
	if err != nil {
		return 0, err
	}
	if len(rows) > 0 {
		keys := make([]string, len(rows))
		for i, r := range rows {
			keys[i] = r.key
		}
		_, err = s.exec(ctx, `INSERT INTO expiration_sweeps(domain,key_id,due_at) SELECT DISTINCT ?,value,0 FROM json_each(?) WHERE true
 ON CONFLICT(domain,key_id) DO UPDATE SET due_at=0,revision=revision+1 WHERE claim_token IS NOT NULL OR due_at>0`, domain, jsonArray(keys))
		if err != nil {
			return 0, err
		}
		if source == "dump_records" {
			if err = s.registerDumpFiles(ctx, rows); err != nil {
				return 0, err
			}
		}
		cursor = rows[len(rows)-1].rowid
	}
	_, err = s.exec(ctx, "UPDATE cleanup_backfills SET next_rowid=max(next_rowid,?),complete=max(complete,?) WHERE source=?", cursor, float64(len(rows)) < limit, source)
	return len(rows), err
}

func decodeDumpBodyDescriptorKey(ctx context.Context, raw, label string) (string, error) {
	value, err := zodx.ParseJSON(raw)
	if err == nil {
		value, err = zodx.Parse(ctx, contracts.DumpBodyDescriptorSchema, value)
	}
	if err != nil {
		return "", jsonx.WithCause(fmt.Errorf("Invalid %s: %s", label, err), err)
	}
	key, _ := value.(*jsonx.Object).String("key")
	return key, nil
}

func (s *ExpirationSweepStore) registerDumpFiles(ctx context.Context, rows []cleanupRow) error {
	fields := []struct{ column, kind, label string }{
		{"request_body_descriptor", "dump-request", "request"},
		{"response_body_descriptor", "dump-response", "response"},
		{"response_upstream_body_descriptor", "dump-response-upstream", "upstream response"},
	}
	files := jsonx.NewArray()
	for _, r := range rows {
		for i, field := range fields {
			if r.descriptors[i] == nil {
				continue
			}
			key, err := decodeDumpBodyDescriptorKey(ctx, *r.descriptors[i], fmt.Sprintf("dump record %s/%s %s body descriptor during expiration backfill", r.key, r.id, field.label))
			if err != nil {
				return err
			}
			files.Append(jsonx.NewObject(
				jsonx.M("fileKey", key),
				jsonx.M("ownerKind", field.kind),
				jsonx.M("keyId", r.key),
				jsonx.M("recordId", r.id),
			))
		}
	}
	if files.Len() == 0 {
		return nil
	}
	_, err := s.exec(ctx, `INSERT INTO spilled_files(file_key,owner_kind,owner_key,state,collect_after)
 SELECT json_extract(incoming.value,'$.fileKey'), json_extract(incoming.value,'$.ownerKind'),
   json_array(records.key_id,records.id), 'owned', NULL
 FROM json_each(?) AS incoming
 JOIN dump_records AS records
   ON records.key_id = json_extract(incoming.value,'$.keyId')
  AND records.id = json_extract(incoming.value,'$.recordId')
 WHERE (
   json_extract(incoming.value,'$.ownerKind') = 'dump-request'
   AND json_extract(records.request_body_descriptor,'$.key') = json_extract(incoming.value,'$.fileKey')
 ) OR (
   json_extract(incoming.value,'$.ownerKind') = 'dump-response'
   AND json_extract(records.response_body_descriptor,'$.key') = json_extract(incoming.value,'$.fileKey')
 ) OR (
   json_extract(incoming.value,'$.ownerKind') = 'dump-response-upstream'
   AND json_extract(records.response_upstream_body_descriptor,'$.key') = json_extract(incoming.value,'$.fileKey')
 )
 ON CONFLICT(file_key) DO NOTHING`, encodeJSON(files))
	return err
}
