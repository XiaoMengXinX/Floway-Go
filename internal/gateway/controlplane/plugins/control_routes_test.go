package cpplugins_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/plugins"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

type controlManager struct {
	cpplugins.Manager
	stored, active string
	events         []string
}

func (m *controlManager) GetEnabledManifest(_ context.Context, id string, _ plugins.Repository) (*j.Object, error) {
	m.events = append(m.events, "manifest:"+id)
	if m.stored == "" {
		return nil, nil
	}
	return j.NewObject(j.M("contributions", j.NewObject(j.M("controlRoutes", j.NewObject(j.M("auth", m.stored)))))), nil
}

func (m *controlManager) WithPluginLease(_ context.Context, requirements plugins.Requirements, _ func() (plugins.Repository, plugins.FileStore), work func() (any, error)) (any, error) {
	m.events = append(m.events, "lease:"+strings.Join(requirements["controlRoutes"], ","))
	defer func() { m.events = append(m.events, "release") }()
	return work()
}

func (m *controlManager) LookupControlRoutes(id string) (string, func(*http.Request, *j.Object) (http.Handler, error)) {
	m.events = append(m.events, "lookup:"+id)
	if m.active == "" {
		return "", nil
	}
	return m.active, func(r *http.Request, auth *j.Object) (http.Handler, error) {
		method, _ := auth.String("authMethod")
		m.events = append(m.events, "prepare:"+method)
		data, err := j.Encode(auth)
		if err != nil {
			return nil, err
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			m.events = append(m.events, "body")
			w.Write(data)
		}), nil
	}
}

func TestControlRoutesAdmission(t *testing.T) {
	platform.InitEnv(func(string) (string, bool) { return "", false })
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	if err = migrations.Apply(ctx, db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	store := repo.New(db, repo.Options{})
	user, err := store.Users.CreateNewUser(ctx, repo.User{Username: "member"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO sessions(id,user_id,created_at,last_seen_at) VALUES ('admin',?,'',''),('member',?,'','')", repo.SeedAdminUserID, user.ID); err != nil {
		t.Fatal(err)
	}
	if err = store.APIKeys.Save(ctx, &repo.APIKey{ID: "fixture", Key: "test-key", ServerSecret: strings.Repeat("0", 64), UserID: repo.SeedAdminUserID, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	mux := routing.New(routing.Options{Repo: store, Output: func(string) {}})
	manager := &controlManager{}
	cpplugins.Register(mux, cpplugins.Deps{Repo: store, PluginManager: manager, ControlRoutes: manager})
	const missing = "Plugin control routes not found."
	const admin = "Admin privileges required"
	const direct = "Direct admin authentication (session or x-floway-admin-key) is required"
	const read = "manifest:demo"
	const leased = read + " lease:demo lookup:demo"
	for _, tc := range []struct {
		name, path, session, stored, active string
		status                              int
		body, events                        string
	}{
		{"unauthenticated", "demo/ext", "", "admin", "admin", 401, "Unauthorized", ""},
		{"invalid", "BAD/ext", "member", "", "", 404, missing, ""},
		{"absent", "demo/ext", "member", "", "", 404, missing, read},
		{"stored admin", "demo/ext", "member", "admin", "admin", 403, admin, read},
		{"direct only", "demo/ext?key=test-key", "", "admin", "admin", 403, direct, read},
		{"inactive", "demo/ext", "admin", "admin", "", 503, `Plugin \"demo\" control routes are unavailable.`, leased + " release"},
		{"tightened", "demo/ext", "member", "authenticated", "admin", 403, admin, leased + " release"},
		{"tightened direct", "demo/ext?key=test-key", "", "authenticated", "admin", 403, direct, leased + " release"},
		{"asset precedence", "demo/ext/assets/hello", "member", "authenticated", "authenticated", 200, `"apiKeyId":null`, leased + " prepare:session release body"},
		{"api key", "demo/%65xt/a?key=test-key", "", "authenticated", "authenticated", 200, `"apiKeyId":"fixture"`, leased + " prepare:api-key release body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager.events = nil
			manager.stored, manager.active = tc.stored, tc.active
			r := httptest.NewRequest("GET", "http://example.test/api/plugins/"+tc.path, nil)
			if tc.session != "" {
				r.Header.Set("X-Floway-Session", tc.session)
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.body) || !slices.Equal(manager.events, strings.Fields(tc.events)) {
				t.Fatalf("got %d %s %v", w.Code, w.Body, manager.events)
			}
		})
	}
}
