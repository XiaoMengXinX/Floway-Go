package scheduled

import (
	"context"
	"database/sql"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Give each scenario a private copy of the same synthetic database.
var databaseImage = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "scheduled-fixture")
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

func testDB(t testing.TB) *sql.DB {
	t.Helper()
	data, err := databaseImage()
	must(t, err)
	path := filepath.Join(t.TempDir(), "scheduled.db")
	must(t, os.WriteFile(path, data, 0600))
	db, err := sqldb.Open(path)
	must(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec("PRAGMA synchronous=OFF; PRAGMA journal_mode=MEMORY")
	must(t, err)
	return db
}

func setupRows(c *testvec.Case, db *sql.DB) {
	tx, err := db.Begin()
	must(c, err)
	defer tx.Rollback()
	setup := obj(c.Raw, "setup")
	for _, v := range arr(setup, "rows").All() {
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
			_, err := tx.Exec("INSERT INTO "+table.At(0).(string)+"("+strings.Join(cols, ",")+") VALUES("+strings.Join(marks, ",")+")", args...)
			must(c, err)
		}
	}
	for _, q := range arr(setup, "sql").All() {
		_, err = tx.Exec(q.(string))
		must(c, err)
	}
	must(c, tx.Commit())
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
		if marker := obj(obj(c.Raw, "after"), name); marker.Has("$count") {
			var count int
			must(c, db.QueryRow("SELECT count(*) FROM "+name).Scan(&count))
			result.Append(count)
			continue
		}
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
