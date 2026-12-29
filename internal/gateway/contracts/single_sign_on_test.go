package contracts_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
)

func TestSignInURL(t *testing.T) {
	for _, tc := range []struct {
		raw, href string
		issue     contracts.SignInURLError
	}{
		{"\ufeff https://EXAMPLE.test:443/a/ ", "https://example.test/a/", ""},
		{"http://LOCALHOST:88", "http://localhost:88/", ""},
		{"http://127.1", "http://127.0.0.1/", ""},
		{"http://[::1]:99", "http://[::1]:99/", ""},
		{"http://127.0.0.2", "", "https-required"},
		{"ftp://localhost", "", "https-required"},
		{"/relative", "", "invalid"},
	} {
		u, issue := contracts.ParseSignInURL(tc.raw)
		if issue != tc.issue || (u == nil) != (tc.href == "") || u != nil && u.String() != tc.href {
			t.Errorf("%q: got %v, %q", tc.raw, u, issue)
		}
	}
}

func TestPublicOriginAndScopes(t *testing.T) {
	for _, raw := range []string{"https://EXAMPLE.test", "https://example.test:443", "https://example.test//", "https://a@example.test", "https://example.test?", "https://example.test#x"} {
		if origin, issue := contracts.ParseSingleSignOnPublicOrigin(raw); origin != "" || issue != "origin-only" {
			t.Errorf("%q: got %q, %q", raw, origin, issue)
		}
	}
	if origin, issue := contracts.ParseSingleSignOnPublicOrigin(" https://example.test/ "); origin != "https://example.test" || issue != "" {
		t.Errorf("got %q, %q", origin, issue)
	}
	if !contracts.HasOpenIDScope("email\ufeffopenid\u00a0profile") || contracts.HasOpenIDScope("OpenID xopenid openid-extra") {
		t.Error("unexpected scope tokenization")
	}
}
