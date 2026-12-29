package decision

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/completions/routetest"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestVectors(t *testing.T) {
	routes := map[string]common.GatewayHTTPRoute{
		"typesafeSystemOne": TypesafeSystemOneRoute,
		"openAiDecisions":   OpenAIDecisionsRoute,
		"geminiDecisions":   GeminiDecisionsRoute,
	}
	scenario := routetest.Suite{Op: core.Decision, Routes: routes}.Scenario(t)
	handlers := testvec.Handlers{"scenario-decision": scenario, "errors": errorVector}
	for name := range routes {
		handlers["scenario-shared-"+name] = scenario
	}
	testvec.RunWith(t, routetest.Options, handlers)
}

func errorVector(c *testvec.Case) {
	source := wire.Protocol(testvec.Arg[string](c, 0))
	routetest.CheckErrorVector(c, func() any {
		switch c.Raw.Field("symbol") {
		case "decisionErrorBody":
			extra, _ := c.Arg(3).(*jsonx.Object)
			return DecisionErrorBody(source, testvec.IntArg(c, 1), testvec.Arg[string](c, 2), extra)
		case "decisionGatewayError":
			return DecisionGatewayError(source, testvec.IntArg(c, 1), testvec.Arg[string](c, 2), nil)
		case "decisionUnsupportedUpstreamError":
			return DecisionUnsupportedUpstreamError(source)(testvec.Arg[string](c, 1))
		case "decisionWrapNonJsonError":
			return DecisionWrapNonJSONError(source)(testvec.Arg[string](c, 1), testvec.IntArg(c, 2))
		case "renderDecisionHostError":
			render := RenderDecisionHostError(source)
			return routetest.HostErrorValue(render, testvec.Arg[*jsonx.Object](c, 1))
		default:
			c.Fatal("unknown error vector")
			return nil
		}
	})
}
