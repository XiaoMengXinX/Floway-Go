package sqldb

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestOpenSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a?b#c%20d é.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE t (x)"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	for pragma, want := range map[string]string{
		"foreign_keys":       "1",
		"legacy_alter_table": "0",
		"defer_foreign_keys": "0",
		"recursive_triggers": "0",
		"journal_mode":       "delete",
		"synchronous":        "2",
		"busy_timeout":       "0",
	} {
		var got string
		if err := db.QueryRow("PRAGMA " + pragma).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s = %s, want %s", pragma, got, want)
		}
	}
}

func TestOpenCreatesParentDirectories(t *testing.T) {
	t.Chdir(t.TempDir())
	for range 2 {
		db, err := Open("./data/nested/floway.db")
		if err != nil {
			t.Fatal(err)
		}
		db.Close()
	}
	if _, err := os.Stat("data/nested/floway.db"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("file", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open("file/floway.db"); err == nil {
		t.Error("opened a database below a file")
	}
}

func openMemory(t *testing.T, schema string) *sql.DB {
	t.Helper()
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestStatementResults(t *testing.T) {
	db := openMemory(t, `
		CREATE TABLE parent (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT UNIQUE);
		CREATE TABLE child (parent_id INTEGER REFERENCES parent (id) ON DELETE CASCADE);
		CREATE TABLE log (x);
		CREATE TRIGGER parent_log AFTER INSERT ON parent BEGIN INSERT INTO log VALUES (1), (2), (3); END;`)
	for _, step := range []struct {
		query           string
		changes, lastID int64
	}{
		{"INSERT INTO parent (name) VALUES ('a'), ('b')", 2, 2},
		{"INSERT INTO parent (name) VALUES ('a') ON CONFLICT DO NOTHING", 0, 2},
		{"INSERT INTO parent (name) VALUES ('c') RETURNING id", 1, 4},
		{"INSERT INTO child VALUES (1), (1), (2)", 3, 3},
		{"UPDATE parent SET name = name", 3, 3},
		{"DELETE FROM parent WHERE id = 1", 1, 3},
		{"DELETE FROM parent WHERE id = 1", 0, 3},
	} {
		result, err := db.Exec(step.query)
		if err != nil {
			t.Fatalf("%s: %v", step.query, err)
		}
		changes, _ := result.RowsAffected()
		lastID, _ := result.LastInsertId()
		if changes != step.changes || lastID != step.lastID {
			t.Errorf("%s: %d changes, last id %d", step.query, changes, lastID)
		}
	}
}

func TestValueTypes(t *testing.T) {
	db := openMemory(t, "CREATE TABLE t (id INTEGER PRIMARY KEY, x, i INTEGER)")
	for _, test := range []struct{ bound, read, integer any }{
		{nil, nil, nil},
		{int64(3), int64(3), int64(3)},
		{float64(3), float64(3), int64(3)},
		{1.5, 1.5, 1.5},
		{"3", "3", int64(3)},
		{"a\x00é", "a\x00é", "a\x00é"},
		{"", "", ""},
		{[]byte{0, 255}, []byte{0, 255}, []byte{0, 255}},
		{[]byte{}, []byte{}, []byte{}},
	} {
		if _, err := db.Exec("INSERT OR REPLACE INTO t VALUES (1, ?1, ?1)", test.bound); err != nil {
			t.Fatal(err)
		}
		var read, integer any
		if err := db.QueryRow("SELECT x, i FROM t").Scan(&read, &integer); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(read, test.read) || !reflect.DeepEqual(integer, test.integer) {
			t.Errorf("%#v read as %#v and %#v", test.bound, read, integer)
		}
	}
}

func TestIntegerRange(t *testing.T) {
	db := openMemory(t, `CREATE TABLE t (x INTEGER);
		INSERT INTO t VALUES (9007199254740991), (-9007199254740991), (9007199254740992), (-9007199254740992)`)
	read := func(name string, row *sql.Row, want string) {
		t.Helper()
		var value any
		err := row.Scan(&value)
		if want == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			return
		}
		var rangeError *jsonx.RangeError
		if !errors.As(err, &rangeError) ||
			rangeError.Message != "Value is too large to be represented as a JavaScript number: "+want {
			t.Errorf("%s: got %v", name, err)
		}
	}
	for i, want := range []string{"", "", "9007199254740992", "-9007199254740992"} {
		read("query", db.QueryRow("SELECT x FROM t WHERE rowid = ?", i+1), want)
	}
	prepared, err := db.Prepare("SELECT x FROM t WHERE rowid = 3")
	if err != nil {
		t.Fatal(err)
	}
	read("prepared", prepared.QueryRow(), "9007199254740992")
	prepared.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	read("transaction", tx.QueryRow("SELECT x FROM t WHERE rowid = 4"), "-9007199254740992")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	// Only reading converts, so a statement may still use the value.
	read("text", db.QueryRow("SELECT CAST(x AS TEXT) FROM t WHERE rowid = 3"), "")
}

func TestTransactionIsAtomic(t *testing.T) {
	db := openMemory(t, "CREATE TABLE t (x UNIQUE)")
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO t VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec("INSERT INTO t VALUES (1)")
	if err = AsError(err); err == nil || err.Error() != "UNIQUE constraint failed: t.x" {
		t.Errorf("got %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM t").Scan(&count); err != nil || count != 0 {
		t.Errorf("count = %d, err = %v", count, err)
	}
}

func TestInMemoryDatabaseSurvivesIdleAndCancellation(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE t (x)"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := db.ExecContext(ctx, "INSERT INTO t VALUES (1)"); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM t").Scan(&count); err != nil || count != 0 {
		t.Fatalf("count = %d, err = %v", count, err)
	}
}

func TestAsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.db")
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if _, err := first.Exec("CREATE TABLE t (x UNIQUE); INSERT INTO t VALUES (1)"); err != nil {
		t.Fatal(err)
	}

	check := func(name string, err error, code int, message string) {
		t.Helper()
		var sqliteError *Error
		if !errors.As(AsError(err), &sqliteError) {
			t.Fatalf("%s: got %v", name, err)
		}
		if sqliteError.Code != code || sqliteError.Message != message {
			t.Errorf("%s: got %d %q", name, sqliteError.Code, sqliteError.Message)
		}
	}
	_, err = first.Exec("INSERT INTO t VALUES (1)")
	check("unique", err, 2067, "UNIQUE constraint failed: t.x")
	_, err = first.Exec("NOPE")
	check("syntax", err, 1, `near "NOPE": syntax error`)

	tx, err := first.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO t VALUES (2)"); err != nil {
		t.Fatal(err)
	}
	_, err = second.Exec("INSERT INTO t VALUES (3)")
	check("busy", err, 5, "database is locked")

	_, err = Open(t.TempDir())
	check("open", err, 14, "unable to open database file")

	if AsError(nil) != nil {
		t.Error("nil changed")
	}
	if other := errors.New("other"); AsError(other) != other {
		t.Error("foreign error changed")
	}
}

