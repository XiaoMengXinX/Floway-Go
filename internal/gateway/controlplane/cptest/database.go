package cptest

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

var migrated = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "controlplane-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "base.db")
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
	const at = "'2026-01-01T00:00:00.000Z'"
	_, err = db.Exec("UPDATE users SET created_at=" + at + "; UPDATE access_records SET created_at=" + at + ", updated_at=" + at +
		"; UPDATE site_settings SET updated_at=" + at + "; UPDATE search_config SET updated_at=" + at)
	if err != nil {
		return nil, err
	}
	if err = db.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

func openDB(t testing.TB) *sql.DB {
	t.Helper()
	data, err := migrated()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "scenario.db")
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := sqldb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err = db.Exec("PRAGMA foreign_keys=ON; PRAGMA synchronous=OFF; PRAGMA journal_mode=MEMORY"); err != nil {
		t.Fatal(err)
	}
	return db
}

func quoted(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func (s *Scenario) insert(rows *j.Array) {
	for _, pair := range rows.All() {
		table := pair.(*j.Array)
		for _, v := range table.At(1).(*j.Array).All() {
			var columns, marks []string
			var values []any
			for key, value := range v.(*j.Object).All() {
				columns = append(columns, quoted(key))
				marks = append(marks, "?")
				cell := s.c.Decode(value)
				if n, ok := cell.(j.Number); ok {
					if i, ok := n.SafeInteger(); ok {
						cell = i
					} else {
						cell = n.Float64()
					}
				}
				values = append(values, cell)
			}
			query := "INSERT INTO " + quoted(table.At(0).(string)) + " (" + strings.Join(columns, ",") + ") VALUES (" + strings.Join(marks, ",") + ")"
			if _, err := s.DB.Exec(query, values...); err != nil {
				s.c.Fatalf("%s: %v", query, err)
			}
		}
	}
}

func (s *Scenario) exec(ctx context.Context, obj *j.Object) error {
	statements, _ := obj.Array("sql")
	for _, v := range statements.All() {
		if _, err := s.DB.ExecContext(ctx, v.(string)); err != nil {
			return err
		}
	}
	return nil
}

// Before runs each method hook once and applies persistent method faults.
func (s *Scenario) Before(ctx context.Context, operation string) error {
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	if hook := s.hooks[operation]; hook != nil {
		delete(s.hooks, operation)
		if err := s.exec(ctx, hook); err != nil {
			return err
		}
		ms, _ := hook.Number("advanceMs")
		s.now.Add(int64(ms.Float64()))
	}
	if message, ok := s.faults.String(operation); ok {
		return errors.New(message)
	}
	return nil
}

type table struct {
	name string
	keys []string
}

func (s *Scenario) tables() []table {
	rows, err := s.DB.Query(`SELECT m.name AS table_name, p.name AS column_name FROM sqlite_schema m LEFT JOIN pragma_table_info(m.name) p ON p.pk>0 WHERE m.type='table' AND m.name NOT LIKE 'sqlite_%' ORDER BY m.name,p.pk`)
	if err != nil {
		s.c.Fatal(err)
	}
	defer rows.Close()
	var out []table
	for rows.Next() {
		var name string
		var key sql.NullString
		if err = rows.Scan(&name, &key); err != nil {
			s.c.Fatal(err)
		}
		if len(out) == 0 || out[len(out)-1].name != name {
			out = append(out, table{name: name})
		}
		t := &out[len(out)-1]
		if key.Valid {
			t.keys = append(t.keys, key.String)
		}
	}
	if err = rows.Err(); err != nil {
		s.c.Fatal(err)
	}
	return out
}

type rowSet struct {
	keys []string
	ids  map[string]*j.Array
	rows map[string]*j.Object
}
type snapshot map[string]rowSet

func (s *Scenario) snapshot(tables []table) snapshot {
	state := snapshot{}
	for _, t := range tables {
		state[t.name] = s.readTable(t)
	}
	return state
}

func (s *Scenario) readTable(t table) rowSet {
	columns := "*"
	order := slices.Clone(t.keys)
	for i, k := range order {
		order[i] = quoted(k)
	}
	if len(order) == 0 {
		order = []string{"rowid"}
		// Usage tables have a logical identity, but no declared primary key.
		if t.name == "usage" || t.name == "usage_requests" {
			t.keys = []string{"key_id", "model", "upstream", "hour", "pricing_selector"}
			if t.name == "usage" {
				t.keys = append(t.keys, "metric")
			}
		} else {
			columns = "rowid AS __rowid__, *"
			t.keys = []string{"__rowid__"}
		}
	}
	rows, err := s.DB.Query("SELECT " + columns + " FROM " + quoted(t.name) + " ORDER BY " + strings.Join(order, ","))
	if err != nil {
		s.c.Fatal(err)
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		s.c.Fatal(err)
	}
	set := rowSet{ids: map[string]*j.Array{}, rows: map[string]*j.Object{}}
	cells := make([]any, len(names))
	dest := make([]any, len(names))
	for i := range dest {
		dest[i] = &cells[i]
	}
	for rows.Next() {
		if err = rows.Scan(dest...); err != nil {
			s.c.Fatal(err)
		}
		obj := j.NewObject()
		for i, name := range names {
			switch v := cells[i].(type) {
			case int64:
				obj.Set(name, j.Int(v))
			case float64:
				obj.Set(name, j.Float(v))
			default:
				obj.Set(name, v)
			}
		}
		id := j.NewArray()
		for _, k := range t.keys {
			id.Append(obj.Field(k))
		}
		obj.Delete("__rowid__")
		raw, err := j.Encode(id)
		if err != nil {
			s.c.Fatal(err)
		}
		key := string(raw)
		set.keys = append(set.keys, key)
		set.ids[key] = id
		set.rows[key] = obj
	}
	if err = rows.Err(); err != nil {
		s.c.Fatal(err)
	}
	return set
}

func (s *Scenario) changes(before, after snapshot) *j.Object {
	changes := j.NewObject()
	for name, now := range after {
		old := before[name]
		put, del := j.NewArray(), j.NewArray()
		for _, key := range now.keys {
			row := now.rows[key]
			if prev := old.rows[key]; prev == nil || testvec.Diff(prev, row) != "" {
				copy := row.ShallowCopy()
				for k, v := range row.All() {
					if text, ok := v.(string); ok {
						copy.Set(k, s.normalize(text))
					}
				}
				put.Append(copy)
			}
		}
		for _, key := range old.keys {
			if now.rows[key] == nil {
				del.Append(old.ids[key])
			}
		}
		group := j.NewObject()
		if put.Len() != 0 {
			group.Set("put", put)
		}
		if del.Len() != 0 {
			group.Set("del", del)
		}
		if group.Len() != 0 {
			changes.Set(name, group)
		}
	}
	return changes
}
