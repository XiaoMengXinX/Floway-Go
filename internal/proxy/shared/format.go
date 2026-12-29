package shared

import (
	"errors"
	"strconv"
	"strings"
)

// FormatURI returns the URI of config. For every valid configuration,
// [ParseURI] is its inverse. It fails for text that is not well-formed Unicode.
func FormatURI(config Config) (string, error) {
	switch config := config.(type) {
	case *HTTP:
		return formatHTTP(config)
	case *SOCKS5:
		return formatSOCKS5(config)
	case *Shadowsocks:
		return formatShadowsocks(config)
	case *Shadowsocks2022:
		return formatShadowsocks2022(config)
	case *Trojan:
		return formatTrojan(config)
	case *VLESSTCP:
		return formatVLESSTCP(config)
	case *VLESSWebSocket:
		return formatVLESSWebSocket(config)
	case *REALITY:
		return formatREALITY(config)
	}
	return "", errors.New("unknown ProxyConfig kind: " + config.Kind())
}

func formatHTTP(config *HTTP) (string, error) {
	scheme := "http"
	if config.TLS {
		scheme = "https"
	}
	return formatParts(scheme, config.Username, config.Password, config.Server, "")
}

func formatSOCKS5(config *SOCKS5) (string, error) {
	return formatParts("socks5", config.Username, config.Password, config.Server, "")
}

func formatShadowsocks(config *Shadowsocks) (string, error) {
	userinfo := EncodeBase64URL(UTF8Bytes(config.Method + ":" + config.Password))
	return formatParts("ss", &userinfo, nil, config.Server, "")
}

func formatShadowsocks2022(config *Shadowsocks2022) (string, error) {
	return formatParts("ss", &config.Method, &config.PasswordBase64, config.Server, "")
}

func formatTrojan(config *Trojan) (string, error) {
	var allowInsecure *string
	if config.AllowInsecure != nil {
		value := "0"
		if *config.AllowInsecure {
			value = "1"
		}
		allowInsecure = &value
	}
	return formatParts("trojan", &config.Password, nil, config.Server, formatQuery(
		param{"sni", config.SNI}, param{"allowInsecure", allowInsecure},
	))
}

func formatVLESSTCP(config *VLESSTCP) (string, error) {
	return formatParts("vless", &config.UUID, nil, config.Server, formatQuery(
		param{"type", new("tcp")}, param{"security", new("tls")},
	))
}

func formatVLESSWebSocket(config *VLESSWebSocket) (string, error) {
	return formatParts("vless", &config.UUID, nil, config.Server, formatQuery(
		param{"type", new("ws")}, param{"security", new("tls")}, param{"host", config.WSHost}, param{"path", &config.Path},
	))
}

func formatREALITY(config *REALITY) (string, error) {
	return formatParts("vless", &config.UUID, nil, config.Server, formatQuery(
		param{"type", new("tcp")}, param{"security", new("reality")},
		param{"pbk", &config.PublicKey}, param{"sni", &config.ServerName}, param{"sid", config.ShortID},
	))
}

func formatParts(scheme string, username, password *string, server Server, query string) (string, error) {
	authority, err := formatAuthority(scheme, username, password, server)
	if err != nil {
		return "", err
	}
	fragment, err := formatFragment(server)
	if err != nil {
		return "", err
	}
	return authority + query + fragment, nil
}

// formatAuthority leaves out a password that has no user name.
func formatAuthority(scheme string, username, password *string, server Server) (string, error) {
	var userinfo string
	if username != nil && *username != "" {
		encoded, err := encodeComponent(*username)
		if err != nil {
			return "", err
		}
		userinfo = encoded
		if password != nil && *password != "" {
			if encoded, err = encodeComponent(*password); err != nil {
				return "", err
			}
			userinfo += ":" + encoded
		}
		userinfo += "@"
	}
	return scheme + "://" + userinfo + server.Host + ":" + strconv.Itoa(server.Port), nil
}

func formatFragment(server Server) (string, error) {
	if server.Name == "" || server.Name == server.defaultName() {
		return "", nil
	}
	encoded, err := encodeComponent(server.Name)
	if err != nil {
		return "", err
	}
	return "#" + encoded, nil
}

type param struct {
	name  string
	value *string // nil if absent
}

func formatQuery(params ...param) string {
	var pairs []string
	for _, p := range params {
		if p.value != nil {
			pairs = append(pairs, encodeForm(p.name)+"="+encodeForm(*p.value))
		}
	}
	if len(pairs) == 0 {
		return ""
	}
	return "?" + strings.Join(pairs, "&")
}
