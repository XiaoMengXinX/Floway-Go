package completions

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/completions/routetest"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestVectors(t *testing.T) {
	scenario := routetest.Suite{Op: core.OpenAICompletions, Routes: map[string]common.GatewayHTTPRoute{"openaiCompletions": OpenAICompletionsRoute}}.Scenario(t)
	testvec.RunWith(t, routetest.Options, testvec.Handlers{
		"scenario-openaiCompletions": scenario, "scenario-shared": scenario,
		"tokenUsageFromOpenAICompletionsUsage": func(c *testvec.Case) {
			c.Check(TokenUsageFromOpenAICompletionsUsage(c.Arg(0), c.Arg(1), testvec.Arg[bool](c, 2), testvec.Arg[string](c, 3)))
		},
		"openaiCompletionsUsageOptions.createStreamAccumulator": func(c *testvec.Case) {
			ctx := testvec.Arg[*jsonx.Object](c, 0)
			model, _ := ctx.Object("model")
			id, _ := ctx.Object("identity")
			name, _ := id.String("model")
			upstream, _ := id.String("upstream")
			a, err := OpenAICompletionsUsageOptions.CreateStreamAccumulator(common.MeteringStreamUsageContext{Model: model, Identity: contracts.MeteredModelIdentity{Model: name, Upstream: upstream}})
			if err != nil {
				c.Fatal(err)
			}
			for _, event := range testvec.Arg[*jsonx.Array](c, 1).All() {
				if err := a.Observe(event); err != nil {
					c.Fatal(err)
				}
			}
			s := testvec.Arg[*jsonx.Object](c, 2)
			entries, err := a.Finish(common.StreamUsageCompletionStatus{CompletedNormally: s.Field("completedNormally") == true, Aborted: s.Field("aborted") == true, Panicked: s.Field("panicked") == true})
			out := jsonx.NewArray()
			for _, e := range entries {
				identity := jsonx.NewObject(jsonx.M("model", e.Identity.Model), jsonx.M("upstream", e.Identity.Upstream), jsonx.M("pricing", e.Identity.Pricing))
				out.Append(jsonx.NewObject(jsonx.M("identity", identity), jsonx.M("quantities", e.Quantities), jsonx.M("serviceTier", e.ServiceTier)))
			}
			c.Check(out, err)
		},
	})
}
