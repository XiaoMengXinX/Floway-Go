package migrations_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
)

const vectorDir = "../testdata/migrations"

// row maps column names to cells in the vectors' JSON encoding.
type row map[string]any

type seedStep struct {
	Insert string `json:"insert"`
	Rows   []row  `json:"rows"`
	SQL    string `json:"sql"`
	Params []any  `json:"params"`
}

type vectorError struct {
	Code     int    `json:"code"`
	Message  string `json:"message"`
	NodeCode string `json:"nodeCode"`
}

func readVectors(t *testing.T, name string, target any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(vectorDir, name))
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func openDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := openScratch(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// openScratch opens a database that need not survive a crash, which saves the
// tests most of their disk writes.
func openScratch(path string) (*sql.DB, error) {
	db, err := sqldb.Open(path)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec("PRAGMA synchronous = OFF; PRAGMA journal_mode = MEMORY"); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// filesThrough returns the embedded migrations up to and including last.
func filesThrough(last string) (fstest.MapFS, error) {
	entries, err := fs.ReadDir(migrations.Files, ".")
	if err != nil {
		return nil, err
	}
	files := fstest.MapFS{}
	for _, entry := range entries {
		if entry.Name() <= last {
			data, err := fs.ReadFile(migrations.Files, entry.Name())
			if err != nil {
				return nil, err
			}
			files[entry.Name()] = &fstest.MapFile{Data: data}
		}
	}
	return files, nil
}

func applyThrough(db *sql.DB, last string) error {
	files, err := filesThrough(last)
	if err != nil {
		return err
	}
	return migrations.Apply(context.Background(), db, files)
}

// snapshot is the database file holding exactly the migrations through one
// level. ready is closed once data or err is set.
type snapshot struct {
	ready chan struct{}
	data  []byte
	err   error
}

// levels builds every level once, each on top of the one before it. A test
// waits only for the level it starts from.
var levels = sync.OnceValues(func() (map[string]*snapshot, error) {
	entries, err := fs.ReadDir(migrations.Files, ".")
	if err != nil {
		return nil, err
	}
	snapshots := map[string]*snapshot{}
	for _, entry := range entries {
		snapshots[entry.Name()] = &snapshot{ready: make(chan struct{})}
	}
	go func() {
		dir, err := os.MkdirTemp("", "migration-levels")
		defer os.RemoveAll(dir)
		path := filepath.Join(dir, "level.db")
		var db *sql.DB
		if err == nil {
			db, err = openScratch(path)
		}
		if err == nil {
			defer db.Close()
		}
		for _, entry := range entries {
			level := snapshots[entry.Name()]
			if err == nil {
				err = applyThrough(db, entry.Name())
			}
			if err == nil {
				level.data, err = os.ReadFile(path)
			}
			level.err = err
			close(level.ready)
		}
	}()
	return snapshots, nil
})

// databaseAt opens a fresh database holding exactly the migrations through level.
func databaseAt(t *testing.T, level string) *sql.DB {
	t.Helper()
	snapshots, err := levels()
	if err != nil {
		t.Fatal(err)
	}
	snapshot, ok := snapshots[level]
	if !ok {
		t.Fatalf("no migration %s", level)
	}
	<-snapshot.ready
	if snapshot.err != nil {
		t.Fatalf("building level %s: %v", level, snapshot.err)
	}
	path := filepath.Join(t.TempDir(), "level.db")
	if err := os.WriteFile(path, snapshot.data, 0o600); err != nil {
		t.Fatal(err)
	}
	return openDB(t, path)
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func quote(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

func bindValue(cell any) (any, error) {
	switch cell := cell.(type) {
	case nil, string, int64:
		return cell, nil
	case json.Number:
		return cell.Int64()
	case map[string]any:
		if text, ok := cell["$real"].(string); ok {
			return strconv.ParseFloat(text, 64)
		}
		if text, ok := cell["$bigint"].(string); ok {
			return strconv.ParseInt(text, 10, 64)
		}
		if text, ok := cell["$bytes"].(string); ok {
			return base64.StdEncoding.DecodeString(text)
		}
	}
	return nil, fmt.Errorf("unknown cell %#v", cell)
}

func insertRow(db execer, table string, values row) (int64, error) {
	columns := slices.Sorted(maps.Keys(values))
	args := make([]any, len(columns))
	names := make([]string, len(columns))
	for i, column := range columns {
		value, err := bindValue(values[column])
		if err != nil {
			return 0, err
		}
		args[i], names[i] = value, quote(column)
	}
	query := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", quote(table),
		strings.Join(names, ", "), strings.TrimSuffix(strings.Repeat("?, ", len(names)), ", "))
	result, err := db.ExecContext(context.Background(), query, args...)
	if err != nil {
		return 0, sqldb.AsError(err)
	}
	return result.RowsAffected()
}

// runStep runs one seed step and returns the number of directly changed rows.
func runStep(db execer, step seedStep) (int64, error) {
	if step.Insert == "" {
		args := make([]any, len(step.Params))
		for i, param := range step.Params {
			value, err := bindValue(param)
			if err != nil {
				return 0, err
			}
			args[i] = value
		}
		result, err := db.ExecContext(context.Background(), step.SQL, args...)
		if err != nil {
			return 0, sqldb.AsError(err)
		}
		return result.RowsAffected()
	}
	var total int64
	for _, values := range step.Rows {
		changes, err := insertRow(db, step.Insert, values)
		if err != nil {
			return total, err
		}
		total += changes
	}
	return total, nil
}

func queryRows(t *testing.T, db execer, query string, args ...any) []row {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	result := []row{}
	for rows.Next() {
		cells := make([]any, len(columns))
		targets := make([]any, len(columns))
		for i := range cells {
			targets[i] = &cells[i]
		}
		if err := rows.Scan(targets...); err != nil {
			t.Fatal(err)
		}
		values := row{}
		for i, column := range columns {
			values[column] = cells[i]
		}
		result = append(result, values)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

func tableRows(t *testing.T, db execer, table string) []row {
	t.Helper()
	return queryRows(t, db, "SELECT * FROM "+quote(table))
}

func tableNames(t *testing.T, db execer) []string {
	t.Helper()
	var names []string
	for _, table := range queryRows(t, db,
		"SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite\\_%' ESCAPE '\\' ORDER BY name") {
		names = append(names, table["name"].(string))
	}
	return names
}

// nonEmptyTables returns the contents of every table except the ledger.
func nonEmptyTables(t *testing.T, db execer) map[string][]row {
	t.Helper()
	tables := map[string][]row{}
	for _, name := range tableNames(t, db) {
		if name == "_migrations" {
			continue
		}
		if rows := tableRows(t, db, name); len(rows) > 0 {
			tables[name] = rows
		}
	}
	return tables
}

func ledger(t *testing.T, db execer) []string {
	t.Helper()
	names := []string{}
	for _, entry := range queryRows(t, db, "SELECT name FROM _migrations ORDER BY rowid") {
		names = append(names, entry["name"].(string))
	}
	return names
}

// matcher compares expected cells with stored values. Cells marked $bind must
// be equal exactly when their labels are.
type matcher struct {
	end      time.Time
	bindings map[string]string
}

// testStart precedes every migration run, including the ones that build levels.
var testStart = time.Now().Truncate(time.Millisecond)

func newMatcher() *matcher {
	return &matcher{end: time.Now(), bindings: map[string]string{}}
}

func (m *matcher) cell(want, got any) bool {
	switch want := want.(type) {
	case nil:
		return got == nil
	case string:
		return got == want
	case json.Number:
		number, err := want.Int64()
		return err == nil && got == number
	case map[string]any:
		return m.marker(want, got)
	}
	return false
}

func (m *matcher) marker(want map[string]any, got any) bool {
	if _, ok := want["$now"]; ok {
		text, _ := got.(string)
		at, err := time.Parse("2006-01-02T15:04:05.000Z", text)
		return err == nil && !at.Before(testStart) && !at.After(m.end)
	}
	if pattern, ok := want["$match"].(string); ok {
		text, isText := got.(string)
		if !isText || !regexp.MustCompile("^(?:"+pattern+")$").MatchString(text) {
			return false
		}
		label, ok := want["$bind"].(string)
		if !ok {
			return true
		}
		if bound, ok := m.bindings[label]; ok {
			return bound == text
		}
		for _, other := range m.bindings {
			if other == text {
				return false
			}
		}
		m.bindings[label] = text
		return true
	}
	if bounds, ok := want["$range"].([]any); ok {
		low, _ := bounds[0].(json.Number).Int64()
		high, _ := bounds[1].(json.Number).Int64()
		number, isInteger := got.(int64)
		return isInteger && low <= number && number <= high
	}
	value, err := bindValue(want)
	if err != nil {
		return false
	}
	if data, ok := value.([]byte); ok {
		stored, isBlob := got.([]byte)
		return isBlob && bytes.Equal(data, stored)
	}
	return got == value
}

func (m *matcher) row(want, got row) bool {
	if len(want) != len(got) {
		return false
	}
	saved := maps.Clone(m.bindings)
	for column, cell := range want {
		value, ok := got[column]
		if !ok || !m.cell(cell, value) {
			m.bindings = saved
			return false
		}
	}
	return true
}

// pair is one expected row together with the stored rows it may equal.
type pair struct {
	want  row
	table string
}

// diffTables compares tables as sets of rows and describes the first difference.
func (m *matcher) diffTables(want, got map[string][]row) string {
	var pending []pair
	for _, table := range slices.Sorted(maps.Keys(want)) {
		if len(want[table]) != len(got[table]) {
			return fmt.Sprintf("%s has %d rows, want %d\ngot  %s\nwant %s",
				table, len(got[table]), len(want[table]), dump(got[table]), dump(want[table]))
		}
		for _, wantRow := range want[table] {
			// A row that matches nothing on its own needs no search.
			if !slices.ContainsFunc(got[table], func(gotRow row) bool {
				return (&matcher{end: m.end, bindings: map[string]string{}}).row(wantRow, gotRow)
			}) {
				return fmt.Sprintf("%s lacks\nwant %s\ngot  %s", table, dump(wantRow), dump(got[table]))
			}
			pending = append(pending, pair{wantRow, table})
		}
	}
	for table := range got {
		if len(want[table]) == 0 && len(got[table]) > 0 {
			return fmt.Sprintf("%s should be empty, got %s", table, dump(got[table]))
		}
	}
	used := map[string][]bool{}
	for table, rows := range got {
		used[table] = make([]bool, len(rows))
	}
	if !m.assign(pending, got, used) {
		return fmt.Sprintf("rows match one by one but not together\nwant %s\ngot  %s", dump(want), dump(got))
	}
	return ""
}

func (m *matcher) assign(pending []pair, got map[string][]row, used map[string][]bool) bool {
	if len(pending) == 0 {
		return true
	}
	next := pending[0]
	for i, gotRow := range got[next.table] {
		if used[next.table][i] {
			continue
		}
		saved := maps.Clone(m.bindings)
		if m.row(next.want, gotRow) {
			used[next.table][i] = true
			if m.assign(pending[1:], got, used) {
				return true
			}
			used[next.table][i] = false
			m.bindings = saved
		}
	}
	return false
}

func dump(value any) string {
	text, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%#v", value)
	}
	return string(text)
}

// diffError compares an error with the expected one. CHECK messages quote the
// constraint's SQL text, so only their code counts.
func diffError(want *vectorError, err error) string {
	if want == nil {
		if err != nil {
			return fmt.Sprintf("unexpected error: %v", err)
		}
		return ""
	}
	if want.NodeCode != "" {
		if err == nil || err.Error() != want.NodeCode+": illegal operation on a directory, read" {
			return fmt.Sprintf("got %v, want %s", err, want.NodeCode)
		}
		return ""
	}
	var sqliteError *sqldb.Error
	if !errors.As(err, &sqliteError) {
		return fmt.Sprintf("got error %v, want %d %s", err, want.Code, want.Message)
	}
	if sqliteError.Code != want.Code || (want.Code != 275 && sqliteError.Message != want.Message) {
		return fmt.Sprintf("got error %d %q, want %d %q", sqliteError.Code, sqliteError.Message, want.Code, want.Message)
	}
	return ""
}
