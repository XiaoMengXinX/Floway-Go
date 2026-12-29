// Package proxytest converts between proxy configurations and the form they have
// in golden vectors. It is imported by tests only.
package proxytest

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// Unknown is a configuration of a kind that no package knows.
type Unknown struct {
	shared.Server
	Name string
}

func (u *Unknown) Kind() string { return u.Name }

// Config converts an object of a vector.
func Config(object *jsonx.Object) shared.Config {
	text := func(key string) string {
		value, _ := object.String(key)
		return value
	}
	optional := func(key string) *string {
		if value, ok := object.String(key); ok {
			return &value
		}
		return nil
	}
	flag := func(key string) *bool {
		if value, ok := object.Field(key).(bool); ok {
			return &value
		}
		return nil
	}
	port, _ := jsonx.ReadSafeInteger(object.Field("port"))
	server := shared.Server{Name: text("name"), Host: text("host"), Port: int(port)}
	switch kind := text("kind"); kind {
	case "http":
		return &shared.HTTP{Server: server, TLS: *flag("tls"), Username: optional("username"), Password: optional("password")}
	case "socks5":
		return &shared.SOCKS5{Server: server, Username: optional("username"), Password: optional("password")}
	case "ss":
		return &shared.Shadowsocks{Server: server, Method: text("method"), Password: text("password")}
	case "ss2022":
		return &shared.Shadowsocks2022{Server: server, Method: text("method"), PasswordBase64: text("passwordBase64")}
	case "trojan":
		return &shared.Trojan{Server: server, Password: text("password"), SNI: optional("sni"), AllowInsecure: flag("allowInsecure")}
	case "vless-tcp":
		return &shared.VLESSTCP{Server: server, UUID: text("uuid")}
	case "vless-ws":
		return &shared.VLESSWebSocket{Server: server, UUID: text("uuid"), Path: text("path"), WSHost: optional("wsHost")}
	case "reality":
		return &shared.REALITY{
			Server: server, UUID: text("uuid"), PublicKey: text("publicKey"), ServerName: text("serverName"), ShortID: optional("shortId"),
		}
	default:
		return &Unknown{Server: server, Name: kind}
	}
}

// Object is the inverse of [Config]. The order of members is not significant.
func Object(config shared.Config) *jsonx.Object {
	server := config.Address()
	object := jsonx.NewObject(
		jsonx.M("kind", config.Kind()), jsonx.M("host", server.Host), jsonx.M("port", jsonx.Int(int64(server.Port))), jsonx.M("name", server.Name),
	)
	set := func(key string, value *string) {
		if value != nil {
			object.Set(key, *value)
		}
	}
	switch config := config.(type) {
	case *shared.HTTP:
		object.Set("tls", config.TLS)
		set("username", config.Username)
		set("password", config.Password)
	case *shared.SOCKS5:
		set("username", config.Username)
		set("password", config.Password)
	case *shared.Shadowsocks:
		object.Set("method", config.Method)
		object.Set("password", config.Password)
	case *shared.Shadowsocks2022:
		object.Set("method", config.Method)
		object.Set("passwordBase64", config.PasswordBase64)
	case *shared.Trojan:
		object.Set("password", config.Password)
		set("sni", config.SNI)
		if config.AllowInsecure != nil {
			object.Set("allowInsecure", *config.AllowInsecure)
		}
	case *shared.VLESSTCP:
		object.Set("uuid", config.UUID)
	case *shared.VLESSWebSocket:
		object.Set("uuid", config.UUID)
		object.Set("path", config.Path)
		set("wsHost", config.WSHost)
	case *shared.REALITY:
		object.Set("uuid", config.UUID)
		object.Set("publicKey", config.PublicKey)
		object.Set("serverName", config.ServerName)
		set("shortId", config.ShortID)
	default:
		panic(fmt.Sprintf("no vector form for %T", config))
	}
	return object
}

// nodeCodes are the codes that Node.js gives to errors of these messages.
var nodeCodes = map[string]string{
	"Invalid URL": "ERR_INVALID_URL",
	"The encoded data was not valid for encoding utf-8": "ERR_ENCODING_INVALID_ENCODED_DATA",
}

// WithCodes returns err with the code of Node.js added to its direct cause, if
// that has one.
func WithCodes(err error) error {
	uriError, ok := err.(*shared.URIError)
	if !ok || uriError.Cause == nil {
		return err
	}
	code, ok := nodeCodes[uriError.Cause.Error()]
	if !ok {
		return err
	}
	return &shared.URIError{Message: uriError.Message, Cause: testvec.WithErrorFields(uriError.Cause, jsonx.M("code", code))}
}
