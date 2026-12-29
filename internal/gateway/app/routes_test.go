package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestAppRoutes(t *testing.T) {
	platform.InitEnv(func(string) (string, bool) { return "", false })
	platform.InitRuntimeKind(platform.RuntimeNode)
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrations.Apply(t.Context(), db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	var calls *j.Array
	store := repo.New(db, repo.Options{Before: func(_ context.Context, name string) error {
		switch name {
		case "users.getById":
			calls.Append("user")
		case "sessions.getByIdAndTouch":
			calls.Append("session")
		case "apiKeys.findByRawKey":
			calls.Append("lookup")
			return errors.New("fixture lookup failed")
		}
		return nil
	}})
	user, err := store.Users.CreateNewUser(t.Context(), repo.User{Username: "fixture", CreatedAt: "2026-01-01T00:00:00.000Z"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO sessions(id,user_id,created_at,last_seen_at) VALUES ('admin',?,'',''), ('user',?,'','')", repo.SeedAdminUserID, user.ID); err != nil {
		t.Fatal(err)
	}
	bindings := &gwruntime.Bindings{Repo: store}
	a, err := CreateApp(Options{Repo: store, Resolvers: gwruntime.Resolvers{Bindings: func(*http.Request) *gwruntime.Bindings { return bindings }}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	testvec.RunFile(t, "testdata/vectors/routes.json", testvec.Options{}, func(c *testvec.Case) {
		calls = j.NewArray()
		r := httptest.NewRequest(testvec.Arg[string](c, 0), "http://app.test"+testvec.Arg[string](c, 1), nil)
		for k, v := range testvec.Arg[*j.Object](c, 2).All() {
			r.Header.Set(k, v.(string))
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		keys := make([]string, 0, len(w.Header()))
		for k := range w.Header() {
			keys = append(keys, strings.ToLower(k))
		}
		slices.Sort(keys)
		headers := j.NewArray()
		for _, k := range keys {
			headers.Append(j.NewArray(k, w.Header().Get(k)))
		}
		body := w.Body.String()
		if w.Code == 500 {
			parsed, err := j.Parse(body)
			if err != nil {
				c.Fatal(err)
			}
			e, _ := parsed.(*j.Object).Object("error")
			if stack, _ := e.String("stack"); stack != "" {
				e.Set("stack", "<stack>")
			}
			b, err := j.Encode(parsed)
			if err != nil {
				c.Fatal(err)
			}
			body = string(b)
		}
		c.Check(j.NewObject(j.M("status", j.Int(int64(w.Code))), j.M("headers", headers), j.M("body", body), j.M("calls", calls)), nil)
	})
}
