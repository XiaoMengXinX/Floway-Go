package host

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestPipelineBridge(t *testing.T) {
	const listenForAbort = `
 const reason={};
 const child=defineTerminal({name:"listen",response:{},async execute(_,s){
  const signal=s.signal;
  check(!signal.aborted,"child missed abort before registration");
  await new Promise(resolve=>signal.addEventListener("abort",resolve,{once:true}));
  check(signal.aborted&&signal.reason===reason,"lost child abort reason");
  return {}
 }});
`
	const alreadyAborted = `
 const reason={};
 const child=defineTerminal({name:"aborted",response:{},execute(_,s){
  check(s.signal.aborted&&s.signal.reason===reason,"child started with stale signal");
  return {}
 }});
`
	ctx := t.Context()
	r := testRealm(t)
	for _, tc := range []struct{ name, body string }{
		{"carry", `
 const graph=terminal(["v"],(_,s)=>{
  const stream=createStream(s,async function*(){yield ok(1);yield ok(2)});
  return {v:carryResources(ok(stream),stream)}
 });
 const {v}=await run(graph),out=[];
 for await(const item of host.open(v.value))out.push(item.value);
 check(out.join()==="1,2","carried stream")
`},
		{"operation", `
 const {operationOk}=h("@floway-dev/upstream");
 const {response}=await run(terminal(["response"],(_,s)=>
  ({response:operationOk({status:200,headers:[]},createStream(s,async function*(){}))})));
 check((await host.open(response.value.body).next()).done,"operation stream")
`},
		{"undeclared", `
 const graph=terminal(["v"],(_,s)=>{
  const stream=createStream(s,async function*(){});
  return {v:{...carryResources(ok(stream),stream)}}
 });
 const reason=await failure(run(graph));
 check(reason.message==='Undeclared resource discovered inside value at key "v"',reason)
`},
		{"serviceTypes", `
 const seen=[];
 const p=compile(compose({name:"services",spaces:[defineSpace()],request:{a:required},response:{},stages:[
  defineTerminal({name:"read",request:{a:required()},response:{},execute(r){seen.push(r.a.x);return {}}})
 ]}));
 for(const services of [new class Services{},[],null]){
  call=host.run(p,{a:{x:1}},services);
  await call;
  host.cancel(call);call=undefined
 }
 check(JSON.stringify(seen)==="[1,1,1]","class,array,null a.x="+seen)
`},
		{"fields", `
 const response=ok("hi"),action={a:1};
 const out=await run(terminal(["response","action"],()=>({response,action})));
 check(out.response===response&&out.action===action,JSON.stringify(out))
`},
		{"handoff", `
 const value={get late(){throw Error("late")}},fn=()=>value;
 const p=compile(graph({fn:required,n:required,v:required},
  defineStep({name:"pass",execute:(r,s)=>s.next(r)}),
  defineTerminal({name:"inner",response:{fn:required(),n:required(),v:required()},execute(){
   return {fn,n:1n,v:value}
  }})));
 const out=await run(p);
 check(out.fn===fn&&out.n===1n&&out.v===value,"handoff")
`},
		{"getter", `
 const v={get late(){throw Error("late")}};
 check((await run(terminal(["v"],()=>({v})))).v===v,"getter holder")
`},
		{"throw", `
 const x={x:5};
 check(await failure(run(terminal([],()=>{throw x})))===x,"thrown identity")
`},
		{"cause", `
 const x=new RangeError("primary",{cause:{get late(){throw new TypeError("secondary")}}});
 const caught=await failure(run(terminal([],()=>{throw x})));
 check(caught===x,caught)
`},
		{"bigint", `
 check(await failure(run(terminal([],()=>{throw 1n})))===1n,"thrown bigint")
`},
		{"panic", `
 const x=Error("first"),reader=host.open(createStream(host,async function*(){throw x}));
 check(await failure(reader.next())===x,"initial failure");
 const second=await failure(reader.next());
 check(second.message==="Stream has already panicked"&&second.cause===x,"panic cause")
`},
		{"structural", `
 const reader=host.open(createStream(host,async function*(){yield {ok:true,value:undefined};yield {...ok(2)};yield {ok:false}}));
 check((await reader.next()).value.value===undefined,"explicit undefined");
 check((await reader.next()).value.value===2,"copied ok");
 check((await failure(reader.next())).message==="Stream must yield Result values created with ok() or err()","missing error")
`},
		{"identity", `
 const value={},item=ok(value),bytes=Buffer.from("x");
 const reader=host.open(createStream(host,async function*(){yield item;yield ok(bytes);yield ok(1n)}));
 const first=(await reader.next()).value;
 check(first===item&&first.value===value,"result identity");
 check((await reader.next()).value.value===bytes,"buffer");
 check((await reader.next()).value.value===1n,"bigint");
 check((await reader.next()).done,"eof")
`},
		{"error", `
 const x={code:503,message:"busy",retry:true},item=err(x);
 const reader=host.open(createStream(host,async function*(){yield item}));
 const out=(await reader.next()).value;
 check(out.error===x&&out===item,"error identity")
`},
		{"transform", `
 const item=ok({}),source=createStream(host,async function*(){yield item});
 let caught;
 const reader=host.open(transformStream(host,source,(v,c)=>{
  c.emit(v);c.end();
  try{c.emit(9)}catch(e){caught=e}
 }));
 check((await reader.next()).value===item,"transform identity");
 check(caught?.message==="Cannot emit after stream transform has ended",caught);
 check((await reader.next()).done,"end")
`},
		{"asyncTransform", `
 const source=createStream(host,async function*(){yield ok(1)});
 const reader=host.open(transformStream(host,source,async(v,c)=>{await 0;c.emit(10)}));
 check((await reader.next()).done,"late emit")
`},
		{"dispose", `
 const seen=[];
 host.discard(createStream(host,async function*(){},{onDisposeUnopened(s){
  seen.push(typeof s.run,s.signal instanceof AbortSignal)
 }}));
 check(seen.join()==="function,true","dispose "+seen)
`},
		{"cancel", `
 const seen=[];
 await run(terminal(["v"],(_,s)=>{
  const source=createStream(s,async function*(){},{onDisposeUnopened(){seen.push("inner")}});
  return {v:createStream(s,async function*(){},{moveResources:[source],onDisposeUnopened(child){
   seen.push(child.signal.aborted?"aborted":"live")
  }})}
 }));
 host.cancel(call);call=undefined;
 check(seen.join()==="aborted,inner","cancel "+seen)
`},
		{"cancelDispose", `
 const seen=[];
 for(const asyncHook of [false,true]){
  await run(terminal(["v"],(_,s)=>{
   const signal=s.signal;
   signal.addEventListener("abort",()=>seen.push("abort"));
   const dispose=()=>{seen.push("dispose:"+signal.aborted)};
   return {v:createStream(s,async function*(){},{onDisposeUnopened:asyncHook?async()=>dispose():dispose})}
  }));
  host.cancel(call);call=undefined
 }
 check(seen.join()==="abort,dispose:true,abort,dispose:true","sync,async "+seen)
`},
		{"abort", `
 let signal;
 await run(terminal([],(_,s)=>{signal=s.signal;return {}}));
 controller.abort("X");
 check(signal.aborted&&signal.reason==="X","abort")
`},
		{"abortBeforeRun", `
 const reason={};
 controller.abort(reason);
 await run(terminal([],(_,s)=>{
  check(s.signal.aborted&&s.signal.reason===reason,"missing initial abort");
  return {}
 }))
`},
		{"abortAfterRun", `
 const reason={};
 const pending=run(terminal([],async(_,s)=>{
  const signal=s.signal;
  check(!signal.aborted,"abort delivered before listener registration");
  await new Promise(resolve=>signal.addEventListener("abort",resolve,{once:true}));
  check(signal.aborted&&signal.reason===reason,"lost abort reason");
  return {}
 }));
 controller.abort(reason);
 await pending
`},
		{"abortAfterNestedRun", listenForAbort + `
 const nested=compile(graph({},child));
 const pending=run(terminal([],async(_,s)=>{
  const inner=s.run(nested,{},{});
  try{return await inner}finally{s.cancel(inner)}
 }));
 controller.abort(reason);
 await pending
`},
		{"cancelAfterNestedRun", `
 const seen=[];
 const nested=terminal([],(_,s)=>{
  const signal=s.signal;
  seen.push(signal.aborted);
  signal.addEventListener("abort",()=>seen.push(signal.aborted));
  return {}
 });
 const pending=run(terminal([],async(_,s)=>{
  const inner=s.run(nested,{},{});
  try{return await inner}finally{s.cancel(inner)}
 }));
 host.cancel(call);call=undefined;
 await pending;
 check(seen.join()==="false,true","child signal "+seen)
`},
		{"abortAfterRunNext", listenForAbort + `
 const pass=defineStep({name:"pass",execute:(r,s)=>s.next(r)});
 const pending=run(compile(graph({},pass,child)));
 controller.abort(reason);
 await pending
`},
		{"abortAfterRunTo", listenForAbort + `
 const pass=defineStep({name:"pass",execute:(r,s)=>s.next(r)});
 const route=defineBranch({name:"route",to:{end:{}},execute:(r,s)=>s.to.end(r)})
  .to({end:graph({},pass,child)});
 const pending=run(compile(graph({},route)));
 controller.abort(reason);
 await pending
`},
		{"abortBeforeRunNext", alreadyAborted + `
 const pass=defineStep({name:"pass",execute:(r,s)=>s.next(r)});
 controller.abort(reason);
 await run(compile(graph({},pass,child)))
`},
		{"abortBeforeNext", alreadyAborted + `
 const pass=defineStep({name:"pass",execute(r,s){
  controller.abort(reason);
  return s.next(r)
 }});
 await run(compile(graph({},pass,child)))
`},
		{"abortBeforeToAfterAwait", alreadyAborted + `
 const route=defineBranch({name:"route",to:{end:{}},async execute(r,s){
  await 0;
  return s.to.end(r)
 }}).to({end:graph({},child)});
 const pending=run(compile(graph({},route)));
 controller.abort(reason);
 await pending
`},
		{"abortExplicitNextSignal", alreadyAborted + `
 const pass=defineStep({name:"pass",execute:(r,s)=>s.next(r,{signal:AbortSignal.abort(reason)})});
 const pending=run(compile(graph({},pass,child)));
 controller.abort("parent");
 await pending
`},
		{"abortBeforeFirstRead", `
 await run(terminal([],(_,s)=>{
  controller.abort("stop");
  check(s.signal.aborted&&s.signal.reason==="stop","stale first read");
  return {}
 }))
`},
		{"abortBeforeResume", `
 const ready=Promise.withResolvers(),resume=Promise.withResolvers();
 const pending=run(terminal([],async(_,s)=>{
  ready.resolve();
  await resume.promise;
  check(s.signal.aborted&&s.signal.reason==="stop","stale first read");
  return {}
 }));
 await ready.promise;
 controller.abort("stop");
 resume.resolve();
 await pending
`},
		{"branch", `
 const late=Error("late");
 const branch=defineBranch({name:"b",to:{a:{}}});
 const bound=branch.to({a:()=>{throw late}});
 let caught;
 try{compile(graph({},bound))}catch(e){caught=e}
 check(caught===late,"compile error");
 let n=0;
 const leaf=graph({},defineTerminal({name:"leaf",response:{},execute:()=>({})}));
 const target=defineBranch({name:"d",to:dynamic({})}).to(()=>{n++;return {a:()=>{n++;return leaf}}});
 const root=graph({},target);
 check(n===0,"early factory");compile(root);compile(root);check(n===4,"per compile")
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fn, err := r.run(ctx, "evaluate", `(async h=>{
 const {createHostScope,defineTerminal,defineStep,defineBranch,defineSpace,compose,compile,required,dynamic,createStream,transformStream,carryResources,ok,err}=h("@floway-dev/pipeline");
 const check=(v,m)=>{if(!v)throw Error(String(m))};
 const failure=p=>p.then(()=>{throw Error("expected rejection")},e=>e);
 const graph=(response,...stages)=>compose({name:"p",spaces:[defineSpace()],request:{},response,stages});
 const terminal=(keys,execute)=>compile(graph(Object.fromEntries(keys.map(k=>[k,required])),
  defineTerminal({name:"t",response:Object.fromEntries(keys.map(k=>[k,required()])),execute})));
 const controller=new AbortController(),host=createHostScope({signal:controller.signal,waitUntil(){}});
 let call;
 const run=p=>call=host.run(p,{},{});
 try{`+tc.body+`}
 finally{if(call)host.cancel(call);await host.close();await host.drainBackground()}
})`)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPipelineNativeFields(t *testing.T) {
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(h=>{
 const {compose,compile,defineSpace,defineTerminal,required,ok}=h("@floway-dev/pipeline");
 return compile(compose({name:"native",spaces:[defineSpace()],request:{},response:{response:required,action:required},stages:[
  defineTerminal({name:"end",response:{response:required(),action:required()},execute(){
   return {response:ok({head:{status:201,headers:[]},body:"hi"}),action:"compact"}
  }})
 ]}))
})`)
	if err != nil {
		t.Fatal(err)
	}
	graph, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport)
	if err != nil {
		t.Fatal(err)
	}
	for _, services := range []any{nil, &core.UpstreamServices{}} {
		h := p.NewHost(ctx, p.HostOptions{})
		call := h.Run(graph.(*p.Compiled), p.Record{}, services)
		out, err := call.Wait()
		if err != nil {
			t.Fatal(err)
		}
		action, _ := out.Get("action")
		response, _ := out.Get("response")
		if services == nil {
			if _, ok := response.(*jsonx.Object); !ok || action != "compact" {
				t.Errorf("ordinary fields = %T, %T", response, action)
			}
		} else if res := core.Response.Get(out); !res.OK() || res.Value.Head.Status != 201 || res.Value.Body != "hi" || action != core.ActionCompact {
			t.Errorf("gateway fields = %v, %v", res, action)
		}
		if err = h.Cancel(call); err != nil {
			t.Fatal(err)
		}
		if err = h.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
