package host

import (
	"context"
	"testing"
	"time"
)

func TestWebStreamLifecycle(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ name, body string }{
		{"reentrantSize", `
 for(const started of [false,true])for(const action of ["close","release","abort","error"]){
  let controller,writer,cleanup;
  const writes=[],reason=new Error(action);
  const stream=new WritableStream({start(c){controller=c},write(v){writes.push(v)}},{size(){
   if(action==="close")cleanup=writer.close();
   if(action==="release")writer.releaseLock();
   if(action==="abort")cleanup=writer.abort(reason);
   if(action==="error"){controller.error(reason);throw new Error("size")}
   return 1
  }});
  writer=stream.getWriter();
  if(started)await turn();
  const error=await writer.write(1).catch(e=>e);
  if(action==="close"||action==="release"){
   const message=action==="close"?"WritableStream is closed":"Mismatched WritableStreams";
   check(error?.code==="ERR_INVALID_STATE"&&error.message==="Invalid state: "+message,action+": "+error)
  }else check(error===reason,"stored error: "+error);
  await cleanup;
  check(!writes.length,"unexpected write during "+action)
 }
 for(const queued of [true,false]){
  let ctrl;
  const src=new ReadableStream({start(c){ctrl=c}},{size(v){if(v===2)ctrl.close();return 1}});
  if(queued)ctrl.enqueue(1);
  ctrl.enqueue(2);
  check((await Array.fromAsync(src)).join()===(queued?"1,2":""),"close in readable size")
 }`},
		{"reentrantCleanup", `
 for(const action of ["abort","cancel","close"]){
  const calls=[],reason=new Error("abort"),other=new Error("cancel");
  let nested;
  const t=new TransformStream({
   cancel(e){calls.push(e);nested=e===other?w.abort(reason):r.cancel(other)},
   flush(){calls.push("flush");nested=r.cancel(other)}
  });
  const w=t.writable.getWriter(),r=t.readable.getReader();
  await turn();
  if(action==="cancel"){
   const cancel=r.cancel(other);
   await Promise.all([rejects(cancel,reason),rejects(nested,reason),rejects(w.closed,reason)])
  }else{
   await (action==="abort"?w.abort(reason):w.close());
   await nested
  }
  check(calls.length===1&&calls[0]===(action==="close"?"flush":action==="cancel"?other:reason),"cleanup: "+calls)
 }`},
		{"blockedAbortAndCancel", `
 for(const fails of [false,true]){
  const abort=new Error("abort"),cancel=new Error("cancel"),failure=new Error("cleanup");
  const t=new TransformStream({cancel(e){check(e===cancel,"cleanup reason");if(fails)throw failure}});
  const writer=t.writable.getWriter(),write=writer.write(1);
  await turn();
  const a=writer.abort(abort),c=t.readable.cancel(cancel);
  await Promise.all([rejects(write,abort),rejects(writer.closed,abort),fails?rejects(a,failure):a,fails?rejects(c,failure):c])
 }`},
		{"cancel", `
 for(const active of [false,true]){
  let reason;
  const src=new ReadableStream({pull(c){if(active)c.enqueue(Uint8Array.of(65))},cancel(e){reason=e}});
  const out=src.pipeThrough(new TextDecoderStream()).getReader();
  if(active)check((await out.read()).value==="A","decode");
  await out.cancel("bye");await turn();
  check(reason==="bye"&&!src.locked,"source cancel "+active+": "+reason)
 }`},
		{"cancelOnRead", `
 let reason,calls=0;
 const src=new ReadableStream({start(c){c.enqueue(1)},cancel(e){reason=e}});
 const reader=src.pipeThrough(new TransformStream({transform(v,c){calls++;c.enqueue(v)}})).getReader();
 await turn();
 const read=reader.read();
 await reader.cancel("bye");await turn();
 check((await read).done&&reason==="bye"&&calls===0,"cancel reason "+reason+", transform calls "+calls)`},
		{"cancelOnReadError", `
 const error=new Error("cancel");
 let calls=0;
 const t=new TransformStream({transform(){calls++},async cancel(){await turn();throw error}});
 const writer=t.writable.getWriter(),reader=t.readable.getReader();
 const write=writer.write(1);
 await turn();
 const read=reader.read();
 await rejects(reader.cancel("bye"),error);
 await rejects(write,error);await rejects(writer.closed,error);
 check((await read).done&&calls===0,"transform calls "+calls)`},
		{"controllerError", `
 const error=new Error("X");
 let reason;
 const src=new ReadableStream({start(c){c.enqueue(1)},cancel(e){reason=e}});
 const t=new TransformStream({transform(v,c){c.error(error)}});
 await rejects(src.pipeThrough(t).getReader().read(),error);
 await turn();
 check(reason===error&&!src.locked&&!t.writable.locked,"pipe cleanup");
 const direct=new TransformStream({transform(v,c){c.error(error)}});
 const writer=direct.writable.getWriter(),read=direct.readable.getReader().read();
 await writer.write(1);
 await rejects(read,error);await rejects(writer.closed,error);await rejects(writer.ready,error)`},
		{"transformNullStrategy", `
 for(const [writable,readable] of [[null,{}],[{},null]]){
  const t=new TransformStream({},writable,readable);
  const writer=t.writable.getWriter(),reader=t.readable.getReader();
  check(writer.desiredSize===1,"default writable capacity");
  const write=writer.write(42);
  check((await reader.read()).value===42,"transform value");
  await write;await writer.close();
  check((await reader.read()).done,"transform close")
 }`},
		{"backpressure", `
 const calls=[];
 const t=new TransformStream({transform(v,c){calls.push(v);c.enqueue(v)}});
 const writer=t.writable.getWriter();
 const writes=[1,2,3,4,5].map(v=>writer.write(v));
 await turn();check(calls.length===0,"transformed without demand: "+calls);
 const reader=t.readable.getReader();
 check((await reader.read()).value===1,"first");
 await turn();check(calls.join()==="1","one read: "+calls);
 await reader.cancel("bye");
 await writes[0];for(const p of writes.slice(1))await rejects(p,"bye");
 await rejects(writer.closed,"bye")`},
		{"abort", `
 const log=[];
 const t=new TransformStream({transform(v,c){log.push(v);c.enqueue(v)},cancel(e){log.push(e)}});
 const writer=t.writable.getWriter(),reader=t.readable.getReader();
 const write=writer.write(1);
 await turn();
 const abort=writer.abort("stop"),read=reader.read();
 await abort;await rejects(write,"stop");await rejects(read,"stop");
 check(log.join()==="stop","abort before demand: "+log);
 log.length=0;
 const both=new TransformStream({cancel(e){log.push(e)}});
 await Promise.all([both.readable.cancel("read"),both.writable.abort("write")]);
 check(log.join()==="read","cancel called twice: "+log)`},
		{"sizeError", `
 const e=new Error("size");
 const w=new WritableStream({},{size(){throw e}}).getWriter();
 await rejects(w.write(1),e);
 check(w.desiredSize===null,"size error left stream writable");
 await rejects(w.ready,e);await rejects(w.closed,e)`},
		{"pipe", `
 const t=new TransformStream();
 const done=ReadableStream.from([42]).pipeTo(t.writable);
 await turn();check(t.writable.locked,"pipe completed before read");
 const reader=t.readable.getReader();
 check((await reader.read()).value===42,"pipe value");
 await done;check(!t.writable.locked&&(await reader.read()).done,"pipe completion")`},
		{"ready", `
 const gate=Promise.withResolvers();
 const writer=new WritableStream({write(){return gate.promise}},new ByteLengthQueuingStrategy({highWaterMark:3})).getWriter();
 const first=writer.write(Uint8Array.of(1,2)),ready=writer.ready;
 await ready;check(writer.desiredSize===1,"available capacity");
 const second=writer.write(Uint8Array.of(3)),blocked=writer.ready;
 let resumed=false;blocked.then(()=>resumed=true);
 await turn();check(!resumed&&writer.desiredSize===0&&blocked!==ready,"queue full");
 gate.resolve();await blocked;check(resumed&&writer.desiredSize>0,"drained");
 await Promise.all([first,second,writer.close()])`},
		{"zeroCapacity", `
 for(const method of ["error","close"]){
  const e=new Error("closed");
  const s=new ReadableStream({start(c){c[method](e)}});
  const dest=new WritableStream({},{highWaterMark:0});
  const done=s.pipeTo(dest);
  if(method==="error")await rejects(done,e);else await done;
  check(!s.locked&&!dest.locked,"release at zero capacity")
 }`},
		{"typed", `
 let n=0;
 const s=new ReadableStream({type:"bytes",pull(c){
  const req=c.byobRequest;req.view[0]=++n;req.respond(1);
  if(n===2)c.close()
 }});
 const reader=s.getReader({mode:"byob"});
 const {value}=await reader.read(new Uint16Array(1));
 check(value instanceof Uint16Array&&new Uint8Array(value.buffer).join()==="1,2","typed partial read");
 const closed=new ReadableStream({type:"bytes",start(c){c.enqueue(Uint8Array.of(1));c.close()}});
 const error=await closed.getReader({mode:"byob"}).read(new Uint16Array(1)).catch(e=>e);
 check(error.message==="Invalid state: ReadableStream closed","incomplete element")`},
		{"byob", `
 for(const method of ["start","pull"]){
  const s=new ReadableStream({type:"bytes",[method](c){c.enqueue(Uint8Array.of(1,2,3,4,5));c.close()}});
  const r=s.getReader({mode:"byob"});
  for(const expected of ["1,2","3,4","5",""]){
   const view=new Uint8Array(new ArrayBuffer(4),1,2),{value,done}=await r.read(view);
   check(value.join()===expected&&done===!expected,method+" data: "+value);
   check(value.byteOffset===1&&value.buffer.byteLength===4&&view.buffer.byteLength===0,"view buffer")
  }
 }`},
		{"respond", `
 const s=new ReadableStream({type:"bytes",pull(c){const req=c.byobRequest;req.view[0]=7;req.respond(1);c.close()}});
 const {value}=await s.getReader({mode:"byob"}).read(new Uint8Array(4));
 check(value.join()==="7"&&value.buffer.byteLength===4,"respond buffer "+value.buffer.byteLength)`},
		{"releasePartial", `
 let ctrl;
 const s=new ReadableStream({type:"bytes",start(c){ctrl=c;c.enqueue(Uint8Array.of(7))}});
 const r=s.getReader({mode:"byob"}),pending=r.read(new Uint16Array(1));
 r.releaseLock();
 check(await pending.catch(e=>e instanceof TypeError)===true,"released read");
 ctrl.enqueue(Uint8Array.of(8));ctrl.close();
 const bytes=[];
 for await(const chunk of s)bytes.push(...chunk);
 check(bytes.join()==="7,8","bytes after release: "+bytes)`},
		{"releaseRequest", `
 let ctrl;
 const s=new ReadableStream({type:"bytes",start(c){ctrl=c}});
 const r=s.getReader({mode:"byob"}),pending=r.read(new Uint16Array(1));
 const req=ctrl.byobRequest;
 r.releaseLock();
 const read=s.getReader().read();
 check(req.view!==null&&ctrl.byobRequest===req,"lost BYOB request");
 req.view[0]=7;req.respond(1);ctrl.close();
 check(req.view===null&&(await read).value.join()==="7","released request data");
 check(await pending.catch(e=>e instanceof TypeError)===true,"released read")`},
		{"teeIdleError", `
 let ctrl,settled=false;
 const [a,b]=new ReadableStream({type:"bytes",start(c){ctrl=c}}).tee();
 const error=new Error("source");
 a.cancel().then(()=>settled=true);
 ctrl.error(error);await turn();
 check(settled,"branch cancel pending");
 await rejects(b.getReader().read(),error)`},
		{"teeBufferedError", `
 let ctrl;
 const [a,b]=new ReadableStream({start(c){ctrl=c;c.enqueue(1)}}).tee();
 const error=new Error("source");
 await turn();ctrl.error(error);await turn();
 for(const branch of [a,b])await rejects(branch.getReader().read(),error)`},
		{"teePartialRead", `
 const [a,b]=new ReadableStream({type:"bytes",start(c){c.enqueue(Uint8Array.of(1));c.close()}}).tee();
 const byob=a.getReader({mode:"byob"}),reader=b.getReader();
 const partial=byob.read(new Uint16Array(1)).catch(e=>e);
 const first=reader.read(),end=reader.read();
 const error=await partial;
 check(error instanceof TypeError&&error.code==="ERR_INVALID_STATE"&&error.message==="Invalid state: Partial read","partial read: "+error);
 await rejects(byob.closed,error);
 check((await first).value.join()==="1"&&(await end).done,"sibling byte and EOF");
 await reader.closed`},
		{"teeSwitchReader", `
 const [a,b]=new ReadableStream({type:"bytes",start(c){c.enqueue(Uint8Array.of(1,2));c.close()}}).tee();
 const byob=a.getReader({mode:"byob"}),reader=b.getReader();
 check((await byob.read(new Uint8Array(1))).value.join()==="1","BYOB pull");
 check((await reader.read()).value.join()==="1"&&(await reader.read()).value.join()==="2","default pull");
 check((await reader.read()).done,"tee close")`},
		{"tee", `
 const [a,b]=new ReadableStream({type:"bytes",start(c){c.enqueue(Uint8Array.of(1,2));c.close()}}).tee();
 (await a.getReader().read()).value[0]=9;
 const reader=b.getReader();
 check((await reader.read()).value[0]===1,"shared byte storage");
 reader.releaseLock();check((await b.getReader({mode:"byob"}).read(new Uint8Array(1))).done,"byte branch");
 const [x,y]=ReadableStream.from([{}]).tee();
 check((await x.getReader().read()).value===(await y.getReader().read()).value,"object identity")`},
		{"release", `
 for(const bytes of [false,true]){
  const s=new ReadableStream(bytes?{type:"bytes"}:{});
  const r=s.getReader(bytes?{mode:"byob"}:{}),read=()=>r.read(new Uint8Array(1));
  const pending=read(),closed=r.closed;
  r.releaseLock();
  for(const [p,msg] of [[pending,"Releasing reader"],[closed,"Reader released"],[r.closed,"Reader released"],[read(),"The reader is not attached to a stream"],[r.cancel(),"The reader is not attached to a stream"]]){
   const error=await p.catch(e=>e);
   check(error instanceof TypeError&&error.code==="ERR_INVALID_STATE"&&error.message==="Invalid state: "+msg,"release: "+error)
  }
 }`},
		{"break", `
 let cancelled=false;
 const s=new ReadableStream({start(c){c.enqueue(1)},cancel(){cancelled=true}});
 for await(const v of s){break}
 check(cancelled&&!s.locked,"iterator cleanup")`},
		{"errorReleasesSize", `
 const keep=[],refs=[];
 async function iteration(end){
  const bytes=new Uint8Array(32768);refs.push(new WeakRef(bytes));
  let controller;
  const stream=new ReadableStream({start(c){controller=c},pull(){if(end==="throwPull")throw Error("pull")}}, {size(){return bytes.byteLength}});
  if(end==="error")controller.error(Error("source"));
  else await stream.getReader().read().catch(()=>{});
  keep.push(stream);
 }
 for(const end of ["error","throwPull"]){
  for(let i=0;i<64;i++)await iteration(end);
 }
 for(let i=0;i<2;i++){for(let j=0;j<40000;j++){const a={};a.self=a}}
 check(refs.every(ref=>!ref.deref()),"size closures retained")`},
		{"gzip", `
 const stream=new CompressionStream("gzip"),writer=stream.writable.getWriter(),reader=stream.readable.getReader();
 let first;
 const read=reader.read().then(v=>first=v.value);
 await writer.write(new Uint8Array(2048));await turn();
 check(first?.length===10&&first[0]===31&&first[1]===139,"gzip header");
 await writer.close();await read;
 reader.releaseLock();
 const decoded=ReadableStream.from([first,...await Array.fromAsync(stream.readable)]).pipeThrough(new DecompressionStream("gzip"));
 const bytes=new Uint8Array(await new Response(decoded).arrayBuffer());
 check(bytes.length===2048&&bytes.every(v=>v===0),"gzip roundtrip")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			f, err := r.run(ctx, "evaluate", `(async()=>{
 const check=(ok,msg)=>{if(!ok)throw new Error(msg)};
 const rejects=async(p,e)=>check(await p.then(()=>false,v=>v===e),"rejection: "+e);
 const turn=()=>new Promise(resolve=>setTimeout(resolve,0));
`+tc.body+`})`)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Call(ctx, &Function{f.(*Reference)}, nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}