func TestPreparedStatementBoundary(t *testing.T) {
	db := openMemory(t, "CREATE TABLE t(x); CREATE TABLE log(y)")
	for _, query := range []string{
		`CREATE TRIGGER writes AFTER INSERT ON t BEGIN
			INSERT INTO log VALUES('a;b'); INSERT INTO log VALUES(NEW.x); END;
			INSERT INTO t VALUES(3)`,
		`; -- ; ?
			/* ; ? */ INSERT INTO t VALUES(1); INSERT INTO t VALUES(2)`,
	} {
		stmt, err := db.Prepare(query)
		if err != nil {
			t.Fatal(err)
		}
		_, err = stmt.Exec()
		stmt.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	var values string
	if err := db.QueryRow("SELECT group_concat(y, ',') FROM log").Scan(&values); err != nil || values != "a;b,1" {
		t.Fatalf("log = %q, err = %v", values, err)
	}
	stmt, err := db.Prepare(`SELECT 1 AS x; SELECT 2 AS x`)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	var x int
	if err := stmt.QueryRow().Scan(&x); err != nil || x != 1 {
		t.Fatalf("x = %d, err = %v", x, err)
	}
	if err := db.QueryRow(`SELECT 'a'';b'; SELECT 2`).Scan(&values); err != nil || values != "a';b" {
		t.Fatalf("values = %q, err = %v", values, err)
	}
}

func TestUnboundParameters(t *testing.T) {
	db := openMemory(t, "CREATE TABLE t(x)")
	stmt, err := db.Prepare("INSERT INTO t VALUES(?)")
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	if _, err := stmt.Exec(4); err != nil {
		t.Fatal(err)
	}
	result, err := stmt.Exec()
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); n != 1 || err != nil {
		t.Fatalf("changed %d, err = %v", n, err)
	}
	if _, err := db.Exec("INSERT INTO t VALUES(?)"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM t WHERE x IS NULL").Scan(&count); err != nil || count != 2 {
		t.Fatalf("NULL count = %d, err = %v", count, err)
	}
	for _, query := range []string{"SELECT ? AS x", "SELECT ?2", "SELECT :missing", "SELECT @missing", "SELECT $missing"} {
		read, err := db.Prepare(query)
		if err != nil {
			t.Fatal(err)
		}
		var value any
		err = read.QueryRow().Scan(&value)
		read.Close()
		if err != nil || value != nil {
			t.Errorf("%s = %v, err = %v", query, value, err)
		}
	}
	var first, second any
	if err := db.QueryRow("SELECT ?, ?", 8).Scan(&first, &second); err != nil || first != int64(8) || second != nil {
		t.Errorf("partial bind = %v, %v, err = %v", first, second, err)
	}
}

