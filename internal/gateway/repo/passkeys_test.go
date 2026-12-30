package repo

import (
	"errors"
	"reflect"
	"testing"
)

func TestPasskeys(t *testing.T) {
	ctx, db := t.Context(), openMigrated(t)
	s := New(db, Options{}).Passkeys
	keys := []*Passkey{
		{ID: "z", Name: "first", UserID: 1, DeviceType: "singleDevice", Transports: []string{}},
		{ID: "Z", Name: "second", UserID: 1, DeviceType: "multiDevice", CreatedAt: "x", Transports: []string{"usb", "", "usb"}, BackedUp: true, Counter: 5},
		{ID: "a", Name: "third", UserID: 1, DeviceType: "singleDevice", CreatedAt: "x", Transports: []string{}},
		{ID: "b", Name: "last", UserID: 2, DeviceType: "singleDevice", Transports: []string{}},
	}
	for i := len(keys) - 1; i >= 0; i-- {
		if err := s.Insert(ctx, keys[i]); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Insert(ctx, keys[0]); err == nil || err.Error() != "UNIQUE constraint failed: passkeys.id" {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(must(s.ListAll(ctx)), keys) || !reflect.DeepEqual(must(s.ListByUserID(ctx, 1)), keys[:3]) {
		t.Fatal("passkey order or fields")
	}
	if must(s.Rename(ctx, "Z", 2, "new")) != nil || must(s.DeleteByIDForUser(ctx, "Z", 2)) {
		t.Fatal("owner mismatch")
	}
	if err := s.RecordUse(ctx, "Z", 0, false, "later"); err != nil {
		t.Fatal(err)
	}
	if key := must(s.Rename(ctx, "Z", 1, "new")); key.Name != "new" || key.Counter != 0 || key.BackedUp || *key.LastUsedAt != "later" {
		t.Fatal(key)
	}
	for _, raw := range []string{"null", "[1]", "["} {
		must(db.Exec("UPDATE passkeys SET transports_json=? WHERE id='Z'", raw))
		want := "passkeys.transports_json must be a JSON array of strings for Z"
		if raw == "[" {
			want = "passkeys.transports_json is malformed for Z"
		}
		if rows, err := s.ListAll(ctx); rows != nil || err == nil || err.Error() != want || (raw == "[" && errors.Unwrap(err) == nil) {
			t.Fatalf("%s: %v, %v", raw, rows, err)
		}
	}
	if _, err := s.Rename(ctx, "Z", 1, "saved"); err == nil {
		t.Fatal("missing decode error")
	}
	var name string
	if err := db.QueryRow("SELECT name FROM passkeys WHERE id='Z'").Scan(&name); err != nil || name != "saved" {
		t.Fatalf("rename: %s %v", name, err)
	}
	if got := must(s.CountByUserIDs(ctx, []int64{2, 1, 3, 2})); !reflect.DeepEqual(got, map[int64]int64{1: 3, 2: 1, 3: 0}) {
		t.Fatal(got)
	}
	if !must(s.DeleteByIDForUser(ctx, "Z", 1)) || must(s.DeleteByUserID(ctx, 1)) != 2 || must(s.GetByID(ctx, "Z")) != nil {
		t.Fatal("delete")
	}
}

func TestPasskeyChallenges(t *testing.T) {
	ctx := t.Context()
	s := New(openMigrated(t), Options{}).PasskeyChallenges
	uid := int64(1)
	c := PasskeyChallenge{"one", "registration", &uid, "challenge", "rp", "origin", "2", "0"}
	if err := s.Create(ctx, &c); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(ctx, &c); err == nil || err.Error() != "UNIQUE constraint failed: passkey_challenges.id" {
		t.Fatal(err)
	}
	if must(s.Take(ctx, c.ID, "authentication", "1")) != nil {
		t.Fatal("kind mismatch")
	}
	results := make(chan *PasskeyChallenge, 2)
	for range 2 {
		go func() {
			got, err := s.Take(ctx, c.ID, c.Kind, "1")
			if err != nil {
				t.Error(err)
			}
			results <- got
		}()
	}
	a, b := <-results, <-results
	if a == nil {
		a, b = b, a
	}
	if !reflect.DeepEqual(a, &c) || b != nil {
		t.Fatal(a, b)
	}
	for _, expiry := range []string{"2", "😀"} {
		c.ExpiresAt = expiry
		if err := s.Create(ctx, &c); err != nil {
			t.Fatal(err)
		}
		now := "2"
		if expiry == "😀" {
			now = "\ue000"
		}
		if must(s.Take(ctx, c.ID, c.Kind, now)) != nil || must(s.Take(ctx, c.ID, c.Kind, "")) != nil {
			t.Fatal("expired challenge")
		}
	}
	for _, row := range []*PasskeyChallenge{&c, {ID: "anon", Kind: "authentication", ExpiresAt: "😀"}, {ID: "due", Kind: "authentication", ExpiresAt: "\ue000"}} {
		if err := s.Create(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	if must(s.DeleteByUserID(ctx, uid)) != 1 || must(s.DeleteExpired(ctx, "\ue000")) != 1 || must(s.Take(ctx, "anon", "authentication", "")) == nil {
		t.Fatal("challenge cleanup")
	}
}

func TestRestoreUsersRequiresBatch(t *testing.T) {
	err := New(nil, Options{}).RestoreUsers(t.Context(), UsersRestoreInput{Mode: "merge"})
	if err == nil || err.Error() != "restoreUsers requires atomic SQL batch support" {
		t.Fatal(err)
	}
}

func TestRestoreUsersPasskeys(t *testing.T) {
	ctx := t.Context()
	r := New(openMigrated(t), Options{})
	last := "used"
	old := Passkey{"key", 1, "old", "abc", 5, "multiDevice", true, []string{"usb"}, "a", "then", &last}
	if err := r.Passkeys.Insert(ctx, &old); err != nil {
		t.Fatal(err)
	}
	if err := r.PasskeyChallenges.Create(ctx, &PasskeyChallenge{Kind: "authentication", ExpiresAt: "tomorrow"}); err != nil {
		t.Fatal(err)
	}
	key := Passkey{ID: "key", UserID: 1, Name: "new", DeviceType: "singleDevice", CreatedAt: "now", Transports: []string{}}
	if err := r.RestoreUsers(ctx, UsersRestoreInput{Mode: "merge", Passkeys: []*Passkey{&key}}); err != nil {
		t.Fatal(err)
	}
	other := key
	other.UserID = 2
	for _, input := range []UsersRestoreInput{{Mode: "merge", Passkeys: []*Passkey{&other}}, {Mode: "replace", Passkeys: []*Passkey{&other, &old}}} {
		if err := r.RestoreUsers(ctx, input); err == nil || err.Error() != "NOT NULL constraint failed: passkeys.user_id" {
			t.Fatal(err)
		}
		if got := must(r.Passkeys.GetByID(ctx, key.ID)); !reflect.DeepEqual(got, &key) {
			t.Fatal(got)
		}
	}
	if must(r.PasskeyChallenges.Take(ctx, "", "authentication", "")) == nil {
		t.Fatal("challenge rollback")
	}
	if err := r.PasskeyChallenges.Create(ctx, &PasskeyChallenge{ID: "drop", Kind: "authentication", ExpiresAt: "tomorrow"}); err != nil {
		t.Fatal(err)
	}
	if err := r.RestoreUsers(ctx, UsersRestoreInput{Mode: "replace", Passkeys: []*Passkey{&other}}); err != nil {
		t.Fatal(err)
	}
	if must(r.PasskeyChallenges.Take(ctx, "drop", "authentication", "")) != nil {
		t.Fatal("challenge survived replace")
	}
	if got := must(r.Passkeys.GetByID(ctx, key.ID)); !reflect.DeepEqual(got, &other) {
		t.Fatal(got)
	}
}
