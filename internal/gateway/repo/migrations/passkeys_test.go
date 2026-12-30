package migrations_test

import "testing"

func TestInboundPackUpgrade(t *testing.T) {
	db := databaseAt(t, "0126_external_identities.sql")
	if _, err := db.Exec(`INSERT INTO spilled_files VALUES
 ('a','inbound-json-pack','x','staged',1,'t',2),
 ('b','inbound-json-pack','y','owned',NULL,NULL,NULL),
 ('c','inbound-json-pack','z','retired',3,NULL,NULL),
 ('d','Inbound-json-pack','w','staged',4,NULL,NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := applyThrough(db, "0127_rename_inbound_pack_owner_kind.sql"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM spilled_files WHERE
 (owner_kind='inbound-pack' AND ((file_key='a' AND owner_key='x' AND state='staged' AND collect_after=1 AND claim_token='t' AND claimed_at=2)
 OR (file_key='b' AND state='owned') OR (file_key='c' AND state='retired')))
 OR (file_key='d' AND owner_kind='Inbound-json-pack')`).Scan(&n); err != nil || n != 4 {
		t.Fatalf("rows=%d err=%v", n, err)
	}
}

func TestSiteOriginUpgrade(t *testing.T) {
	for _, tc := range []struct {
		setup  string
		origin any
		rows   int
	}{
		{"UPDATE single_sign_on_settings SET public_origin=' example/'", " example/", 1},
		{"", nil, 1},
		{"DELETE FROM single_sign_on_settings", nil, 0},
	} {
		db := databaseAt(t, "0127_rename_inbound_pack_owner_kind.sql")
		if _, err := db.Exec("UPDATE site_settings SET updated_at='old', offload_large_request_fields=0; UPDATE single_sign_on_settings SET updated_at='sso',client_secret='secret';" + tc.setup); err != nil {
			t.Fatal(err)
		}
		if err := applyThrough(db, "0128_passkeys_and_site_public_origin.sql"); err != nil {
			t.Fatal(err)
		}
		var origin any
		if err := db.QueryRow("SELECT public_origin FROM site_settings WHERE updated_at='old' AND offload_large_request_fields=0").Scan(&origin); err != nil || origin != tc.origin {
			t.Fatalf("origin=%v err=%v", origin, err)
		}
		var n int
		if err := db.QueryRow("SELECT count(*) FROM single_sign_on_settings WHERE updated_at='sso' AND client_secret='secret'").Scan(&n); err != nil || n != tc.rows {
			t.Fatalf("sso rows=%d err=%v", n, err)
		}
	}
}

func TestInboundPackUpgradeCollision(t *testing.T) {
	db := databaseAt(t, "0126_external_identities.sql")
	if _, err := db.Exec(`INSERT INTO spilled_files VALUES
 ('a','inbound-json-pack','x','staged',1,NULL,NULL),
 ('b','inbound-json-pack','y','owned',NULL,NULL,NULL),
 ('c','inbound-pack','y','owned',NULL,NULL,NULL)`); err != nil {
		t.Fatal(err)
	}
	err := applyThrough(db, "0127_rename_inbound_pack_owner_kind.sql")
	if err == nil || err.Error() != "UNIQUE constraint failed: spilled_files.owner_kind, spilled_files.owner_key" {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM spilled_files WHERE owner_kind='inbound-json-pack'").Scan(&n); err != nil || n != 2 {
		t.Fatalf("rows=%d err=%v", n, err)
	}
}
