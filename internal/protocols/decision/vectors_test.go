package decision_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	t.Parallel()
	testvec.Run(t, testvec.Handlers{
		"DECISION_PROTOCOLS": func(c *testvec.Case) { c.Check(decision.Protocols, nil) },
		"DEFAULT_DECISION_PATHS": func(c *testvec.Case) {
			paths := jsonx.NewObject()
			for protocol, path := range decision.DefaultPaths {
				paths.Set(string(protocol), path)
			}
			c.Check(testvec.AnyOrder(paths), nil)
		},
	})
}
