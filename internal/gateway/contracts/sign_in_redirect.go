package contracts

import (
	"net/url"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

const (
	ReturnToParam    = "return_to"
	MaxReturnToBytes = 2048
)

var returnToBase, _ = weburl.Parse("http://floway.invalid")

// ParseReturnTo admits only local dashboard destinations. Validate the browser's
// normalized URL, not only its raw prefix.
func ParseReturnTo(raw string) string {
	if raw == "" || jsonx.Trim(raw) != raw ||
		!strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, "/\\") ||
		strings.ContainsFunc(raw, func(c rune) bool { return c <= 31 || c == 127 }) {
		return ""
	}
	parsed, err := returnToBase.Resolve(raw)
	if err != nil || parsed.Origin() != returnToBase.Origin() {
		return ""
	}
	pathname := parsed.Pathname()
	if pathname != "/dashboard" && !strings.HasPrefix(pathname, "/dashboard/") {
		return ""
	}
	dest := pathname + parsed.Search() + parsed.Hash()
	if len(dest) > MaxReturnToBytes {
		return ""
	}
	return dest
}

func SignInPath(returnTo, ssoError string) string {
	formEscape := func(v string) string {
		return strings.NewReplacer("%2A", "*", "~", "%7E").Replace(url.QueryEscape(v))
	}
	var params []string
	if ssoError != "" {
		params = append(params, "sso_error="+formEscape(ssoError))
	}
	if dst := ParseReturnTo(returnTo); dst != "" {
		params = append(params, ReturnToParam+"="+formEscape(dst))
	}
	if len(params) == 0 {
		return "/"
	}
	return "/?" + strings.Join(params, "&")
}
