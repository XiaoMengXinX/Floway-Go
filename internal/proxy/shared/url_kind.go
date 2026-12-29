package shared

import (
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

// KindLabel returns a label for the protocol of a proxy URI, for display. It
// needs less of the URI to be valid than [ParseURI].
func KindLabel(uri string) string {
	u, err := weburl.Parse(uri)
	if err != nil {
		return "PROXY"
	}
	switch scheme := strings.TrimSuffix(u.Protocol(), ":"); scheme {
	case "ss":
		if strings.HasPrefix(u.Username(), "2022-blake3-") {
			return "SS-2022"
		}
		return "SS"
	case "vless":
		params := parseQuery(u.Search())
		switch {
		case params["security"] == "reality":
			return "REALITY"
		case params["type"] == "ws":
			return "VLESS-WS"
		}
		return "VLESS"
	default:
		return strings.ToUpper(scheme)
	}
}
