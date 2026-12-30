package transfer

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestGroupNameConflictWithLargeIDs(t *testing.T) {
	first, _ := importID(jsonx.Float(1 << 63))
	second, _ := importID(jsonx.Float(1 << 64))
	err := validateGroupNames([]repo.GroupWithMembers{
		{Group: repo.Group{ID: first, Name: "team"}},
		{Group: repo.Group{ID: second, Name: "team"}},
	}, nil)
	if err == nil || err.Error() != "active group names conflict for ids 9223372036854776000 and 18446744073709552000" {
		t.Fatal(err)
	}
}

func TestMergeReadsUpstreamsBeforeWritingUsers(t *testing.T) {
	ctx := t.Context()
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	r := repo.New(db, repo.Options{})
	const stamp = "2026-01-01T00:00:00.000Z"
	_, err = r.Upstreams.Insert(ctx, repo.UpstreamInsertion{Upstream: shared.UpstreamRecord{ID: "u1", Kind: "custom", Name: "demo", Enabled: true, CreatedAt: stamp, UpdatedAt: stamp, Config: jsonx.NewObject(), OptionOverrides: jsonx.NewObject()}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE upstreams SET disabled_public_model_ids='[1]'"); err != nil {
		t.Fatal(err)
	}
	_, want := r.Upstreams.List(ctx)
	if want == nil {
		t.Fatal("expected unreadable upstream")
	}
	existing, err := r.Users.List(ctx)
	if err != nil || len(existing) == 0 {
		t.Fatal(err)
	}
	u := existing[0]
	original := u.Username
	u.Username = "after_merge"
	err = (Deps{Repo: r}).restore(httptest.NewRequest("POST", "/api/import", nil), &Data{Users: []*repo.User{u}}, nil, true)
	if err == nil || err.Error() != want.Error() {
		t.Fatalf("restore %v, want %v", err, want)
	}
	got, err2 := r.Users.GetByID(ctx, u.ID)
	if err2 != nil {
		t.Fatal(err2)
	}
	if got.Username != original {
		t.Fatalf("username changed to %q on failed merge", got.Username)
	}
}

func TestImportPropagatesLeaseFailure(t *testing.T) {
	raw, err := os.ReadFile("../testdata/import-minimal.json")
	if err != nil {
		t.Fatal(err)
	}
	value, err := jsonx.Parse(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	data := value.(*jsonx.Object)
	data.Set("upstreams", jsonx.NewArray(jsonx.NewObject(jsonx.M("kind", "custom"))))
	failure := errors.New("storage failure")
	d := Deps{WithUpstreamKind: func(context.Context, string, func(context.Context) error) error { return failure }}
	w := httptest.NewRecorder()
	err = d.importData(w, httptest.NewRequest("POST", "/api/import", nil), jsonx.NewObject(jsonx.M("data", data)))
	if err != failure || w.Body.Len() != 0 {
		t.Fatalf("err=%v body=%q", err, w.Body.String())
	}
}

func TestEmptyRestoreResolvesScheduler(t *testing.T) {
	r := httptest.NewRequest("POST", "/", nil)
	d := Deps{}
	_, want := d.Resolvers.BackgroundSchedulerFromContext(r)
	if err := d.restoreUpstreams(r, nil); err == nil || err.Error() != want.Error() {
		t.Fatal(err)
	}
}

func TestMergeGroupErrorOrder(t *testing.T) {
	ctx := t.Context()
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	r := repo.New(db, repo.Options{})
	if err = r.Groups.Save(ctx, &repo.Group{ID: 9, Name: "taken"}); err != nil {
		t.Fatal(err)
	}
	big, _ := importID(jsonx.Float(1 << 63))
	for _, tc := range []struct{ name, want string }{{"taken", "UNIQUE constraint failed: groups.name"}, {"free", "datatype mismatch"}} {
		data := &Data{Groups: []repo.GroupWithMembers{{Group: repo.Group{ID: 3, Name: tc.name}}, {Group: repo.Group{ID: big, Name: "big"}}}}
		err = (Deps{Repo: r}).restore(httptest.NewRequest("POST", "/api/import", nil), data, nil, true)
		if err == nil || err.Error() != tc.want {
			t.Fatalf("%s: got %v, want %s", tc.name, err, tc.want)
		}
		if g, err := r.Groups.GetByID(ctx, 3); err != nil || g != nil {
			t.Fatalf("group after rollback: %v, %v", g, err)
		}
	}
}

func TestMergeChecksRetainedEmails(t *testing.T) {
	first, second := "K@example.org", "k@example.org"
	existing := []*repo.User{{ID: 2, Email: &first}, {ID: 3, Email: &second}}
	err := validateUserEmails([]*repo.User{{ID: 1}}, existing)
	if err == nil || err.Error() != "active user emails conflict for ids 2 and 3" {
		t.Fatalf("retained email conflict: %v", err)
	}
	if err := validateUserEmails([]*repo.User{{ID: 2}}, existing); err != nil {
		t.Fatal(err)
	}
}

func TestImportPluginModelColumns(t *testing.T) {
	ctx := t.Context()
	mod, err := host.LoadServerModule(ctx, "file:///manual-import.mjs", plugins.LoadOptions{HostImport: host.ServerImport, Source: `export default ()=>({
		setup(){},registration:{
			kind:"manual-import",runtime:{catalogMode:"local-manual",pipelines:{}},
			normalizeConfig(u){return u.config},
			validateManualModels(){return [{upstreamModelId:"m",publicModelId:" visible ",kind:"generation",
				toJSON(key){return key?{publicModelId:1}:{label:"stored"}}
			}]}
		}
	})`})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := mod.(*host.Module).Value(ctx, "registration")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := host.Registration(raw.(*jsonx.Object))
	if err != nil {
		t.Fatal(err)
	}
	registry, err := cp.NewRegistry(reg)
	if err != nil {
		t.Fatal(err)
	}
	input, err := jsonx.Parse(`{"id":"up","kind":"manual-import","name":"test","enabled":false,"sort_order":1,"usage_refresh_interval_minutes":0,"created_at":"a","updated_at":"b","option_overrides":{},"hue":1,"config":{},"manual_models":[]}`)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := parseUpstream(ctx, input, registry)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	d := Deps{Repo: repo.New(db, repo.Options{}), Registry: registry}
	d.Resolvers.Background = func(*http.Request) platform.BackgroundScheduler { return nil }
	platform.InitEnv(func(string) (string, bool) { return "", false })
	if err = d.restoreUpstreams(httptest.NewRequestWithContext(ctx, "POST", "/api/import", nil), []Upstream{entry}); err != nil {
		t.Fatal(err)
	}
	var id, public, kind, config string
	if err = db.QueryRow("SELECT upstream_model_id,public_model_id,kind,config_json FROM upstream_manual_models WHERE upstream_id='up'").Scan(&id, &public, &kind, &config); err != nil {
		t.Fatal(err)
	}
	if id != "m" || public != "visible" || kind != "generation" || config != `{"label":"stored"}` {
		t.Fatalf("manual model columns: %q %q %q %s", id, public, kind, config)
	}
}
