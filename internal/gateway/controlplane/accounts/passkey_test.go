package accounts

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

const (
	ownKeys     = "/api/users/me/passkeys"
	registerKey = ownKeys + "/register/"
	loginKey    = "/auth/passkey/login/"
)

type passkeyFixture struct {
	t   *testing.T
	mux *routing.Mux
	db  *repo.Repo
	now int64
}

func newPasskeyFixture(t *testing.T) *passkeyFixture {
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = migrations.Apply(t.Context(), db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	f := &passkeyFixture{t: t, now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()}
	f.db = repo.New(db, repo.Options{Now: func() time.Time { return time.UnixMilli(f.now) }})
	f.mux = routing.New(routing.Options{Repo: f.db, Output: func(string) {}, LogError: func(err error) { t.Error(err) }})
	Register(f.mux, Deps{Repo: f.db, Now: func() int64 { return f.now }})
	return f
}

func (f *passkeyFixture) session(id int64, admin bool) string {
	ctx := f.t.Context()
	if err := f.db.Users.Save(ctx, &repo.User{ID: id, Username: fmt.Sprintf("user%d", id), IsAdmin: admin, CreatedAt: "2026-01-01T00:00:00.000Z"}); err != nil {
		f.t.Fatal(err)
	}
	session, err := f.db.Sessions.Create(ctx, id, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return session.ID
}

func (f *passkeyFixture) origin(origin string) {
	if err := f.db.SiteSettings.Save(f.t.Context(), repo.SiteSettings{PublicOrigin: &origin}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *passkeyFixture) request(method, path, session, body string, status int) map[string]any {
	f.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if session != "" {
		r.Header.Set("X-Floway-Session", session)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	if w.Code != status || w.Header().Get("Set-Cookie") != "" {
		f.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	if method == "POST" && (status < 400 || strings.HasSuffix(path, "/start")) && w.Header().Get("Cache-Control") != "no-store" {
		f.t.Fatalf("%s headers %v", path, w.Header())
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		f.t.Fatal(err, w.Body.String())
	}
	return out
}

func TestPasskeySessions(t *testing.T) {
	f := newPasskeyFixture(t)
	token := f.session(1, false)
	f.origin("https://login.test")
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	point, err := key.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	marshal := func(value any) []byte {
		b, err := webauthncbor.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	enc := base64.RawURLEncoding.EncodeToString
	id := []byte("test-device")
	rp := sha256.Sum256([]byte("login.test"))
	finish := func(start map[string]any, registration bool) string {
		options := start["options"].(map[string]any)
		typ := "webauthn.get"
		if registration {
			typ = "webauthn.create"
		}
		client := []byte(fmt.Sprintf(`{"type":%q,"challenge":%q,"origin":"https://login.test"}`, typ, options["challenge"]))
		fields := map[string]any{"clientDataJSON": enc(client)}
		data := append(rp[:], 0x1d, 0, 0, 0, 0)
		if registration {
			data[32] |= 0x40
			data = append(data, make([]byte, 16)...)
			data = binary.BigEndian.AppendUint16(data, uint16(len(id)))
			data = append(data, id...)
			data = append(data, marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: point[1:33], -3: point[33:]})...)
			fields["attestationObject"] = enc(marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": data}))
			fields["transports"] = []string{"internal"}
		} else {
			hash := sha256.Sum256(client)
			digest := sha256.Sum256(append(data, hash[:]...))
			signature, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
			if err != nil {
				t.Fatal(err)
			}
			fields["authenticatorData"] = enc(data)
			fields["signature"] = enc(signature)
		}
		nested, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf(`{"challengeId":%q,"name":"  ","response":{"id":%q,"rawId":%q,"type":"public-key","clientExtensionResults":{},"response":%s}}`, start["challengeId"], enc(id), enc(id), nested)
	}
	start := f.request("POST", registerKey+"start", token, "", 200)
	body := finish(start, true)
	f.request("POST", registerKey+"finish", token, strings.Replace(body, `["internal"]`, `"internal"`, 1), 400)
	registered := f.request("POST", registerKey+"finish", token, body, 201)
	saved := registered["passkey"].(map[string]any)
	if saved["name"] != "Passkey" || saved["lastUsedAt"] != nil || saved["deviceType"] != "multiDevice" || saved["backedUp"] != true || len(saved) != 8 {
		t.Fatal(saved)
	}
	f.request("POST", registerKey+"finish", token, finish(f.request("POST", registerKey+"start", token, "", 200), true), 409)
	login := finish(f.request("POST", loginKey+"start", "", "", 200), false)
	result := f.request("POST", loginKey+"finish", "", login, 200)
	signal := result["signal"].(map[string]any)
	if !regexp.MustCompile("^[a-f0-9]{64}$").MatchString(result["token"].(string)) || signal["userId"] != "MQ" || signal["allAcceptedCredentialIds"].([]any)[0] != enc(id) {
		t.Fatal(result)
	}
	if out := f.request("POST", loginKey+"finish", "", login, 400); out["code"] != "expired" {
		t.Fatal(out)
	}
	path := ownKeys + "/" + enc(id)
	other := f.session(2, false)
	f.request("PATCH", path, other, `{"name":"other"}`, 404)
	f.request("DELETE", path, other, "", 404)
	renamed := f.request("PATCH", path, token, `{"name":" Laptop "}`, 200)["passkey"].(map[string]any)
	if renamed["name"] != "Laptop" || renamed["lastUsedAt"] != "2026-01-01T00:00:00.000Z" {
		t.Fatal(renamed)
	}
	deleted := f.request("DELETE", path, token, "", 200)
	if len(deleted["signal"].(map[string]any)["allAcceptedCredentialIds"].([]any)) != 0 {
		t.Fatal(deleted)
	}
	unknown := f.request("POST", loginKey+"finish", "", finish(f.request("POST", loginKey+"start", "", "", 200), false), 400)
	if unknown["code"] != "unknown_credential" || unknown["rpId"] != "login.test" {
		t.Fatal(unknown)
	}
}

func TestPasskeyOriginAndExpiry(t *testing.T) {
	f := newPasskeyFixture(t)
	f.request("POST", loginKey+"start", "", "", 400)
	f.origin("http://127.0.0.1")
	f.request("POST", loginKey+"start", "", "", 400)
	f.origin("https://login.test")
	start := func() string {
		attempt := f.request("POST", loginKey+"start", "", "", 200)
		return fmt.Sprintf(`{"challengeId":%q,"response":{"id":"a","rawId":"a","type":"public-key","clientExtensionResults":{},"response":{"clientDataJSON":"x","authenticatorData":"x","signature":"x"}}}`, attempt["challengeId"])
	}
	check := func(body, code string) {
		t.Helper()
		out := f.request("POST", loginKey+"finish", "", body, 400)
		if out["code"] != code {
			t.Fatal(out)
		}
	}
	attempt := start()
	f.origin("http://127.0.0.1")
	check(attempt, "unavailable")
	f.origin("https://login.test:8443")
	check(attempt, "expired")
	f.origin("https://login.test")
	check(attempt, "expired")
	attempt = start()
	f.now += 300000
	check(attempt, "expired")
}

func TestPasskeyAdmin(t *testing.T) {
	f := newPasskeyFixture(t)
	admin := f.session(1, true)
	user := f.session(2, false)
	const clear = "/api/users/2/passkeys"
	f.request("DELETE", clear, user, "", 403)
	f.request("DELETE", "/api/users/0/passkeys", admin, "", 400)
	f.request("DELETE", "/api/users/9/passkeys", admin, "", 404)
	if out := f.request("GET", ownKeys, user, "", 200); out["signal"] != nil {
		t.Fatal(out)
	}
	f.origin("https://login.test")
	challenge := f.request("POST", registerKey+"start", user, "", 200)
	ctx := t.Context()
	if err := f.db.Passkeys.Insert(ctx, &repo.Passkey{ID: "test", UserID: 2, Name: "test", DeviceType: "singleDevice", PublicKey: "YQ", CreatedAt: "2026-01-01T00:00:00.000Z"}); err != nil {
		t.Fatal(err)
	}
	f.request("DELETE", clear, admin, "", 200)
	f.request("GET", ownKeys, user, "", 401)
	if key, err := f.db.Passkeys.GetByID(ctx, "test"); err != nil || key != nil {
		t.Fatal(key, err)
	}
	if c, err := f.db.PasskeyChallenges.Take(ctx, challenge["challengeId"].(string), "registration", "2026-01-01T00:00:01.000Z"); err != nil || c != nil {
		t.Fatal(c, err)
	}
	second := f.session(1, true)
	f.request("DELETE", "/api/users/1/passkeys", admin, "", 200)
	f.request("GET", ownKeys, second, "", 401)
	f.request("GET", ownKeys, admin, "", 200)
}

func TestPasskeyExternalAccount(t *testing.T) {
	platform.InitEnv(func(string) (string, bool) { return "", false })
	f := newPasskeyFixture(t)
	admin := f.session(1, true)
	ctx := t.Context()
	status, err := f.db.ExternalIdentities.ProvisionUser(ctx, repo.ExternalUserProvision{
		Issuer: "https://issuer.test", Subject: "external", Username: "external", ProviderUsername: "external",
		IDTokenClaims: j.NewObject(), CreatedAt: "2026-01-01T00:00:00.000Z",
		DefaultKey: repo.ExternalUserKey{ID: "fixture", Name: "default", Key: "synthetic", ServerSecret: strings.Repeat("a", 64)},
	})
	if err != nil || status != "created" {
		t.Fatal(status, err)
	}
	user, err := f.db.Users.FindByUsername(ctx, "external")
	if err != nil || user == nil {
		t.Fatal(user, err)
	}
	session, err := f.db.Sessions.Create(ctx, user.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out := f.request("POST", registerKey+"start", session.ID, "", 400); out["error"] != externalPasskeyError {
		t.Fatal(out)
	}
	if out := f.request("DELETE", fmt.Sprintf("/api/users/%d/passkeys", user.ID), admin, "", 400); out["error"] != externalPasskeyError {
		t.Fatal(out)
	}
	f.request("GET", ownKeys, session.ID, "", 200)
	f.request("PATCH", ownKeys+"/x?key=synthetic", "", `{}`, 400)
	if out := f.request("GET", ownKeys+"?key=synthetic", "", "", 401); out["error"] != "Managing passkeys requires a signed-in dashboard session." {
		t.Fatal(out)
	}
}

func TestPasskeyDirectoryAndUserDeletion(t *testing.T) {
	f := newPasskeyFixture(t)
	admin := f.session(1, true)
	user := f.session(2, false)
	f.origin("https://login.test")
	ctx := t.Context()
	challenge := f.request("POST", registerKey+"start", user, "", 200)
	for _, id := range []string{"a", "b"} {
		if err := f.db.Passkeys.Insert(ctx, &repo.Passkey{ID: id, UserID: 2, Name: id, DeviceType: "singleDevice", PublicKey: "YQ", CreatedAt: "2026-01-01T00:00:00.000Z"}); err != nil {
			t.Fatal(err)
		}
	}
	dir := f.request("GET", "/api/user-directory", admin, "", 200)
	counts := map[float64]any{}
	for _, item := range dir["users"].([]any) {
		row := item.(map[string]any)
		counts[row["id"].(float64)] = row["passkeyCount"]
	}
	if counts[1] != float64(0) || counts[2] != float64(2) {
		t.Fatalf("passkey counts = %v", counts)
	}
	f.request("DELETE", "/api/users/2", admin, "", 200)
	if keys, err := f.db.Passkeys.ListByUserID(ctx, 2); err != nil || len(keys) != 0 {
		t.Fatalf("keys after user deletion: %v, %v", keys, err)
	}
	if c, err := f.db.PasskeyChallenges.Take(ctx, challenge["challengeId"].(string), "registration", "2026-01-01T00:00:01.000Z"); err != nil || c != nil {
		t.Fatalf("challenge after user deletion: %v, %v", c, err)
	}
}
