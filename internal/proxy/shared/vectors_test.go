package shared_test

import (
	"reflect"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/proxytest"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	testvec.RunWith(t, testvec.Options{Parallel: true}, testvec.Handlers{
		"constants":            func(c *testvec.Case) { c.Check(shared.DefaultDialDeadlineMS, nil) },
		"utf8Bytes":            func(c *testvec.Case) { c.Check(shared.UTF8Bytes(testvec.Arg[string](c, 0)), nil) },
		"base64UrlEncodeBytes": func(c *testvec.Case) { c.Check(shared.EncodeBase64URL(testvec.Arg[[]byte](c, 0)), nil) },
		"base64DecodeBytes":    func(c *testvec.Case) { c.Check(shared.DecodeBase64(testvec.Arg[string](c, 0))) },
		"base64UrlDecodeBytes": func(c *testvec.Case) { c.Check(shared.DecodeBase64URL(testvec.Arg[string](c, 0))) },
		"kindFromUri":          func(c *testvec.Case) { c.Check(shared.KindLabel(testvec.Arg[string](c, 0)), nil) },
		"formatProxyUri": func(c *testvec.Case) {
			c.Check(shared.FormatURI(proxytest.Config(testvec.Arg[*jsonx.Object](c, 0))))
		},
		"parseProxyUri": func(c *testvec.Case) {
			config, err := shared.ParseURI(testvec.Arg[string](c, 0))
			if err != nil {
				c.Check(nil, proxytest.WithCodes(err))
				return
			}
			object := proxytest.Object(config)
			c.Check(testvec.AnyOrder(object), nil)
			if kind := config.Kind(); (kind == "http" || kind == "socks5") && object.Has("password") && !object.Has("username") {
				return // a password alone has no form in a URI
			}
			uri, err := shared.FormatURI(config)
			if err != nil {
				c.Fatal(err)
			}
			if again, err := shared.ParseURI(uri); !reflect.DeepEqual(again, config) {
				c.Errorf("%s parses to %+v (%v), want %+v", uri, again, err, config)
			}
		},
	})
}
