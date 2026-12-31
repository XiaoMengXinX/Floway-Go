package runtime

import (
	"context"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type cancelDuringSetup struct {
	*fixture
	cancel context.CancelFunc
}

func (l *cancelDuringSetup) LoadServerModule(context.Context, LoadOptions) (PluginModule, error) {
	return l, nil
}

func (l *cancelDuringSetup) Setup(ctx context.Context, setup *jsonx.Object) error {
	l.cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	return l.fixture.Setup(ctx, setup)
}

func TestInstallOrUpdateCanceledDuringSetup(t *testing.T) {
	archives := map[string][]byte{"v1": lifecycleArchive(t, 2, "1"), "v2": lifecycleArchive(t, 2, "2")}
	for _, version := range []string{"v1", "v2"} {
		t.Run(version, func(t *testing.T) {
			f, db := lifecycleFixture(t)
			if version == "v2" {
				first, err := f.manager.InstallOrUpdate(t.Context(), archives["v1"], db, f)
				if err != nil || str(obj(first, "report"), "serverStatus") != "active" {
					t.Fatalf("initial install = %v, err = %v", first, err)
				}
			}
			data := archives[version]
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			InitPluginServerLoader(&cancelDuringSetup{f, cancel})
			result, err := f.manager.InstallOrUpdate(ctx, data, db, f)
			if err != nil || ctx.Err() != context.Canceled {
				t.Fatalf("install: %v, request: %v, owners: %s", err, ctx.Err(), stringify(f.owners))
			}
			report := obj(result, "report")
			if result.Field("created") != (version == "v1") || str(report, "serverStatus") != "active" || arr(report, "diagnostics").Len() != 0 {
				t.Fatalf("result = %s", stringify(result))
			}
			row, err := db.Plugins.GetByID(t.Context(), "acme")
			if err != nil || row == nil || row.SHA256 != hash(data) || !row.Enabled || row.ServerStatus == nil || *row.ServerStatus != "active" {
				t.Fatalf("stored plugin = %+v, err = %v", row, err)
			}
			if f.owners.Field("acme") != "acme" || f.manager.active.Field("acme") != row.SHA256 {
				t.Fatalf("owners = %s, active = %s", stringify(f.owners), stringify(f.manager.active))
			}
			if len(f.files) != 1 || f.files[row.ArchiveKey] == nil {
				t.Fatalf("expected only %s in file store", row.ArchiveKey)
			}
		})
	}
}