func TestIdentifiersAndInvalidText(t *testing.T) {
	db := openMemory(t, `CREATE TABLE t("abc" TEXT); INSERT INTO t VALUES(CAST(x'c3' AS TEXT))`)
	var value string
	err := AsError(db.QueryRow(`SELECT "abc" AS x`).Scan(&value))
	if err == nil || err.Error() != `no such column: "abc" - should this be a string literal in single-quotes?` {
		t.Errorf("identifier error = %v", err)
	}
	if err := db.QueryRow(`SELECT "abc" FROM t`).Scan(&value); err != nil || value != "\ufffd" {
		t.Errorf("value = %q, err = %v", value, err)
	}
	rows, err := db.Query("SELECT CAST(x'e282' AS TEXT), x'c3'")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatal(rows.Err())
	}
	var blob []byte
	if err := rows.Scan(&value, &blob); err != nil || value != "\ufffd" || !reflect.DeepEqual(blob, []byte{0xc3}) {
		t.Errorf("text = %q, blob = %x, err = %v", value, blob, err)
	}
}

func TestRejectedBindings(t *testing.T) {
	for _, tc := range []struct {
		expr string
		args []any
	}{
		{"?", []any{7, 8}}, {"1", []any{7}}, {":k", []any{9}}, {"@x", []any{7}}, {"$x", []any{7}},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			t.Parallel()
			db := openMemory(t, "CREATE TABLE t(x)")
			check := func(err error) {
				t.Helper()
				var failure *Error
				if !errors.As(err, &failure) || failure.Code != 25 || failure.Message != "column index out of range" {
					t.Errorf("unexpected bind result: %v", err)
				}
			}
			insert := "INSERT INTO t VALUES(" + tc.expr + ")"
			write, err := db.Prepare(insert)
			if err != nil {
				t.Fatal(err)
			}
			defer write.Close()
			_, err = write.Exec(tc.args...)
			check(err)
			_, err = db.Exec(insert, tc.args...)
			check(err)
			var n int
			if err := db.QueryRow("SELECT count(*) FROM t").Scan(&n); err != nil || n != 0 {
				t.Fatalf("count = %d, err = %v", n, err)
			}
			query := "SELECT " + tc.expr + " AS v"
			read, err := db.Prepare(query)
			if err != nil {
				t.Fatal(err)
			}
			defer read.Close()
			check(read.QueryRow(tc.args...).Scan(&n))
			check(db.QueryRow(query, tc.args...).Scan(&n))
		})
	}
}

func TestSQLiteParameterNames(t *testing.T) {
	db := openMemory(t, "CREATE TABLE t(x)")
	insert, err := db.Prepare("INSERT INTO t VALUES(?01)")
	if err != nil {
		t.Fatal(err)
	}
	defer insert.Close()
	if _, err := insert.Exec(7); err != nil {
		t.Fatal(err)
	}
	var x int
	if err := db.QueryRow("SELECT x FROM t").Scan(&x); err != nil || x != 7 {
		t.Fatalf("x = %d, err = %v", x, err)
	}
	read, err := db.Prepare("SELECT ?01, $x::y(z), :k, ?, ?1")
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	for _, tc := range []struct{ args, want []any }{
		{[]any{7, 8}, []any{int64(7), nil, nil, int64(8), int64(7)}},
		{nil, []any{nil, nil, nil, nil, nil}},
	} {
		var a, b, c, d, e any
		if err := read.QueryRow(tc.args...).Scan(&a, &b, &c, &d, &e); err != nil {
			t.Fatal(err)
		}
		if got := []any{a, b, c, d, e}; !reflect.DeepEqual(got, tc.want) {
			t.Errorf("got %#v, want %#v", got, tc.want)
		}
	}
}

