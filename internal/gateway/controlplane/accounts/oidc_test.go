package accounts

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/oidc"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

type oidcFixture struct {
	d          Deps
	mux        *routing.Mux
	settings   repo.SingleSignOnSettings
	origin     string
	signingKey *ecdsa.PrivateKey
	params     url.Values
	now        int64
	mode, name string
}

func newOIDCFixture(t *testing.T) *oidcFixture {
	t.Helper()
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = migrations.Apply(t.Context(), db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &oidcFixture{now: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).UnixMilli(), name: "alice", signingKey: key,
		origin: "https://site.test", settings: repo.SingleSignOnSettings{Enabled: true, Issuer: "https://id.test/" + uuid.NewString(), ClientID: "dashboard", ClientSecret: "synthetic", ProviderName: "Test", Scopes: "openid profile email", SessionTTLHours: 2}}
	store := repo.New(db, repo.Options{Now: func() time.Time { return time.UnixMilli(f.now) }})
	f.d = Deps{Repo: store, UUID: uuid.NewString, Token: shared.GenerateAPIKeyToken, Now: func() int64 { return f.now },
		Resolvers: gwruntime.Resolvers{Background: func(*http.Request) platform.BackgroundScheduler { return func(work func()) { work() } }}}
	f.mux = routing.New(routing.Options{Repo: store, Output: func(string) {}, LogError: func(err error) { t.Error(err) }})
	Register(f.mux, f.d)
	platform.InitFetch(f.fetch, platform.FetchOptions{})
	return f
}

func (f *oidcFixture) save(t *testing.T) {
	t.Helper()
	if err := f.d.Repo.SiteSettings.Save(t.Context(), repo.SiteSettings{PublicOrigin: &f.origin}); err != nil {
		t.Fatal(err)
	}
	if err := f.d.Repo.SingleSignOn.Save(t.Context(), f.settings); err != nil {
		t.Fatal(err)
	}
}

func (f *oidcFixture) fetch(ctx context.Context, target string, init httpx.FetchInit) (*httpx.Response, error) {
	res := &httpx.Response{Status: 200, Headers: httpx.NewHeaders([]httpx.HeaderLine{{Name: "content-type", Value: "application/json"}})}
	var body string
	enc := base64.RawURLEncoding.EncodeToString
	issuer := f.settings.Issuer
	switch target {
	case issuer + "/.well-known/openid-configuration":
		if f.mode == "unavailable" {
			return nil, errors.New("offline")
		}
		if f.mode == "issuer" {
			issuer = "https://other.test"
		}
		body = fmt.Sprintf(`{"issuer":%q,"authorization_endpoint":"https://id.test/auth","token_endpoint":"https://id.test/token","jwks_uri":"https://id.test/keys","id_token_signing_alg_values_supported":["ES256"],"token_endpoint_auth_methods_supported":["client_secret_post"]}`, issuer)
	case "https://id.test/keys":
		body = fmt.Sprintf(`{"keys":[{"kty":"EC","crv":"P-256","kid":"test","alg":"ES256","x":%q,"y":%q}]}`, enc(f.signingKey.X.FillBytes(make([]byte, 32))), enc(f.signingKey.Y.FillBytes(make([]byte, 32))))
	case "https://id.test/token":
		reader, err := init.Body.Open(ctx)
		if err != nil {
			return nil, err
		}
		defer reader.Close()
		data, err := io.ReadAll(reader)
		if err != nil {
			return nil, err
		}
		form, err := url.ParseQuery(string(data))
		if err != nil {
			return nil, err
		}
		challenge := sha256.Sum256([]byte(form.Get("code_verifier")))
		if init.Method != "POST" || form.Get("code") != "synthetic-code" || form.Get("client_id") != f.settings.ClientID || form.Get("client_secret") != f.settings.ClientSecret || form.Get("redirect_uri") != f.origin+"/login/callback" || enc(challenge[:]) != f.params.Get("code_challenge") {
			return nil, errors.New("invalid token exchange")
		}
		switch f.mode {
		case "503":
			res.Status = 503
		case "challenge":
			res.Status = 401
			res.Headers = httpx.NewHeaders([]httpx.HeaderLine{{Name: "www-authenticate", Value: `Basic realm="test"`}})
		case "invalid_grant", "invalid_client":
			res.Status = 400
			body = fmt.Sprintf(`{"error":%q,"error_description":"Unknown client"}`, f.mode)
		case "malformed":
			body = "{"
		default:
			nonce, sub := f.params.Get("nonce"), "test-subject"
			if f.mode == "nonce" {
				nonce = "wrong"
			}
			if f.mode == "subject" {
				sub = ""
			}
			now := time.Now().Unix()
			claims := fmt.Sprintf(`{"iss":%q,"sub":%q,"aud":"dashboard","exp":%d,"iat":%d,"nonce":%q,"preferred_username":%q,"email":" Alice@Example.com "}`, issuer, sub, now+300, now, nonce, f.name)
			input := enc([]byte(`{"alg":"ES256","kid":"test"}`)) + "." + enc([]byte(claims))
			digest := sha256.Sum256([]byte(input))
			r, s, err := ecdsa.Sign(rand.Reader, f.signingKey, digest[:])
			if err != nil {
				return nil, err
			}
			sig := make([]byte, 64)
			r.FillBytes(sig[:32])
			s.FillBytes(sig[32:])
			if f.mode == "signature" {
				sig[0] ^= 1
			}
			body = fmt.Sprintf(`{"access_token":"synthetic-access","token_type":"Bearer","id_token":%q}`, input+"."+enc(sig))
		}
	default:
		return nil, fmt.Errorf("unexpected fetch %s", target)
	}
	res.Body = io.NopCloser(strings.NewReader(body))
	return res, nil
}

