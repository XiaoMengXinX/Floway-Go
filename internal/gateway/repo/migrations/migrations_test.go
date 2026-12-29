package migrations_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
)

func TestData(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join(vectorDir, "data", "*.json"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no vectors: %v", err)
	}
	for _, path := range paths {
		t.Run(strings.TrimSuffix(filepath.Base(path), ".json"), func(t *testing.T) {
			t.Parallel()
			var scenarios []struct {
				Name   string           `json:"name"`
				From   string           `json:"from"`
				To     string           `json:"to"`
				Seed   []seedStep       `json:"seed"`
				Tables map[string][]row `json:"tables"`
				Error  *vectorError     `json:"error"`
			}
			readVectors(t, filepath.Join("data", filepath.Base(path)), &scenarios)
			for _, scenario := range scenarios {
				t.Run(scenario.Name, func(t *testing.T) {
					t.Parallel()
					db := databaseAt(t, scenario.From)
					for i, step := range scenario.Seed {
						if _, err := runStep(db, step); err != nil {
							t.Fatalf("seed %d: %v", i, err)
						}
					}
					before, ledgerBefore := nonEmptyTables(t, db), ledger(t, db)

					err := applyThrough(db, scenario.To)
					if diff := diffError(scenario.Error, err); diff != "" {
						t.Fatal(diff)
					}
					after := nonEmptyTables(t, db)
					if scenario.Error != nil {
						if !reflect.DeepEqual(before, after) {
							t.Errorf("contents changed\nbefore %s\nafter  %s", dump(before), dump(after))
						}
						if got := ledger(t, db); !slices.Equal(got, ledgerBefore) {
							t.Errorf("ledger changed to %v", got)
						}
						return
					}
					if diff := newMatcher().diffTables(scenario.Tables, after); diff != "" {
						t.Error(diff)
					}
				})
			}
		})
	}
}

func TestConstraints(t *testing.T) {
	var entries []struct {
		Table   string               `json:"table"`
		Level   string               `json:"level"`
		Through string               `json:"through"`
		Setup   []seedStep           `json:"setup"`
		Base    row                  `json:"base"`
		Cases   [][2]json.RawMessage `json:"cases"`
	}
	readVectors(t, "constraints.json", &entries)
	for _, entry := range entries {
		for _, level := range slices.Compact([]string{entry.Level, entry.Through}) {
			t.Run(entry.Table+"@"+strings.TrimSuffix(level, ".sql"), func(t *testing.T) {
				t.Parallel()
				// The setup rows use the column names of entry.Level.
				from := entry.Level
				if len(entry.Setup) == 0 {
					from = level
				}
				db := databaseAt(t, from)
				for i, step := range entry.Setup {
					if _, err := runStep(db, step); err != nil {
						t.Fatalf("setup %d: %v", i, err)
					}
				}
				if err := applyThrough(db, level); err != nil {
					t.Fatal(err)
				}
				tx, err := db.Begin()
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				for _, probe := range entry.Cases {
					values := row{}
					for column, cell := range entry.Base {
						values[column] = cell
					}
					var overrides row
					decoder := json.NewDecoder(strings.NewReader(string(probe[0])))
					decoder.UseNumber()
					if err := decoder.Decode(&overrides); err != nil {
						t.Fatal(err)
					}
					for column, cell := range overrides {
						values[column] = cell
					}
					var want int
					if err := json.Unmarshal(probe[1], &want); err != nil {
						t.Fatal(err)
					}
					if _, err := tx.Exec("SAVEPOINT probe"); err != nil {
						t.Fatal(err)
					}
					_, insertErr := insertRow(tx, entry.Table, values)
					if _, err := tx.Exec("ROLLBACK TO probe; RELEASE probe"); err != nil {
						t.Fatal(err)
					}
					if got := errorCode(insertErr); got != want {
						t.Errorf("%s: got %d (%v), want %d", probe[0], got, insertErr, want)
					}
				}
			})
		}
	}
}

