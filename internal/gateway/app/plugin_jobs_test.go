package app

import (
	"runtime"
	"slices"
	"testing"
	"weak"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func jobManifest(ids ...string) *jsonx.Object {
	jobs := jsonx.NewArray()
	for _, id := range ids {
		jobs.Append(jsonx.NewObject(jsonx.M("id", id), jsonx.M("intervalMs", jsonx.Int(100))))
	}
	return jsonx.NewObject(jsonx.M("contributions", jsonx.NewObject(jsonx.M("scheduledJobs", jobs))))
}

func TestScheduledJobsDriver(t *testing.T) {
	d := NewScheduledJobsDriver()
	manifest := jobManifest("demo:ok", "demo:bad", "demo:missing")
	entries := []plugins.ManifestEntry{{ID: "other", Manifest: jobManifest("other:ok")}, {ID: "demo", Manifest: manifest}}
	for _, tc := range []struct {
		requirements plugins.Requirements
		want         []string
	}{
		{nil, nil}, {plugins.Requirements{"upstreams": {"demo:ok"}}, nil},
		{plugins.Requirements{"scheduledJobs": {"demo:bad", "other:ok", "demo:ok"}}, []string{"other", "demo"}},
	} {
		ids, err := d.ResolveMatchingPluginIDs(t.Context(), entries, plugins.Repository{}, tc.requirements)
		if err != nil || !slices.Equal(ids, tc.want) {
			t.Fatalf("matching %v: %v %v", tc.requirements, ids, err)
		}
	}
	s, err := d.CreateSetupSession("demo", manifest)
	if err != nil {
		t.Fatal(err)
	}
	setup := jsonx.NewObject(jsonx.M("pluginId", "demo"))
	if err = s.AttachContext(setup); err != nil {
		t.Fatal(err)
	}
	register := setup.Field("registerScheduledJob").(host.SetupCallback)
	handler := &host.Function{}
	register([]any{nil, handler})
	register([]any{"demo:extra", handler})
	register([]any{"demo:bad", false})
	register([]any{"demo:bad", handler})
	register([]any{"demo:ok", handler})
	register([]any{"demo:ok", &host.Function{}})
	for _, apply := range []bool{false, true} {
		run := s.Preflight
		if apply {
			run = s.Activate
		}
		result, err := run()
		if err != nil || !result.HasDeclaredContributions || !result.HasActiveContributions || !result.HasErrors || result.OverlayChanged != apply {
			t.Fatalf("apply=%t: %+v %v", apply, result, err)
		}
		want := []string{
			`registered a scheduled job with an invalid id.`,
			`registered scheduled job "demo:extra" which is not declared in manifest.json contributions.scheduledJobs.`,
			`registered scheduled job "demo:bad" with a non-function handler.`,
			`registered duplicate scheduled job "demo:bad".`,
			`registered duplicate scheduled job "demo:ok".`,
			`declared scheduled job "demo:missing" in manifest.json but did not register it during setup().`,
		}
		details := []string{"null", "demo:extra", "demo:bad", "demo:bad", "demo:ok", "demo:missing"}
		if result.Diagnostics.Len() != len(want) {
			t.Fatalf("diagnostics: %v", result.Diagnostics)
		}
		for i, v := range result.Diagnostics.All() {
			item := v.(*jsonx.Object)
			if item.Field("code") != "SETUP_THROW" || item.Field("message") != `Plugin "demo" `+want[i] || item.Field("detail") != details[i] {
				t.Fatalf("diagnostic %d: %v", i, item)
			}
		}
		job := d.lookupJob("demo", "demo:ok")
		if (job != nil) != apply || job != nil && job != handler || d.lookupJob("demo", "demo:bad") != nil {
			t.Fatalf("apply=%t: unexpected registry", apply)
		}
	}
	if changed, err := d.Deactivate("demo"); !changed || err != nil || d.lookupJob("demo", "demo:ok") != nil {
		t.Fatalf("deactivate: %t %v", changed, err)
	}
}

func TestScheduledJobsLifecycle(t *testing.T) {
	ctx := t.Context()
	sql, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer sql.Close()
	if err = migrations.Apply(ctx, sql, migrations.Files); err != nil {
		t.Fatal(err)
	}
	db := plugins.FromRepo(repo.New(sql, repo.Options{}))
	jobs := db.Native.PluginScheduledJobs
	for _, job := range []struct{ plugin, id string }{{"demo", "demo:a"}, {"demo", "demo:b"}, {"other", "other:c"}} {
		if ok, err := jobs.TryClaim(ctx, job.plugin, job.id, "token", 100, 200, 10); err != nil || !ok {
			t.Fatalf("claim: %v %v", ok, err)
		}
	}
	d := NewScheduledJobsDriver()
	if err = d.OnUpdate(ctx, "demo", jobManifest("demo:b"), db); err != nil {
		t.Fatal(err)
	}
	rows, err := jobs.ListAll(ctx)
	if err != nil || len(rows) != 2 || rows[0].JobID != "demo:b" || *rows[0].LockedUntil != 200 {
		t.Fatalf("after update: %v %v", rows, err)
	}
	if err = d.OnUninstall(ctx, "demo", db); err != nil {
		t.Fatal(err)
	}
	rows, err = jobs.ListAll(ctx)
	if err != nil || len(rows) != 1 || rows[0].JobID != "other:c" {
		t.Fatalf("after uninstall: %v %v", rows, err)
	}
}

func TestScheduledJobsSetupCallback(t *testing.T) {
	ctx := t.Context()
	mod, err := host.LoadServerModule(ctx, "file:///app-driver/jobs.mjs", plugins.LoadOptions{
		PluginID: "demo", HostImport: host.ServerImport,
		Source: `export default ()=>({
    setup(ctx){
     ctx.registerScheduledJob("demo:a",async ({pluginId,runtimeLocation})=>{throw Error(pluginId+"@"+runtimeLocation)});
    }
  })`,
	})
	if err != nil {
		t.Fatal(err)
	}
	d := NewScheduledJobsDriver()
	s, err := d.CreateSetupSession("demo", jobManifest("demo:a"))
	if err != nil {
		t.Fatal(err)
	}
	setup := jsonx.NewObject(jsonx.M("pluginId", "demo"))
	if err = s.AttachContext(setup); err != nil {
		t.Fatal(err)
	}
	if err = mod.Setup(ctx, setup); err != nil {
		t.Fatal(err)
	}
	result, err := s.Activate()
	if err != nil || result.HasErrors || !result.HasActiveContributions {
		t.Fatalf("activate: %+v %v", result, err)
	}
	loc := "SJC"
	run := func() error { return d.RunJob(ctx, "demo", "demo:a", &loc, plugins.Repository{}, nil) }
	if err := run(); err == nil || err.Error() != "demo@SJC" {
		t.Fatalf("job: %v", err)
	}
	if _, err = d.Deactivate("demo"); err != nil {
		t.Fatal(err)
	}
	if err := run(); err == nil || err.Error() != `Scheduled job "demo:a" for plugin "demo" is not registered on the active server runtime` {
		t.Fatalf("inactive job: %v", err)
	}
}

func TestScheduledJobsSessionLifetime(t *testing.T) {
	ctx := t.Context()
	mod, err := host.LoadServerModule(ctx, "file:///app-driver/job-lifetime.mjs", plugins.LoadOptions{
		PluginID: "demo", HostImport: host.ServerImport,
		Source: `export default ()=>({setup(ctx){
   ctx.registerScheduledJob("demo:a",()=>ctx.registerScheduledJob("demo:a",()=>{}));
  }})`,
	})
	if err != nil {
		t.Fatal(err)
	}
	d := NewScheduledJobsDriver()
	prepare := func(apply bool) weak.Pointer[jobSession] {
		s, err := d.CreateSetupSession("demo", jobManifest("demo:a"))
		if err != nil {
			t.Fatal(err)
		}
		setup := jsonx.NewObject()
		if err = s.AttachContext(setup); err != nil {
			t.Fatal(err)
		}
		if err = mod.Setup(ctx, setup); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			runtime.GC()
			if result, err := s.Preflight(); err != nil || result.HasErrors || !result.HasActiveContributions {
				t.Fatalf("preflight: %+v %v", result, err)
			}
		}
		if apply {
			if result, err := s.Activate(); err != nil || result.HasErrors || !result.HasActiveContributions {
				t.Fatalf("activate: %+v %v", result, err)
			}
			if err = d.RunJob(ctx, "demo", "demo:a", nil, plugins.Repository{}, nil); err != nil {
				t.Fatal(err)
			}
			if result, err := s.Preflight(); err != nil || !result.HasErrors {
				t.Fatalf("late duplicate: %+v %v", result, err)
			}
		}
		return weak.Make(s.(*jobSession))
	}
	for _, apply := range []bool{false, true} {
		session := prepare(apply)
		runtime.GC()
		if session.Value() != nil {
			t.Errorf("apply=%t: setup callback retained the session", apply)
		}
		if apply {
			if err = d.RunJob(ctx, "demo", "demo:a", nil, plugins.Repository{}, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
}