func (f *oidcFixture) request(method, body, origin string, cookie *http.Cookie) *httptest.ResponseRecorder {
	path := "/auth/oidc/start"
	if method == "POST" {
		path = "/auth/oidc/complete?state=ignored"
	}
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, req)
	return w
}

func (f *oidcFixture) start(t *testing.T) *http.Cookie {
	t.Helper()
	w := f.request("GET", "", "", nil)
	cookies := w.Result().Cookies()
	if w.Code != 302 || len(cookies) != 1 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("start %d %v %s", w.Code, w.Header(), w.Body)
	}
	u, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	p := u.Query()
	if u.Host != "id.test" || p.Get("scope") != f.settings.Scopes || p.Get("redirect_uri") != f.origin+"/login/callback" || p.Get("state") == "" || p.Get("nonce") == "" || p.Get("code_challenge_method") != "S256" || p.Get("client_id") != "dashboard" || p.Get("response_type") != "code" {
		t.Fatal(u)
	}
	f.params = p
	c := cookies[0]
	secure := strings.HasPrefix(f.origin, "https:")
	digest := sha256.Sum256([]byte(p.Get("state")))
	name := fmt.Sprintf("floway_sign_in_%x", digest[:8])
	if secure {
		name = "__Host-" + name
	}
	if c.Name != name || c.Secure != secure || c.Domain != "" || c.Path != "/" || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.MaxAge != 600 {
		t.Fatal(c)
	}
	return c
}

func (f *oidcFixture) complete(t *testing.T, c *http.Cookie, origin, callback string, cleared bool) *httptest.ResponseRecorder {
	t.Helper()
	w := f.request("POST", fmt.Sprintf(`{"callback":%q,"extra":true}`, callback), origin, c)
	cookies := w.Result().Cookies()
	if w.Header().Get("Cache-Control") != "no-store" || cleared && (len(cookies) != 1 || cookies[0].Name != c.Name || cookies[0].MaxAge != -1 || cookies[0].Value != "" || cookies[0].Secure != c.Secure) || !cleared && len(cookies) != 0 {
		t.Fatalf("completion %d %v %s", w.Code, w.Header(), w.Body)
	}
	return w
}

func TestOIDCMissingSiteOrigin(t *testing.T) {
	f := newOIDCFixture(t)
	if err := f.d.Repo.SingleSignOn.Save(t.Context(), f.settings); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	c, err := f.d.loadOIDCConfig(w, httptest.NewRequest("GET", "/auth/oidc/start", nil))
	if c != nil || err == nil || err.Error() != "single_sign_on_settings is enabled while site_settings.public_origin is null" {
		t.Fatalf("config = %v, error = %v", c, err)
	}
}