func TestCheckTexts(t *testing.T) {
	var entries []struct {
		Table string               `json:"table"`
		Level string               `json:"level"`
		Setup []seedStep           `json:"setup"`
		Base  row                  `json:"base"`
		Cases [][2]json.RawMessage `json:"cases"`
	}
	readVectors(t, "check_texts.json", &entries)
	for _, entry := range entries {
		t.Run(entry.Table+"@"+strings.TrimSuffix(entry.Level, ".sql"), func(t *testing.T) {
			t.Parallel()
			for _, probe := range entry.Cases {
				values := maps.Clone(entry.Base)
				decoder := json.NewDecoder(bytes.NewReader(probe[0]))
				decoder.UseNumber()
				if err := decoder.Decode(&values); err != nil {
					t.Fatal(err)
				}
				var text string
				if err := json.Unmarshal(probe[1], &text); err != nil {
					t.Fatal(err)
				}
				db := databaseAt(t, entry.Level)
				for _, step := range entry.Setup {
					if _, err := runStep(db, step); err != nil {
						t.Fatal(err)
					}
				}
				_, err := insertRow(db, entry.Table, values)
				if want := "CHECK constraint failed: " + text; err == nil || err.Error() != want {
					t.Errorf("%s\ngot  %v\nwant %s", probe[0], err, want)
				}
			}
		})
	}
}

func TestTriggers(t *testing.T) {
	var entries []struct {
		Level string   `json:"level"`
		Name  string   `json:"name"`
		Dump  []string `json:"dump"`
		Steps []struct {
			seedStep
			Expect struct {
				Changes *int64           `json:"changes"`
				Error   *vectorError     `json:"error"`
				After   map[string][]row `json:"after"`
			} `json:"expect"`
		} `json:"steps"`
	}
	readVectors(t, "triggers.json", &entries)
	for _, entry := range entries {
		t.Run(entry.Name, func(t *testing.T) {
			t.Parallel()
			tx, err := databaseAt(t, entry.Level).Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			contents := func() map[string][]row {
				tables := map[string][]row{}
				for _, table := range entry.Dump {
					tables[table] = tableRows(t, tx, table)
				}
				return tables
			}
			previous := contents()
			for i, step := range entry.Steps {
				if _, err := tx.Exec("SAVEPOINT step"); err != nil {
					t.Fatal(err)
				}
				changes, stepErr := runStep(tx, step.seedStep)
				finish := "RELEASE step"
				if stepErr != nil {
					finish = "ROLLBACK TO step; RELEASE step"
				}
				if _, err := tx.Exec(finish); err != nil {
					t.Fatal(err)
				}
				if diff := diffError(step.Expect.Error, stepErr); diff != "" {
					t.Errorf("step %d %s: %s", i, dump(step.seedStep), diff)
				}
				if step.Expect.Changes != nil && *step.Expect.Changes != changes {
					t.Errorf("step %d: %d changes, want %d", i, changes, *step.Expect.Changes)
				}
				current := contents()
				for _, table := range entry.Dump {
					want, changed := step.Expect.After[table]
					if !changed {
						if !reflect.DeepEqual(previous[table], current[table]) {
							t.Errorf("step %d %s changed %s\nfrom %s\nto   %s", i, dump(step.seedStep),
								table, dump(previous[table]), dump(current[table]))
						}
						continue
					}
					if diff := newMatcher().diffTables(map[string][]row{table: want},
						map[string][]row{table: current[table]}); diff != "" {
						t.Errorf("step %d %s: %s", i, dump(step.seedStep), diff)
					}
				}
				previous = current
			}
		})
	}
}

func TestRunner(t *testing.T) {
	type object struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	var scenarios []struct {
		Name                 string         `json:"name"`
		Files                map[string]any `json:"files"`
		Before               []string       `json:"before"`
		FilesBeforeSecondRun map[string]any `json:"filesBeforeSecondRun"`
		Runs                 []struct {
			Error   *vectorError                `json:"error"`
			Ledger  []struct{ Name string }     `json:"ledger"`
			Objects []object                    `json:"objects"`
			Tables  map[string][]map[string]any `json:"tables"`
		} `json:"runs"`
	}
	readVectors(t, "runner.json", &scenarios)
	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(files map[string]any) {
				for name, content := range files {
					path := filepath.Join(dir, name)
					var err error
					if text, ok := content.(string); ok {
						err = os.WriteFile(path, []byte(text), 0o600)
					} else {
						err = os.Mkdir(path, 0o700)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			write(scenario.Files)
			db := openDB(t, filepath.Join(t.TempDir(), "runner.db"))
			for _, statement := range scenario.Before {
				if _, err := db.Exec(statement); err != nil {
					t.Fatal(err)
				}
			}
			for i, run := range scenario.Runs {
				if i == 1 {
					write(scenario.FilesBeforeSecondRun)
				}
				err := migrations.Apply(context.Background(), db, os.DirFS(dir))
				if diff := diffError(run.Error, err); diff != "" {
					t.Fatalf("run %d: %s", i, diff)
				}
				wantLedger := []string{}
				for _, entry := range run.Ledger {
					wantLedger = append(wantLedger, entry.Name)
				}
				if got := ledger(t, db); !slices.Equal(got, wantLedger) {
					t.Errorf("run %d: ledger %v, want %v", i, got, wantLedger)
				}
				objects := []object{}
				for _, entry := range queryRows(t, db, `SELECT type, name FROM sqlite_schema
					WHERE name <> '_migrations' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY type, name`) {
					objects = append(objects, object{entry["type"].(string), entry["name"].(string)})
				}
				if !slices.Equal(objects, run.Objects) {
					t.Errorf("run %d: objects %v, want %v", i, objects, run.Objects)
				}
				want := map[string][]row{}
				for table, rows := range run.Tables {
					for _, values := range rows {
						want[table] = append(want[table], values)
					}
				}
				if diff := newMatcher().diffTables(want, nonEmptyTables(t, db)); diff != "" {
					t.Errorf("run %d: %s", i, diff)
				}
			}
		})
	}
}

