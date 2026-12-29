package oidc_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/oidc"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func config(path string) oidc.Config {
	issuer, _ := weburl.Parse("https://example.test/" + path)
	return oidc.Config{Issuer: issuer, ClientID: "test id", ClientSecret: "s&c", Scopes: "openid email", PublicOrigin: "https://app.test"}
}

func metadata(c oidc.Config) string {
	return fmt.Sprintf(`{"issuer":%q,"authorization_endpoint":"https://example.test/start?x=1&state=old&y=2&state=duplicate","token_endpoint":"https://example.test/token","jwks_uri":"https://keys.test/jwks","id_token_signing_alg_values_supported":["ES256"],"token_endpoint_auth_methods_supported":["client_secret_basic","client_secret_post"],"extension":true}`, c.Issuer.String())
}

func response(status int, data string) *httpx.Response {
	return &httpx.Response{Status: status, Headers: &httpx.Headers{}, Body: io.NopCloser(strings.NewReader(data))}
}

func failure(t *testing.T, err error, code string) *oidc.Failure {
	t.Helper()
	f, ok := errors.AsType[*oidc.Failure](err)
	if !ok || f.Code != code {
		t.Fatalf("wanted %s, got %#v", code, err)
	}
	return f
}

func TestDiscovery(t *testing.T) {
	c := config("realm/")
	data := metadata(c)
	platform.InitFetch(func(ctx context.Context, u string, init httpx.FetchInit) (*httpx.Response, error) {
		if u != "https://example.test/realm/.well-known/openid-configuration" || init.Method != "GET" || init.Body != nil || init.Redirect != httpx.RedirectManual {
			t.Errorf("discovery %s %#v", u, init)
		}
		return response(200, data), nil
	}, platform.FetchOptions{})
	obj, err := oidc.FetchProviderMetadata(t.Context(), c.Issuer)
	if err != nil || obj.Field("extension") != true {
		t.Fatal(err, obj)
	}
	for _, tc := range []struct{ from, to, want string }{
		{"realm/", "other/", "issuer"},
		{"authorization_endpoint", "other", "names no authorization_endpoint"},
		{"https://keys", "http://keys", "invalid jwks_uri"},
		{`["ES256"]`, `["HS256","none"]`, "only with HS256, none"},
		{`["ES256"]`, `[null]`, "invalid id_token_signing_alg_values_supported"},
	} {
		data = strings.Replace(metadata(c), tc.from, tc.to, 1)
		_, err := oidc.FetchProviderMetadata(t.Context(), c.Issuer)
		if f := failure(t, err, "misconfigured"); !strings.Contains(f.Message, tc.want) {
			t.Error(f)
		}
	}
}

func TestPendingDiscovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := config("pending")
		var calls, tracked atomic.Int32
		schedule := func(work func()) { tracked.Add(1); go work() }
		gate := make(chan struct{})
		platform.InitFetch(func(ctx context.Context, u string, init httpx.FetchInit) (*httpx.Response, error) {
			if calls.Add(1) == 1 {
				<-gate
				return nil, &httpx.FetchError{Message: "fetch failed", Cause: &httpx.SystemError{Code: "ECONNRESET"}}
			}
			return response(200, metadata(c)), nil
		}, platform.FetchOptions{})
		results := make(chan error, 2)
		for range 2 {
			go func() { _, _, err := oidc.BeginAuthorization(t.Context(), c, schedule); results <- err }()
		}
		synctest.Wait()
		close(gate)
		for range 2 {
			f := failure(t, <-results, "provider_unavailable")
			if f.Message != "request to https://example.test failed: fetch failed: ECONNRESET" {
				t.Error(f)
			}
		}
		for _, delay := range []time.Duration{0, 5*time.Minute - time.Millisecond, time.Millisecond} {
			time.Sleep(delay)
			if _, _, err := oidc.BeginAuthorization(t.Context(), c, schedule); err != nil {
				t.Fatal(err)
			}
		}
		if calls.Load() != 3 || tracked.Load() != 3 {
			t.Fatal(calls.Load(), tracked.Load())
		}
	})
}