func TestOIDCRoutes(t *testing.T) {
	f := newOIDCFixture(t)
	for _, method := range []string{"GET", "POST"} {
		w := f.request(method, `{"callback":""}`, "", nil)
		if w.Code != 404 || w.Body.String() != `{"error":"Single sign-on is not enabled."}` || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	maxCallback := strings.Repeat("😀", 8192)
	if w := f.request("POST", `{"callback":"`+maxCallback+`"}`, "", nil); w.Code != 404 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("valid callback did not reach handler: %d %s", w.Code, w.Body)
	}
	for _, body := range []string{`{}`, `{"callback":false}`, `{"callback":"` + maxCallback + `😀"}`} {
		if w := f.request("POST", body, "", nil); w.Code != 400 || w.Header().Get("Cache-Control") != "" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	f.save(t)
	for mode, code := range map[string]string{"issuer": "misconfigured", "unavailable": "provider_unavailable"} {
		f.mode = mode
		w := f.request("GET", "", "", nil)
		if w.Code != 302 || w.Header().Get("Location") != f.origin+"/?sso_error="+code || len(w.Result().Cookies()) != 0 {
			t.Fatal(w.Header())
		}
	}
	f.mode = ""
	f.origin = "http://127.0.0.1:5174"
	f.save(t)
	first := f.start(t)
	state := f.params.Get("state")
	second := f.start(t)
	if first.Name == second.Name {
		t.Fatal("attempts share a cookie")
	}
	w := f.complete(t, first, f.origin, "?state="+state+"&error=access_denied", true)
	if w.Code != 400 || w.Body.String() != `{"error":"Sign-in was cancelled or refused by the identity provider.","code":"cancelled","returnTo":null}` {
		t.Fatal(w.Body)
	}
}

func TestOIDCFailures(t *testing.T) {
	f := newOIDCFixture(t)
	f.save(t)
	for _, tc := range []struct {
		mode   string
		status int
		code   string
	}{
		{"foreign", 403, "rejected"}, {"missing-origin", 403, "rejected"}, {"missing-state", 400, "expired"}, {"missing-cookie", 400, "expired"}, {"tamper", 400, "expired"}, {"expired", 400, "expired"},
		{"duplicate", 403, "rejected"}, {"access_denied", 400, "cancelled"}, {"temporarily_unavailable", 502, "provider_unavailable"}, {"invalid_scope", 500, "misconfigured"},
		{"nonce", 403, "rejected"}, {"signature", 403, "rejected"}, {"subject", 403, "rejected"}, {"malformed", 403, "rejected"}, {"invalid_grant", 400, "expired"}, {"invalid_client", 500, "misconfigured"}, {"challenge", 500, "misconfigured"}, {"503", 502, "provider_unavailable"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f.mode = tc.mode
			c := f.start(t)
			origin := f.origin
			callback := "?state=" + f.params.Get("state") + "&code=synthetic-code"
			cleared := true
			switch tc.mode {
			case "foreign":
				origin = "https://elsewhere.test"
				cleared = false
			case "missing-origin":
				origin = ""
				cleared = false
			case "missing-state":
				callback = "error=access_denied"
				cleared = false
			case "missing-cookie":
				c = nil
				cleared = false
				callback += "&error=access_denied"
			case "tamper":
				c.Value += "="
			case "expired":
				f.now += 600000
			case "duplicate":
				callback += "&state=other"
			case "access_denied", "temporarily_unavailable", "invalid_scope":
				callback = "state=" + f.params.Get("state") + "&error=" + tc.mode
			}
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			w := func() *httptest.ResponseRecorder {
				previous := os.Stderr
				os.Stderr = writer
				defer func() { os.Stderr = previous; writer.Close() }()
				return f.complete(t, c, origin, callback, cleared)
			}()
			data, err := io.ReadAll(reader)
			if err != nil {
				t.Fatal(err)
			}
			log := string(data)
			if tc.code == "cancelled" || tc.code == "expired" {
				if log != "" {
					t.Errorf("unexpected diagnostic %q", log)
				}
			} else if !strings.HasPrefix(log, "[oidc] "+tc.code+" ") || strings.Count(log, "\n") != 1 {
				t.Errorf("diagnostic %q", log)
			}
			for _, s := range []string{f.settings.ClientSecret, "synthetic-code", "synthetic-access", "alice", f.params.Get("nonce"), f.params.Get("state")} {
				if strings.Contains(log, s) {
					t.Error("private data in diagnostic")
				}
			}
			if tc.mode == "invalid_client" && (!strings.Contains(log, "invalid_client") || !strings.Contains(log, "Unknown client")) {
				t.Error(log)
			}
			if w.Code != tc.status || w.Body.String() != fmt.Sprintf(`{"error":%q,"code":%q,"returnTo":null}`, oidcFailures[tc.code].message, tc.code) {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		})
	}
	ids, err := f.d.Repo.ExternalIdentities.ListAll(t.Context())
	if err != nil || len(ids) != 0 {
		t.Fatalf("%v %v", ids, err)
	}
}

func TestOIDCSession(t *testing.T) {
	f := newOIDCFixture(t)
	ctx := t.Context()
	store := f.d.Repo
	for _, name := range []string{"Members", "Engineering"} {
		g, err := store.Groups.Create(ctx, name, 10)
		if err != nil {
			t.Fatal(err)
		}
		f.settings.DefaultGroupIDs = append(f.settings.DefaultGroupIDs, g.ID)
	}
	f.save(t)
	login := func() *httptest.ResponseRecorder {
		c := f.start(t)
		return f.complete(t, c, f.origin, "?code=synthetic-code&state="+f.params.Get("state"), true)
	}
	success := func() int64 {
		t.Helper()
		w := login()
		var result struct {
			Token string
			User  struct {
				ID                                   int64
				Username, Email                      string
				IsAdmin, HasExternalIdentity         bool
				Preferences                          map[string]any
				CanViewPermissions, CanViewUpstreams *bool
			}
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Token == "" || result.User.IsAdmin || !result.User.HasExternalIdentity || result.User.Preferences == nil || result.User.CanViewPermissions == nil || result.User.CanViewUpstreams == nil || result.User.Email != "alice@example.com" || result.User.Username != "alice" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		session, err := store.Sessions.GetByIDAndTouch(ctx, result.Token)
		if err != nil || session == nil || session.UserID != result.User.ID || session.ExpiresAt == nil || *session.ExpiresAt != "2026-06-01T02:00:00.000Z" {
			t.Fatalf("%+v %v", session, err)
		}
		return result.User.ID
	}
	id := success()
	groups := f.settings.DefaultGroupIDs
	f.settings.DefaultGroupIDs = nil
	f.save(t)
	f.name = "renamed"
	if success() != id {
		t.Fatal("local ID changed")
	}
	binding, err := store.ExternalIdentities.GetByUserID(ctx, id)
	if err != nil || binding == nil || binding.ProviderUsername != "renamed" || binding.IDTokenClaims.Field("preferred_username") != "renamed" || binding.IDTokenClaims.Field("email") != " Alice@Example.com " || binding.IDTokenClaims.Has("access_token") {
		t.Fatalf("%+v %v", binding, err)
	}
	if got, err := store.Groups.ListIDsByUserID(ctx, id); err != nil || !slices.Equal(got, groups) {
		t.Fatalf("groups %v %v", got, err)
	}
	if keys, err := store.APIKeys.ListByUserID(ctx, id); err != nil || len(keys) != 1 || keys[0].Name != "Default" {
		t.Fatalf("keys %v %v", keys, err)
	}
	if ok, err := store.Users.SoftDelete(ctx, id); err != nil || !ok {
		t.Fatal(err)
	}
	if w := login(); w.Code != 403 || w.Body.String() != `{"error":"This account was removed.","code":"account_removed","returnTo":null}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if ok, err := store.ExternalIdentities.ReleaseRemoved(ctx, id); err != nil || !ok {
		t.Fatal(err)
	}
	f.name = "alice"
	if success() == id {
		t.Fatal("reused deleted user")
	}
}

func TestOIDCProvisioning(t *testing.T) {
	f := newOIDCFixture(t)
	ctx := t.Context()
	email := "alice@example.com"
	for i, tc := range []struct{ name, want string }{
		{"admin", "admin-2"}, {"张三", "sso-user"}, {"", "sso-user-2"}, {"---UPN@@Contoso.com----", "UPN-Contoso.com"}, {strings.Repeat("x", 80), strings.Repeat("x", 64)}, {strings.Repeat("x", 80), strings.Repeat("x", 62) + "-2"},
	} {
		a := oidc.ProviderAccount{Issuer: f.settings.Issuer, Subject: fmt.Sprint(i), Email: &email, IDTokenClaims: j.NewObject()}
		if tc.name != "" {
			a.PreferredUsername = &tc.name
		}
		u, err := f.d.signInProviderAccount(ctx, a, nil)
		if err != nil || u.Username != tc.want || u.PasswordHash != nil || u.IsAdmin || (u.Email != nil) != (i == 0) {
			t.Fatalf("%+v %v", u, err)
		}
		if a.PreferredUsername == nil {
			b, err := f.d.Repo.ExternalIdentities.GetByUserID(ctx, u.ID)
			if err != nil || b.ProviderUsername != a.Subject {
				t.Fatalf("%+v %v", b, err)
			}
		}
	}
	_, err := f.d.signInProviderAccount(ctx, oidc.ProviderAccount{Issuer: f.settings.Issuer, Subject: "missing", IDTokenClaims: j.NewObject()}, []int64{123, 456})
	if failure, ok := errors.AsType[*oidc.Failure](err); !ok || failure.Code != "misconfigured" || failure.Message != "a default group (123, 456) was deleted" {
		t.Fatal(err)
	}
}

func TestOIDCConcurrentProvision(t *testing.T) {
	f := newOIDCFixture(t)
	ctx := t.Context()
	name := "latest"
	a := oidc.ProviderAccount{Issuer: f.settings.Issuer, Subject: "shared", PreferredUsername: &name, IDTokenClaims: j.NewObject(j.M("version", "latest"))}
	// The other request commits after lookup and before this request writes its key.
	d := f.d
	var winner *repo.User
	d.UUID = func() string {
		earlier := a
		earlier.PreferredUsername = nil
		earlier.IDTokenClaims = j.NewObject()
		var err error
		winner, err = f.d.signInProviderAccount(ctx, earlier, nil)
		if err != nil {
			t.Fatal(err)
		}
		return uuid.NewString()
	}
	u, err := d.signInProviderAccount(ctx, a, nil)
	if err != nil || winner == nil || u.ID != winner.ID || u.Username != "sso-user" {
		t.Fatalf("%+v %v", u, err)
	}
	binding, err := d.Repo.ExternalIdentities.GetByUserID(ctx, u.ID)
	if err != nil || binding.ProviderUsername != "latest" || binding.IDTokenClaims.Field("version") != "latest" {
		t.Fatalf("%+v %v", binding, err)
	}
}

func TestOIDCUsernameExhaustion(t *testing.T) {
	f := newOIDCFixture(t)
	ctx := t.Context()
	for i := 1; i <= 100; i++ {
		name := "taken"
		if i > 1 {
			name += fmt.Sprintf("-%d", i)
		}
		if _, err := f.d.Repo.Users.CreateNewUser(ctx, repo.User{Username: name, CreatedAt: f.d.isoNow()}); err != nil {
			t.Fatal(err)
		}
	}
	attempts := 0
	f.d.Token = func() string { attempts++; return shared.GenerateAPIKeyToken() }
	name := "taken"
	_, err := f.d.signInProviderAccount(ctx, oidc.ProviderAccount{Issuer: f.settings.Issuer, Subject: "new", PreferredUsername: &name, IDTokenClaims: j.NewObject()}, nil)
	if err == nil || err.Error() != "no free username within 100 attempts for a new external user" || attempts != 100 {
		t.Fatalf("attempts=%d error=%v", attempts, err)
	}
}

func TestOIDCReturnTo(t *testing.T) {
	f := newOIDCFixture(t)
	f.save(t)
	target := "/dashboard/settings?tab=preferences#section"
	start := func(raw string) *httptest.ResponseRecorder {
		q := url.Values{"return_to": {raw}}
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, httptest.NewRequest("GET", "/auth/oidc/start?"+q.Encode(), nil))
		return w
	}
	first := start(target)
	if first.Code != http.StatusFound || len(first.Result().Cookies()) != 1 {
		t.Fatalf("%d %v", first.Code, first.Header())
	}
	firstLocation, err := url.Parse(first.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if firstLocation.Query().Has("return_to") {
		t.Fatal("internal dashboard path was leaked to the provider")
	}
	second := start("//elsewhere.invalid/dashboard")
	if second.Code != http.StatusFound || len(second.Result().Cookies()) != 1 {
		t.Fatalf("%d %v", second.Code, second.Header())
	}
	secondLocation, err := url.Parse(second.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		location *url.URL
		response *httptest.ResponseRecorder
		want     *string
	}{{firstLocation, first, &target}, {secondLocation, second, nil}} {
		w := f.complete(t, c.response.Result().Cookies()[0], f.origin,
			"state="+c.location.Query().Get("state")+"&error=access_denied", true)
		var body struct {
			Code     string
			ReturnTo *string
		}
		if err = json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Code != "cancelled" ||
			(c.want == nil) != (body.ReturnTo == nil) ||
			c.want != nil && *body.ReturnTo != *c.want {
			t.Fatalf("%d %s %v", w.Code, w.Body, err)
		}
	}
}
