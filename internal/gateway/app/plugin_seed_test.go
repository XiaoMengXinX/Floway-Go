package app_test

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func seedPluginDB(t *testing.T, db *sql.DB, upstreams *j.Array) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	encode := func(v j.Value) string {
		t.Helper()
		b, err := j.Encode(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	const created = "2026-01-01T00:00:00.000Z"
	exec("UPDATE users SET created_at=? WHERE id=1", created)
	exec("INSERT INTO users(id,username,created_at) VALUES(2,'alice',?)", created)
	for i, id := range []string{"k_admin", "k_alice"} {
		exec(`INSERT INTO api_keys(id,user_id,name,key,enabled,created_at,server_secret)
			VALUES(?,?,?,?,1,?,?)`, id, i+1, "Key "+id, "raw-"+id, created, fmt.Sprintf("%x", sha256.Sum256([]byte(id))))
	}
	fetched := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).Add(-time.Minute).UnixMilli()
	for i, item := range upstreams.All() {
		u := item.(*j.Object)
		id := u.Field("id").(string)
		config, ok := u.Get("config")
		if !ok {
			config = j.NewObject(j.M("baseUrl", "https://"+strings.Replace(id, "_", "-", 1)+".test/v1"), j.M("apiKey", "sk-1"))
		}
		row := map[string]any{
			"id": id, "kind": u.Field("kind"), "name": id, "enabled": 1, "sort_order": i, "hue": 210, "version": 7,
			"created_at": created, "updated_at": created, "config_json": encode(config), "state_json": nil,
			"option_overrides": "{}", "disabled_public_model_ids": "[]", "proxy_fallback_list_json": `[{"id":"direct_fetch"}]`,
			"models_cache_revision": catalog.ModelCatalogRevision, "models_cache_fetched_at": fetched,
		}
		if state, ok := u.Get("state"); ok && state != nil {
			row["state_json"] = encode(state)
		}
		overrides, _ := u.Object("row")
		for key, value := range overrides.All() {
			if n, ok := value.(j.Number); ok {
				value = n.Float64()
			}
			row[key] = value
		}
		var columns []string
		var args []any
		for key, value := range row {
			columns = append(columns, key)
			args = append(args, value)
		}
		exec("INSERT INTO upstreams ("+strings.Join(columns, ",")+") VALUES (?"+strings.Repeat(",?", len(args)-1)+")", args...)
		options, ok := u.Object("options")
		if !ok {
			options = j.NewObject()
		}
		models, _ := u.Array("models")
		for _, entry := range models.All() {
			tuple := entry.(*j.Array)
			mid := tuple.At(0).(string)
			endpoints := tuple.At(1).(*j.Object)
			kind := "generation"
			for op := range endpoints.All() {
				switch {
				case strings.Contains(op, "Embeddings"):
					kind = "embedding"
				case op == "rerank" || op == "decision":
					kind = op
				}
				break
			}
			model := j.NewObject(
				j.M("id", mid),
				j.M("upstreamModelId", "up-"+mid),
				j.M("limits", j.NewObject()),
				j.M("kind", kind),
				j.M("endpoints", endpoints),
				j.M("upstreamData", j.NewObject()),
				j.M("options", options),
				j.M("opaqueBlobCompatibilityScope", j.NewObject(j.M("bindToUpstream", true))),
			)
			if tuple.Len() > 2 {
				model.Assign(tuple.At(2).(*j.Object))
			}
			exec(`INSERT INTO upstream_models(upstream_id,model_id,upstream_model_id,kind,source,disabled,model_json)
			VALUES(?,?,?,?,'auto',0,?)`, row["id"], model.Field("id"), model.Field("upstreamModelId"), model.Field("kind"), encode(model))
		}
	}
}
