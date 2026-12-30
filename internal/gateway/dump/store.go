package dump

import (
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type DumpListOptions struct {
	Before    string
	BeforeSet bool // Distinguishes an explicit empty cursor from the first page.
	Q         string
	Failures  bool
	Limit     int
}

type DumpStore interface {
	CreateSession(keyID, recordID string, startedAt int64) SpillSession
	Put(context.Context, string, contracts.DumpWriteRecord) error
	List(context.Context, string, DumpListOptions) ([]contracts.DumpMetadata, error)
	OpenWireStream(context.Context, string, string) (io.ReadCloser, error)
	DeleteExpiredBatch(context.Context, string, int64, int) (int, error)
	FindOldestCreatedAt(context.Context, string) (*int64, error)
}

type FileDumpStoreOptions struct{ SpillThresholdBytes int64 }

type FileDumpStore struct {
	threshold int64
	db        *sql.DB
	files     platform.FileStore
	now       func() int64
	uuid      func() string
}

func nowMS() int64 { return time.Now().UnixMilli() }

func NewFileDumpStore(db *sql.DB, files platform.FileStore, options ...FileDumpStoreOptions) *FileDumpStore {
	return NewFileDumpStoreWithClock(db, files, nowMS, options...)
}

// NewFileDumpStoreWithClock uses now (Unix milliseconds) for retention and staging.
func NewFileDumpStoreWithClock(db *sql.DB, files platform.FileStore, now func() int64, options ...FileDumpStoreOptions) *FileDumpStore {
	threshold := int64(DefaultSpillThresholdBytes)
	if len(options) > 0 {
		threshold = options[0].SpillThresholdBytes
	}
	return &FileDumpStore{threshold: threshold, db: db, files: files, now: now, uuid: uuid.NewString}
}

const dumpFilePrefix = "dumps/v1/"

func hourBucket(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006010215") }
func (s *FileDumpStore) bodyPath(keyID, bucket, id, side string) string {
	return dumpFilePrefix + keyID + "/" + bucket + "/" + id + "-" + s.uuid() + "." + side + ".gz"
}

func (s *FileDumpStore) putGzipStream(ctx context.Context, key string, src io.Reader) error {
	stream := render(func(o *output) {
		gz := gzip.NewWriter(o)
		if _, err := io.Copy(gz, src); err != nil {
			o.err = err
			return
		}
		o.err = gz.Close()
	}, nil)
	defer stream.Close()
	return s.files.PutStream(ctx, key, stream)
}

var sides = [...]string{"req", "resp", "resp.up"}
var owners = [...]string{"dump-request", "dump-response", "dump-response-upstream"}
var labels = [...]string{" request", " response", " upstream response"}

// Stage every key in one autocommitted statement. The record insert takes ownership.
func (s *FileDumpStore) stage(ctx context.Context, keyID, id, bucket string, kinds [3]string) ([3]string, error) {
	var keys [3]string
	var groups []string
	var args []any
	collectAfter := s.now() + repo.SpilledFileStageGraceMS
	for i, kind := range kinds {
		if kind == "" {
			continue
		}
		keys[i] = s.bodyPath(keyID, bucket, id, sides[i])
		groups = append(groups, "(?,?,json_array(?,?),'staged',?)")
		args = append(args, keys[i], owners[i], keyID, id, collectAfter)
	}
	if len(groups) == 0 {
		return keys, nil
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO spilled_files(file_key,owner_kind,owner_key,state,collect_after) VALUES `+strings.Join(groups, ","), args...)
	return keys, sqldb.AsError(err)
}

func (s *FileDumpStore) Put(ctx context.Context, keyID string, record contracts.DumpWriteRecord) error {
	meta, req, res := record.Meta, record.Request, record.Response
	id, _ := meta.String("id")
	completed, _ := meta.Number("completedAt")
	label := "dump record " + id
	bucket := hourBucket(int64(completed.Float64()))
	var kinds [3]string
	if len(req.Body.Bytes) > 0 {
		kinds[0] = "bytes"
	}
	if res.Body.Type == "stream" {
		kinds[1] = "events"
	} else if res.Body.Type == "bytes" && len(res.Body.Bytes) > 0 {
		kinds[1] = "bytes"
	}
	up := res.Upstream
	if record.Capture != nil {
		kinds[2] = "capture"
	} else if up != nil {
		if up.Body.Type == "stream" {
			kinds[2] = "events"
		} else if up.Body.Type == "bytes" && up.Body.Body.Length() > 0 {
			kinds[2] = "bytes"
		}
	}
	keys, err := s.stage(ctx, keyID, id, bucket, kinds)
	if err != nil {
		return err
	}
	var descriptors [3]any
	var blobs []blobRef
	if req.Body.Kind == "spilled" && req.Body.ByteLength > 0 {
		keys[0], kinds[0] = req.Body.FileKey, "bytes"
	}
	for i, kind := range kinds {
		if kind == "" {
			continue
		}
		key := keys[i]
		d := object("key", key, "type", kind)
		var src io.ReadCloser
		switch kind {
		case "capture":
			var doc *jsonx.Object
			doc, blobs, err = s.storeCapture(ctx, keyID, id, bucket, record, label)
			if err != nil {
				return err
			}
			src = JSONToStream(doc)
		case "events":
			events := res.Body.Events
			if i == 2 {
				events = up.Body.Events
			}
			validated, e := ValidateDumpStreamEvents(eventValues(events), label+labels[i]+" events")
			if e != nil {
				return e
			}
			src = JSONToStream(validated)
		case "bytes":
			var b contracts.DumpRequestBody
			var headers []contracts.DumpHeader
			switch i {
			case 0:
				b, headers = req.Body, req.Headers
			case 1:
				b.Bytes, headers = res.Body.Bytes, res.Headers
			case 2:
				b, headers = up.Body.Body.DumpRequestBody, up.Headers
				if b.Kind == "spilled" {
					return fmt.Errorf("Standalone upstream body cannot reference a capture blob: %s", b.FileKey)
				}
			}
			d.Set("encoding", bodyEncoding(b, headers))
			if b.Kind != "spilled" {
				src = BytesToStream(b.Bytes)
			}
		}
		if src != nil {
			err = s.putGzipStream(ctx, key, src)
			src.Close()
			if err != nil {
				return err
			}
		}
		descriptors[i], err = EncodeDumpBodyDescriptor(d, label+labels[i]+" body descriptor")
		if err != nil {
			return err
		}
	}
	metadata, err := EncodePersistedDumpMetadata(meta, label+" metadata")
	if err != nil {
		return err
	}
	headers, err := EncodeDumpHeaders(headerValues(req.Headers), label+" request headers")
	if err != nil {
		return err
	}
	var responseHeaders any
	if res.Body.Type != "none" {
		responseHeaders, err = EncodeDumpHeaders(headerValues(res.Headers), label+" response headers")
		if err != nil {
			return err
		}
	}
	var upstreamID any
	if u, ok := meta.Object("upstream"); ok {
		upstreamID = u.Field("id")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return sqldb.AsError(err)
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO dump_records(key_id,id,created_at,upstream_id,meta_json,
 request_headers_json,response_headers_json,request_body_descriptor,response_body_descriptor,response_upstream_body_descriptor)
 VALUES(?,?,?,?,?,?,?,?,?,?)`, keyID, id, completed.Float64(), upstreamID, metadata, headers, responseHeaders, descriptors[0], descriptors[1], descriptors[2])
	if err != nil {
		return sqldb.AsError(err)
	}
	if len(blobs) > 0 {
		args := make([]any, 0, 4*len(blobs))
		for _, blob := range blobs {
			args = append(args, keyID, id, blob.index, blob.key)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO dump_record_blobs(key_id,record_id,blob_index,file_key) VALUES `+strings.TrimSuffix(strings.Repeat("(?,?,?,?),", len(blobs)), ","), args...)
		if err != nil {
			return sqldb.AsError(err)
		}
	}
	return sqldb.AsError(tx.Commit())
}

func fetchBodyStream(ctx context.Context, files platform.FileStore, key string) (io.ReadCloser, error) {
	stream, err := files.GetStream(ctx, key)
	if err != nil {
		return nil, err
	}
	if stream == nil {
		return nil, fmt.Errorf("dump body missing for key=%s", key)
	}
	// readBody owns the handle, including when the decoder closes on corruption.
	return struct {
		io.Reader
		io.Closer
	}{httpx.NewGzipReader(io.NopCloser(stream)), stream}, nil
}

type metadataRow struct {
	id, meta   string
	upstreamID *string
	name       *string
	kind, hue  any
}

func (r metadataRow) hydrateUpstream() (any, error) {
	if r.upstreamID == nil || r.name == nil {
		return nil, nil
	}
	id := *r.upstreamID
	kind := columnValue(r.kind)
	if err := shared.AssertUpstreamKind(jsString(kind)); err != nil {
		return nil, jsonx.WithCause(errors.New("Invalid upstream kind for "+id), err)
	}
	hue, err := shared.NormalizeUpstreamHue(columnValue(r.hue))
	if err != nil {
		return nil, jsonx.WithCause(errors.New("Invalid upstream hue for "+id), err)
	}
	return upstreamRef(id, *r.name, kind, hue), nil
}

// jsString converts a database value to the string that JavaScript's String
// produces for it; null becomes the empty string.
func jsString(value any) string {
	switch value := value.(type) {
	case nil:
		return ""
	case string:
		return value
	case bool:
		if value {
			return "true"
		}
		return "false"
	case []byte:
		parts := make([]string, len(value))
		for i, b := range value {
			parts[i] = strconv.Itoa(int(b))
		}
		return strings.Join(parts, ",")
	case jsonx.Number:
		return value.String()
	}
	return ""
}

// columnValue converts a database value to the JSON value that node:sqlite
// returns for it.
func columnValue(value any) jsonx.Value {
	switch value := value.(type) {
	case nil, bool, string, []byte:
		return value
	case int64:
		return jsonx.Int(value)
	case float64:
		return jsonx.Float(value)
	}
	return nil
}

func (r metadataRow) decode() (contracts.DumpMetadata, error) {
	meta, err := DecodePersistedDumpMetadata(r.meta, "dump record "+r.id+" metadata")
	if err != nil {
		return nil, err
	}
	upstream, err := r.hydrateUpstream()
	if err != nil {
		return nil, err
	}
	meta.Set("upstream", upstream)
	return meta, nil
}

const metaColumns = `SELECT d.id,d.meta_json,d.upstream_id,u.name,u.kind,u.hue `
const visible = ` FROM dump_records d JOIN api_keys k ON k.id=d.key_id
 LEFT JOIN upstreams u ON u.id=d.upstream_id
 WHERE d.key_id=? AND k.deleted_at IS NULL AND d.created_at>=?-k.dump_retention_seconds*1000`

func (s *FileDumpStore) List(ctx context.Context, keyID string, opts DumpListOptions) ([]contracts.DumpMetadata, error) {
	query := metaColumns + visible
	args := []any{keyID, s.now()}
	if opts.BeforeSet || opts.Before != "" {
		query += ` AND (d.created_at,d.id)<(SELECT created_at,id FROM dump_records WHERE key_id=? AND id=?)`
		args = append(args, keyID, opts.Before)
	}
	if opts.Failures {
		query += ` AND (json_extract(d.meta_json,'$.error') IS NOT NULL OR json_extract(d.meta_json,'$.status')>=400
 OR json_extract(d.meta_json,'$.clientDisconnected')=1)`
	}
	if opts.Q != "" {
		query += ` AND instr(lower(d.id||' '||coalesce(json_extract(d.meta_json,'$.path'),'')||' '||
 coalesce(json_extract(d.meta_json,'$.model'),'')||' '||coalesce(u.name,'')||' '||
 coalesce(json_extract(d.meta_json,'$.status'),'')||' '||
 coalesce(json_extract(d.meta_json,'$.error.reason'),json_extract(d.meta_json,'$.error.kind'),'')),lower(?))>0`
		args = append(args, opts.Q)
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY d.created_at DESC,d.id DESC LIMIT ?", append(args, opts.Limit)...)
	if err != nil {
		return nil, sqldb.AsError(err)
	}
	defer rows.Close()
	result := []contracts.DumpMetadata{}
	for rows.Next() {
		var r metadataRow
		if err := rows.Scan(&r.id, &r.meta, &r.upstreamID, &r.name, &r.kind, &r.hue); err != nil {
			return nil, err
		}
		meta, err := r.decode()
		if err != nil {
			return nil, err
		}
		result = append(result, meta)
	}
	if err := rows.Err(); err != nil {
		return nil, sqldb.AsError(err)
	}
	return result, nil
}

func (s *FileDumpStore) DeleteExpiredBatch(ctx context.Context, keyID string, now int64, limit int) (int, error) {
	const prefix = `DELETE FROM dump_records WHERE rowid IN (SELECT rowid FROM dump_records WHERE key_id=? AND `
	const suffix = ` ORDER BY created_at,rowid LIMIT ?)`
	const retention = `(SELECT dump_retention_seconds FROM api_keys WHERE id=? AND deleted_at IS NULL)`
	result, err := s.db.ExecContext(ctx, prefix+"created_at<?-"+retention+"*1000"+suffix, keyID, now, keyID, limit)
	if err != nil {
		return 0, sqldb.AsError(err)
	}
	n, err := result.RowsAffected()
	if err != nil || int(n) >= limit {
		return int(n), err
	}
	result, err = s.db.ExecContext(ctx, prefix+retention+" IS NULL"+suffix, keyID, keyID, limit-int(n))
	if err != nil {
		return 0, sqldb.AsError(err)
	}
	m, err := result.RowsAffected()
	return int(n + m), err
}

func (s *FileDumpStore) FindOldestCreatedAt(ctx context.Context, keyID string) (*int64, error) {
	var first *int64
	err := s.db.QueryRowContext(ctx, "SELECT min(created_at) FROM dump_records WHERE key_id=?", keyID).Scan(&first)
	return first, sqldb.AsError(err)
}
