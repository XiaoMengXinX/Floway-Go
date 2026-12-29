package settings_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/settings"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	handlers := testvec.Handlers{"wire": func(c *testvec.Case) {
		src := c.Arg(0).(*j.Object)
		var dst *j.Object
		switch c.Field("symbol") {
		case "wireToRecord":
			dst = settings.WireToRecord(src, c.Arg(1).(*j.Object))
		case "recordToWire":
			dst = settings.RecordToWire(src)
		default:
			c.Fatal(c.Field("symbol"))
		}
		c.Check(dst, nil)
		if dst == src || dst.Field("targets") != src.Field("targets") {
			c.Error("expected new object sharing targets")
		}
	}}
	for _, file := range []string{"createAlias", "updateAlias", "listAliases", "deleteAlias", "getClientSettings", "putGlobalClientSettings", "putOwnClientSettings", "putSiteSettings", "singleSignOn", "getWebSearchConfigRoute", "putWebSearchConfigRoute", "testWebSearchConfigRoute", "writeFailures"} {
		handlers[file] = func(c *testvec.Case) {
			s := cptest.New(c)
			if kind, ok := c.Raw.String("runtimeKind"); ok {
				platform.InitRuntimeKind(platform.RuntimeKind(kind))
				c.Cleanup(func() { platform.InitRuntimeKind(platform.RuntimeNode) })
			}
			settings.Register(s.Mux, settings.Deps{Repo: s.Repo, Now: s.Now, UUID: s.UUID, Fetch: s.Fetch})
			s.Run(c)
		}
	}
	testvec.RunWith(t, testvec.Options{Markers: cptest.Markers}, handlers)
}
