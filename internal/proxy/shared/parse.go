package shared

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

var (
	shadowsocksMethods     = []string{"aes-128-gcm", "aes-256-gcm", "chacha20-ietf-poly1305"}
	shadowsocks2022Methods = []string{"2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305"}
)

// ParseURI parses a proxy URI. Failures are a *[URIError], whose message may
// contain the URI including its credentials.
func ParseURI(uri string) (Config, error) {
	u, err := weburl.Parse(uri)
	if err != nil {
		return nil, newURIError("malformed proxy URI: "+uri, err)
	}
	port, err := resolvePort(u, uri)
	if err != nil {
		return nil, err
	}
	server := Server{Host: u.Hostname(), Port: port}
	if server.Name, err = decodeField(strings.TrimPrefix(u.Hash(), "#"), "fragment"); err != nil {
		return nil, err
	}
	if server.Name == "" {
		server.Name = server.defaultName()
	}
	switch scheme := strings.TrimSuffix(u.Protocol(), ":"); scheme {
	case "http", "https":
		return parseHTTP(u, server, scheme == "https")
	case "socks5":
		return parseSOCKS5(u, server)
	case "ss":
		return parseShadowsocks(u, server)
	case "trojan":
		return parseTrojan(u, server)
	case "vless":
		return parseVLESS(u, server)
	default:
		return nil, newURIError("unknown scheme: "+scheme, nil)
	}
}

func (s Server) defaultName() string { return s.Host + ":" + strconv.Itoa(s.Port) }

func decodeField(text, field string) (string, error) {
	decoded, err := decodeComponent(text)
	if err != nil {
		return "", newURIError("malformed percent-encoding in "+field, err)
	}
	return decoded, nil
}

func resolvePort(u *weburl.URL, uri string) (int, error) {
	raw := rawPort(u, uri)
	if raw == "" {
		return 0, newURIError("port required: "+uri, nil)
	}
	port, err := strconv.ParseUint(raw, 10, 16)
	if err != nil || port == 0 {
		return 0, newURIError("port out of range (1..65535): "+uri, nil)
	}
	return int(port), nil
}

// rawPort returns the port in digits, or "" if there is none.
func rawPort(u *weburl.URL, uri string) string {
	if port := u.Port(); port != "" {
		return port
	}
	if port := explicitAuthorityPort(uri); port != "" {
		return port
	}
	if u.Protocol() == "https:" {
		return "443"
	}
	return ""
}

var decimalPort = regexp.MustCompile(`^[0-9]+$`)

// explicitAuthorityPort finds the port that was written in uri, even if it is
// the default of the scheme, which a parsed URL does not tell. It returns "" if
// there is none.
func explicitAuthorityPort(uri string) string {
	_, authority, ok := strings.Cut(uri, "://")
	if !ok {
		return ""
	}
	for _, delimiter := range []string{"/", "?", "#"} {
		authority, _, _ = strings.Cut(authority, delimiter)
	}
	authority = authority[strings.LastIndexByte(authority, '@')+1:]
	if strings.HasPrefix(authority, "[") {
		_, authority, _ = strings.Cut(authority, "]")
	}
	_, port, _ := strings.Cut(authority, ":")
	if !decimalPort.MatchString(port) {
		return ""
	}
	return port
}

func parseHTTP(u *weburl.URL, server Server, tls bool) (Config, error) {
	username, password, err := parseCredentials(u, "http")
	if err != nil {
		return nil, err
	}
	return &HTTP{Server: server, TLS: tls, Username: username, Password: password}, nil
}

func parseSOCKS5(u *weburl.URL, server Server) (Config, error) {
	username, password, err := parseCredentials(u, "socks5")
	if err != nil {
		return nil, err
	}
	return &SOCKS5{Server: server, Username: username, Password: password}, nil
}

func parseCredentials(u *weburl.URL, scheme string) (username, password *string, err error) {
	if username, err = decodeOptional(u.Username(), scheme+" username"); err != nil {
		return nil, nil, err
	}
	if password, err = decodeOptional(u.Password(), scheme+" password"); err != nil {
		return nil, nil, err
	}
	return username, password, nil
}

func decodeOptional(text, field string) (*string, error) {
	if text == "" {
		return nil, nil
	}
	decoded, err := decodeField(text, field)
	if err != nil {
		return nil, err
	}
	return &decoded, nil
}

func parseShadowsocks(u *weburl.URL, server Server) (Config, error) {
	userinfo, err := decodeField(u.Username(), "ss userinfo")
	if err != nil {
		return nil, err
	}
	if slices.Contains(shadowsocks2022Methods, userinfo) {
		key, err := decodeField(u.Password(), "ss-2022 password")
		if err != nil {
			return nil, err
		}
		return &Shadowsocks2022{Server: server, Method: userinfo, PasswordBase64: key}, nil
	}
	raw, err := DecodeBase64URL(userinfo)
	var credentials string
	if err == nil {
		credentials, err = jsonx.DecodeUTF8(raw)
	}
	if err != nil {
		return nil, newURIError("malformed ss userinfo (invalid base64)", err)
	}
	method, password, ok := strings.Cut(strings.TrimPrefix(credentials, "\uFEFF"), ":")
	if !ok {
		return nil, newURIError("malformed ss userinfo: "+userinfo, nil)
	}
	if !slices.Contains(shadowsocksMethods, method) {
		return nil, newURIError("unknown ss method: "+method, nil)
	}
	return &Shadowsocks{Server: server, Method: method, Password: password}, nil
}

func parseTrojan(u *weburl.URL, server Server) (Config, error) {
	password, err := decodeField(u.Username(), "trojan password")
	if err != nil {
		return nil, err
	}
	config := &Trojan{Server: server, Password: password}
	params := parseQuery(u.Search())
	config.SNI = params.nonEmpty("sni")
	if value, ok := params["allowInsecure"]; ok {
		allow := value == "1"
		config.AllowInsecure = &allow
	}
	return config, nil
}

func parseVLESS(u *weburl.URL, server Server) (Config, error) {
	uuid, err := decodeField(u.Username(), "vless uuid")
	if err != nil {
		return nil, err
	}
	params := parseQuery(u.Search())
	transport, security := params.or("type", "tcp"), params.or("security", "tls")
	switch {
	case transport == "tcp" && security == "reality":
		return parseREALITY(params, server, uuid)
	case transport == "tcp" && security == "tls":
		return &VLESSTCP{Server: server, UUID: uuid}, nil
	case transport == "ws" && security == "tls":
		return &VLESSWebSocket{Server: server, UUID: uuid, Path: params.or("path", "/"), WSHost: params.nonEmpty("host")}, nil
	}
	return nil, newURIError("unsupported vless transport: type="+transport+", security="+security, nil)
}

func parseREALITY(params query, server Server, uuid string) (Config, error) {
	for _, required := range []string{"pbk", "sni"} {
		if params[required] == "" {
			return nil, newURIError("reality requires "+required, nil)
		}
	}
	return &REALITY{
		Server: server, UUID: uuid, PublicKey: params["pbk"], ServerName: params["sni"], ShortID: params.nonEmpty("sid"),
	}, nil
}

func (q query) or(name, fallback string) string {
	if value, ok := q[name]; ok {
		return value
	}
	return fallback
}

// nonEmpty returns nil for a parameter that is absent or empty.
func (q query) nonEmpty(name string) *string {
	if value := q[name]; value != "" {
		return &value
	}
	return nil
}
