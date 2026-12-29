package migrations_test

import "testing"

func TestExternalIdentityUpgrade(t *testing.T) {
	db := databaseAt(t, "0125_site_settings_offload_large_request_fields.sql")
	if _, err := db.Exec("INSERT INTO sessions VALUES ('s',1,'created','seen')"); err != nil {
		t.Fatal(err)
	}
	if err := applyThrough(db, "0126_external_identities.sql"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM sessions WHERE id='s' AND user_id=1 AND created_at='created' AND last_seen_at='seen' AND expires_at IS NULL").Scan(&count); err != nil || count != 1 {
		t.Fatalf("existing sessions: %d, %v", count, err)
	}
}
