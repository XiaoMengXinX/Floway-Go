package repo

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func execStoredRow(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func TestStoredRowsTargets(t *testing.T) {
	db := openMigrated(t)
	r := New(db, Options{})
	ctx := t.Context()

	for _, raw := range []string{"{}", "null", `[null,7,"x"]`} {
		execStoredRow(t, db, "INSERT OR REPLACE INTO model_aliases ("+modelAliasColumns+") VALUES ('a','alias','generation','random',NULL,1,?,NULL,0,'','')", raw)
		a, err := r.ModelAliases.GetByID(ctx, "a")
		if err != nil {
			t.Fatal(err)
		}
		if err = r.ModelAliases.Update(ctx, a); err != nil {
			t.Fatal(err)
		}
		var got string
		if err = db.QueryRow("SELECT targets FROM model_aliases WHERE id='a'").Scan(&got); err != nil || got != raw {
			t.Fatalf("targets %s: %s %v", raw, got, err)
		}
	}
}

func TestStoredRowsProxy(t *testing.T) {
	db := openMigrated(t)
	r := New(db, Options{})
	ctx := t.Context()
	reviewUpstream(t, r, "u")

	if err := r.Proxies.Save(ctx, ProxyInput{ID: "1", Name: "proxy", URL: "http://localhost"}); err != nil {
		t.Fatal(err)
	}
	execStoredRow(t, db, `UPDATE upstreams SET proxy_fallback_list_json='[{"id":1}]' WHERE id='u'`)
	if deleted, err := r.Proxies.Delete(ctx, "1"); err != nil || deleted {
		t.Fatal(deleted, err)
	}
}

func TestStoredRowsModels(t *testing.T) {
	db := openMigrated(t)
	r := New(db, Options{})
	ctx := t.Context()
	reviewUpstream(t, r, "u")

	u, err := r.Upstreams.GetByID(ctx, "u")
	if err != nil {
		t.Fatal(err)
	}
	execStoredRow(t, db, "UPDATE upstreams SET disabled_public_model_ids='[null]' WHERE id='u'")
	model := jsonx.NewObject(jsonx.M("id", "m"), jsonx.M("upstreamModelId", "m"), jsonx.M("kind", "generation"))
	v, err := r.Upstreams.PublishModelsRefresh(ctx, UpstreamModelsRefresh{ID: "u", Version: u.Version, FetchedAt: 1, Revision: 1, Models: []UpstreamModelEntry{{AutoModel, model}}})
	if err != nil || v == nil {
		t.Fatal(v, err)
	}
	execStoredRow(t, db, `INSERT INTO upstream_models(upstream_id,model_id,upstream_model_id,kind,source,disabled,model_json) VALUES('u','z','z','generation','auto',0,'{"id":"m","kind":"embedding"}')`)
	c, err := r.UpstreamModels.ListCatalog(ctx, CatalogFilter{})
	if err != nil {
		t.Fatal(err)
	}
	models := c.ModelsByUpstream["u"]
	if len(models) != 2 || models[0].(*jsonx.Object).Field("kind") != "embedding" {
		t.Fatal(models)
	}
	execStoredRow(t, db, "UPDATE upstream_models SET model_json='null' WHERE upstream_id='u'")
	if _, err = r.UpstreamModels.ListCatalog(ctx, CatalogFilter{}); err == nil || err.Error() != "Cannot read properties of null (reading 'id')" {
		t.Fatal(err)
	}
}

func TestStoredRowsUsage(t *testing.T) {
	db := openMigrated(t)
	r := New(db, Options{})
	ctx := t.Context()

	for _, id := range []string{"b", "a"} {
		if err := r.Usage.Record(ctx, contracts.UsageRecord{KeyID: id, Model: "m", Hour: "2026-01-01T00", Requests: 1}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := r.Usage.Query(ctx, UsageQuery{KeyIDs: []string{"a", "b"}, Start: "2026-01-01T00", End: "2026-01-01T01"})
	if err != nil || len(rows) != 2 || rows[0].KeyID != "a" {
		t.Fatal(rows, err)
	}
}

func TestStoredRowsAccess(t *testing.T) {
	db := openMigrated(t)
	r := New(db, Options{})
	ctx := t.Context()
	reviewUpstream(t, r, "u")

	scope := ac.AccessScope{Kind: ac.UpstreamModelScope, UpstreamID: "u", Model: ac.ModelPattern{Kind: ac.ExactPattern, Value: "a"}}
	input := ac.AccessRecordInput{Principal: ac.AccessPrincipal{Kind: ac.UserPrincipal, ID: 1}, Scope: scope, Values: ac.AdministratorAccessValues(scope)}
	record, err := r.AccessRecords.Save(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	execStoredRow(t, db, "UPDATE access_records SET id=0 WHERE id=?", record.ID)
	input.Scope.Model.Value = "b"
	var conflict *ac.AccessRecordConflictError
	if _, err = r.AccessRecords.Save(ctx, input); !errors.As(err, &conflict) {
		t.Fatal(err)
	}
}

func TestStoredRowsPerformance(t *testing.T) {
	db := openMigrated(t)
	r := New(db, Options{})
	ctx := t.Context()

	for i, metric := range []string{"ttft_ms", "tpot_us"} {
		execStoredRow(t, db, insertBucket, []string{"2026-01-01T00", "2026-01-01T01"}[i], "k", "m", "u", "chat", "HKG", metric, 0, 1, 1)
	}
	if _, err := r.Performance.ListAll(ctx); err == nil || !strings.Contains(err.Error(), "2026-01-01T00") {
		t.Fatal(err)
	}
}
