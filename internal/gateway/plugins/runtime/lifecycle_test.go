package runtime

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func lifecycleArchive(t *testing.T, schema int, version string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	manifest := fmt.Sprintf(`{"schemaVersion":%d,"id":"acme","name":{"en":" Demo ","fr":"Exemple"},"version":%q,"hostCompat":{"hostContractEpoch":2},"server":{"entry":"index.mjs"},"contributions":{"upstreams":[{"kind":"acme","displayName":"Demo","overridesBuiltin":true}],"controlRoutes":{}}}`, schema, version)
	for _, entry := range [][2]string{{"manifest.json", manifest}, {"index.mjs", "export default () => ({setup(){}})"}} {
		f, err := w.Create(entry[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(entry[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func lifecycleFixture(t *testing.T) (*fixture, Repository) {
	t.Helper()
	f := newFixture(&testvec.Case{TB: t, Raw: jsonx.NewObject()}, nil)
	f.trace, f.logs = jsonx.NewArray(), jsonx.NewArray()
	f.manager.table.Set("hostContractEpoch", jsonx.Int(2))
	db := FromRepo(repo.New(f.db, repo.Options{}))
	db.Plugins = f
	return f, db
}

type lifecycleDriver struct {
	*fixture
	calls *[]string
	fail  error
}

func (d lifecycleDriver) OnUpdate(ctx context.Context, id string, manifest *jsonx.Object, db Repository) error {
	row, err := db.Plugins.GetByID(ctx, id)
	if err != nil {
		return err
	}
	*d.calls = append(*d.calls, "update "+row.Version+" "+str(manifest, "version"))
	return d.fail
}

func (d lifecycleDriver) OnUninstall(ctx context.Context, id string, db Repository) error {
	row, err := db.Plugins.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if row != nil {
		return errors.New("row still exists")
	}
	*d.calls = append(*d.calls, "uninstall "+id)
	return nil
}

func TestLifecycleHooksAndStorage(t *testing.T) {
	f, db := lifecycleFixture(t)
	var calls []string
	d := lifecycleDriver{fixture: f, calls: &calls}
	m := NewPluginManager([]PluginContributionDriver{d}, PluginManagerOptions{HostCompatTable: f.manager.table})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	first := lifecycleArchive(t, 2, "1")
	result, err := m.InstallOrUpdate(ctx, first, db, f)
	if err != nil || str(obj(result, "report"), "serverStatus") != "active" || str(obj(result, "report"), "name") != "Demo" {
		t.Fatalf("install %v %v", result, err)
	}
	list, err := m.ListPluginsWithContribution(t.Context(), "controlRoutes", db)
	if err != nil || stringify(list) != `[{"id":"acme","name":{"en":"Demo","fr":"Exemple"}}]` {
		t.Fatalf("list %s %v", stringify(list), err)
	}
	s := db.Native.PluginStorage.ForPlugin("acme")
	if _, err = s.KVSet(t.Context(), "k", "1", nil, 0); err != nil {
		t.Fatal(err)
	}
	if err = s.FilePut(t.Context(), repo.StoredPluginFile{Key: "f", StorageKey: "blob", ContentType: "text/plain", SizeBytes: 1}); err != nil {
		t.Fatal(err)
	}
	f.files["blob"] = []byte("x")
	for _, data := range [][]byte{first, lifecycleArchive(t, 1, "2")} {
		if _, err = m.InstallOrUpdate(ctx, data, db, f); err != nil {
			t.Fatal(err)
		}
	}
	if row, err := s.KVGet(t.Context(), "k", 1); err != nil || row == nil {
		t.Fatalf("after update %v %v", row, err)
	}
	if manifest, err := m.GetEnabledManifest(t.Context(), "acme", db); err != nil || manifest != nil {
		t.Fatalf("incompatible %v %v", manifest, err)
	}
	if err = m.Uninstall(ctx, "acme", db, f); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(calls, []string{"update 1 1", "uninstall acme"}) || len(f.files) != 0 {
		t.Fatalf("hooks %v files %v", calls, f.files)
	}
	if row, err := s.KVGet(t.Context(), "k", 1); err != nil || row != nil {
		t.Fatalf("after uninstall %v %v", row, err)
	}
}

func TestLifecycleCommitRollback(t *testing.T) {
	f, db := lifecycleFixture(t)
	f.faults.Set("commit", jsonx.NewArray("broken", ""))
	result, err := f.manager.InstallOrUpdate(t.Context(), lifecycleArchive(t, 2, "1"), db, f)
	if err != nil {
		t.Fatal(err)
	}
	report := obj(result, "report")
	if str(report, "serverStatus") != "failed" || f.owners.Len() != 0 || len(f.manager.GetActiveServerPluginIDsForTesting()) != 0 {
		t.Fatal(stringify(report))
	}
	if got := str(arr(report, "diagnostics").At(0).(*jsonx.Object), "message"); got != `Failed to commit gateway changes for plugin "acme": broken` {
		t.Fatal(got)
	}
}

func TestFactorySetupAudit(t *testing.T) {
	for factory, missing := range map[string]bool{
		"h=>({})": true, `h=>({["a"]:1})`: true, "h=>({setup(){}})": false, "h=>({...h})": false, "h=>({[x]:1})": false,
		"function(h){function f(){return {setup(){}}}return {a:1}}": true,
		"h=>{if(h)return {}; return}":                               false, "h=>{if(h)return {}; return h()}": false,
	} {
		ds := AuditEntryModuleSource("server", "main.mjs", "export default "+factory)
		if (ds.Len() != 0) != missing {
			t.Errorf("%s: %s", factory, stringify(ds))
		}
	}
}

type capturingLoader struct {
	*fixture
	gates []func() bool
}

func (l *capturingLoader) LoadServerModule(context.Context, LoadOptions) (PluginModule, error) {
	return l, nil
}
func (l *capturingLoader) Setup(ctx context.Context, setup *jsonx.Object) error {
	if !slices.Equal(setup.Keys(), []string{"pluginId", "kv", "files", "register"}) {
		return fmt.Errorf("setup keys %v", setup.Keys())
	}
	kv := setup.Field("kv").(PluginStorage)
	files := setup.Field("files").(PluginStorage)
	if kv.Active() || files.Active() {
		return errors.New("storage open during setup")
	}
	l.gates = append(l.gates, kv.Active)
	return l.fixture.Setup(ctx, setup)
}

func TestLifecycleLazyGateAndExternalDisable(t *testing.T) {
	f, db := lifecycleFixture(t)
	l := &capturingLoader{fixture: f}
	InitPluginServerLoader(l)
	m := NewPluginManager([]PluginContributionDriver{f}, PluginManagerOptions{ActivationMode: "lazy", HostCompatTable: f.manager.table})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	data := lifecycleArchive(t, 2, "1")
	if _, err := m.ValidateArchive(ctx, data, db); err != nil {
		t.Fatal(err)
	}
	if _, err := m.InstallOrUpdate(ctx, data, db, f); err != nil {
		t.Fatal(err)
	}
	if len(l.gates) != 2 || l.gates[0]() || l.gates[1]() {
		t.Fatalf("preflight gates %d", len(l.gates))
	}
	lease := func(fn func() (any, error)) (any, error) {
		return m.WithPluginLease(ctx, Requirements{"upstreams": {"acme"}}, func() (Repository, FileStore) { return db, f }, fn)
	}
	_, err := lease(func() (any, error) {
		if len(l.gates) != 3 || !l.gates[2]() || l.gates[1]() || f.owners.Field("acme") != "acme" {
			t.Fatal("activation did not open the live gate alone")
		}
		if _, err := db.Plugins.SetEnabled(t.Context(), "acme", false, "now"); err != nil {
			return nil, err
		}
		return lease(func() (any, error) {
			if f.owners.Len() != 0 || !l.gates[2]() {
				t.Fatal("expected deactivation with previous gate still open")
			}
			return nil, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLifecycleBootGatesAndRollback(t *testing.T) {
	f, db := lifecycleFixture(t)
	l := &capturingLoader{fixture: f}
	InitPluginServerLoader(l)
	m := f.manager
	if _, err := m.InstallOrUpdate(t.Context(), lifecycleArchive(t, 2, "1"), db, f); err != nil {
		t.Fatal(err)
	}
	if _, err := m.LoadAllEnabled(t.Context(), db, f); err != nil {
		t.Fatal(err)
	}
	f.faults.Set("commit", jsonx.NewArray("boot error", ""))
	reports, err := m.LoadAllEnabled(t.Context(), db, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.gates) != 3 || !l.gates[0]() || !l.gates[1]() || l.gates[2]() || str(reports.At(0).(*jsonx.Object), "serverStatus") != "failed" {
		t.Fatal(stringify(reports))
	}
}

func TestLifecycleEagerHookFailure(t *testing.T) {
	f, db := lifecycleFixture(t)
	var calls []string
	failure := errors.New("prune failed")
	d := lifecycleDriver{fixture: f, calls: &calls, fail: failure}
	m := NewPluginManager([]PluginContributionDriver{d}, PluginManagerOptions{HostCompatTable: f.manager.table})
	if _, err := m.InstallOrUpdate(t.Context(), lifecycleArchive(t, 2, "1"), db, f); err != nil {
		t.Fatal(err)
	}
	if _, err := m.InstallOrUpdate(t.Context(), lifecycleArchive(t, 2, "2"), db, f); err != failure {
		t.Fatalf("update %v", err)
	}
	manifest, err := m.GetEnabledManifest(t.Context(), "acme", db)
	if err != nil || str(manifest, "version") != "2" || len(f.files) != 2 || !slices.Equal(calls, []string{"update 2 2"}) {
		t.Fatalf("update state %v %v %v", manifest, err, calls)
	}
	if _, err = db.Plugins.SetEnabled(t.Context(), "acme", false, "now"); err != nil {
		t.Fatal(err)
	}
	if manifest, err = m.GetEnabledManifest(t.Context(), "acme", db); err != nil || manifest != nil {
		t.Fatalf("disabled %v %v", manifest, err)
	}
	_, err = m.WithPluginLease(t.Context(), nil, nil, func() (any, error) {
		if f.owners.Field("acme") != "acme" {
			t.Fatal("lost eager owner")
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLifecycleManifestCache(t *testing.T) {
	row := testRecord("p", "1")
	db := Repository{Plugins: aliasStore{record: row}}
	m := NewPluginManager(nil, PluginManagerOptions{})
	check := func(version string) {
		t.Helper()
		manifest, err := m.GetEnabledManifest(t.Context(), "p", db)
		if err != nil || str(manifest, "version") != version {
			t.Fatalf("manifest %v, error %v", manifest, err)
		}
	}
	check("1")
	row.ManifestJSON = testRecord("p", "2").ManifestJSON
	check("1")
	row.SHA256 = "new"
	check("2")
}

func TestLifecycleLazyCommitFailure(t *testing.T) {
	f, db := lifecycleFixture(t)
	l := &capturingLoader{fixture: f}
	InitPluginServerLoader(l)
	m := NewPluginManager([]PluginContributionDriver{f}, PluginManagerOptions{ActivationMode: "lazy", HostCompatTable: f.manager.table})
	if _, err := m.InstallOrUpdate(t.Context(), lifecycleArchive(t, 2, "1"), db, f); err != nil {
		t.Fatal(err)
	}
	f.faults.Set("commit", jsonx.NewArray("failed"))
	runs := 0
	lease := func() error {
		_, err := m.WithPluginLease(t.Context(), Requirements{"upstreams": {"acme"}}, func() (Repository, FileStore) { return db, f }, func() (any, error) { runs++; return nil, nil })
		return err
	}
	if err := lease(); err == nil || err.Error() != "failed" || runs != 0 {
		t.Fatalf("commit error %v, runs %d", err, runs)
	}
	if err := lease(); err != nil || runs != 1 || len(l.gates) != 2 || l.gates[1]() {
		t.Fatalf("retry %v, runs %d, setups %d", err, runs, len(l.gates))
	}
}
