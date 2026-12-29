package transfer

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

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
