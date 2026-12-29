package rerank

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/completions/routetest"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/rerank"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestVectors(t *testing.T) {
	routes := map[string]common.GatewayHTTPRoute{
		"cohereV1Rerank": CohereV1RerankRoute,
		"cohereV2Rerank": CohereV2RerankRoute,
		"jinaV1Rerank":   JinaV1RerankRoute,
		"voyageV1Rerank": VoyageV1RerankRoute,
	}
	scenario := routetest.Suite{Op: core.Rerank, Routes: routes}.Scenario(t)
	handlers := testvec.Handlers{"scenario-rerank": scenario, "errors": errorVector}
	for name := range routes {
		handlers["scenario-shared-"+name] = scenario
	}
	testvec.RunWith(t, routetest.Options, handlers)
}

func errorVector(c *testvec.Case) {
	source := wire.Protocol(testvec.Arg[string](c, 0))
	routetest.CheckErrorVector(c, func() any {
		switch c.Raw.Field("symbol") {
		case "rerankProtocolErrorBody":
			var extra *jsonx.Object
			if len(c.Args()) == 3 {
				extra, _ = c.Arg(2).(*jsonx.Object)
			}
			return RerankProtocolErrorBody(source, testvec.Arg[string](c, 1), extra)
		case "rerankGatewayError":
			return RerankGatewayError(source, testvec.IntArg(c, 1), testvec.Arg[string](c, 2))
		case "rerankUnsupportedUpstreamError":
			return RerankUnsupportedUpstreamError(source)(testvec.Arg[string](c, 1))
		case "rerankWrapNonJsonError":
			return RerankWrapNonJSONError(source)(testvec.Arg[string](c, 1), testvec.IntArg(c, 2))
		case "renderRerankHostError":
			render := RenderRerankHostError(source)
			return routetest.HostErrorValue(render, testvec.Arg[*jsonx.Object](c, 1))
		default:
			c.Fatal("unknown error vector")
			return nil
		}
	})
}