func TestApplyCancelledContext(t *testing.T) {
	db := openDB(t, ":memory:")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	files := fstest.MapFS{
		"1.sql": {Data: []byte("CREATE TABLE done (x);")},
		"2.sql": {Data: []byte(`CREATE TABLE partial (x);
			WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) INSERT INTO partial SELECT max(i) FROM n;`)},
	}
	if err := migrations.Apply(ctx, db, files); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	if got := ledger(t, db); !slices.Equal(got, []string{"1.sql"}) {
		t.Errorf("ledger = %v", got)
	}
	if got := tableNames(t, db); !slices.Equal(got, []string{"_migrations", "done"}) {
		t.Errorf("tables = %v", got)
	}
	// The rollback left the connection usable.
	files["2.sql"].Data = []byte("CREATE TABLE next (x);")
	if err := migrations.Apply(context.Background(), db, files); err != nil {
		t.Fatal(err)
	}
}

type definition struct {
	Name          string            `json:"name"`
	WithoutRowid  bool              `json:"withoutRowid"`
	Strict        bool              `json:"strict"`
	Autoincrement bool              `json:"autoincrement"`
	Columns       [][]any           `json:"columns"`
	Collations    map[string]string `json:"collations"`
	ForeignKeys   [][]any           `json:"foreignKeys"`
	Indexes       []index           `json:"indexes"`
	Triggers      []trigger         `json:"triggers"`
}

type index struct {
	Name        string  `json:"name"`
	Unique      bool    `json:"unique"`
	Origin      string  `json:"origin"`
	Partial     bool    `json:"partial"`
	Columns     [][]any `json:"columns"`
	Expressions [][]any `json:"expressions,omitempty"`
	Where       string  `json:"where,omitempty"`
}

type trigger struct {
	Name        string   `json:"name"`
	Timing      string   `json:"timing"`
	Event       string   `json:"event"`
	Of          []string `json:"of,omitempty"`
	Conditional bool     `json:"conditional"`
}

func TestSchema(t *testing.T) {
	var vectors struct {
		Definitions map[string]definition `json:"definitions"`
		Levels      []struct {
			Migration string            `json:"migration"`
			Tables    map[string]string `json:"tables"`
		} `json:"levels"`
	}
	readVectors(t, "schema.json", &vectors)
	if len(vectors.Levels) != 122 {
		t.Fatalf("%d levels", len(vectors.Levels))
	}
	// Levels share definitions, so they are normalized before the parallel subtests.
	wants := map[string]string{}
	for hash, want := range vectors.Definitions {
		wants[hash] = dump(normalize(want))
	}
	var names []string
	for _, level := range vectors.Levels {
		names = append(names, level.Migration)
		t.Run(level.Migration, func(t *testing.T) {
			t.Parallel()
			db := databaseAt(t, level.Migration)
			for _, name := range tableNames(t, db) {
				hash, ok := level.Tables[name]
				if !ok {
					t.Errorf("unexpected table %s", name)
					continue
				}
				got, want := dump(describe(t, db, name)), wants[hash]
				if got != want {
					t.Errorf("%s\ngot  %s\nwant %s", name, got, want)
				}
			}
			if got := len(tableNames(t, db)); got != len(level.Tables) {
				t.Errorf("%d tables, want %d", got, len(level.Tables))
			}
		})
	}
	embedded, err := migrations.Files.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, entry := range embedded {
		files = append(files, entry.Name())
	}
	if !slices.Equal(files, names) {
		t.Errorf("embedded files differ from the ledger names: %v", files)
	}
}

var whitespace = regexp.MustCompile(`\s+`)

func squash(sql string) string { return strings.ToLower(whitespace.ReplaceAllString(sql, "")) }

