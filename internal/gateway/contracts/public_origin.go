package contracts

import (
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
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

func NormalizePublicOrigin(raw string) string {
	return strings.TrimSuffix(j.Trim(raw), "/")
}

func ParsePublicOrigin(raw string) (string, SignInURLError) {
	u, issue := parsePublicOrigin(raw)
	if issue != "" {
		return "", issue
	}
	return u.Origin(), ""
}

func parsePublicOrigin(raw string) (*weburl.URL, SignInURLError) {
	origin := NormalizePublicOrigin(raw)
	u, issue := ParseSignInURL(origin)
	if issue != "" {
		return nil, issue
	}
	if origin != u.Origin() {
		return nil, SignInURLOriginOnly
	}
	return u, ""
}