func TestAuthorization(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := config("sign-in")
		ctx := t.Context()
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		var attempt oidc.Attempt
		var reads int
		kid := "first"
		var raw string
		var expires string
		platform.InitFetch(func(ctx context.Context, u string, init httpx.FetchInit) (*httpx.Response, error) {
			switch u {
			case "https://example.test/sign-in/.well-known/openid-configuration":
				return response(200, metadata(c)), nil
			case "https://example.test/token":
				form, err := url.ParseQuery(string(init.Body.(httpx.FormBody).BytesBody))
				if err != nil || init.Method != "POST" || form.Get("code") != "a+b" || form.Get("grant_type") != "authorization_code" || form.Get("client_id") != c.ClientID || form.Get("client_secret") != c.ClientSecret || form.Get("redirect_uri") != c.PublicOrigin+"/login/callback" || form.Get("code_verifier") != attempt.CodeVerifier || httpx.NewHeaders(init.Headers).Has("authorization") {
					t.Errorf("token exchange %v %v", form, err)
				}
				fields := ""
				if expires != "" {
					fields = `,"expires_in":` + expires
				}
				return response(200, fmt.Sprintf(`{"access_token":"unused","token_type":"Bearer","id_token":%q%s}`, raw, fields)), nil
			case "https://keys.test/jwks":
				reads++
				jwk := jose.JSONWebKey{Key: &key.PublicKey, KeyID: kid, Use: "sig", Algorithm: "ES256"}
				b, err := jwk.MarshalJSON()
				if err != nil {
					t.Error(err)
				}
				return response(200, `{"keys":[`+string(b)+`]}`), nil
			default:
				t.Errorf("unexpected %s", u)
				return response(500, ""), nil
			}
		}, platform.FetchOptions{})
		location, a, err := oidc.BeginAuthorization(ctx, c, nil)
		if err != nil {
			t.Fatal(err)
		}
		attempt = a
		hash := sha256.Sum256([]byte(a.CodeVerifier))
		if !strings.HasPrefix(location, "https://example.test/start?x=1&state="+a.State+"&y=2&client_id=test+id&") || strings.Count(location, "state=") != 1 || !strings.HasSuffix(location, "&nonce="+a.Nonce+"&code_challenge="+base64.RawURLEncoding.EncodeToString(hash[:])+"&code_challenge_method=S256") {
			t.Fatal(location)
		}
		audience := `"aud":["test id","second"],"azp":"test id"`
		sign := func(nonce string, private *ecdsa.PrivateKey) string {
			signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: private}, (&jose.SignerOptions{}).WithHeader("kid", kid))
			if err != nil {
				t.Fatal(err)
			}
			claims := fmt.Sprintf(`{"iss":%q,%s,"sub":"id","iat":%d,"exp":%d,"nonce":%q,"preferred_username":" Alice ","email":" Alice@Example.com "}`, c.Issuer.String(), audience, time.Now().Unix(), time.Now().Unix()+300, nonce)
			signed, err := signer.Sign([]byte(claims))
			if err != nil {
				t.Fatal(err)
			}
			id, err := signed.CompactSerialize()
			if err != nil {
				t.Fatal(err)
			}
			return id
		}
		complete := func() (oidc.ProviderAccount, error) {
			return oidc.CompleteAuthorization(ctx, c, "?code=a%2Bb&state="+a.State, a, nil)
		}
		other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{sign("wrong", key), sign(a.Nonce, other)} {
			raw = bad
			_, err := complete()
			failure(t, err, "rejected")
		}
		raw = sign(a.Nonce, key)
		account, err := complete()
		if err != nil {
			t.Fatal(err)
		}
		if account.Subject != "id" || *account.PreferredUsername != "Alice" || *account.Email != "alice@example.com" || account.IDTokenClaims.Field("email") != " Alice@Example.com " || reads != 1 {
			t.Fatal(account, reads)
		}
		for _, audience = range []string{`"aud":"test id","azp":"other"`, `"aud":["test id"],"azp":"other"`} {
			raw = sign(a.Nonce, key)
			if _, err := complete(); err != nil {
				t.Fatal(audience, err)
			}
		}
		for _, expires = range []string{`"3600"`, `0`, `" .2e2str"`, `["3"]`} {
			if _, err := complete(); err != nil {
				t.Fatal(expires, err)
			}
		}
		for _, expires = range []string{`""`, `null`, `"-1"`, `"Infinity"`, `1e999`} {
			_, err := complete()
			f := failure(t, err, "rejected")
			checkCause(t, f, "OperationProcessingError")
			if !strings.Contains(f.Message, "expires_in") {
				t.Fatal(expires, f)
			}
		}
		expires = "60"
		for _, audience = range []string{`"aud":"other","azp":"test id"`, `"aud":["test id","second"]`, `"aud":["test id","second"],"azp":"other"`} {
			raw = sign(a.Nonce, key)
			_, err := complete()
			failure(t, err, "rejected")
		}
		audience = `"aud":"test id"`
		kid = "second"
		raw = sign(a.Nonce, key)
		time.Sleep(59 * time.Second)
		_, err = complete()
		failure(t, err, "rejected")
		time.Sleep(time.Second)
		if _, err = complete(); err != nil || reads != 2 {
			t.Fatal(err, reads)
		}
	})
}

