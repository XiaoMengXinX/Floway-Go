package accounts

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/oidc"
)

func TestOIDCTransaction(t *testing.T) {
	// Node crypto fixture with twelve 0x01 IV bytes and expiry at 600000 ms.
	const previous = "AQEBAQEBAQEBAQEB15DFXO2FsKvv4xUDECr4gqNU6sDySUWCkXB_pnT2tGjrMjCFhZJOl53kmllek_Qn8O6gtXH8TS9H_WrkVWqkhwlsyplWBX1sr79TR74QG83_P6GtV6_pFRzuj1aDpQ"
	const value = "AQEBAQEBAQEBAQEBHAZv-bMzMQJ1qbciJJllQ15kWSOSIhQwl0yIO1SuQIpD1P_RakOdevKF1ydpIElodyWAetGgS7EYjIK5MfK4aT_NNu6EvX5eFERQ5PEBp4H0cQgASpZuDEn9LmpvwttZWsttMWJQBFrgp0U5WWOMVKR_b2i8eOy9Xf0VoqFQm84uN8Mx22gjyHewsjgV"
	const name = "floway_sign_in_4ba69735ca53765e"
	for _, tc := range []struct {
		label, value, secret, state string
		now                         int64
		valid                       bool
	}{
		{"valid", value, "synthetic", "state", 599999, true},
		{"previous schema", previous, "synthetic", "state", 599999, false},
		{"expired", value, "synthetic", "state", 600000, false},
		{"wrong key", value, "other", "state", 1, false},
		{"wrong state", value, "synthetic", "another", 1, false},
		{"padded", value + "=", "synthetic", "state", 1, false},
		{"short", "AQEB", "synthetic", "state", 1, false},
		{"modified", "B" + value[1:], "synthetic", "state", 1, false},
		{"empty", "", "synthetic", "state", 1, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			d := Deps{Now: func() int64 { return tc.now }}
			c := oidc.Config{PublicOrigin: "http://127.0.0.1:5174", ClientSecret: tc.secret}
			r := httptest.NewRequest("POST", "/", nil)
			cookieName := name
			if tc.state != "state" {
				cookieName = attemptCookie(c.PublicOrigin, tc.state).Name
			}
			r.AddCookie(&http.Cookie{Name: cookieName, Value: tc.value})
			w := httptest.NewRecorder()
			a, err := d.takeTransaction(w, r, c, tc.state)
			if err != nil || (a != nil) != tc.valid || a != nil && *a != (signInAttempt{oidc.Attempt{State: "state", Nonce: "nonce", CodeVerifier: "verifier"}, "/dashboard/search?q=query#replies"}) {
				t.Fatalf("attempt=%+v err=%v", a, err)
			}
			cookies := w.Result().Cookies()
			if len(cookies) != 1 || cookies[0].Name != cookieName || cookies[0].MaxAge != -1 || cookies[0].Secure || cookies[0].Value != "" {
				t.Fatalf("deletion %v", cookies)
			}
		})
	}
}
