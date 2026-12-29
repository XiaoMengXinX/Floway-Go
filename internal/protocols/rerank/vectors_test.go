package rerank_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/rerank"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	t.Parallel()
	testvec.Run(t, testvec.Handlers{
		"RERANK_PROTOCOLS": func(c *testvec.Case) { c.Check(rerank.Protocols, nil) },
		"DEFAULT_RERANK_PATHS": func(c *testvec.Case) {
			paths := jsonx.NewObject()
			for protocol, path := range rerank.DefaultPaths {
				paths.Set(string(protocol), path)
			}
			c.Check(testvec.AnyOrder(paths), nil)
		},
	})
}
