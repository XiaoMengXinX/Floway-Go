package repo

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestSingleSignOn(t *testing.T) {
	ctx, db := t.Context(), openMigrated(t)
	s := New(db, Options{}).SingleSignOn
	seed := SingleSignOnSettings{ProviderName: "SSO", Scopes: "openid profile email", DefaultGroupIDs: []int64{}, SessionTTLHours: 168}
	if got := must(s.Get(ctx)); !reflect.DeepEqual(got, seed) {
		t.Fatalf("defaults: %+v", got)
	}
	settings := SingleSignOnSettings{true, "Provider", "issuer", "client", "secret", "scopes", []int64{2, 1, 2, 1 << 53}, -1}
	if err := s.Save(ctx, settings); err != nil {
		t.Fatal(err)
	}
	if got := must(s.Get(ctx)); !reflect.DeepEqual(got, settings) {
		t.Fatalf("settings: %+v", got)
	}
	for _, raw := range []string{"null", "{}", "[0]", "[1.1]", "[true]", `["1"]`, "["} {
		must(db.Exec("UPDATE single_sign_on_settings SET default_group_ids_json=?", raw))
		_, err := s.Get(ctx)
		want := "single_sign_on_settings.default_group_ids_json must be a JSON array of positive integers"
		if raw == "[" {
			want = "single_sign_on_settings.default_group_ids_json is malformed"
			if errors.Unwrap(err) == nil {
				t.Fatal("missing parse cause")
			}
		}
		if err == nil || err.Error() != want {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	must(db.Exec("DELETE FROM single_sign_on_settings"))
	if err := s.Save(ctx, seed); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx); err == nil || err.Error() != "single_sign_on_settings singleton row missing" {
		t.Fatal(err)
	}
}

func TestExternalIdentityLifecycle(t *testing.T) {
	ctx := t.Context()
	r := New(openMigrated(t), Options{})
	s := r.ExternalIdentities
	for _, g := range []*Group{{ID: 5, Name: "a"}, {ID: 7, Name: "b"}, {ID: 8, Name: "c"}} {
		if err := r.Groups.Save(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	must(r.Groups.SoftDelete(ctx, 8))
	email := "Ada@example.org"
	v := ExternalUserProvision{Issuer: "I", Subject: "S", ProviderUsername: "provider", IDTokenClaims: jsonx.NewObject(jsonx.M("sub", "test")), Username: "Ada", Email: &email, DefaultKey: ExternalUserKey{"id", "Default", "token", strings.Repeat("a", 64)}, GroupIDs: []int64{7, 5}, CreatedAt: "t"}
	if got := must(s.ProvisionUser(ctx, v)); got != "created" {
		t.Fatal(got)
	}
	user := must(r.Users.GetByID(ctx, 2))
	if !reflect.DeepEqual(user, &User{ID: 2, Username: "Ada", Email: &email, CreatedAt: "t"}) {
		t.Fatalf("user: %+v", user)
	}
	key := must(r.APIKeys.GetByID(ctx, "id"))
	if !reflect.DeepEqual(key, &APIKey{ID: "id", UserID: 2, Name: "Default", Key: "token", ServerSecret: v.DefaultKey.ServerSecret, CreatedAt: "t", Enabled: true}) {
		t.Fatalf("key: %+v", key)
	}
	if groups := must(r.Groups.ListIDsByUserID(ctx, 2)); !reflect.DeepEqual(groups, []int64{5, 7}) {
		t.Fatal(groups)
	}
	if id := must(s.Find(ctx, "I", "S")); id.UserID != 2 || id.IDTokenClaims.Field("sub") != "test" || must(s.Find(ctx, "i", "S")) != nil {
		t.Fatal(id)
	}
	if err := s.UpdateSnapshot(ctx, "I", "S", "new", jsonx.NewObject(jsonx.M("updated", true))); err != nil {
		t.Fatal(err)
	}
	if id := must(s.GetByUserID(ctx, 2)); id.CreatedAt != "t" || id.ProviderUsername != "new" || encodeJSON(id.IDTokenClaims) != `{"updated":true}` {
		t.Fatal(id)
	}

	snapshot := func() []any {
		return []any{must(r.Users.ListIncludingDeleted(ctx)), must(s.ListAll(ctx)), must(r.APIKeys.ListIncludingDeleted(ctx)), must(r.ReadUserDirectory(ctx))}
	}
	before := snapshot()
	for _, tc := range []struct {
		subject, user, email string
		groups               []int64
		want                 string
	}{
		{"S", "other", "other", nil, "identity-exists"},
		{"S", "ADA", "other", []int64{99}, "identity-exists"},
		{"new", "ADA", "other", nil, "username-taken"},
		{"new", "other", "ada@EXAMPLE.org", nil, "email-taken"},
		{"new", "ADA", "other", []int64{8}, "group-missing"},
		{"new", "other", "other", []int64{7, 99}, "group-missing"},
		{"new", "other", "other", []int64{5, 5}, "group-missing"},
	} {
		input := v
		input.Subject, input.Username, input.Email, input.GroupIDs = tc.subject, tc.user, &tc.email, tc.groups
		input.DefaultKey.ID, input.DefaultKey.Key = "new", "new"
		input.DefaultKey.ServerSecret = strings.Repeat("b", 64)
		if got := must(s.ProvisionUser(ctx, input)); got != tc.want {
			t.Fatalf("%+v got %q", tc, got)
		}
		if !reflect.DeepEqual(before, snapshot()) {
			t.Fatalf("state changed on %+v", tc)
		}
	}
	conflict := v
	conflict.Subject, conflict.Username, conflict.Email, conflict.GroupIDs = "new", "new", nil, []int64{99}
	if _, err := s.ProvisionUser(ctx, conflict); err == nil || !strings.Contains(err.Error(), "api_keys.") || !reflect.DeepEqual(before, snapshot()) {
		t.Fatalf("key conflict: %v", err)
	}
	if must(s.ReleaseRemoved(ctx, 2)) || !must(r.Users.SoftDelete(ctx, 2)) {
		t.Fatal("active release or soft delete")
	}
	if got := must(s.ProvisionUser(ctx, v)); got != "identity-exists" {
		t.Fatal(got)
	}
	removed := must(s.ListRemovedUsers(ctx))
	if len(removed) != 1 || removed[0].ID != 2 || removed[0].Username != "Ada" || *removed[0].Email != email || removed[0].ProviderUsername != "new" || removed[0].DeletedAt == "" {
		t.Fatal(removed)
	}
	if !must(s.ReleaseRemoved(ctx, 2)) || must(s.ReleaseRemoved(ctx, 2)) {
		t.Fatal("release")
	}
	v.DefaultKey.ID, v.DefaultKey.Key = "fresh", "fresh"
	v.DefaultKey.ServerSecret = strings.Repeat("c", 64)
	v.GroupIDs = nil
	if must(s.ProvisionUser(ctx, v)) != "created" || must(s.Find(ctx, "I", "S")).UserID != 3 {
		t.Fatal("reprovision")
	}
}

func TestRestoreUsers(t *testing.T) {
	ctx := t.Context()
	r := New(openMigrated(t), Options{})
	session := must(r.Sessions.Create(ctx, 1, nil))
	old := ExternalIdentity{Issuer: "i", Subject: "s", UserID: 1, CreatedAt: "original", IDTokenClaims: jsonx.NewObject()}
	if err := r.RestoreUsers(ctx, UsersRestoreInput{Mode: "merge", ExternalIdentities: []*ExternalIdentity{&old}}); err != nil {
		t.Fatal(err)
	}
	original := must(r.Users.GetByID(ctx, 1))
	originalIDs := must(r.ExternalIdentities.ListAll(ctx))
	if len(originalIDs) != 1 || originalIDs[0].UserID != 1 || encodeJSON(originalIDs[0].IDTokenClaims) != "{}" {
		t.Fatal(originalIDs)
	}
	changed := old
	changed.UserID = 2
	other := old
	other.Subject = "other"
	big := -int64(math.Float64bits(1e30))
	for _, tc := range []struct {
		input UsersRestoreInput
		want  string
	}{
		{UsersRestoreInput{"merge", []*User{{ID: 2, Username: "other"}}, []*ExternalIdentity{&changed}, nil}, "NOT NULL constraint failed: external_identities.user_id"},
		{UsersRestoreInput{"merge", nil, []*ExternalIdentity{&other}, nil}, "UNIQUE constraint failed: external_identities.user_id"},
		{UsersRestoreInput{"replace", []*User{{ID: 3, Username: "a"}, {ID: 4, Username: "A"}, {ID: big}}, nil, nil}, "UNIQUE constraint failed: users.username"},
		{UsersRestoreInput{"replace", []*User{{ID: 3, Username: "a"}, {ID: big}}, nil, nil}, "datatype mismatch"},
	} {
		if err := r.RestoreUsers(ctx, tc.input); err == nil || err.Error() != tc.want {
			t.Fatalf("restore: %v, want %s", err, tc.want)
		}
		if !reflect.DeepEqual(must(r.Users.ListIncludingDeleted(ctx)), []*User{original}) || !reflect.DeepEqual(must(r.ExternalIdentities.ListAll(ctx)), originalIDs) || must(r.Sessions.GetByIDAndTouch(ctx, session.ID)) == nil {
			t.Fatalf("failed rollback after %s", tc.want)
		}
	}
	changed.UserID, changed.CreatedAt, changed.ProviderUsername = 1, "later", "new"
	changed.IDTokenClaims = jsonx.NewObject(jsonx.M("sub", "new"))
	if err := r.RestoreUsers(ctx, UsersRestoreInput{"merge", []*User{{ID: 1, Username: "local", CreatedAt: "later"}}, []*ExternalIdentity{&changed}, nil}); err != nil {
		t.Fatal(err)
	}
	u := must(r.Users.GetByID(ctx, 1))
	id := must(r.ExternalIdentities.GetByUserID(ctx, 1))
	if u.Username != "local" || u.CreatedAt != original.CreatedAt || id.CreatedAt != "original" || id.ProviderUsername != "new" || id.IDTokenClaims.Field("sub") != "new" {
		t.Fatal(u, id)
	}
	if err := r.RestoreUsers(ctx, UsersRestoreInput{Mode: "replace", ExternalIdentities: []*ExternalIdentity{&other}}); err != nil {
		t.Fatal(err)
	}
	if must(r.Sessions.GetByIDAndTouch(ctx, session.ID)) != nil || len(must(r.Users.ListIncludingDeleted(ctx))) != 0 || must(r.ExternalIdentities.Find(ctx, "i", "s")) != nil || len(must(r.ExternalIdentities.ListRemovedUsers(ctx))) != 0 || !must(r.ExternalIdentities.ReleaseRemoved(ctx, 1)) {
		t.Fatal("replace or orphan release")
	}
}

func TestSessionExpiry(t *testing.T) {
	ctx, db := t.Context(), openMigrated(t)
	now := time.Unix(0, 0)
	s := New(db, Options{Now: func() time.Time { return now }}).Sessions
	exact, later := isoTime(now.Add(time.Second)), isoTime(now.Add(time.Second+time.Millisecond))
	expired := must(s.Create(ctx, 9, &exact))
	valid := must(s.Create(ctx, 9, &later))
	permanent := must(s.Create(ctx, 9, nil))
	now = now.Add(time.Second)
	check := func() {
		t.Helper()
		if must(s.GetByIDAndTouch(ctx, expired.ID)) != nil {
			t.Fatal("expired session returned")
		}
		if got := must(s.GetByIDAndTouch(ctx, valid.ID)); got.LastSeenAt != exact || *got.ExpiresAt != later {
			t.Fatal(got)
		}
		if got := must(s.GetByIDAndTouch(ctx, permanent.ID)); got.LastSeenAt != exact || got.ExpiresAt != nil {
			t.Fatal(got)
		}
	}
	check()
	var last string
	if err := db.QueryRow("SELECT last_seen_at FROM sessions WHERE id=?", expired.ID).Scan(&last); err != nil || last != expired.CreatedAt {
		t.Fatal(last, err)
	}
	if n := must(s.DeleteExpired(ctx, exact)); n != 1 {
		t.Fatal(n)
	}
	check()
}

func TestExternalIdentityStoredClaims(t *testing.T) {
	ctx, db := t.Context(), openMigrated(t)
	r := New(db, Options{})
	must(r.Users.SoftDelete(ctx, 1))
	must(db.Exec("INSERT INTO external_identities VALUES ('issuer','subject',1,'provider','{}','t')"))
	for _, raw := range []string{"null", "1", "[]", "{"} {
		must(db.Exec("UPDATE external_identities SET id_token_claims_json=?", raw))
		want := "id_token_claims_json must be a JSON object for (issuer, subject)"
		if raw == "{" {
			want = "id_token_claims_json is malformed for (issuer, subject)"
		}
		ids, err := r.ExternalIdentities.ListAll(ctx)
		if ids != nil || err == nil || err.Error() != want || (raw == "{" && errors.Unwrap(err) == nil) {
			t.Fatalf("%s: %v %v", raw, ids, err)
		}
		if len(must(r.ExternalIdentities.ListRemovedUsers(ctx))) != 1 {
			t.Fatal("missing removed user")
		}
	}
}

func TestConcurrentExternalIdentity(t *testing.T) {
	ctx := t.Context()
	r := New(openMigrated(t), Options{})
	type outcome struct {
		result string
		err    error
	}
	start := make(chan struct{})
	results := make(chan outcome, 2)
	for _, name := range []string{"one", "two"} {
		go func() {
			v := ExternalUserProvision{Issuer: "issuer", Subject: "subject", Username: name, IDTokenClaims: jsonx.NewObject(), DefaultKey: ExternalUserKey{ID: name, Key: name, ServerSecret: strings.Repeat("a", 64)}}
			<-start
			result, err := r.ExternalIdentities.ProvisionUser(ctx, v)
			results <- outcome{result, err}
		}()
	}
	close(start)
	counts := map[string]int{}
	for range 2 {
		got := <-results
		if got.err != nil {
			t.Fatal(got.err)
		}
		counts[got.result]++
	}
	if counts["created"] != 1 || counts["identity-exists"] != 1 || len(must(r.Users.List(ctx))) != 2 || len(must(r.APIKeys.List(ctx))) != 1 || len(must(r.ExternalIdentities.ListAll(ctx))) != 1 {
		t.Fatal(counts)
	}
}
