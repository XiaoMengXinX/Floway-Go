package dump

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

type memoryFiles struct {
	platform.FileStore
	mu             sync.Mutex
	blobs          map[string][]byte
	ops            *jsonx.Array
	failure        *jsonx.Object
	opened, closed int
}

func (f *memoryFiles) record(op, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops.Append(jsonx.NewArray("files."+op, key))
	if msg, ok := f.failure.String(op); ok {
		return errors.New(msg)
	}
	return nil
}
func (f *memoryFiles) Put(_ context.Context, key string, data []byte) error {
	if err := f.record("put", key); err != nil {
		return err
	}
	f.blobs[key] = bytes.Clone(data)
	return nil
}
func (f *memoryFiles) PutStream(_ context.Context, key string, src io.Reader) error {
	if err := f.record("putStream", key); err != nil {
		return err
	}
	data, err := io.ReadAll(src)
	if err == nil {
		f.mu.Lock()
		f.blobs[key] = data
		f.mu.Unlock()
	}
	return err
}

func (f *memoryFiles) DeleteKeys(_ context.Context, keys []string) error {
	for _, key := range keys {
		if err := f.record("delete", key); err != nil {
			return err
		}
		f.mu.Lock()
		delete(f.blobs, key)
		f.mu.Unlock()
	}
	return nil
}

type trackedFile struct {
	*bytes.Reader
	files *memoryFiles
}

func (f *trackedFile) Close() error { f.files.closed++; return nil }
func (f *memoryFiles) GetStream(_ context.Context, key string) (io.ReadCloser, error) {
	if err := f.record("getStream", key); err != nil {
		return nil, err
	}
	b, ok := f.blobs[key]
	if !ok {
		return nil, nil
	}
	f.opened++
	return &trackedFile{bytes.NewReader(b), f}, nil
}

