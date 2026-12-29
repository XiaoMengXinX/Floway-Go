package sqldb_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
)

func TestBatchCommitFailure(t *testing.T) {
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE p(id INTEGER PRIMARY KEY);
 CREATE TABLE c(x REFERENCES p(id) DEFERRABLE INITIALLY DEFERRED)`); err != nil {
		t.Fatal(err)
	}
	batch := func(query string) ([]int64, error) {
		return repo.RunStatements(t.Context(), db, []repo.Statement{{SQL: query}})
	}
	if _, err := batch("INSERT INTO c VALUES(9)"); !sqldb.RolledBack(err) || err.Error() != "FOREIGN KEY constraint failed" {
		t.Fatalf("commit: %v", err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM c").Scan(&n); err != nil || n != 0 {
		t.Fatalf("count = %d, err = %v", n, err)
	}
	changes, err := batch("INSERT INTO p VALUES(1); INSERT INTO p VALUES(2)")
	if err != nil || len(changes) != 1 || changes[0] != 1 {
		t.Fatalf("changes = %v, err = %v", changes, err)
	}
	if err := db.QueryRow("SELECT count(*) FROM p").Scan(&n); err != nil || n != 1 {
		t.Fatalf("count = %d, err = %v", n, err)
	}
}

func TestBatchPreparesBeforeBegin(t *testing.T) {
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	batch := []repo.Statement{{SQL: "CREATE TABLE a(x)"}, {SQL: "INSERT INTO a VALUES(1)"}}
	if _, err := repo.RunStatements(t.Context(), db, batch); err == nil || err.Error() != "no such table: a" {
		t.Fatalf("prepare: %v", err)
	}
	if _, err := db.Exec("CREATE TABLE a(x); BEGIN"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.RunStatements(t.Context(), db, batch[1:]); err == nil || err.Error() != "cannot start a transaction within a transaction" {
		t.Fatalf("begin: %v", err)
	}
	if _, err := db.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	if changes, err := repo.RunStatements(t.Context(), db, nil); err != nil || changes == nil || len(changes) != 0 {
		t.Fatalf("empty batch: %v, %v", changes, err)
	}
}

func TestCommitWithoutRollback(t *testing.T) {
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("CREATE TABLE committed(n); COMMIT"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err == nil || sqldb.RolledBack(err) {
		t.Fatalf("unexpected replay permission: %v", err)
	}
}