func TestPrepareEmpty(t *testing.T) {
	db := openMemory(t, "")
	for _, query := range []string{"", ";", "-- x", "/* x */"} {
		stmt, err := db.Prepare(query)
		if err == nil {
			stmt.Close()
		}
		if err == nil || err.Error() != "The SQL query contains no statements." {
			t.Errorf("prepare %q: %v", query, err)
		}
		if _, err := db.Exec(query); err != nil {
			t.Errorf("exec %q: %v", query, err)
		}
	}
}

func TestDateText(t *testing.T) {
	db := openMemory(t, "CREATE TABLE d(x DATETIME, y DATE); INSERT INTO d VALUES ('2026-01-01','2026-01-02'), ('2026-01-01 00:00:00.000','2026-01-02T01:20:30+02:00')")
	rows, err := db.Query("SELECT x,y FROM d ORDER BY rowid")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for _, want := range [][2]string{{"2026-01-01", "2026-01-02"}, {"2026-01-01 00:00:00.000", "2026-01-02T01:20:30+02:00"}} {
		if !rows.Next() {
			t.Fatalf("missing row: %v", rows.Err())
		}
		var x, y any
		if err := rows.Scan(&x, &y); err != nil || x != want[0] || y != want[1] {
			t.Errorf("got %#v, %#v, err = %v", x, y, err)
		}
	}
}

func TestReuseAfterBindingFailure(t *testing.T) {
	db := openMemory(t, "CREATE TABLE t(x)")
	s, err := db.Prepare("INSERT INTO t VALUES (?)")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Exec(7, 8); err == nil {
		t.Fatal("extra argument accepted")
	}
	if _, err := s.Exec(); err != nil {
		t.Fatal(err)
	}
	var total, nonNull int
	if err := db.QueryRow("SELECT count(*), count(x) FROM t").Scan(&total, &nonNull); err != nil || total != 1 || nonNull != 0 {
		t.Fatalf("total=%d, non-NULL=%d, err=%v", total, nonNull, err)
	}
}

func TestReturningDeferredConstraint(t *testing.T) {
	db := openMemory(t, `CREATE TABLE p(id INTEGER PRIMARY KEY);
  CREATE TABLE c(x REFERENCES p(id) DEFERRABLE INITIALLY DEFERRED)`)
	for _, query := range []string{"INSERT INTO c VALUES(1) RETURNING x", "INSERT INTO c VALUES(1),(2) RETURNING x"} {
		stmt, err := db.Prepare(query)
		if err != nil {
			t.Fatal(err)
		}
		var v int
		for _, run := range []func() error{
			func() error { return stmt.QueryRow().Scan(&v) },
			func() error { _, err := stmt.Exec(); return err },
			func() error { return db.QueryRow(query).Scan(&v) },
		} {
			if err := run(); err == nil || err.Error() != "FOREIGN KEY constraint failed" {
				t.Fatalf("%s: %v", query, err)
			}
		}
		stmt.Close()
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM c").Scan(&count); err != nil || count != 0 {
		t.Fatalf("count = %d, err = %v", count, err)
	}
}

func TestPreparedRunStopsAtFirstRow(t *testing.T) {
	const query = `SELECT 1 UNION ALL SELECT json('x')`
	db := openMemory(t, "")
	stmt, err := db.Prepare(query)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	result, err := stmt.Exec()
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 0 {
		t.Fatalf("changes = %d, err = %v", n, err)
	}
	var value int
	if err := stmt.QueryRow().Scan(&value); err != nil || value != 1 {
		t.Fatalf("value = %d, err = %v", value, err)
	}
	if _, err := db.Exec(query); err == nil || err.Error() != "malformed JSON" {
		t.Fatalf("script: %v", err)
	}
	rows, err := stmt.Query()
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() || rows.Next() || rows.Err() == nil || rows.Err().Error() != "malformed JSON" {
		t.Fatalf("rows: %v", rows.Err())
	}
}

