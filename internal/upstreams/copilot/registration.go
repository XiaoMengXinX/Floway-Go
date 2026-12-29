package copilot

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var Registration = &core.Registration{
	Kind: "copilot", CatalogMode: shared.RemoteCatalog, DefaultOptions: DefaultOptions,
	Pipelines: Pipelines, GetModels: GetModels, RunScheduledTask: RunScheduledTask,
}
