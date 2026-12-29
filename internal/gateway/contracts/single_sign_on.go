package contracts

import (
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

const (
	SingleSignOnProviderNameMaxLength = 64
	SingleSignOnSessionMaxHours       = 8760
)

type SignInURLError string

const (
	SignInURLInvalid       SignInURLError = "invalid"
	SignInURLHTTPSRequired SignInURLError = "https-required"
	SignInURLOriginOnly    SignInURLError = "origin-only"
)

func ParseSignInURL(raw string) (*weburl.URL, SignInURLError) {
	u, err := weburl.Parse(j.Trim(raw))
	if err != nil {
		return nil, SignInURLInvalid
	}
	switch u.Protocol() {
	case "https:":
		return u, ""
	case "http:":
		switch u.Hostname() {
		case "localhost", "127.0.0.1", "[::1]":
			return u, ""
		}
	}
	return nil, SignInURLHTTPSRequired
}

func NormalizeSingleSignOnOrigin(raw string) string {
	return strings.TrimSuffix(j.Trim(raw), "/")
}

func ParseSingleSignOnPublicOrigin(raw string) (string, SignInURLError) {
	origin := NormalizeSingleSignOnOrigin(raw)
	u, issue := ParseSignInURL(origin)
	if issue != "" {
		return "", issue
	}
	if origin != u.Origin() {
		return "", SignInURLOriginOnly
	}
	return origin, ""
}

func HasOpenIDScope(scopes string) bool {
	for scope := range strings.FieldsFuncSeq(scopes, j.IsSpace) {
		if scope == "openid" {
			return true
		}
	}
	return false
}