func TestSparseNumberedParameters(t *testing.T) {
	db := openMemory(t, "CREATE TABLE t(x)")
	for _, q := range []string{"SELECT ?32767", "SELECT ?33000", "SELECT ?250000", "; /* ; */ SELECT ?32767;", "SELECT coalesce(?32766, ?)"} {
		var v any
		if err := db.QueryRow(q).Scan(&v); err != nil || v != nil {
			t.Fatalf("%s: %v, %v", q, v, err)
		}
	}
	for _, q := range []string{"SELECT ?0", "SELECT ?250001", "SELECT ?999999999999999999999999999"} {
		if _, err := db.Prepare(q); err == nil || err.Error() != "variable number must be between ?1 and ?250000" {
			t.Errorf("%s: %v", q, err)
		}
	}
	args := make([]any, 32768)
	args[0], args[32766], args[32767] = 1, 2, 3
	var a, b, c, d int
	if err := db.QueryRow("SELECT ?1, ?32767, ?, ?32767 /* ?250001 */; SELECT 9", args...).Scan(&a, &b, &c, &d); err != nil || a != 1 || b != 2 || c != 3 || d != 2 {
		t.Fatalf("%v %v %v %v: %v", a, b, c, d, err)
	}
	if _, err := db.Exec("INSERT INTO t VALUES(coalesce(?33000,'?250001;')); INSERT INTO t VALUES('tail')"); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := db.QueryRow("SELECT group_concat(x) FROM t").Scan(&got); err != nil || got != "?250001;,tail" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestBindSurrogate(t *testing.T) {
	db := openMemory(t, "")
	var text, blob string
	const surrogate = "\xed\xa0\x80"
	if err := db.QueryRow("SELECT hex(?),hex(?)", surrogate, []byte(surrogate)).Scan(&text, &blob); err != nil || text != "EFBFBD" || blob != "EDA080" {
		t.Fatalf("%s, %s, %v", text, blob, err)
	}
}

func TestDatabasePathErrors(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "x.sql")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		filepath.Join(file, "db"):    "EEXIST: file already exists, mkdir '" + file + "'",
		filepath.Join(dir, "b\x00c"): `The "path" argument must be a string, Uint8Array, or URL without null bytes.`,
	} {
		if db, err := Open(path); err == nil {
			db.Close()
			t.Errorf("opened %q", path)
		} else if err.Error() != want {
			t.Errorf("got %v, want %q", err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "b")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("truncated path: %v", err)
	}
}

func TestOpenURI(t *testing.T) {
	t.Chdir(t.TempDir())
	db, err := Open("file:unit.db?mode=memory")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE t(x); INSERT INTO t VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"file:unit.db?mode=ro":  "unable to open database file",
		"file:unit.db?mode=bad": "no such access mode: bad",
	} {
		if db, err := Open(path); err == nil {
			db.Close()
			t.Errorf("opened %q", path)
		} else if err.Error() != want {
			t.Errorf("%s: %v", path, err)
		}
	}
	if files, err := os.ReadDir("."); err != nil || len(files) != 0 {
		t.Fatalf("files = %v, err = %v", files, err)
	}
}

func TestDatabasePathHandling(t *testing.T) {
	t.Chdir(t.TempDir())
	for path, want := range map[string]string{"data/z/": "data/z", "dir/x\xed\xa0\x80y": "dir/x\ufffdy"} {
		db, err := Open(path)
		if err != nil {
			t.Fatalf("%q: %v", path, err)
		}
		db.Close()
		if info, err := os.Stat(want); err != nil || !info.Mode().IsRegular() {
			t.Errorf("%q: %v, %v", want, info, err)
		}
	}
	for link, target := range map[string]string{"dir/missing": "absent", "dir/loop": "loop"} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string]string{
		"dir/missing/db": "ENOENT: no such file or directory, mkdir 'dir/missing'",
		"dir/loop/db":    "ELOOP: too many symbolic links encountered, mkdir 'dir/loop'",
		"x\x00y/name":    `The argument 'path' must be a string, Uint8Array, or URL without null bytes. Received 'x\x00y'`,
	} {
		if db, err := Open(path); err == nil {
			db.Close()
			t.Errorf("opened %q", path)
		} else if err.Error() != want {
			t.Errorf("%q: %v", path, err)
		}
	}
}

func TestSQLSurrogate(t *testing.T) {
	db := openMemory(t, "CREATE TABLE t(x); INSERT INTO t VALUES('\xed\xa0\x80')")
	var prepared, script string
	if err := db.QueryRow("SELECT hex('\xed\xa0\x80'),hex(x) FROM t").Scan(&prepared, &script); err != nil || prepared != "EFBFBD" || script != "EFBFBD" {
		t.Fatalf("prepared = %q, script = %q, err = %v", prepared, script, err)
	}
}

