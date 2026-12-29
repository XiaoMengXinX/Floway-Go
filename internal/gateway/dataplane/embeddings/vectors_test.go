package embeddings

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/completions/routetest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestVectors(t *testing.T) {
	scenario := routetest.Suite{Op: core.OpenAIEmbeddings, Routes: map[string]common.GatewayHTTPRoute{"openaiEmbeddings": OpenAIEmbeddingsRoute}}.Scenario(t)
	testvec.RunWith(t, routetest.Options, testvec.Handlers{"scenario-openaiEmbeddings": scenario, "scenario-shared": scenario})
}
