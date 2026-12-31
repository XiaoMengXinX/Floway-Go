package runtime

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func hash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func TestManagerVectors(t *testing.T) {
	archives := map[string][]byte{}
	testvec.RunFile(t, "testdata/vectors/managerArchives.json", testvec.Options{}, func(c *testvec.Case) {
		data := testvec.Field[[]byte](c, "bytes")
		c.Diff("sha256", c.Raw.Field("sha256"), hash(data))
		archives[str(c.Raw, "name")] = data
	})
	testvec.RunFile(t, "testdata/vectors/PluginManager.json", testvec.Options{}, func(c *testvec.Case) {
		f := newFixture(c, archives)
		for i, v := range arr(c.Raw, "steps").All() {
			f.checkStep(i, v.(*jsonx.Object))
		}
	})
}

func newFixture(c *testvec.Case, archives map[string][]byte) *fixture {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		c.Fatal(err)
	}
	c.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE plugins(id TEXT PRIMARY KEY,name TEXT,version TEXT,sha256 TEXT,archive_key TEXT,manifest_json TEXT,enabled INTEGER,server_status TEXT,server_diagnostics_json TEXT,server_compat_fingerprint TEXT,created_at TEXT,updated_at TEXT,archive_incompatible INTEGER,archive_diagnostics_json TEXT)`)
	if err != nil {
		c.Fatal(err)
	}
	// Load the actual production spill and plugin storage schema in this
	// intentionally minimal legacy fixture before inserting its records.
	spill, err := migrations.Files.ReadFile("0065_responses_state.sql")
	if err != nil {
		c.Fatal(err)
	}
	text := string(spill)
	start := strings.Index(text, "CREATE TABLE spilled_files")
	if start < 0 {
		c.Fatal("missing spill schema")
	}
	end := strings.Index(text[start:], "CREATE TABLE responses_items")
	if end < 0 {
		c.Fatal("missing spill schema")
	}
	if _, err = db.Exec(text[start : start+end]); err != nil {
		c.Fatal(err)
	}
	for _, name := range []string{"0129_plugin_storage.sql", "0130_plugin_scheduled_jobs.sql"} {
		data, err := migrations.Files.ReadFile(name)
		if err != nil {
			c.Fatal(err)
		}
		if _, err = db.Exec(string(data)); err != nil {
			c.Fatal(err)
		}
	}
	for _, value := range arr(c.Raw, "rows").All() {
		row := value.(*jsonx.Object)
		var args []any
		for _, v := range row.All() {
			if n, ok := v.(jsonx.Number); ok {
				v = int(n.Float64())
			}
			args = append(args, v)
		}
		query := "INSERT INTO plugins (" + strings.Join(row.Keys(), ",") + ") VALUES (" + strings.Repeat("?,", len(args)-1) + "?)"
		if _, err = db.Exec(query, args...); err != nil {
			c.Fatal(err)
		}
	}
	f := &fixture{PluginStore: repo.New(db, repo.Options{}).Plugins, c: c, db: db, setup: obj(c.Raw, "setup"), faults: obj(c.Raw, "faults").ShallowCopy(), now: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), owners: jsonx.NewInsertionOrderedObject(), files: map[string][]byte{}, archives: archives, held: map[string]hold{}}
	for _, v := range arr(c.Raw, "stored").All() {
		pair := v.(*jsonx.Array)
		f.files[pair.At(0).(string)] = archives[pair.At(1).(string)]
	}
	table, err := jsonx.Parse(`{"hostContractEpoch":1,"packages":{"up":{"a":"h1","b":"h2"},"ui":{"c":"h3"}}}`)
	if err != nil {
		c.Fatal(err)
	}
	options := obj(c.Raw, "options")
	f.manager = NewPluginManager([]PluginContributionDriver{f}, PluginManagerOptions{
		HostImport:      func(string) (any, error) { return jsonx.NewObject(), nil },
		HostCompatTable: table.(*jsonx.Object), ActivationMode: str(options, "activationMode"),
		MaxActiveServerPlugins: numberOption(options, "maxActiveServerPlugins"), MaxCachedWebAssetPlugins: numberOption(options, "maxCachedWebAssetPlugins"),
		Now: func() time.Time { return f.now }, LogError: func(msg string, err error) { f.logs.Append(jsonx.NewArray(msg, testvec.ErrorOf(err))) },
	})
	if f.faults.Field("noLoader") == true {
		ResetPluginServerLoaderForTesting()
	} else {
		InitPluginServerLoader(f)
	}
	c.Cleanup(ResetPluginServerLoaderForTesting)
	return f
}

func (f *fixture) rows() *jsonx.Array {
	rows, err := f.db.Query("SELECT * FROM plugins ORDER BY id")
	if err != nil {
		f.c.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		f.c.Fatal(err)
	}
	out := jsonx.NewArray()
	for rows.Next() {
		items := make([]any, len(columns))
		for i := range items {
			items[i] = new(any)
		}
		if err := rows.Scan(items...); err != nil {
			f.c.Fatal(err)
		}
		o := jsonx.NewObject()
		for i, key := range columns {
			o.Set(key, testvec.Normalize(*items[i].(*any)))
		}
		out.Append(o)
	}
	if err = rows.Err(); err != nil {
		f.c.Fatal(err)
	}
	return out
}

type outcome struct {
	value any
	err   error
}

func (result outcome) object() *jsonx.Object {
	if result.err == nil {
		if result.value == jsonx.Undefined {
			return jsonx.NewObject()
		}
		return jsonx.NewObject(jsonx.M("result", result.value))
	}
	e := jsonx.NewObject(jsonx.M("name", testvec.ErrorName(result.err)), jsonx.M("message", result.err.Error()))
	var op *PluginOperationError
	if errors.As(result.err, &op) {
		e.Set("code", op.Code)
		if op.InUse != nil {
			e.Set("inUse", op.InUse)
		}
		if op.Diagnostics != nil {
			e.Set("diagnostics", op.Diagnostics)
		}
	}
	return jsonx.NewObject(jsonx.M("error", e))
}

func (f *fixture) checkStep(i int, s *jsonx.Object) {
	f.now = f.now.Add(time.Second)
	f.trace, f.logs = jsonx.NewArray(), jsonx.NewArray()
	before := f.rows()
	value, err := f.run(s)
	got := outcome{value, err}.object()
	if f.trace.Len() != 0 {
		got.Set("trace", f.trace)
	}
	if f.logs.Len() != 0 {
		got.Set("logs", f.logs)
	}
	got.Set("active", f.manager.GetActiveServerPluginIDsForTesting())
	after := f.rows()
	if !jsonx.Equal(before, after) {
		got.Set("plugins", after)
	}
	got.Set("files", slices.Sorted(maps.Keys(f.files)))
	for _, k := range []string{"result", "error", "trace", "logs", "active", "plugins", "files"} {
		f.c.Diff(fmt.Sprintf("step %d %s %s", i, s.Field("op"), k), s.Field(k), got.Field(k))
	}
}

type hold struct {
	release chan struct{}
	done    chan outcome
}

func stringList(a *jsonx.Array) []string {
	out := []string{}
	for _, v := range a.All() {
		out = append(out, v.(string))
	}
	return out
}

func (f *fixture) lease(s *jsonx.Object) (any, error) {
	var requirements Requirements
	if kinds, ok := s.Array("kinds"); ok {
		requirements = Requirements{"upstreams": stringList(kinds)}
	}
	key := str(s, "hold")
	h := hold{make(chan struct{}), make(chan outcome, 1)}
	entered := make(chan *jsonx.Object)
	run := func() (any, error) {
		return f.manager.WithPluginLease(f.c.Context(), requirements, func() (Repository, FileStore) { return Repository{Plugins: f}, f }, func() (any, error) {
			snapshot := f.owners.ShallowCopy()
			if key != "" {
				entered <- snapshot
				<-h.release
			}
			if msg, ok := s.String("throws"); ok {
				return nil, errors.New(msg)
			}
			return snapshot, nil
		})
	}
	if key == "" {
		return run()
	}
	go func() { v, err := run(); h.done <- outcome{v, err} }()
	select {
	case snapshot := <-entered:
		f.held[key] = h
		return snapshot, nil
	case out := <-h.done:
		return out.value, out.err
	}
}

// Hold the queue until the goroutines have entered in the order specified
// by the vector. Once released all results are observed independently.
func (f *fixture) parallel(steps *jsonx.Array) *jsonx.Array {
	m := f.manager
	release := m.enqueueSync()
	tail := func() chan struct{} { m.mu.Lock(); defer m.mu.Unlock(); return m.tail }
	results := make([]chan outcome, steps.Len())
	for i, v := range steps.All() {
		prev := tail()
		results[i] = make(chan outcome, 1)
		go func() {
			value, err := f.run(v.(*jsonx.Object))
			results[i] <- outcome{value, err}
		}()
		for tail() == prev {
			goruntime.Gosched()
		}
	}
	release()
	out := jsonx.NewArray()
	for _, ch := range results {
		out.Append((<-ch).object())
	}
	return out
}

func (f *fixture) run(s *jsonx.Object) (any, error) {
	ctx := f.c.Context()
	m, db := f.manager, Repository{Plugins: f}
	id := str(s, "id")
	data := f.archives[str(s, "archive")]
	key := str(s, "hold")
	switch s.Field("op") {
	case "install":
		return m.InstallOrUpdate(ctx, data, db, f)
	case "validate":
		return m.ValidateArchive(ctx, data, db)
	case "list":
		return m.ListReports(ctx, db)
	case "web":
		return m.GetWebRuntimeResponse(ctx, db, func(id, sha, path string) string { return "/" + id + "/" + sha + "/" + path })
	case "enable", "disable":
		return m.SetEnabled(ctx, id, s.Field("op") == "enable", db, f)
	case "uninstall":
		return jsonx.Undefined, m.Uninstall(ctx, id, db, f)
	case "loadAll":
		return m.LoadAllEnabled(ctx, db, f)
	case "readArchive":
		file, err := m.ReadArchive(ctx, id, db, f)
		if file == nil {
			return nil, err
		}
		return jsonx.NewObject(jsonx.M("filename", file.Filename), jsonx.M("sha256", hash(file.Bytes))), err
	case "asset":
		sha, ok := s.String("sha256")
		if !ok {
			sha = hash(data)
		}
		file, err := m.ReadWebAsset(ctx, id, sha, str(s, "path"), db, f)
		if file == nil {
			return nil, err
		}
		return file, err
	case "acquire":
		m.AcquireActiveLease(stringList(arr(s, "ids")))
	case "drop":
		return m.ReleaseActiveLease(stringList(arr(s, "ids"))), nil
	case "reset":
		return jsonx.Undefined, m.ResetForTesting()
	case "lease":
		return f.lease(s)
	case "release":
		h := f.held[key]
		close(h.release)
		out := <-h.done
		delete(f.held, key)
		return out.value, out.err
	case "parallel":
		return f.parallel(arr(s, "steps")), nil
	case "sql":
		_, err := f.db.Exec(str(s, "sql"))
		return jsonx.Undefined, err
	case "file":
		f.files[str(s, "key")] = f.c.Decode(s.Field("value")).([]byte)
	case "fault":
		f.faults.Assign(obj(s, "set"))
	default:
		f.c.Fatal(s.Field("op"))
	}
	return jsonx.Undefined, nil
}