// normalize makes the expression texts of a definition comparable.
func normalize(want definition) definition {
	for i := range want.Indexes {
		want.Indexes[i].Where = squash(want.Indexes[i].Where)
		for _, expression := range want.Indexes[i].Expressions {
			expression[1] = squash(expression[1].(string))
		}
	}
	return want
}

func values(rows []row, columns ...string) [][]any {
	result := [][]any{}
	for _, entry := range rows {
		cells := []any{}
		for _, column := range columns {
			cells = append(cells, entry[column])
		}
		result = append(result, cells)
	}
	return result
}

func describe(t *testing.T, db execer, table string) definition {
	t.Helper()
	list := queryRows(t, db, "SELECT wr, strict FROM pragma_table_list WHERE schema = 'main' AND name = ?", table)[0]
	source := queryRows(t, db, "SELECT sql FROM sqlite_schema WHERE type = 'table' AND name = ?", table)[0]["sql"].(string)
	columns := queryRows(t, db, "SELECT * FROM pragma_table_xinfo(?)", table)
	got := definition{
		Name:          table,
		WithoutRowid:  list["wr"] == int64(1),
		Strict:        list["strict"] == int64(1),
		Autoincrement: regexp.MustCompile(`(?i)\bautoincrement\b`).MatchString(source),
		Columns:       values(columns, "cid", "name", "type", "notnull", "dflt_value", "pk", "hidden"),
		Collations:    map[string]string{},
		ForeignKeys: values(queryRows(t, db, "SELECT * FROM pragma_foreign_key_list(?)", table),
			"id", "seq", "table", "from", "to", "on_update", "on_delete", "match"),
		Indexes:  []index{},
		Triggers: []trigger{},
	}
	for _, match := range regexp.MustCompile(`(?i)(\w+) [^,]*\bCOLLATE (\w+)`).FindAllStringSubmatch(source, -1) {
		got.Collations[match[1]] = strings.ToUpper(match[2])
	}
	for _, entry := range queryRows(t, db, "SELECT * FROM pragma_index_list(?) ORDER BY name", table) {
		name := entry["name"].(string)
		description := index{
			Name:    name,
			Unique:  entry["unique"] == int64(1),
			Origin:  entry["origin"].(string),
			Partial: entry["partial"] == int64(1),
			Columns: values(queryRows(t, db, "SELECT * FROM pragma_index_xinfo(?)", name),
				"seqno", "cid", "name", "desc", "coll", "key"),
		}
		// Only indexes made by CREATE INDEX have SQL text.
		for _, created := range queryRows(t, db,
			"SELECT sql FROM sqlite_schema WHERE type = 'index' AND name = ? AND sql IS NOT NULL", name) {
			terms, where := splitIndex(created["sql"].(string))
			description.Where = squash(where)
			for _, column := range description.Columns {
				if column[1] == int64(-2) {
					description.Expressions = append(description.Expressions, []any{column[0], squash(terms[column[0].(int64)])})
				}
			}
		}
		got.Indexes = append(got.Indexes, description)
	}
	for _, entry := range queryRows(t, db,
		"SELECT name, sql FROM sqlite_schema WHERE type = 'trigger' AND tbl_name = ? ORDER BY name", table) {
		got.Triggers = append(got.Triggers, describeTrigger(entry["name"].(string), entry["sql"].(string)))
	}
	return got
}

// splitIndex returns the indexed terms and the partial condition of a CREATE INDEX.
func splitIndex(text string) (terms []string, where string) {
	start := strings.IndexByte(text, '(') + 1
	depth, from := 1, start
	for i := start; i < len(text); i++ {
		switch text[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				terms = append(terms, text[from:i])
				_, where, _ = strings.Cut(text[i:], "WHERE")
				return terms, where
			}
		case ',':
			if depth == 1 {
				terms = append(terms, text[from:i])
				from = i + 1
			}
		}
	}
	panic(fmt.Sprintf("unbalanced index definition %q", text))
}

var triggerHead = regexp.MustCompile(`(?s)^CREATE TRIGGER \S+\s+(BEFORE|AFTER) (INSERT|DELETE|UPDATE)(?: OF ([\w, ]+?))?\s+ON "?\w+"?(.*?)\bBEGIN\b`)

func describeTrigger(name, text string) trigger {
	head := triggerHead.FindStringSubmatch(text)
	result := trigger{Name: name, Timing: head[1], Event: head[2], Conditional: strings.Contains(head[4], "WHEN")}
	if head[3] != "" {
		result.Of = strings.Split(strings.ReplaceAll(head[3], " ", ""), ",")
	}
	return result
}

