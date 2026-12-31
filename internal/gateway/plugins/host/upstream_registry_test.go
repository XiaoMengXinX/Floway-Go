package host

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/vertex"
)

func TestRegistryCustomRuntime(t *testing.T) {
	const owner = "registry-custom-test"
	if _, err := core.Registry.SetPluginOverlay(owner, []*core.Registration{custom.Registration}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { core.Registry.ClearPluginOverlay(owner) })
	r := testRealm(t)
	module, err := ServerImport("@floway-dev/upstream")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := r.run(t.Context(), "inspect", module, `m=>Object.keys(m.upstreamRegistry.get("custom")).sort()`)
	want := jsonx.NewArray("catalogMode", "defaultOptions", "getModels", "kind", "optionDefaultsForRecord", "pipelines", "projectManualModels", "requiresNetworkForModels", "sameRemoteConnection")
	if err != nil || !jsonx.Equal(keys, want) {
		t.Fatalf("custom fields: %v, err %v", keys, err)
	}
	identity, err := r.run(t.Context(), "inspect", module, `m=>{
		const rt=m.upstreamRegistry.find("custom");
		return rt.optionDefaultsForRecord({kind:"custom"})===rt.defaultOptions
	}`)
	if err != nil || identity != true {
		t.Fatalf("default options identity: %v, err %v", identity, err)
	}
	const dir = "../../../upstreams/custom/testdata/vectors/"
	// These three methods expose the pinned epoch1 SDK contract, not the
	// current native option schema. Retain the original a142e50 expectations
	// independently rather than deriving them through the projection.
	const epoch1Dir = "testdata/epoch1-custom-options/"
	for method, file := range map[string]string{
		"optionDefaultsForRecord":  "customUpstreamRegistration.optionDefaultsForRecord",
		"requiresNetworkForModels": "customUpstreamRegistration.requiresNetworkForModels",
		"sameRemoteConnection":     "customUpstreamRegistration.sameRemoteConnection",
		"projectManualModels":      "projectCustomManualModels",
	} {
		t.Run(method, func(t *testing.T) {
			fn, err := r.run(t.Context(), "evaluate", `(m,key,args)=>m.upstreamRegistry.get("custom")[key](...args)`)
			if err != nil {
				t.Fatal(err)
			}
			fixtureDir := dir
			if method == "optionDefaultsForRecord" || method == "projectManualModels" {
				fixtureDir = epoch1Dir
			}
			testvec.RunFile(t, fixtureDir+file+".json", testvec.Options{}, func(c *testvec.Case) {
				v, err := CallSync(c.Context(), &Function{fn.(*Reference)}, nil, module, method, c.Args())
				c.Check(v, err)
			})
		})
	}
	fn, err := r.run(t.Context(), "evaluate", `async(m,record,manualModels,replies)=>{
		const requests=[];
		const fetcher=async(url,init)=>{
			requests.push({url,...init});
			const {status,headers,body}=replies.shift();
			const data=new TextEncoder().encode(typeof body==="string"?body:JSON.stringify(body));
			return new Response(data,{status,headers})
		};
		try {
			const result=await m.upstreamRegistry.get("custom").getModels(record,{manualModels,fetcher});
			return {result,requests}
		} catch(e){
			if(!(e instanceof m.UpstreamModelsUnavailableError))throw e;
			const {name,message,displayResponse,httpResponse}=e;
			return {error:{name,message,displayResponse,httpResponse},requests}
		}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	testvec.RunFile(t, epoch1Dir+"customUpstreamRegistration.getModels.json", testvec.Options{}, func(c *testvec.Case) {
		v, err := Call(c.Context(), &Function{fn.(*Reference)}, nil, module, c.Arg(0), c.Arg(1), c.Arg(2))
		if err != nil {
			c.Fatal(err)
		}
		c.Diff("response", c.Raw.ShallowCopyWithout("name", "symbol", "args"), v)
	})
}

func TestRegistryRuntimeReceivers(t *testing.T) {
	module, err := ServerImport("@floway-dev/upstream")
	if err != nil {
		t.Fatal(err)
	}
	owner := testRealm(t)
	t.Cleanup(func() { core.Registry.ClearPluginOverlay("runtime-receivers") })
	same, err := owner.run(t.Context(), "inspect", module, `({upstreamRegistry:registry})=>{
		const entry={kind:"runtime-receivers",defaultOptions:{},catalogMode:"remote",pipelines:{},
			optionDefaultsForRecord(){return this.defaultOptions},
			sameRemoteConnection(a,b){return this===entry&&a===b},
			async getModels(u,{repo}){return [{id:(await repo.upstreams.getById(u.id)).name}]},
			async runScheduledTask(u,{repo,fetcher}){
				const fetch=await fetcher(u);
				const result=await (await fetch("https://example.invalid/usage",{method:"GET"})).json();
				await repo.upstreams.saveState(u.id,(state,version)=>({value:state.value+version}));
				await repo.recordUpstreamMetric(u.id,"usage",{},result.value,123)
			}
		};
		registry.setPluginOverlay("runtime-receivers",[entry]);
		const rt=registry.get(entry.kind),row={};
		return rt===entry&&rt.optionDefaultsForRecord(row)===rt.defaultOptions&&rt.sameRemoteConnection(row,row)
	}`)
	if err != nil || same != true {
		t.Fatalf("runtime identity: %v, err %v", same, err)
	}

	consumer := testRealm(t)
	fn, err := consumer.run(t.Context(), "evaluate", `async({upstreamRegistry:registry})=>{
		const rt=registry.find("runtime-receivers");
		const u={kind:rt.kind,id:"row"},events=[];
		const repo={
			upstreams:{
				getById(id){return {...u,name:id+"-model",version:2}},
				saveState(id,mutate){events.push([id,mutate({value:5},2)])}
			},
			recordUpstreamMetric(...args){events.push(args)}
		};
		const models=await rt.getModels(u,{repo});
		await rt.runScheduledTask(u,{repo,async fetcher(row){
			events.push(row.id);
			return async(url,init)=>{events.push([url,init.method]);return Response.json({value:13})}
		}});
		return [models,events,"projectManualModels" in rt]
	}`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Call(t.Context(), &Function{fn.(*Reference)}, nil, module)
	if err != nil {
		t.Fatal(err)
	}
	events := jsonx.NewArray("row",
		jsonx.NewArray("https://example.invalid/usage", "GET"),
		jsonx.NewArray("row", object("value", num(7))),
		jsonx.NewArray("row", "usage", object(), num(13), num(123)))
	want := jsonx.NewArray(jsonx.NewArray(object("id", "row-model")), events, false)
	if diff := testvec.Diff(want, got); diff != "" {
		t.Error(diff)
	}
}

func TestRegistryVertexProjectionError(t *testing.T) {
	const owner = "registry-vertex-test"
	if _, err := core.Registry.SetPluginOverlay(owner, []*core.Registration{vertex.Registration}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { core.Registry.ClearPluginOverlay(owner) })
	module, err := ServerImport("@floway-dev/upstream")
	if err != nil {
		t.Fatal(err)
	}
	got, err := testRealm(t).run(t.Context(), "inspect", module, `m=>{
		const rt=m.upstreamRegistry.get("vertex");
		try{rt.getModels({kind:"custom"},{}).catch(()=>{})}catch(e){return e.message}
	}`)
	if err != nil || got != "Expected vertex upstream record, got custom" {
		t.Fatalf("synchronous projection error: %v, err %v", got, err)
	}
}
