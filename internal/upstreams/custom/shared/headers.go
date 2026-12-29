package shared

import (
	"regexp"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

var fieldName = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

const anthropicBeta = "anthropic-beta"

var transportNames = []string{
	"accept-encoding", "authorization", "cdn-loop", "connection",
	"content-encoding", "content-length", "content-type", "cookie",
	"expect", "forwarded", "host", "keep-alive",
	"proxy-authorization", "proxy-authenticate", "proxy-authentication-info", "proxy-connection",
	"te", "trailer", "transfer-encoding", "true-client-ip",
	"upgrade", "x-api-key", "x-client-ip",
	"x-floway-admin-key", "x-floway-session", "x-forwarded-for", "x-forwarded-host",
	"x-forwarded-proto", "x-goog-api-key", "x-openai-actor-authorization",
	"x-real-ip",
}

var transportPrefixes = []string{"cf-", "sec-websocket-", "x-forwarded-"}

func ParseIngressHeaderName(name string) (key, issue string) {
	key = strings.ToLower(strings.ReplaceAll(jsonx.Trim(name), "İ", "i\u0307"))
	return key, headerIssue(key)
}

// IngressHeaderNameIssue returns nil for a usable header.
func IngressHeaderNameIssue(name string) any {
	_, issue := ParseIngressHeaderName(name)
	if issue == "" {
		return nil
	}
	return issue
}

func headerIssue(name string) string {
	switch {
	case !fieldName.MatchString(name):
		return "invalid"
	case name == anthropicBeta:
		return "anthropic-messages-owned"
	case slices.Contains(transportNames, name):
		return "transport-owned"
	}
	for _, prefix := range transportPrefixes {
		if strings.HasPrefix(name, prefix) {
			return "transport-owned"
		}
	}
	return ""
}

func IsIngressHeaderValue(value string) bool {
	for _, r := range value {
		if r != '\t' && (r < 32 || r == 127 || r > 255) {
			return false
		}
	}
	return true
}
