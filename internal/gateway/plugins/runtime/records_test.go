package runtime

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type testRecords struct {
	PluginStore
	rows []*repo.Plugin
}

func testRecord(id, version string) *repo.Plugin {
	return &repo.Plugin{
		ID: id, Version: version, Enabled: true, SHA256: "s", ArchiveKey: "key",
		ManifestJSON: fmt.Sprintf(`{"schemaVersion":1,"id":%q,"name":"P","version":%q,"contributions":{},"hostCompat":{"hostContractEpoch":1},"server":{"entry":"index.mjs"}}`, id, version),
	}
}

func recordDB(rows ...*repo.Plugin) Repository {
	return Repository{Plugins: testRecords{rows: rows}}
}

func (r testRecords) List(context.Context) ([]*repo.Plugin, error) { return r.rows, nil }

func (testRecords) UpdateEvaluation(context.Context, string, string, repo.PluginEvaluation) (bool, error) {
	return true, nil
}

func TestRepeatedRecordUsage(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"list", "boot"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			db := recordDB(testRecord("p", "1"), testRecord("q", "3"), testRecord("p", "2"))
			var seen []string
			driver := &usageDriver{inspect: func(entries []ManifestEntry) (map[string]*jsonx.Array, error) {
				refs := map[string]*jsonx.Array{}
				for _, entry := range entries {
					seen = append(seen, entry.ID+"-"+str(entry.Manifest, "version"))
					refs[entry.ID] = jsonx.NewArray(jsonx.NewObject(jsonx.M("resourceId", entry.ID)))
				}
				return refs, nil
			}}
			m := NewPluginManager([]PluginContributionDriver{driver}, PluginManagerOptions{ActivationMode: "lazy"})
			var reports *jsonx.Array
			var err error
			if op == "boot" {
				reports, err = m.LoadAllEnabled(t.Context(), db, nil)
			} else {
				reports, err = m.ListReports(t.Context(), db)
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(seen, []string{"p-2", "q-3"}) {
				t.Fatalf("inspected %v", seen)
			}
			if reports.Len() != 3 {
				t.Fatalf("got %d reports", reports.Len())
			}
			for i, v := range reports.All() {
				report := v.(*jsonx.Object)
				refs := arr(report, "inUse")
				if refs.Len() != 1 || refs.At(0).(*jsonx.Object).Field("resourceId") != report.Field("id") {
					t.Errorf("report %d usage = %v", i, refs.Items())
				}
			}
		})
	}
}

type aliasStore struct {
	PluginStore
	record *repo.Plugin
}

func (s aliasStore) GetByID(context.Context, string) (*repo.Plugin, error) { return s.record, nil }
func (aliasStore) DeleteByID(context.Context, string) (bool, error)        { return true, nil }

func TestRecordAlias(t *testing.T) {
	db := Repository{Plugins: aliasStore{record: testRecord("p", "1")}}
	f := &fixture{files: map[string][]byte{"key": {1}}, trace: jsonx.NewArray()}
	InitPluginServerLoader(f)
	t.Cleanup(ResetPluginServerLoaderForTesting)
	m := NewPluginManager(nil, PluginManagerOptions{})
	archive, err := m.ReadArchive(t.Context(), "alias", db, f)
	if err != nil || archive == nil || archive.Filename != "p-1.flwplg" {
		t.Fatalf("ReadArchive = %v, %v", archive, err)
	}
	if err := m.Uninstall(t.Context(), "alias", db, f); err != nil {
		t.Fatal(err)
	}
	if got := stringify(f.trace.At(1)); got != `["loader.evict","p","s"]` {
		t.Fatalf("eviction = %s", got)
	}
}