func TestCallbackAndTokenFailures(t *testing.T) {
	c := config("failures")
	if value, ok := oidc.CallbackState("?st%61te=first+%2B%&state=second"); !ok || value != "first +%" {
		t.Fatal(value, ok)
	}
	var reply *httpx.Response
	platform.InitFetch(func(ctx context.Context, u string, init httpx.FetchInit) (*httpx.Response, error) {
		if init.Method == "GET" {
			return response(200, strings.Replace(metadata(c), `["client_secret_basic","client_secret_post"]`, "null", 1)), nil
		}
		auth, _ := httpx.NewHeaders(init.Headers).Get("authorization")
		if auth != "Basic "+base64.StdEncoding.EncodeToString([]byte("test+id:s%26c")) || strings.Contains(string(init.Body.(httpx.FormBody).BytesBody), "client_secret") {
			t.Error("unexpected client authentication")
		}
		if reply == nil {
			t.Error("unexpected token exchange")
			return response(500, ""), nil
		}
		return reply, nil
	}, platform.FetchOptions{})
	a := oidc.Attempt{State: "ok", Nonce: "nonce", CodeVerifier: "verifier"}
	for _, tc := range []struct{ query, code string }{
		{"state=ok&error=access_denied", "cancelled"},
		{"state=ok&error=temporarily_unavailable", "provider_unavailable"},
		{"state=ok&error=invalid_scope", "misconfigured"},
		{"state=ok&state=ok&code=x", "rejected"},
		{"state=ok&code=x&code=y", "rejected"},
		{"state=ok&code=x&iss=wrong", "rejected"},
		{"state=other&error=access_denied", "rejected"},
	} {
		_, err := oidc.CompleteAuthorization(t.Context(), c, tc.query, a, nil)
		f := failure(t, err, tc.code)
		if tc.code != "rejected" {
			checkCause(t, f, "AuthorizationResponseError")
		}
	}
	for _, tc := range []struct {
		status           int
		body, code, want string
	}{
		{400, `{"error":"invalid_grant"}`, "expired", `{"error":"invalid_grant"}`},
		{400, `{"error_description":"Unknown client","error":"invalid_client","extra":"private"}`, "misconfigured", `{"error":"invalid_client","error_description":"Unknown client"}`},
		{401, "", "misconfigured", "WWW-Authenticate"},
		{503, "private", "provider_unavailable", "https://example.test answered 503"},
		{200, `{"private":}`, "rejected", "failed to parse JSON"},
	} {
		reply = response(tc.status, tc.body)
		if tc.status == 401 {
			reply.Headers.Set("www-authenticate", `Basic realm="fixture"`)
		}
		_, err := oidc.CompleteAuthorization(t.Context(), c, "state=ok&code=x", a, nil)
		f := failure(t, err, tc.code)
		switch tc.status {
		case 400:
			checkCause(t, f, "ResponseBodyError")
		case 401:
			checkCause(t, f, "WWWAuthenticateChallengeError")
		}
		if !strings.Contains(f.Message, tc.want) || strings.Contains(f.Message, "private") {
			t.Errorf("unexpected diagnostic %q", f.Message)
		}
	}
	for _, header := range []string{"", "  ", ","} {
		reply = response(401, `{"error":"invalid_grant"}`)
		reply.Headers.Set("www-authenticate", header)
		_, err := oidc.CompleteAuthorization(t.Context(), c, "state=ok&code=x", a, nil)
		checkCause(t, failure(t, err, "expired"), "ResponseBodyError")
	}
}

func checkCause(t *testing.T, f *oidc.Failure, want string) {
	t.Helper()
	cause, ok := errors.Unwrap(f).(interface{ ErrorName() string })
	if !ok || cause.ErrorName() != want {
		t.Fatalf("wanted %s, got %T", want, f.Cause)
	}
}
