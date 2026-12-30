package host

import (
	"testing"

	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

func TestPipelineNullishHandoff(t *testing.T) {
	ctx := t.Context()
	r := testRealm(t)
	for _, tc := range []struct{ name, body string }{
		{"next", `
 const pass=defineStep({name:"pass",execute:(_,s)=>s.next()});
 const forward=defineStep({name:"forward",execute:(r,s)=>s.next(r)});
 const out=await run(pass,forward,end(r=>({missing:r===undefined})));
 if(!out.missing)throw Error("next() changed its argument")
`},
		{"terminal", `
 for(const value of [undefined,null]){
  if(await run(end(async()=>value))!==value)throw Error("terminal result changed")
 }
`},
		{"step", `
 for(const value of [undefined,null]){
  const pass=defineStep({name:"pass",execute:(r,s)=>s.next(r)});
  const change=defineStep({name:"change",async execute(r,s){await s.next(r);return value}});
  if(await run(pass,change,end(()=>({})))!==value)throw Error("step result changed")
 }
`},
		{"failure", `
 const pass=defineStep({name:"pass",execute:(_,s)=>s.next()});
 const cause=Error("downstream");
 const caught=await run(pass,end(()=>{throw cause})).then(()=>{throw Error("expected rejection")},e=>e);
 if(caught!==cause)throw Error("lost downstream error: "+caught)
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fn, err := r.run(ctx, "evaluate", `(h=>{
 const {defineStep,defineTerminal,compose,compile,defineSpace}=h("@floway-dev/pipeline");
 const graph=(...stages)=>compile(compose({name:"p",spaces:[defineSpace()],request:{},response:{},stages}));
 const end=execute=>defineTerminal({name:"end",response:{},execute});
 return graph(end(async(_,scope)=>{
  async function run(...stages){
   const call=scope.run(graph(...stages),{},{});
   try{return await call}finally{scope.cancel(call)}
  }
`+tc.body+`
  return {}
 }))
})`)
			if err != nil {
				t.Fatal(err)
			}
			graph, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport)
			if err != nil {
				t.Fatal(err)
			}
			h := p.NewHost(ctx, p.HostOptions{Assertions: p.AssertNever})
			call := h.Run(graph.(*p.Compiled), p.Record{}, nil)
			if _, err := call.Wait(); err != nil {
				t.Error(err)
			}
			if err := h.Cancel(call); err != nil {
				t.Error(err)
			}
			if err := h.Close(); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestPipelineHostBoundaries(t *testing.T) {
	ctx := t.Context()
	r := testRealm(t)
	for _, tc := range []struct{ name, body string }{
		{"secret", `
 const value={},handle=secret(value);
 if(!Object.isFrozen(handle)||Reflect.set(handle,"extra",1)||Object.keys(handle).length)throw Error("secret handle is mutable");
 if(!isSecret(handle)||unwrapSecret(handle)!==value||Object.isFrozen(value)||String(handle)!=="[REDACTED]")throw Error("secret value changed")
`},
		{"close", `
 const source=new AbortController(),gate=Promise.withResolvers(),errors=[];
 const host=createHostScope({signal:source.signal,onBackgroundError:e=>errors.push(e)});
 let finished=false;
 const reader=host.open(createStream(host,async function*(producer){
  yield ok(1);
  await gate.promise;
  producer.signal.throwIfAborted();
  finished=true
 }));
 await reader.next();
 reader.discard();
 host.close();
 gate.resolve();
 await host.drainBackground();
 if(errors.length)throw errors[0];
 if(!finished)throw Error("producer did not finish")
`},
		{"externalAbortAfterClose", `
 const source=new AbortController(),gate=Promise.withResolvers(),errors=[];
 const host=createHostScope({signal:source.signal,onBackgroundError:e=>errors.push(e)});
 const reason={},graph=compile(compose({name:"p",spaces:[defineSpace()],request:{},response:{},stages:[
  defineTerminal({name:"wait",response:{},async execute(_,s){
   await gate.promise;
   s.signal.throwIfAborted();
   return {}
  }})
 ]}));
 let finished=false;
 const reader=host.open(createStream(host,async function*(producer){
  const call=producer.run(graph,{},{});
  yield ok(1);
  try{await call}finally{producer.cancel(call)}
  if(producer.signal!==source.signal||producer.signal.reason!==reason)throw Error("lost external signal");
  finished=true
 }));
 await reader.next();
 reader.discard();
 host.close();
 source.abort(reason);
 gate.resolve();
 await host.drainBackground();
 if(errors.length)throw errors[0];
 if(!finished)throw Error("producer did not finish")
`},
		{"assertions", `
 const host=createHostScope();
 const end=defineTerminal({name:"end",response:{},execute:()=>null});
 const pass=defineStep({name:"pass",execute:(_,s)=>s.next()});
 for(const [stages,context] of [[[end],'terminal "end" response'],[[pass,end],'stage "pass" next()']]){
  const graph=compile(compose({name:"p",spaces:[defineSpace()],request:{},response:{},stages}));
  const call=host.run(graph,{},{});
  try{
   const caught=await call.then(()=>{throw Error("expected rejection")},e=>e);
   if(caught.message!=="Expected plain object at "+context)throw Error("unexpected result: "+caught)
  }finally{host.cancel(call)}
 }
 host.close()
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fn, err := r.run(ctx, "evaluate", `(async h=>{
 const {createHostScope,createStream,ok,secret,isSecret,unwrapSecret,defineStep,defineTerminal,compose,compile,defineSpace}=h("@floway-dev/pipeline");
`+tc.body+`})`)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport); err != nil {
				t.Fatal(err)
			}
		})
	}
}
