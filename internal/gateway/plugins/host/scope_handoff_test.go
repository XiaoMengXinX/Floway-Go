package host

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestPipelineNativeNullishHandoff(t *testing.T) {
	ctx := t.Context()
	r := testRealm(t)
	for _, tc := range []struct {
		name   string
		mode   p.AssertionMode
		stages string
	}{
		{"next", p.AssertNever, `
  defineStep({name:"pass",execute:(_,s)=>s.next()}),
  defineTerminal({name:"end",response:{},execute:r=>({observed:r===undefined})})
`},
		{"terminal", p.AssertNever, `
  defineStep({name:"pass",async execute(r,s){return {observed:(await s.next(r))===null}}}),
  defineTerminal({name:"end",response:{},execute:()=>null})
`},
		{"assertions", p.AssertAlways, `defineTerminal({name:"end",response:{},execute:()=>null})`},
	} {
		fn, err := r.run(ctx, "evaluate", `(h=>{
 const {compile,compose,defineSpace,defineStep,defineTerminal}=h("@floway-dev/pipeline");
 return compile(compose({name:"p",spaces:[defineSpace()],request:{},response:{},stages:[`+tc.stages+`]}))
})`)
		if err != nil {
			t.Fatal(err)
		}
		graph, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport)
		if err != nil {
			t.Fatal(err)
		}
		for _, services := range []any{&core.UpstreamServices{}, nil, jsonx.NewObject()} {
			h := p.NewHost(ctx, p.HostOptions{Assertions: tc.mode})
			call := h.Run(graph.(*p.Compiled), p.Record{}, services)
			out, err := call.Wait()
			if tc.mode == p.AssertAlways {
				const want = `Expected plain object at terminal "end" response`
				if err == nil || err.Error() != want {
					t.Errorf("%s with %T: got %v, want %s", tc.name, services, err, want)
				}
			} else if observed, _ := out.Get("observed"); err != nil || observed != true {
				t.Errorf("%s with %T: observed=%v, err=%v", tc.name, services, observed, err)
			}
			if err := h.Cancel(call); err != nil {
				t.Fatal(err)
			}
			if err := h.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestPipelineClosePendingRuns(t *testing.T) {
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(async h=>{
 const {createHostScope,compile,compose,defineSpace,defineTerminal}=h("@floway-dev/pipeline");
 const scheduled=[];
 const host=createHostScope({waitUntil(){scheduled.push(signals.filter(s=>s.aborted).length)}}),ready=Promise.withResolvers(),gate=Promise.withResolvers();
 const signals=[],resumed=[],aborts=[];
 const graph=compile(compose({name:"p",spaces:[defineSpace()],request:{},response:{},stages:[
  defineTerminal({name:"wait",response:{},async execute(_,s){
   const signal=s.signal;
   signal.onabort=()=>aborts.push(signal.reason.name);
   signals.push(signal);
   if(signals.length===2)ready.resolve();
   await gate.promise;
   resumed.push(signal.aborted);
   return {}
  }})
 ]}));
 const calls=[host.run(graph,{},{}),host.run(graph,{},{})];
 await ready.promise;
 let message;
 try{host.close()}catch(e){message=e.message}
 const closed=signals.map(s=>s.aborted);
 if(scheduled.join()!=="1,2")throw Error("waitUntil saw "+scheduled);
 gate.resolve();
 await Promise.all(calls);
 await host.drainBackground();
 if(message!=="Host closed with 2 uncancelled run(s)")throw Error("close: "+message);
 if(host.signal.aborted||aborts.join()!=="AbortError,AbortError")throw Error("abort events: "+aborts);
 if(closed.join()!=="true,true"||resumed.join()!=="true,true")throw Error("closed="+closed+" resumed="+resumed)
})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport); err != nil {
		t.Fatal(err)
	}
}