// Give each scenario a private copy of the same synthetic database.
var databaseImage = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "dump-fixture")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "fixture.db")
	db, err := sqldb.Open(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if _, err = db.Exec("PRAGMA synchronous=OFF; PRAGMA journal_mode=MEMORY"); err != nil {
		return nil, err
	}
	if err = migrations.Apply(context.Background(), db, migrations.Files); err != nil {
		return nil, err
	}
	const stamp = "'2026-01-01T00:00:00.000Z'"
	_, err = db.Exec("UPDATE users SET created_at=" + stamp + "; UPDATE access_records SET created_at=" + stamp + ",updated_at=" + stamp +
		"; UPDATE site_settings SET updated_at=" + stamp + "; UPDATE search_config SET updated_at=" + stamp)
	if err != nil {
		return nil, err
	}
	if err = db.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

func testStore(t testing.TB) (*FileDumpStore, *memoryFiles) {
	t.Helper()
	data, err := databaseImage()
	must(t, err)
	path := filepath.Join(t.TempDir(), "dump.db")
	must(t, os.WriteFile(path, data, 0600))
	db, err := sqldb.Open(path)
	must(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec("PRAGMA synchronous=OFF; PRAGMA journal_mode=MEMORY")
	must(t, err)
	f := &memoryFiles{blobs: map[string][]byte{}, ops: jsonx.NewArray()}
	return NewFileDumpStore(db, f), f
}

func setupRows(c *testvec.Case, db *sql.DB) {
	for _, v := range arr(obj(c.Raw, "setup"), "rows").All() {
		table := v.(*jsonx.Array)
		for _, row := range table.At(1).(*jsonx.Array).All() {
			var cols, marks []string
			var args []any
			for key, val := range row.(*jsonx.Object).All() {
				cols = append(cols, `"`+key+`"`)
				marks = append(marks, "?")
				if n, ok := val.(jsonx.Number); ok {
					val = n.Float64()
				}
				args = append(args, val)
			}
			_, err := db.Exec("INSERT INTO "+table.At(0).(string)+"("+strings.Join(cols, ",")+") VALUES("+strings.Join(marks, ",")+")", args...)
			must(c, err)
		}
	}
}

func snapshot(c *testvec.Case, db *sql.DB) map[string]*jsonx.Array {
	tables, err := db.Query(`SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%'`)
	must(c, err)
	data := map[string]*jsonx.Array{}
	for tables.Next() {
		var name string
		must(c, tables.Scan(&name))
		data[name] = jsonx.NewArray()
	}
	must(c, tables.Err())
	tables.Close()
	for name, result := range data {
		var pk string
		must(c, db.QueryRow("SELECT coalesce(group_concat(name,','),'rowid') FROM (SELECT name FROM pragma_table_info(?) WHERE pk>0 ORDER BY pk)", name).Scan(&pk))
		rows, err := db.Query(`SELECT * FROM "` + name + `" ORDER BY ` + pk)
		must(c, err)
		columns, err := rows.Columns()
		must(c, err)
		values := make([]any, len(columns))
		targets := make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		for rows.Next() {
			must(c, rows.Scan(targets...))
			row := jsonx.NewObject()
			for i, k := range columns {
				row.Set(k, testvec.Normalize(values[i]))
			}
			result.Append(row)
		}
		must(c, rows.Err())
		rows.Close()
	}
	return data
}

func responseFrom(o *jsonx.Object) *contracts.StoredDumpUpstreamResponse {
	if o == nil {
		return nil
	}
	b := obj(o, "body")
	body := contracts.StoredDumpUpstreamBody{Type: str(b, "type")}
	data, _ := b.Field("body").([]byte)
	body.Body = memoryBlob(data, "")
	for _, e := range arr(b, "events").All() {
		body.Events = append(body.Events, e.(*jsonx.Object))
	}
	return &contracts.StoredDumpUpstreamResponse{Status: ptrStatus(o.Field("status")), Headers: headerPairs(arr(o, "headers")), Body: body}
}

func writeCapture(o *jsonx.Object) *contracts.DumpWriteCapture {
	if o == nil {
		return nil
	}
	read := func(r *jsonx.Object) contracts.DumpWriteResponse {
		return contracts.DumpWriteResponse{Body: memoryBlob(r.Field("body").([]byte), ""), Complete: flag(r, "complete"), Error: ptrString(r.Field("error"))}
	}
	result := &contracts.DumpWriteCapture{}
	for _, v := range arr(o, "exchanges").All() {
		x := v.(*jsonx.Object)
		req := obj(x, "request")
		ex := contracts.DumpWriteExchange{UpstreamID: str(x, "upstreamId"), URL: str(req, "url"), Method: str(req, "method"), Headers: headerPairs(arr(req, "headers")),
			Body: memoryBlob(req.Field("body").([]byte), ""), Error: ptrString(x.Field("error"))}
		if r := obj(x, "response"); r != nil {
			ex.Response = &contracts.DumpWriteExchangeResponse{DumpWriteResponse: read(r), Status: int(num(r.Field("status"))), Headers: headerPairs(arr(r, "headers"))}
		}
		result.Exchanges = append(result.Exchanges, ex)
	}
	if r := obj(o, "response"); r != nil {
		res := read(r)
		result.Response = &res
	}
	return result
}

func storeCall(c *testvec.Case, s DumpStore, step *jsonx.Object) (any, error) {
	ctx := c.Context()
	args := c.Decode(step.Field("args")).(*jsonx.Array)
	key := args.At(0).(string)
	switch str(step, "call") {
	case "put":
		raw := args.At(1).(*jsonx.Object)
		req, res := obj(raw, "request"), obj(raw, "response")
		data := req.Field("body").([]byte)
		body := contracts.DumpRequestBody{Kind: "bytes", Bytes: data}
		downstream := responseFrom(res)
		record := contracts.DumpWriteRecord{
			Capture: writeCapture(obj(raw, "capture")), Meta: obj(raw, "meta"),
			Request:  contracts.DumpWriteRequest{Method: str(req, "method"), Path: str(req, "path"), Headers: headerPairs(arr(req, "headers")), Body: body},
			Response: contracts.StoredDumpResponse{Status: downstream.Status, Headers: downstream.Headers, Body: contracts.StoredDumpResponseBody{Type: downstream.Body.Type, Events: downstream.Body.Events, Bytes: downstream.Body.Body.Bytes}, Upstream: responseFrom(obj(res, "upstream"))},
		}
		return jsonx.Undefined, s.Put(ctx, key, record)
	case "openWireStream":
		src, err := s.OpenWireStream(ctx, key, args.At(1).(string))
		if err != nil || src == nil {
			return nil, err
		}
		data, err := ReadStreamBytes(src)
		return string(data), err
	case "list":
		o := args.At(1).(*jsonx.Object)
		return s.List(ctx, key, DumpListOptions{Before: str(o, "before"), BeforeSet: o.Has("before"), Q: str(o, "q"), Failures: flag(o, "failures"), Limit: int(num(o.Field("limit")))})
	case "deleteExpiredBatch":
		return s.DeleteExpiredBatch(ctx, key, num(args.At(1)), int(num(args.At(2))))
	case "findOldestCreatedAt":
		return s.FindOldestCreatedAt(ctx, key)
	}
	c.Fatalf("unknown call %s", str(step, "call"))
	return nil, nil
}

func storeVector(c *testvec.Case) {
	s, files := testStore(c)
	now := num(c.Raw.Field("now"))
	s.now = func() int64 { return now }
	setupRows(c, s.db)
	before := snapshot(c, s.db)
	for _, v := range arr(c.Raw, "steps").All() {
		step := v.(*jsonx.Object)
		if step.Has("now") {
			now = num(step.Field("now"))
		}
		if command, ok := step.String("sql"); ok {
			_, err := s.db.Exec(command)
			must(c, err)
		}
		if failure, ok := step.Object("failFiles"); ok {
			files.failure = failure
		}
		if !step.Has("call") {
			continue
		}
		ids := arr(step, "uuids")
		next := 0
		s.uuid = func() string {
			if next >= ids.Len() {
				c.Fatal("unexpected UUID request")
			}
			next++
			return ids.At(next - 1).(string)
		}
		files.ops = jsonx.NewArray()
		got, err := storeCall(c, s, step)
		checkStep(c, step, got, err)
		if next != ids.Len() {
			c.Error("unused UUID")
		}
		if files.opened != files.closed {
			c.Error("open file after call")
		}
		expectedOps := arr(step, "files")
		if expectedOps == nil {
			expectedOps = jsonx.NewArray()
		}
		c.Diff("files", expectedOps, files.ops)
	}
	after := obj(c.Raw, "after")
	for name, rows := range snapshot(c, s.db) {
		expected, ok := after.Get(name)
		if !ok {
			expected = before[name]
		}
		c.Diff(name, expected, testvec.AnyOrder(rows))
	}
	blobs := jsonx.NewObject()
	for key, data := range files.blobs {
		decoded, err := platform.GunzipBytes(data)
		must(c, err)
		blobs.Set(key, decoded)
	}
	want := obj(c.Raw, "filesAfter")
	if want == nil {
		want = jsonx.NewObject()
	}
	c.Diff("filesAfter", want, testvec.AnyOrder(blobs))
}
