package gwruntime_test

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func authFixture(t *testing.T) (*sql.DB, *repo.Repo) {
	db := must(sqldb.Open(":memory:"))
	t.Cleanup(func() { db.Close() })
	if err := migrations.Apply(t.Context(), db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	setup := must(jsonx.Parse(string(must(os.ReadFile("testdata/auth-setup.json"))))).(*jsonx.Object)
	now, _ := jsonx.ReadSafeInteger(setup.Field("now"))
	rows, _ := setup.Array("rows")
	for _, v := range rows.All() {
		pair := v.(*jsonx.Array)
		table := pair.At(0).(string)
		for _, record := range pair.At(1).(*jsonx.Array).All() {
			row := record.(*jsonx.Object)
			params := make([]any, 0, row.Len())
			for _, field := range row.All() {
				if n, ok := jsonx.ReadSafeInteger(field); ok {
					field = n
				}
				params = append(params, field)
			}
			stmt := "INSERT INTO " + table + " (" + strings.Join(row.Keys(), ",") + ") VALUES (?" + strings.Repeat(",?", len(params)-1) + ")"
			must(db.Exec(stmt, params...))
		}
	}
	return db, repo.New(db, repo.Options{Now: func() time.Time { return time.UnixMilli(now) }})
}

func snapshot(db *sql.DB) *jsonx.Object {
	tables := jsonx.NewObject()
	for _, table := range []string{"users", "api_keys", "sessions", "client_settings"} {
		rows := must(db.Query("SELECT * FROM " + table + " ORDER BY rowid"))
		names := must(rows.Columns())
		values := make([]any, len(names))
		dest := make([]any, len(names))
		for i := range dest {
			dest[i] = &values[i]
		}
		records := jsonx.NewArray()
		for rows.Next() {
			if err := rows.Scan(dest...); err != nil {
				panic(err)
			}
			row := jsonx.NewObject()
			for i, name := range names {
				row.Set(name, testvec.Normalize(values[i]))
			}
			records.Append(row)
		}
		if err := rows.Err(); err != nil {
			panic(err)
		}
		tables.Set(table, records)
	}
	return tables
}

func upstreamIDs(ctx context.Context) any {
	ids := gwruntime.EffectiveUpstreamIDsFromContext(ctx)
	if ids == nil {
		return nil
	}
	return ids
}

func authenticated(ctx context.Context) *jsonx.Object {
	vars := object()
	key, _ := gwruntime.APIKeyFromContext(ctx)
	if key != nil {
		vars.Set("apiKey", object("id", key.ID))
	}
	vars.Set("user", object("id", must(gwruntime.UserFromContext(ctx)).ID))
	if id := gwruntime.SessionIDFromContext(ctx); id != "" {
		vars.Set("sessionId", id)
	}
	vars.Set("authMethod", must(gwruntime.AuthMethodFromContext(ctx)))
	if settings, err := gwruntime.ClientSettingsFromContext(ctx); err == nil {
		const field = "openaiResponsesRetentionSeconds"
		vars.Set("clientSettings", object(field, settings.Object().Field(field)))
	}
	return object("authenticated", object("vars", vars, "upstreamIds", upstreamIDs(ctx)))
}

func authCase(c *testvec.Case, db *sql.DB, stores *repo.Repo) {
	setEnv(c)
	must(db.Exec("SAVEPOINT auth"))
	c.Cleanup(func() { must(db.Exec("ROLLBACK TO auth; RELEASE auth")) })
	if c.Field("withoutSeedAdmin") == true {
		must(db.Exec("DELETE FROM users WHERE id=1"))
	}
	before := snapshot(db)
	r := request(testvec.Arg[*jsonx.Object](c, 0))
	switch c.Field("symbol") {
	case "controlPlaneAuthMiddleware":
		w := httptest.NewRecorder()
		var result *jsonx.Object
		handler := gwruntime.ControlPlaneAuthMiddleware(stores, func(w http.ResponseWriter, r *http.Request) error {
			result = authenticated(r.Context())
			return nil
		})
		err := handler(w, r)
		if err == nil && result == nil {
			var body jsonx.Value
			if w.Body.Len() > 0 {
				body = must(jsonx.Parse(w.Body.String()))
			}
			result = object("response", object("status", w.Code, "json", body))
		}
		c.Check(result, err)
	case "authenticateDataPlaneRequest":
		authed, failure, err := gwruntime.AuthenticateDataPlaneRequest(r, stores)
		switch {
		case err != nil:
			c.Check(nil, err)
		case failure != nil:
			c.Check(object("failure", object("status", failure.Status, "reason", failure.Reason, "message", failure.Message)), nil)
		default:
			c.Check(authenticated(authed.Context()), nil)
		}
	default:
		c.Fatal(c.Field("symbol"))
	}
	after := snapshot(db)
	for table, rows := range before.All() {
		if jsonx.Equal(rows, after.Field(table)) {
			after.Delete(table)
		}
	}
	c.Diff("after", c.Field("after"), after)
}

func accessorCase(c *testvec.Case) {
	input := testvec.Arg[*jsonx.Object](c, 0)
	var auth gwruntime.AuthVars
	if key, ok := input.Object("apiKey"); ok {
		id, _ := key.String("id")
		ids, _ := key.Array("upstreamIds")
		auth.APIKey = &repo.APIKey{ID: id, UpstreamIDs: stringsOf(ids)}
	}
	if user, ok := input.Object("user"); ok {
		id, _ := jsonx.ReadSafeInteger(user.Field("id"))
		auth.User = &repo.User{ID: id}
	}
	auth.SessionID, _ = input.String("sessionId")
	auth.AuthMethod, _ = input.String("authMethod")
	if input.Has("clientSettings") {
		auth.ClientSettings = &contracts.ClientSettings{}
	}
	ctx := gwruntime.WithAuth(c.Context(), auth)
	switch c.Field("symbol") {
	case "apiKeyFromContext":
		key, err := gwruntime.APIKeyFromContext(ctx)
		if err != nil {
			c.Check(nil, err)
		} else {
			c.Check(object("id", key.ID, "upstreamIds", key.UpstreamIDs), nil)
		}
	case "userFromContext":
		user, err := gwruntime.UserFromContext(ctx)
		if err != nil {
			c.Check(nil, err)
		} else {
			c.Check(object("id", user.ID), nil)
		}
	case "sessionIdFromContext":
		if id := gwruntime.SessionIDFromContext(ctx); id != "" {
			c.Check(id, nil)
		} else {
			c.Check(jsonx.Undefined, nil)
		}
	case "authMethodFromContext":
		c.Check(gwruntime.AuthMethodFromContext(ctx))
	case "clientSettingsFromContext":
		settings, err := gwruntime.ClientSettingsFromContext(ctx)
		if err != nil {
			c.Check(nil, err)
			return
		}
		// The vector uses an opaque object to check reference identity.
		if settings == nil || settings != auth.ClientSettings {
			c.Fatal("client settings reference changed")
		}
		c.Check(input.Field("clientSettings"), nil)
	case "effectiveUpstreamIdsFromContext":
		c.Check(upstreamIDs(ctx), nil)
	default:
		c.Fatal(c.Field("symbol"))
	}
}
