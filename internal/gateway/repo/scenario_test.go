package repo

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// migrated is the content of a database file with every migration applied and
// the times that these have written set to a fixed one.
var migrated = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "repo-migrated")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "floway.db")
	db, err := sqldb.Open(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA synchronous = OFF; PRAGMA journal_mode = MEMORY"); err != nil {
		return nil, err
	}
	if err := migrations.Apply(context.Background(), db, migrations.Files); err != nil {
		return nil, err
	}
	const at = "'2026-01-01T00:00:00.000Z'"
	if _, err := db.Exec("UPDATE users SET created_at = " + at + "; UPDATE access_records SET created_at = " + at + ", updated_at = " + at +
		"; UPDATE site_settings SET updated_at = " + at + "; UPDATE search_config SET updated_at = " + at); err != nil {
		return nil, err
	}
	if err := db.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

func openMigrated(t testing.TB) *sql.DB {
	t.Helper()
	data, err := migrated()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "floway.db")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sqldb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec("PRAGMA synchronous = OFF; PRAGMA journal_mode = MEMORY"); err != nil {
		t.Fatal(err)
	}
	return db
}

// memoryFiles is a file store that records what is read.
type memoryFiles struct {
	mu    sync.Mutex
	files map[string][]byte
	gets  []string
	hook  func(key string) (missing bool) // for the next Get only
}

func (m *memoryFiles) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	m.gets = append(m.gets, key)
	hook := m.hook
	m.hook = nil
	m.mu.Unlock()
	if hook != nil && hook(key) {
		return nil, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.files[key], nil
}

func (m *memoryFiles) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	data, err := m.Get(ctx, key)
	if data == nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (m *memoryFiles) Put(_ context.Context, key string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[key] = bytes.Clone(data)
	return nil
}

func (m *memoryFiles) PutStream(ctx context.Context, key string, content io.Reader) error {
	data, err := io.ReadAll(content)
	if err != nil {
		return err
	}
	return m.Put(ctx, key, data)
}

func (m *memoryFiles) DeleteKeys(_ context.Context, keys []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, key := range keys {
		delete(m.files, key)
	}
	return nil
}

var _ platform.FileStore = (*memoryFiles)(nil)

// scenario runs one vector of a SQL store.
type scenario struct {
	*testvec.Case
	db        *sql.DB
	repo      *Repo
	files     *memoryFiles
	mu        sync.Mutex
	now       time.Time
	random    []byte
	mutations []mutatorCall
}

type mutatorCall struct {
	current jsonx.Value
	version int64
}

func (s *scenario) clock() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now
}

// Read hands out the recorded random bytes.
func (s *scenario) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.random) < len(p) {
		return 0, fmt.Errorf("unexpected request for %d random bytes", len(p))
	}
	n := copy(p, s.random)
	s.random = s.random[n:]
	return n, nil
}

func (s *scenario) exec(query string, args ...any) int64 {
	s.Helper()
	result, err := s.db.Exec(query, args...)
	if err != nil {
		s.Fatalf("%s: %v", query, err)
	}
	changes, _ := result.RowsAffected()
	return changes
}

func quoted(name string) string { return `"` + name + `"` }

func (s *scenario) setup() {
	s.Helper()
	setup, _ := s.Raw.Object("setup")
	rows, _ := setup.Array("rows")
	for _, item := range rows.All() {
		table := item.(*jsonx.Array)
		for _, row := range table.At(1).(*jsonx.Array).All() {
			var columns, marks []string
			var args []any
			for column, cell := range row.(*jsonx.Object).All() {
				columns = append(columns, quoted(column))
				marks = append(marks, "?")
				args = append(args, sqlArg(s.Decode(cell)))
			}
			s.exec("INSERT INTO "+quoted(table.At(0).(string))+" ("+strings.Join(columns, ", ")+") VALUES ("+strings.Join(marks, ", ")+")", args...)
		}
	}
	statements, _ := setup.Array("sql")
	for _, statement := range statements.All() {
		s.exec(statement.(string))
	}
	files, _ := setup.Object("files")
	for key, data := range files.All() {
		s.files.files[key] = s.Decode(data).([]byte)
	}
}

func sqlArg(value any) any {
	if number, ok := value.(jsonx.Number); ok {
		if integer, ok := number.SafeInteger(); ok {
			return integer
		}
		return number.Float64()
	}
	return value
}

// tableOrders replaces the primary key of tables that have none, or another
// one, in vectors.
var tableOrders = map[string]string{
	"usage":               "key_id, model, upstream, hour, pricing_selector, metric",
	"usage_requests":      "key_id, model, upstream, hour, pricing_selector",
	"responses_items":     "api_key_id, id",
	"responses_snapshots": "api_key_id, id",
}

