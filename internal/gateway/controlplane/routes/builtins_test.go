package routes_test

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	azure "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/azure/controlplane"
	chatgpt "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/controlplane"
	claudecode "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode/controlplane"
	copilot "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/copilot/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	custom "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom/controlplane"
	kimi "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/kimicode/controlplane"
	ollama "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/ollama/controlplane"
	vertex "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/vertex/controlplane"
)

func registerBuiltins(c *testvec.Case, s *cptest.Scenario) {
	registrations := []*cp.Registration{
		copilot.Registration, custom.Registration, azure.Registration, vertex.Registration,
		chatgpt.Registration, claudecode.Registration, kimi.Registration, ollama.Registration,
	}
	registry, err := cp.NewRegistry(registrations...)
	if err != nil {
		c.Fatal(err)
	}
	s.Registry = registry
	runtimes := make([]*core.Registration, len(registrations))
	for i, reg := range registrations {
		runtimes[i] = reg.Runtime
	}
	if _, err := core.Registry.ReplaceAllBuiltinsForTesting(runtimes); err != nil {
		c.Fatal(err)
	}
}
