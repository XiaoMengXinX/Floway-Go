package sqldb

import (
	"database/sql/driver"
	"testing"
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