func (s *scenario) dump(table string) *jsonx.Array {
	s.Helper()
	order := tableOrders[table]
	if order == "" {
		err := s.db.QueryRow("SELECT group_concat(name, ', ') FROM (SELECT name FROM pragma_table_info(?) WHERE pk > 0 ORDER BY pk)", table).Scan(&order)
		if err != nil {
			s.Fatal(err)
		}
	}
	rows, err := s.db.Query("SELECT * FROM " + quoted(table) + " ORDER BY " + order)
	if err != nil {
		s.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		s.Fatal(err)
	}
	dumped := jsonx.NewArray()
	for rows.Next() {
		cells := make([]any, len(columns))
		targets := make([]any, len(columns))
		for i := range cells {
			targets[i] = &cells[i]
		}
		if err := rows.Scan(targets...); err != nil {
			s.Fatal(err)
		}
		row := jsonx.NewObject()
		for i, column := range columns {
			switch cell := cells[i].(type) {
			case int64:
				row.Set(column, jsonx.Int(cell))
			case float64:
				row.Set(column, realCell(cell))
			case string:
				row.Set(column, anonymousHash(cell))
			default:
				row.Set(column, cell)
			}
		}
		dumped.Append(row)
	}
	if err := rows.Err(); err != nil {
		s.Fatal(err)
	}
	return dumped
}

func (s *scenario) dumpAll() map[string]*jsonx.Array {
	s.Helper()
	rows, err := s.db.Query("SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%'")
	if err != nil {
		s.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			s.Fatal(err)
		}
		names = append(names, name)
	}
	rows.Close()
	tables := map[string]*jsonx.Array{}
	for _, name := range names {
		tables[name] = s.dump(name)
	}
	return tables
}

// objectHash is the part of a file key that depends on the gzip implementation.
var objectHash = regexp.MustCompile(`(responses-items/v3/objects/[0-9a-f]{64}/[0-9a-f]{64}/)[0-9a-f]{64}-`)

func anonymousHash(text string) string { return objectHash.ReplaceAllString(text, "$1{sha256}-") }

func runScenario(c *testvec.Case) {
	s := &scenario{Case: c, db: openMigrated(c), files: &memoryFiles{files: map[string][]byte{}}}
	s.repo = New(s.db, Options{FileStore: s.files, Now: s.clock, Random: s})
	now, _ := c.Raw.Number("now")
	s.now = time.UnixMilli(int64(now.Float64()))
	s.setup()
	before := s.dumpAll()
	steps, _ := c.Raw.Array("steps")
	for i, step := range steps.All() {
		// The damaged-file vector records the reads and final digest, but
		// the external file changes between calls are not SQL steps.
		if c.Raw.Field("name") == "restaging missing and substituted blob bytes" && i >= 2 {
			keys := step.(*jsonx.Object).Field("fileGets").(*jsonx.Array)
			key := keys.At(0).(string)
			switch i {
			case 2:
				delete(s.files.files, key)
			case 3:
				s.files.files[key] = make([]byte, 3)
			case 4:
				s.files.files[key] = make([]byte, 24577)
			}
		}
		s.step(fmt.Sprintf("step %d", i), step.(*jsonx.Object))
	}
	after := s.dumpAll()
	want, _ := c.Raw.Object("after")
	for _, table := range slices.Sorted(maps.Keys(after)) {
		if rows, listed := want.Get(table); listed {
			if table == "spilled_files" && strings.Contains(encodeJSON(rows), "{sha256}") {
				// The primary key sorts by the implementation-dependent gzip digest.
				s.diffUnordered("after "+table, c.Expect(rows).(*jsonx.Array), after[table])
			} else {
				c.Diff("after "+table, rows, testvec.AnyOrder(after[table]))
			}
		} else {
			c.Diff("unchanged "+table, before[table], after[table])
		}
	}
	if files, ok := c.Raw.Object("filesAfter"); ok {
		got := jsonx.NewObject()
		for key, data := range s.files.files {
			got.Set(anonymousHash(key), data)
		}
		c.Diff("files", files, testvec.AnyOrder(got))
	}
}

func (s *scenario) step(label string, step *jsonx.Object) {
	s.Helper()
	if now, ok := step.Number("now"); ok {
		s.mu.Lock()
		s.now = time.UnixMilli(int64(now.Float64()))
		s.mu.Unlock()
	}
	if hook, ok := step.Object("fileGetHook"); ok {
		queries, _ := hook.Array("sql")
		missing := hook.Has("return")
		s.files.hook = func(string) bool {
			for _, query := range queries.All() {
				s.exec(query.(string))
			}
			return missing
		}
		return
	}
	if query, ok := step.String("sql"); ok {
		params, _ := step.Array("params")
		var args []any
		for _, param := range params.All() {
			args = append(args, sqlArg(s.Decode(param)))
		}
		changes := s.exec(query, args...)
		if want, ok := step.Get("changes"); ok {
			s.Diff(label+" changes", want, changes)
		}
		return
	}
	if tables, ok := step.Array("dump"); ok {
		rows, _ := step.Object("rows")
		for _, table := range tables.All() {
			s.Diff(label+" dump", rows.Field(table.(string)), testvec.AnyOrder(s.dump(table.(string))))
		}
		return
	}
	random, _ := step.Array("random")
	s.random = nil
	for _, text := range random.All() {
		data, err := hex.DecodeString(text.(string))
		if err != nil {
			s.Fatal(err)
		}
		s.random = append(s.random, data...)
	}
	s.files.gets = nil
	s.mutations = nil
	if calls, ok := step.Array("concurrent"); ok {
		var group sync.WaitGroup
		outcomes := make([]func(), calls.Len())
		for i, call := range calls.All() {
			group.Go(func() { outcomes[i] = s.call(fmt.Sprintf("%s.%d", label, i), call.(*jsonx.Object)) })
		}
		group.Wait()
		for _, check := range outcomes {
			check()
		}
	} else {
		s.call(label, step)()
	}
	if len(s.random) > 0 {
		s.Errorf("%s: %d random bytes unused", label, len(s.random))
	}
	if gets, ok := step.Get("fileGets"); ok {
		got := []string{}
		for _, key := range s.files.gets {
			got = append(got, anonymousHash(key))
		}
		s.Diff(label+" file gets", gets, got)
	}
	if calls, ok := step.Get("mutatorCalls"); ok {
		got := jsonx.NewArray()
		for _, call := range s.mutations {
			got.Append(jsonx.NewObject(jsonx.M("current", call.current), jsonx.M("version", jsonx.Int(call.version))))
		}
		s.Diff(label+" mutator calls", calls, testvec.AnyOrder(got))
	}
}

