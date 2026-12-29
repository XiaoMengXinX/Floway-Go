package app

import (
	azure "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/azure/controlplane"
	chatgpt "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/controlplane"
	claudecode "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode/controlplane"
	copilot "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/copilot/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	custom "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom/controlplane"
	kimicode "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/kimicode/controlplane"
	ollama "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/ollama/controlplane"
	vertex "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/vertex/controlplane"
)

var BuiltinUpstreamRegistrations = []*cp.Registration{
	copilot.Registration,
	custom.Registration,
	azure.Registration,
	vertex.Registration,
	chatgpt.Registration,
	claudecode.Registration,
	kimicode.Registration,
	ollama.Registration,
}

func init() {
	for _, reg := range BuiltinUpstreamRegistrations {
		if err := core.Registry.RegisterBuiltin(reg.Runtime); err != nil {
			panic(err)
		}
	}
}
