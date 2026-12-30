package host

import "testing"

func TestPipelineScopeOptions(t *testing.T) {
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(async h=>{
 const {createHostScope,defineStep,defineBranch,defineTerminal,dynamic,defineSpace,compose,compile,service,createStream,ok}=h("@floway-dev/pipeline");
 const assert=(v,msg)=>{if(!v)throw new Error(msg)};
 const space=defineSpace(),pipeline=(name,...stages)=>compose({name,spaces:[space],request:{},response:{},stages});
 for(const [services,msg] of [[null,"Invalid services marker"],[[],"Invalid services marker"],[{other:undefined},"Unknown key"],[{provides:true},"Invalid services.provides marker"]]){
  let reason;
  try{defineStep({name:"invalid",services})}catch(e){reason=e.message}
  assert(reason?.includes(msg)&&reason.includes("invalid"),"declaration "+reason)
 }
 const failures=[],host=createHostScope({onBackgroundError:e=>failures.push(e)});
 try{
  const reason={id:1},shared={},root={level:"root",shared};
  let childSignal,leafSignal,workerRan=false,disposed=false;
  const leaf=pipeline("target",defineTerminal({response:{},name:"end",services:service(),execute(r,s){
   assert(s.services.shared===shared&&s.services.level==="leaf","leaf services");
   leafSignal=s.signal;
   assert(leafSignal.reason===reason,"pre-aborted reason");
   return {}
  }}));
  for(const dyn of [false,true]){
   const controller=new AbortController();
   const branch=defineBranch({name:"route",services:{provides:service()},to:dyn?dynamic({}):{end:{}},execute(r,s){
    childSignal=s.signal;
    assert(!childSignal.aborted&&s.services.level==="child","child options");
    return s.to.end(r,{signal:AbortSignal.abort(reason),services:{level:"leaf"}})
   }}).to({end:leaf});
   const graph=compile(pipeline("outer",defineStep({name:"edit",shortCircuit:{},services:{needs:service(),provides:service()},async execute(r,s){
    assert(s.signal.reason===reason,"run reason");
    const call=s.next(r,{signal:controller.signal,services:{level:"child"}});
    const output=await call;
    assert(s.services===root&&root.level==="root","parent services");
    s.cancel(call);
    assert(childSignal.aborted&&!controller.signal.aborted,"explicit cancellation");
    return output
   }}),branch));
   const call=host.run(graph,{},root,{signal:AbortSignal.abort(reason)});
   try{await call}finally{host.cancel(call)}
  }
  const guarded=compile(pipeline("guarded",defineStep({name:"reader",services:service(),shortCircuit:{},execute(r,s){
   let error;
   try{s.next(r,{services:{}})}catch(e){error=e}
   assert(error?.message.includes("cannot override services without declaring services.provides"),"empty override");
   return {}
  }}),leaf));
  const rejected=host.run(guarded,{},root);
  try{await rejected}finally{host.cancel(rejected)}
  const unused=new AbortController().signal,removed=Promise.withResolvers();
  const remove=unused.removeEventListener.bind(unused);
  unused.removeEventListener=(...args)=>{remove(...args);removed.resolve()};
  const release=host.run(compile(pipeline("release",defineStep({name:"forward",execute(r,s){
   return s.next(r,{signal:unused})
  }}),defineTerminal({name:"ignore",response:{},execute(){return {}}}))),{},root);
  try{await release;await removed.promise}finally{host.cancel(release)}
  const live=new AbortController();
  let observed;
  const pending=host.run(compile(pipeline("live",defineTerminal({name:"observe",response:{},execute(r,s){
   observed=s.signal;return {}
  }}))),{},root,{signal:live.signal});
  try{
   await pending;
   live.abort(reason);
   assert(observed.reason===reason,"late signal propagation")
  }finally{host.cancel(pending)}
  const nested=compile(pipeline("nested",defineTerminal({response:{},name:"nested-end",execute(r,s){
   assert(s.services.level==="nested","explicit run services");return {}
  }})));
  const graph=compile(pipeline("worker",defineTerminal({response:{},name:"owner",execute(r,s){
   const stream=createStream(s,async function*(){yield ok(42)});
   const call=s.run(nested,{},{level:"nested"});
   s.detach(async(services,log,w)=>{
    assert(services===root&&log===s.log&&Object.keys(w).sort().join()==="cancel,discard,open","worker scope");
    await call;w.cancel(call);
    for await(const v of w.open(stream))workerRan=v.value===42
   },{moveCalls:[call],moveResources:[stream]});
   const input=createStream(s,async function*(){yield ok(7)});
   s.discard(createStream(s,()=>{throw new Error("opened")},{moveResources:[input],async onDisposeUnopened(w){
    for await(const v of w.open(input))disposed=v.value===7
   }}));
   return {}
  }})));
  const call=host.run(graph,{},root);
  try{await call}finally{host.cancel(call)}
  await host.drainBackground();
  if(failures.length)throw failures[0];
  assert(workerRan&&disposed,"background work")
 }finally{await host.close()}
})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport); err != nil {
		t.Fatal(err)
	}
}
