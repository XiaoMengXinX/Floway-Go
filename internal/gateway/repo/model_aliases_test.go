package repo

import "testing"

func TestAliasJSONRoundTrip(t *testing.T) {
	db := openMigrated(t)
	store := New(db, Options{}).ModelAliases
	ctx := t.Context()
	const targets = `[{"target_model_id":"m","rules":{},"extra":1},{"extra":[true],"target_model_id":"b"}]`
	if _, err := db.Exec("INSERT INTO model_aliases ("+modelAliasColumns+") VALUES ('a','alias','generation','random',NULL,1,?,'[]',0,'','')", targets); err != nil {
		t.Fatal(err)
	}
	a, err := store.GetByID(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if got := encodeAliasTargets(a); got != targets {
		t.Fatalf("read targets %s", got)
	}
	a.Targets[0].TargetModelID = "changed"
	if err := store.Update(ctx, a); err != nil {
		t.Fatal(err)
	}
	var got, meta string
	if err := db.QueryRow("SELECT targets, announced_metadata_json FROM model_aliases WHERE id='a'").Scan(&got, &meta); err != nil {
		t.Fatal(err)
	}
	if got != `[{"target_model_id":"changed","rules":{},"extra":1},{"extra":[true],"target_model_id":"b"}]` || meta != "[]" {
		t.Fatalf("stored targets %s, metadata %s", got, meta)
	}
}
