package host

import "testing"

func TestPipelineRunAbortReason(t *testing.T) {
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(async h=>{
 const {createHostScope,defineSpace,defineTerminal,compose,compile}=h("@floway-dev/pipeline");
 for(const [reason,preAborted,root] of [[1n,false],[-9007199254740993n,true],[new RangeError("stop",{cause:1n}),false],[1n,true,true],[1n,false,true]]){
  const source=new AbortController(),ready=Promise.withResolvers();
  if(preAborted)source.abort(reason);
  const opts={signal:source.signal},host=createHostScope(root?opts:{});
  try{
   const graph=compile(compose({name:"abort",spaces:[defineSpace()],request:{},response:{},stages:[
    defineTerminal({name:"wait",response:{},async execute(_,s){
     const signal=s.signal;
     ready.resolve(signal);
     if(!signal.aborted)await new Promise(resolve=>signal.addEventListener("abort",resolve,{once:true}));
     signal.throwIfAborted()
    }})
   ]}));
   const call=host.run(graph,{},{},root?{}:opts);
   const rejected=call.catch(e=>e);
   try{
    const signal=await ready.promise;
    if(!preAborted)source.abort(reason);
    if(!signal.aborted||signal.reason!==reason)throw Error("stage lost abort reason");
    if(await rejected!==reason)throw Error("call lost thrown reason")
   }finally{host.cancel(call)}
  }finally{host.close();await host.drainBackground()}
 }
})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport); err != nil {
		t.Fatal(err)
	}
}