func errorCode(err error) int {
	if err == nil {
		return 0
	}
	var sqliteError *sqldb.Error
	if !errors.As(err, &sqliteError) {
		return -1
	}
	return sqliteError.Code
}

func TestLedgerOnlyMatchesText(t *testing.T) {
	db := openDB(t, ":memory:")
	if _, err := db.Exec(`CREATE TABLE _migrations(name TEXT PRIMARY KEY);
		INSERT INTO _migrations VALUES(CAST('a.sql' AS BLOB)), (NULL)`); err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{"a.sql": {Data: []byte("CREATE TABLE seen(x); INSERT INTO seen VALUES(1)")}}
	for range 2 {
		if err := migrations.Apply(t.Context(), db, files); err != nil {
			t.Fatal(err)
		}
	}
	got := queryRows(t, db, "SELECT typeof(name) AS kind, name FROM _migrations, seen ORDER BY _migrations.rowid")
	want := []row{{"kind": "blob", "name": []byte("a.sql")}, {"kind": "null", "name": nil}, {"kind": "text", "name": "a.sql"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ledger = %#v", got)
	}
}

func TestRunnerDecodesSQL(t *testing.T) {
	db := openDB(t, ":memory:")
	files := fstest.MapFS{"1.sql": {Data: []byte("CREATE TABLE t(x); INSERT INTO t VALUES ('\xc3'), ('\xe2\x82');")}}
	if err := migrations.Apply(t.Context(), db, files); err != nil {
		t.Fatal(err)
	}
	if got := queryRows(t, db, "SELECT hex(x) AS bytes FROM t"); !reflect.DeepEqual(got, []row{{"bytes": "EFBFBD"}, {"bytes": "EFBFBD"}}) {
		t.Errorf("got %#v", got)
	}
}

func TestRunnerDirectoryInFS(t *testing.T) {
	db := openDB(t, ":memory:")
	files := fstest.MapFS{"z.sql/child": {}}
	err := migrations.Apply(t.Context(), db, files)
	if err == nil || err.Error() != "EISDIR: illegal operation on a directory, read" {
		t.Fatalf("got %v", err)
	}
}

func TestLedgerIntegerRange(t *testing.T) {
	db := openDB(t, ":memory:")
	if _, err := db.Exec("CREATE TABLE _migrations(name);INSERT INTO _migrations VALUES(9007199254740992);CREATE TABLE t(x)"); err != nil {
		t.Fatal(err)
	}
	err := migrations.Apply(t.Context(), db, fstest.MapFS{"a.sql": {Data: []byte("INSERT INTO t VALUES(1)")}})
	if err == nil || err.Error() != "Value is too large to be represented as a JavaScript number: 9007199254740992" {
		t.Fatalf("ledger: %v", err)
	}
	if got := tableRows(t, db, "t"); len(got) != 0 {
		t.Fatalf("t = %#v", got)
	}
}

func TestRunnerPathErrors(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "x.sql")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	db := openDB(t, ":memory:")
	for path, reason := range map[string]string{file: "ENOTDIR: not a directory", filepath.Join(dir, "missingdir"): "ENOENT: no such file or directory"} {
		err := migrations.Apply(t.Context(), db, os.DirFS(path))
		if err == nil || err.Error() != reason+", scandir '"+path+"'" {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestRunnerSymlinkErrors(t *testing.T) {
	for _, tc := range []struct{ target, reason string }{
		{"missing", "ENOENT: no such file or directory"},
		{"a.sql", "ELOOP: too many symbolic links encountered"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := filepath.Join(dir, "a.sql")
			if err := os.Symlink(tc.target, path); err != nil {
				t.Fatal(err)
			}
			db := openDB(t, ":memory:")
			err := migrations.Apply(t.Context(), db, os.DirFS(dir))
			if err == nil || err.Error() != tc.reason+", open '"+path+"'" {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestLedgerColumnCase(t *testing.T) {
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE _migrations(NAME TEXT PRIMARY KEY); INSERT INTO _migrations VALUES('a.sql')"); err != nil {
		t.Fatal(err)
	}
	err = migrations.Apply(t.Context(), db, fstest.MapFS{"a.sql": {Data: []byte("CREATE TABLE replayed(id INTEGER);")}})
	if err == nil || err.Error() != "UNIQUE constraint failed: _migrations.NAME" {
		t.Fatalf("apply: %v", err)
	}
	var n int
	if err = db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='replayed'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("replayed tables: %d, %v", n, err)
	}
}
