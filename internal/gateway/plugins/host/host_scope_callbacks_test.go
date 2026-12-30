package host

import "testing"

func TestHostScopeCallbacks(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ name, body string }{
		{"registration", `
 const seen=[];
 let task;
 const host=createHostScope({
  signal,
  onLog:e=>seen.push([e.stage,e.message,e.fields.key].join(":")),
  waitUntil:p=>{task=p;seen.push("registered")}
 });
 await run(host,s=>{
  s.log.info("ready",{key:secret("value")});
  s.detach(()=>seen.push("worker"))
 });
 const before=seen.join();
 await host.drainBackground();
 host.close();
 check(before==="stage:ready:[REDACTED],registered,worker"&&seen.join()===before,before+" / "+seen);
 check(task instanceof Promise&&await task===undefined,"task")
`},
		{"refusal", `
 let ran=false,error,drain;
 const wait=Error("wait");
 const host=createHostScope({signal,waitUntil(){throw wait}});
 try{await run(host,s=>s.detach(()=>{ran=true}))}catch(e){error=e}
 try{await host.drainBackground()}catch(e){drain=e}
 host.close();
 check(error===wait&&!ran&&!drain,"run="+error+" worker="+ran+" drain="+drain)
`},
		{"cleanup", `
 const tasks=[];
 const host=createHostScope({signal,waitUntil:p=>tasks.push(p)});
 const call=host.run(graph(()=>{}),{},{});
 host.cancel(call);
 check(tasks.length===1,"pending cancellation");
 host.discard(createStream(host,async function*(){},{async onDisposeUnopened(){}}));
 check(tasks.length===2,"async disposal");
 await call;
 host.close();
 await host.drainBackground();
 check(tasks.length===2&&(await Promise.all(tasks)).every(x=>x===undefined),"cleanup tasks")
`},
		{"close", `
 const host=createHostScope({signal,waitUntil(){}});
 let closed,failure,after,disposed=false;
 createStream(host,async function*(){},{onDisposeUnopened(){disposed=true}});
 try{closed=host.close()}catch(e){failure=e}
 const immediate=disposed;
 try{await host.run(graph(()=>{}),{},{})}catch(e){after=e}
 await closed?.catch(()=>{});
 check(failure?.message==="Host closed with unfulfilled resource custody"&&immediate,"close="+failure+" disposed="+immediate);
 check(after?.message==="Cannot call run on an exited or closed scope","run="+after);
 check(host.close()===undefined,"second close");
 await host.drainBackground()
`},
		{"background", `
 let task,reported;
 const work=Error("worker"),handler=Error("handler");
 const host=createHostScope({
  signal,
  waitUntil:p=>{task=p.catch(e=>e)},
  onBackgroundError(e,source){reported=[e,source];throw handler}
 });
 await run(host,s=>s.detach(()=>{throw work}));
 await host.drainBackground();
 host.close();
 check(reported[0]===work&&reported[1]==="detached-worker"&&await task===handler,"background error")
`},
		{"cancelledCallLog", `
 for(const error of [secret("synthetic"),Error("x")]){
  const logs=[];
  const host=createHostScope({signal,waitUntil(){},onLog:entry=>logs.push(entry)});
  const call=host.run(graph(()=>{throw error}),{},{});
  host.cancel(call);
  await call.catch(()=>{});
  await host.drainBackground();
  host.close();
  const expected=error instanceof Error?error:"[REDACTED]";
  check(logs.length===1&&logs[0].error===expected,"unexpected cancelled call log")
 }
`},
		{"cancelledCallError", `
 const failure=Error("x");
 let reported,source;
 const host=createHostScope({signal,waitUntil(){},onBackgroundError(e,s){reported=e;source=s}});
 const call=host.run(graph(()=>{throw failure}),{},{});
 host.cancel(call);
 const caught=await call.catch(e=>e);
 await host.drainBackground();
 host.close();
 check(caught===failure&&reported===failure&&source==="cancelled-call","cancelled-call "+source+" "+reported?.message)
`},
		{"discardedStreamError", `
 const failure=Error("x");
 let reported,source;
 const host=createHostScope({signal,waitUntil(){},onBackgroundError(e,s){reported=e;source=s}});
 const reader=host.open(createStream(host,async function*(){yield ok(1);throw failure}));
 await reader.next();
 reader.discard();
 await host.drainBackground();
 host.close();
 check(reported===failure&&source==="resource-dispose","resource-dispose "+source+" "+reported?.message)
`},
		{"console", `
 const host=createHostScope({signal,waitUntil(){}}),logs=[];
 const {warn,error}=console;
 try{
  console.warn=(...args)=>logs.push(args);
  console.error=(...args)=>logs.push(args);
  await run(host,s=>{
   s.log.warn("ready",{stage:"override"});
   s.detach(()=>{throw secret("value")})
  });
  await host.drainBackground()
 }finally{console.warn=warn;console.error=error;host.close()}
 check(JSON.stringify(logs)===JSON.stringify([["ready",{stage:"override"}],["Background detached worker failed","[REDACTED]",{stage:"pipeline:host"}]]),JSON.stringify(logs))
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			fn, err := r.run(ctx, "evaluate", `(async h=>{
 const {createHostScope,createStream,defineSpace,defineTerminal,compose,compile,secret,ok}=h("@floway-dev/pipeline");
 const signal=new AbortController().signal;
 const check=(v,m)=>{if(!v)throw Error(m)};
 const graph=f=>compile(compose({name:"p",spaces:[defineSpace()],request:{},response:{},stages:[
  defineTerminal({name:"stage",response:{},execute(_,s){f(s);return {}}})
 ]}));
 async function run(host,f){
  const call=host.run(graph(f),{},{});
  try{await call}finally{host.cancel(call)}
 }
`+tc.body+`})`)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport); err != nil {
				t.Fatal(err)
			}
		})
	}
}