func TestManyParameters(t *testing.T) {
	db := openMemory(t, "")
	for _, count := range []int{32767, 250000, 250001} {
		query := "SELECT 1 WHERE 1 IN (" + strings.Repeat("?,", count-1) + "?)"
		var n int
		err := db.QueryRow(query, 1).Scan(&n)
		if count > 250000 {
			if err == nil || err.Error() != "too many SQL variables" {
				t.Fatalf("count = %d: %v", count, err)
			}
		} else if err != nil || n != 1 {
			t.Fatalf("count = %d: %v, %v", count, n, err)
		}
	}
}

func TestBoundOverflowParameters(t *testing.T) {
	db := openMemory(t, "")
	query := "SELECT a,b,c,d FROM (SELECT 1 WHERE 0 IN (" + strings.Repeat("?,", 32764) + "?)) JOIN (SELECT ? AS a, ? AS b, ? AS c, ? AS d)"
	args := make([]any, 32769)
	args[0], args[32765], args[32766], args[32767], args[32768] = 0, "foo\x00bar", []byte{1, 0, 3}, 4, 1.5
	var a, b, c, d any
	if err := db.QueryRow(query, args...).Scan(&a, &b, &c, &d); err != nil || a != "foo\x00bar" || !reflect.DeepEqual(b, []byte{1, 0, 3}) || c != int64(4) || d != 1.5 {
		t.Fatalf("values = %v %v %v %v, err = %v", a, b, c, d, err)
	}
}

