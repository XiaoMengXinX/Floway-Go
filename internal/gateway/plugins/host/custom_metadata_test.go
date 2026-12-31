package host

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom"
)

func TestCustomMetadataRequirements(t *testing.T) {
	ctx := t.Context()
	const owner = "metadata-hook"
	if _, err := core.Registry.SetPluginOverlay(owner, []*core.Registration{custom.Registration}); err != nil {
		t.Fatal(err)
	}
	defer core.Registry.ClearPluginOverlay(owner)
	r := testRealm(t)
	module, err := ServerImport("@floway-dev/upstream")
	if err != nil {
		t.Fatal(err)
	}
	result, err := r.run(ctx, "inspect", module, `({upstreamRegistry})=>{
 const reg=upstreamRegistry.get("custom")
 const get=config=>reg.modelRefreshPluginRequirements({kind:"custom",config})
 return [get({metadataProviders:["one","two"]}),get({metadataProviders:["one"],modelsFetch:{enabled:false}})===undefined]
 }`)
	if err != nil || !jsonx.Equal(result, jsonx.NewArray(object("customModelMetadata", jsonx.NewArray("one", "two")), true)) {
		t.Fatal(result, err)
	}
	fn, err := r.run(ctx, "evaluate", `(function(record){return {customModelMetadata:[this.kind,record.config.name]}})`)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := Registration(object("kind", "hook", "runtime", object("kind", "hook", "modelRefreshPluginRequirements", &Function{fn.(*Reference)})))
	if err != nil {
		t.Fatal(err)
	}
	req, err := reg.Runtime.ModelRefreshPluginRequirements(&shared.UpstreamRecord{Kind: "hook", Config: object("name", "two")})
	if err != nil || len(req["customModelMetadata"]) != 2 || req["customModelMetadata"][0] != "hook" || req["customModelMetadata"][1] != "two" {
		t.Fatal(req, err)
	}
}
