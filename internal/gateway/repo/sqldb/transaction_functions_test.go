package sqldb

import (
	"database/sql/driver"
	"testing"

	sqlite3 "modernc.org/sqlite/lib"
)

func TestBeginWithActiveStatement(t *testing.T) {
	connection, err := connector(":memory:").Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	stmt, err := connection.Prepare("SELECT 1 UNION ALL SELECT 2")
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	rows, err := stmt.(driver.StmtQueryContext).QueryContext(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for range 2 {
		if err := rows.Next(make([]driver.Value, 1)); err != nil {
			t.Fatal(err)
		}
		tx, err := connection.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFailedRollbackDiscardsActiveTransaction(t *testing.T) {
	d, err := connector(":memory:").Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c := d.(*conn)
	defer c.Close()
	if _, err := c.Begin(); err != nil {
		t.Fatal(err)
	}
	// Make SQLite reject both COMMIT and its cleanup ROLLBACK at prepare time.
	sqlite3.Xsqlite3_limit(c.tls, c.db, sqlite3.SQLITE_LIMIT_SQL_LENGTH, 3)
	if err := c.Commit(); err == nil || RolledBack(err) {
		t.Fatalf("unexpected commit outcome: %v", err)
	}
	if c.IsValid() {
		t.Fatal("connection returned to the pool with an active transaction")
	}
}