func TestSparseNames(t *testing.T) {
	db := openMemory(t, "")
	for _, tc := range []struct {
		query   string
		columns []string
		want    []any
	}{
		{"SELECT #x AS a,?40000 AS b,?1 AS c,?2 AS d", []string{"a", "b", "c", "d"}, []any{nil, nil, nil, int64(1)}},
		{"SELECT :abc:: AS a,?40000 AS b,?2 AS c", []string{"a", "b", "c"}, []any{nil, nil, int64(1)}},
		{`SELECT ?40000 AS "?1"`, []string{"?1"}, []any{nil}},
		{"SELECT ?40000 + ?040000", []string{"?40000 + ?040000"}, []any{nil}},
		{"SELECT ?40000 + coalesce(?1, ?2)", []string{"?40000 + coalesce(?1, ?2)"}, []any{nil}},
		{"SELECT ?40000, ?1 /* ?4 */", []string{"?40000", "?1 /* ?4 */"}, []any{nil, int64(1)}},
		{`SELECT "coalesce(?40000, ?1)" FROM (SELECT coalesce(?40000, ?1))`, []string{"coalesce(?40000, ?1)"}, []any{int64(1)}},
		{`SELECT "?40000" FROM (SELECT ?40000)`, []string{"?40000"}, []any{nil}},
	} {
		rows, err := db.Query(tc.query, 1, 2)
		if err != nil {
			t.Fatalf("%s: %v", tc.query, err)
		}
		cols, err := rows.Columns()
		if err != nil || !reflect.DeepEqual(cols, tc.columns) || !rows.Next() {
			t.Fatalf("%s: %v, %v", tc.query, cols, err)
		}
		got := make([]any, len(cols))
		dest := make([]any, len(cols))
		for i := range dest {
			dest[i] = &got[i]
		}
		if err := rows.Scan(dest...); err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: %v, %v", tc.query, got, err)
		}
		rows.Close()
	}
	if _, err := db.Prepare(`SELECT "?1" FROM (SELECT ?40000)`); err == nil || err.Error() != `no such column: "?1" - should this be a string literal in single-quotes?` {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDuplicateColumnNames(t *testing.T) {
	db := openMemory(t, "")
	st, err := db.Prepare("SELECT 1 AS a,2 AS a,3 AS b UNION ALL SELECT 4,5,6")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var a, b, c int
	if err := st.QueryRow().Scan(&a, &b, &c); err != nil || a != 1 || b != 2 || c != 3 {
		t.Fatalf("native columns = %v, %v, %v, err = %v", a, b, c, err)
	}
	record, err := First(t.Context(), st)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := jsonx.Encode(record); err != nil || string(got) != `{"a":2,"b":3}` {
		t.Fatalf("first = %s, err = %v", got, err)
	}
	all, err := All(t.Context(), st)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := jsonx.Encode(all); err != nil || string(got) != `{"results":[{"a":2,"b":3},{"a":5,"b":6}],"success":true,"meta":{}}` {
		t.Fatalf("all = %s, err = %v", got, err)
	}
}

func TestFirstRecord(t *testing.T) {
	db := openMemory(t, "")
	st, err := db.Prepare("SELECT NULL AS a,typeof(?1) AS kind WHERE ?1 UNION ALL SELECT json('x'), NULL WHERE ?1")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if row, err := First(t.Context(), st, 0); err != nil || row != nil {
		t.Fatalf("empty first = %v, err = %v", row, err)
	}
	if row, err := First(t.Context(), st, jsonx.Int(1)); err != nil || !row.Has("a") || row.Field("a") != nil || row.Field("kind") != "real" {
		t.Fatalf("first = %v, err = %v", row, err)
	}
	if _, err := All(t.Context(), st, 1); err == nil || err.Error() != "malformed JSON" {
		t.Fatalf("all error = %v", err)
	}
}

func TestUnavailableFunctions(t *testing.T) {
	db := openMemory(t, "")
	for q, name := range map[string]string{
		"SELECT soundex('hello')":                      "soundex",
		"SELECT sqlite_offset(x) FROM (SELECT 1 AS x)": "sqlite_offset",
	} {
		if st, err := db.Prepare(q); err == nil {
			st.Close()
			t.Errorf("prepared %s", q)
		} else if err.Error() != "no such function: "+name {
			t.Errorf("%s: %v", q, err)
		}
	}
}

func TestPercentiles(t *testing.T) {
	db := openMemory(t, "CREATE TABLE t(x); INSERT INTO t VALUES(8),(NULL),(6),(4),(2)")
	var med, p, cont, disc float64
	err := db.QueryRow("SELECT median(x),percentile(x,25),percentile_cont(x,0.25),percentile_disc(x,0.25) FROM t").Scan(&med, &p, &cont, &disc)
	if err != nil || med != 5 || p != 3.5 || cont != 3.5 || disc != 2 {
		t.Fatalf("median = %v, percentile = %v, continuous = %v, discrete = %v, err = %v", med, p, cont, disc, err)
	}
	var answer any
	if err := db.QueryRow("SELECT median(x) FROM t WHERE x IS NULL").Scan(&answer); err != nil || answer != nil {
		t.Fatalf("empty = %v, err = %v", answer, err)
	}
	for _, query := range []string{"SELECT median('bad')", "SELECT percentile(x,101) FROM t", "SELECT percentile_cont(x,x/10.0) FROM t"} {
		if err := db.QueryRow(query).Scan(&answer); err == nil {
			t.Errorf("accepted %s", query)
		}
	}
	rows, err := db.Query("SELECT median(x) OVER (ORDER BY rowid ROWS 1 PRECEDING) FROM t")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for _, want := range []float64{8, 8, 6, 5, 3} {
		if !rows.Next() {
			t.Fatal(rows.Err())
		}
		if err := rows.Scan(&med); err != nil || med != want {
			t.Fatalf("median = %v, want %v, err = %v", med, want, err)
		}
	}
}

func TestPrepareNoStatements(t *testing.T) {
	db := openMemory(t, "")
	for _, query := range []string{"", "   ", "-- hi", ";"} {
		statement, err := db.Prepare(query)
		if err == nil {
			statement.Close()
			t.Fatalf("prepared %q", query)
		}
		var typeError *jsonx.TypeError
		if !errors.As(err, &typeError) || typeError.Code != "ERR_INVALID_ARG_VALUE" || typeError.Message != "The SQL query contains no statements." {
			t.Fatalf("prepare %q error = %#v", query, err)
		}
	}
}

func TestParentTraversalAndLength(t *testing.T) {
	root := t.TempDir()
	db, err := Open(root + "/data/test/../z")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, p := range []string{"data/test", "data/z"} {
		if _, err := os.Stat(filepath.Join(root, p)); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(root, strings.Repeat("a", 261))
	if db, err := Open(dir + "/z"); err == nil {
		db.Close()
		t.Fatal("opened overlong path")
	} else if err.Error() != "ENAMETOOLONG: name too long, mkdir '"+dir+"'" {
		t.Fatal(err)
	}
}
