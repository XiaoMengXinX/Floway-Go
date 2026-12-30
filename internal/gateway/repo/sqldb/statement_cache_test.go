package sqldb

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"testing"

	sqlite3 "modernc.org/sqlite/lib"
)

func TestIdleStatementLifetime(t *testing.T) {
	d, err := connector(":memory:").Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c := d.(*conn)
	defer c.Close()
	query := func(q string, args ...driver.Value) driver.Rows {
		t.Helper()
		r, err := c.QueryContext(t.Context(), q, positional(args))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	count := func(want int) {
		t.Helper()
		n := 0
		for h := sqlite3.Xsqlite3_next_stmt(c.tls, c.db, 0); h != 0; h = sqlite3.Xsqlite3_next_stmt(c.tls, c.db, h) {
			n++
		}
		if n != want {
			t.Fatalf("got %d live handles, want %d", n, want)
		}
	}
	for _, q := range []string{
		"PRAGMA foreign_keys", "SELECT ? /*" + strings.Repeat("x", maxQueryBytes) + "*/",
		"SELECT 1", "SELECT ?; SELECT 2", "SELECT ?40000", "SELECT ?32766",
	} {
		query(q).Close()
		count(0)
	}
	if _, err := c.ExecContext(t.Context(), "CREATE TABLE t(x)", nil); err != nil {
		t.Fatal(err)
	}
	query("WITH v(x) AS (SELECT ?) INSERT INTO t SELECT x FROM v").Close()
	count(0)
	const q = " with v(x) as (select ?) select x from v"
	first := query(q)
	h := sqlite3.Xsqlite3_next_stmt(c.tls, c.db, 0)
	first.Close()
	count(1)
	r := query(q, "a")
	count(1)
	if sqlite3.Xsqlite3_next_stmt(c.tls, c.db, 0) != h {
		t.Fatal("expected reused handle")
	}
	b := query(q, "b")
	count(2)
	cells := make([]driver.Value, 1)
	if err := r.Next(cells); err != nil || cells[0] != "a" {
		t.Fatalf("row %v: %v", cells, err)
	}
	r.Close()
	b.Close()
	count(1)
	for i := range maxIdleStatements + 1 {
		query(fmt.Sprintf("SELECT ? + %d", i)).Close()
	}
	count(maxIdleStatements)
}

type countingValue int64

func (v *countingValue) Value() (driver.Value, error) {
	*v += 1
	return int64(*v), nil
}

func TestUncachedQueryConvertsArgumentOnce(t *testing.T) {
	db := openMemory(t, "")
	var calls countingValue
	var got int64
	if err := db.QueryRow("VALUES (?)", &calls).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != 1 || calls != 1 {
		t.Fatalf("got %d after %d conversions", got, calls)
	}
}

func TestCachedReadSchemaAndTransaction(t *testing.T) {
	db := openMemory(t, "CREATE TABLE t(x); INSERT INTO t VALUES(1)")
	const q = "SELECT * FROM t WHERE x >= ?"
	var x int
	if err := db.QueryRow(q, 1).Scan(&x); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("UPDATE t SET x=2"); err != nil {
		t.Fatal(err)
	}
	if err = tx.QueryRow(q, 1).Scan(&x); err != nil || x != 2 {
		t.Fatalf("transaction got %d: %v", x, err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("ALTER TABLE t ADD COLUMN y DEFAULT 3"); err != nil {
		t.Fatal(err)
	}
	var y int
	if err = db.QueryRow(q, 1).Scan(&x, &y); err != nil || x != 1 || y != 3 {
		t.Fatalf("after rollback and ALTER got %d,%d: %v", x, y, err)
	}
	if _, err = db.Exec("DROP TABLE t"); err != nil {
		t.Fatal(err)
	}
	if s, err := db.Prepare(q); err == nil {
		s.Close()
		t.Fatal("prepared a query against a dropped table")
	}
	if err := db.QueryRow(q, 1).Scan(&x, &y); err == nil {
		t.Fatal("read from dropped table")
	}
}

func TestCachedReadRebind(t *testing.T) {
	db := openMemory(t, "")
	const q = "SELECT abs(?), ? UNION ALL SELECT 0, NULL"
	var x int
	var y any
	if err := db.QueryRow(q, 1, "bound").Scan(&x, &y); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(q, 2, "partial", 3).Scan(&x, &y); err == nil {
		t.Fatal("accepted extra parameter")
	}
	if err := db.QueryRow(q, int64(-1<<63)).Scan(&x, &y); err == nil {
		t.Fatal("expected integer overflow")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rows, err := db.QueryContext(ctx, q, 3, "cancelled")
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() {
		t.Fatal(rows.Err())
	}
	cancel()
	if rows.Next() || !errors.Is(rows.Err(), context.Canceled) {
		t.Fatalf("cancel: %v", rows.Err())
	}
	rows.Close()
	if err := db.QueryRow(q, -4).Scan(&x, &y); err != nil || x != 4 || y != nil {
		t.Fatalf("got %d,%v: %v", x, y, err)
	}
}

func TestCachedInsertRebindAndSchema(t *testing.T) {
	db := openMemory(t, "CREATE TABLE t(id INTEGER PRIMARY KEY, v TEXT)")
	const q = "INSERT INTO t(id,v) VALUES(?,?)"
	if _, err := db.Exec(q, 1, "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(q, 2); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM t WHERE id=2 AND v IS NULL").Scan(&n); err != nil || n != 1 {
		t.Fatalf("partial binding: %d, %v", n, err)
	}
	if _, err := db.Exec("CREATE TRIGGER deny BEFORE INSERT ON t BEGIN SELECT RAISE(ABORT, 'denied'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(q, 3, "third"); err == nil || err.Error() != "denied" {
		t.Fatalf("trigger: %v", err)
	}
	if _, err := db.Exec("DROP TRIGGER deny"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(q, 3, "third"); err != nil {
		t.Fatal(err)
	}
	const script = q + "; INSERT INTO t VALUES(?+10,?)"
	for _, id := range []int{4, 5} {
		if _, err := db.Exec(script, id, "script"); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.QueryRow("SELECT count(*) FROM t").Scan(&n); err != nil || n != 7 {
		t.Fatalf("script: %d, %v", n, err)
	}
}

func TestCachedColumnNames(t *testing.T) {
	db := openMemory(t, "CREATE TABLE t(x)")
	check := func(want string) {
		t.Helper()
		rows, err := db.Query("SELECT * FROM t WHERE rowid = ?", 1)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		names, err := rows.Columns()
		if err != nil || len(names) != 1 || names[0] != want {
			t.Fatalf("columns %v, want [%s]: %v", names, want, err)
		}
		names[0] = "changed"
	}
	check("x")
	check("x")
	if _, err := db.Exec("ALTER TABLE t RENAME COLUMN x TO y"); err != nil {
		t.Fatal(err)
	}
	check("y")
}

func TestCachedUpdateClearsBindings(t *testing.T) {
	db := openMemory(t, "CREATE TABLE t(x,y); INSERT INTO t VALUES(1,2)")
	const update = "UPDATE t SET x=?, y=?"
	if _, err := db.Exec(update, 3, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(update, 5); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := db.QueryRow("SELECT x=5 AND y IS NULL FROM t").Scan(&ok); err != nil || !ok {
		t.Fatalf("partial update: %t, %v", ok, err)
	}
	if _, err := db.Exec("CREATE TRIGGER deny BEFORE UPDATE ON t BEGIN SELECT RAISE(ABORT, 'denied'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(update, 6, 7); err == nil || err.Error() != "denied" {
		t.Fatalf("trigger: %v", err)
	}
}

func TestCachedUpdateSchemaBeforeBinding(t *testing.T) {
	db := openMemory(t, "CREATE TABLE t(x)")
	const update = "UPDATE t SET x=?"
	if _, err := db.Exec(update, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DROP TABLE t"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(update, 2, 3); err == nil || err.Error() != "no such table: t" {
		t.Fatalf("expected schema error before binding, got %v", err)
	}
}