// call runs a call and returns the comparison of its outcome.
func (s *scenario) call(label string, step *jsonx.Object) func() {
	name, _ := step.String("call")
	label += " " + name
	rawArgs, _ := step.Array("args")
	var args []any
	for _, arg := range rawArgs.All() {
		args = append(args, s.Decode(arg))
	}
	result, err := s.dispatch(name, args)
	return func() {
		s.Helper()
		if want, ok := step.Object("error"); ok {
			message, _ := want.String("message")
			if err == nil {
				s.Errorf("%s: got %v, want error %s", label, result, message)
				return
			}
			var sqlite *sqldb.Error
			if isSQLite, _ := want.Bool("sqlite"); isSQLite != errors.As(err, &sqlite) {
				s.Errorf("%s: got %T, SQLite error is %v", label, err, isSQLite)
			}
			if errorName, ok := want.String("name"); ok && errorName != testvec.ErrorName(err) {
				s.Errorf("%s: got %s (%v), want %s", label, testvec.ErrorName(err), err, errorName)
			}
			if err.Error() != message {
				s.Errorf("%s:\n got %s\nwant %s", label, err, message)
			}
			return
		}
		if err != nil {
			s.Errorf("%s: %v", label, err)
			return
		}

		got := jsonForm(reflect.ValueOf(result))
		if name == "spilledFiles.claimCollectible" && got != nil {
			a := got.(*jsonx.Array)
			for i, k := range a.All() {
				a.Set(i, anonymousHash(k.(string)))
			}
		}
		if unordered, _ := step.Bool("unordered"); unordered {
			if list, ok := s.Expect(step.Field("result")).(*jsonx.Array); ok {
				s.diffUnordered(label, list, got.(*jsonx.Array))
				return
			}
		}
		s.Diff(label, step.Field("result"), testvec.AnyOrder(got))
	}
}

func (s *scenario) diffUnordered(label string, want, got *jsonx.Array) {
	s.Helper()
	remaining := slices.Clone(got.Items())
	for _, item := range want.All() {
		i := slices.IndexFunc(remaining, func(candidate any) bool { return testvec.Diff(item, testvec.AnyOrder(candidate)) == "" })
		if i < 0 {
			s.Errorf("%s: missing %v", label, item)
			continue
		}
		remaining = slices.Delete(remaining, i, i+1)
	}
	if len(remaining) > 0 {
		s.Errorf("%s: unexpected %v", label, remaining)
	}
}

type customCall func(ctx context.Context, s *scenario, args []any) (any, error)

func (s *scenario) dispatch(name string, args []any) (any, error) {
	ctx := context.Background()
	if custom := customCalls[name]; custom != nil {
		return custom(ctx, s, args)
	}
	target := reflect.ValueOf(s.repo)
	store, method, nested := strings.Cut(name, ".")
	if nested {
		target = target.Elem().FieldByNameFunc(func(field string) bool { return strings.EqualFold(field, store) })
	} else {
		method = store
	}
	if !target.IsValid() {
		return nil, fmt.Errorf("no store for %s", name)
	}
	var function reflect.Value
	for i := range target.NumMethod() {
		if strings.EqualFold(target.Type().Method(i).Name, method) {
			function = target.Method(i)
		}
	}
	if !function.IsValid() {
		return nil, fmt.Errorf("no method for %s", name)
	}
	in := []reflect.Value{reflect.ValueOf(ctx)}
	n := function.Type().NumIn()
	if function.Type().IsVariadic() {
		n--
	}
	for i := 1; i < n; i++ {
		var arg any = jsonx.Undefined
		if i <= len(args) {
			arg = args[i-1]
		}
		in = append(in, goForm(arg, function.Type().In(i)))
	}
	out := function.Call(in)
	err, _ := out[len(out)-1].Interface().(error)
	if len(out) == 1 {
		return jsonx.Undefined, err
	}
	return out[0].Interface(), err
}
