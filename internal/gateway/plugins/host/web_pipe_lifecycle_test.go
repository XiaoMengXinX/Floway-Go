package host

import (
	"context"
	"testing"
	"time"
)

func TestWebPipeLifecycle(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ name, body string }{
		{"closingDestination", `
 for(const closed of [false,true])for(const highWaterMark of [0,3])for(const count of [1,3]){
  const gateClose=gate(),dst=new WritableStream({close(){return gateClose.promise}},{highWaterMark});
  const closing=dst.close();
  if(closed){gateClose.resolve();await closing}
  const src=new ReadableStream({start(c){for(let i=1;i<=count;i++)c.enqueue(i);c.close()}});
  const result=await src.pipeTo(dst,{preventCancel:true}).catch(e=>e);
  if(count===1&&highWaterMark)check(result===undefined,"source finished on first read");
  else check(result?.message==="Invalid state: Destination WritableStream is closed","pipe error: "+result);
  check(!src.locked&&!dst.locked,"released pipe locks");
  const rest=await Array.fromAsync(src);
  check(rest.join()===[1,2,3].slice(highWaterMark?1:0,count).join(),"remaining chunks: "+rest);
  gateClose.resolve();await closing
 }`},
		{"stopWhileErroring", `
 for(const signal of [true,false]){
  const ac=new AbortController(),write=gate(),started=gate();
  let controller,canceled;
  const src=new ReadableStream({start(c){controller=c;c.enqueue(1)},cancel(e){canceled=e}});
  const dst=new WritableStream({write(v,c){c.error(reason);started.resolve();return write.promise}});
  const pipe=src.pipeTo(dst,{signal:ac.signal,preventAbort:!signal});
  await started.promise;
  if(signal)ac.abort(other);else controller.error(other);
  await rejects(pipe,other);
  check(!src.locked&&!dst.locked&&canceled===(signal?other:undefined),"stop during erroring");
  write.resolve()
 }`},
		{"sizeDuringAbort", `
 let ctrl,calls=0;
 const pending=gate(),started=gate();
 const dst=new WritableStream({write(v,c){ctrl=c;started.resolve();return pending.promise}},{size(){return ++calls}});
 const w=dst.getWriter(),first=w.write(1);await started.promise;
 const abort=w.abort(reason);
 await rejects(w.write(2),reason);ctrl.error(other);await rejects(w.write(3),reason);
 check(calls===3,"size during pending abort");pending.resolve();await first;await abort`},
		{"sizeFailure", `
 const src=new ReadableStream({start(c){for(let i=0;i<100;i++)c.enqueue(i);c.close()}});
 const dst=new WritableStream({},{highWaterMark:3,size(){throw reason}});
 await rejects(src.pipeTo(dst,{preventCancel:true}),reason);
 const rest=await Array.fromAsync(src);
 check(rest.length===98&&rest[0]===2&&rest.at(-1)===99,"unread queue after size failure: "+rest.length)`},
		{"compressionAbort", `
 for(const C of [CompressionStream,DecompressionStream])for(const phase of ["fresh","write","close"]){
  const {readable,writable}=new C("gzip");
  const reader=readable.getReader(),writer=writable.getWriter();
  const pending=phase==="write"?writer.write(Uint8Array.of(31,139)):phase==="close"?writer.close():null;
  await writer.abort(reason);
  if(pending)await rejects(pending,reason);
  await rejects(writer.closed,reason);
  await rejects(reader.read(),reason)
 }`},
		{"controllerError", `
 const log=[],write=gate(),cancel=gate();
 const src=new ReadableStream({start(c){c.enqueue(1)},cancel(e){
  check(e===reason&&src.locked&&dst.locked,"cancel reason and locks");log.push("cancel");return cancel.promise
 }});
 const dst=new WritableStream({write(v,c){log.push("write");c.error(reason);return write.promise}});
 const pipe=src.pipeTo(dst).catch(e=>{log.push("reject");return e});
 await turn();
 check(log.join()==="write"&&src.locked&&dst.locked,"cancelled during write: "+log);
 write.reject(other);await turn();
 check(log.join()==="write,cancel"&&src.locked&&dst.locked,"released during cancel: "+log);
 cancel.resolve();check(await pipe===reason&&!src.locked&&!dst.locked,"pipe rejection and release")`},
		{"sourceClosesWhileErroring", `
 const write=gate();
 let n=0;
 const src=new ReadableStream({pull(c){c.enqueue(++n);if(n===3)c.close()}},{highWaterMark:0});
 const dst=new WritableStream({write(v,c){c.error(reason);return write.promise}},{highWaterMark:3});
 const pipe=src.pipeTo(dst);await turn();
 check(n===3&&src.locked&&dst.locked,"source closed during write");
 write.reject(other);await rejects(pipe,reason);
 check(!src.locked&&!dst.locked,"release after error")`},
		{"writerError", `
 const write=gate(),log=[];
 const writer=new WritableStream({write(v,c){c.error(reason);return write.promise}}).getWriter();
 const watch=(p,name)=>p.then(()=>log.push(name),e=>log.push(e===reason?name+" failed":"wrong error"));
 const first=watch(writer.write(1),"first"),next=watch(writer.write(2),"next"),closed=watch(writer.closed,"closed");
 await rejects(writer.ready,reason);await turn();
 check(!log.length&&writer.desiredSize===null,"premature completion: "+log);
 write.resolve();await Promise.all([first,next,closed]);
 check(log.join()==="first,next failed,closed failed","write settlement: "+log)`},
		{"abortDuringWrite", `
 const write=gate(),abort=gate(),log=[];
 const writer=new WritableStream({write(){return write.promise},abort(e){
  check(e===reason,"abort reason");log.push("abort");return abort.promise
 }}).getWriter();
 const first=writer.write(1),queued=writer.write(2);
 await turn();
 const a=writer.abort(reason),b=writer.abort(other);
 check(a===b,"pending abort identity");
 const closed=writer.closed.catch(e=>{log.push("closed");return e});
 await rejects(writer.ready,reason);await turn();
 check(!log.length,"abort before write completed");
 write.resolve();await first;await rejects(queued,reason);
 check(log.join()==="abort","abort order: "+log);
 await writer.abort(other);
 abort.reject(other);await rejects(a,other);await rejects(b,other);
 check(await closed===reason&&log.join()==="abort,closed","closed reason and order")`},
		{"abortWhileErroring", `
 const write=gate(),log=[];
 const writer=new WritableStream({write(v,c){c.error(reason);return write.promise},abort(){log.push("abort")}}).getWriter();
 const first=writer.write(1),close=writer.close();await turn();
 const a=writer.abort(other),b=writer.abort();
 check(a===b,"pending abort while erroring");
 write.resolve();await first;
 for(const p of [a,b,close,writer.closed])await rejects(p,reason);
 check(!log.length,"sink abort after controller error")`},
		{"abortDuringStart", `
 const start=gate(),log=[];
 const dst=new WritableStream({start(){return start.promise},abort(e){log.push(e);throw other}});
 const a=dst.abort(reason),b=dst.abort(other);
 check(a===b&&!log.length,"pending stream abort");
 start.resolve();await rejects(a,other);await rejects(b,other);
 check(log.length===1&&log[0]===reason,"stream abort reason")`},
		{"abortDuringClose", `
 for(const fails of [false,true]){
  const closing=gate(),log=[];
  let signal;
  const writer=new WritableStream({start(c){signal=c.signal},close(){log.push("close");return closing.promise},abort(){log.push("abort")}}).getWriter();
  const close=writer.close();await turn();
  const abort=writer.abort(reason);
  check(signal.reason===reason&&writer.desiredSize===null,"abort during close");
  await rejects(writer.ready,reason);
  if(fails){
   closing.reject(other);await rejects(close,other);await rejects(abort,other);await rejects(writer.closed,reason)
  }else{
   closing.resolve();await Promise.all([close,abort,writer.closed]);
   check(writer.desiredSize===0,"closed size")
  }
  check(log.join()==="close","sink cleanup: "+log)
 }`},
		{"capacity", `
 for(const fail of [false,true]){
  const write=gate(),writes=[];
  let pulls=0;
  const src=new ReadableStream({pull(c){c.enqueue(++pulls);if(pulls===5)c.close()}},{highWaterMark:0});
  const dst=new WritableStream({write(v){writes.push(v);if(v===1)return write.promise}},{highWaterMark:3});
  const pipe=src.pipeTo(dst,{preventCancel:true});await turn();
  check(pulls===3&&writes.join()==="1","blocked pulls and writes: "+pulls+" / "+writes);
  if(fail){
   write.reject(reason);await rejects(pipe,reason);
   check(writes.join()==="1"&&(await Array.fromAsync(src)).join()==="4,5","remaining chunks")
  }else{
   write.resolve();await pipe;check(writes.join()==="1,2,3,4,5","write order: "+writes)
  }
 }`},
		{"firstWriteThrows", `
 for(const queued of [false,true]){
  let n=0;
  const src=new ReadableStream({
   start(c){if(queued){for(let i=1;i<=5;i++)c.enqueue(i);c.close()}},
   pull(c){c.enqueue(++n);if(n===5)c.close()}
  },{highWaterMark:0});
  const dst=new WritableStream({write(){throw reason}},{highWaterMark:3});
  await rejects(src.pipeTo(dst,{preventCancel:true}),reason);
  const left=await Array.fromAsync(src);
  check(left.join()==="4,5","unread chunks: "+left)
 }`},
		{"signal", `
 const ac=new AbortController(),log=[],write=gate();
 ac.signal.addEventListener("abort",e=>{log.push("event");e.stopImmediatePropagation()});
 const src=new ReadableStream({start(c){for(let i=1;i<=4;i++)c.enqueue(i)},cancel(e){if(e===reason)log.push("cancel")}});
 const dst=new WritableStream({write(v){log.push(v);return write.promise},abort(e){if(e===reason)log.push("abort")}},{highWaterMark:3});
 const pipe=src.pipeTo(dst,{signal:ac.signal});await turn();ac.abort(reason);await turn();
 check(log.join()==="1,event"&&src.locked&&dst.locked,"abort during write: "+log);
 write.resolve();await rejects(pipe,reason);
 check(log.join()==="1,event,2,3,abort,cancel"&&!src.locked&&!dst.locked,"abort order: "+log)`},
		{"sourceError", `
 const write=gate(),log=[];
 let ctrl;
 const src=new ReadableStream({start(c){ctrl=c;c.enqueue(1);c.enqueue(2)}});
 const dst=new WritableStream({
  write(v){log.push(v);return write.promise},
  abort(e){check(e===reason,"source reason");log.push("abort");throw other}
 },{highWaterMark:2});
 const pipe=src.pipeTo(dst);await turn();ctrl.error(reason);await turn();
 check(log.join()==="1"&&src.locked&&dst.locked,"source failure during write: "+log);
 write.resolve();await rejects(pipe,other);
 check(log.join()==="1,2,abort"&&!src.locked&&!dst.locked,"source cleanup: "+log)`},
		{"pendingByteRead", `
 const ac=new AbortController(),pulled=gate();
 const src=new ReadableStream({type:"bytes",autoAllocateChunkSize:4,pull(c){pulled.resolve(c.byobRequest)}});
 const pipe=src.pipeTo(new WritableStream(),{signal:ac.signal,preventCancel:true});
 const request=await pulled.promise;
 ac.abort(reason);await rejects(pipe,reason);
 check(request?.view.length===4,"released byte read");
 request.view[0]=42;request.respond(1);
 check((await src.getReader().read()).value[0]===42,"retained byte")`},
		{"disturb", `
 const response=new Response("body"),dst=new WritableStream();
 const pipe=response.body.pipeTo(dst,{signal:AbortSignal.abort(reason),preventCancel:true});
 check(response.bodyUsed,"bodyUsed before pipe settles");await rejects(pipe,reason);
 check(response.bodyUsed&&!response.body.locked&&!dst.locked,"bodyUsed after release");
 check(await response.text().catch(e=>e instanceof TypeError),"disturbed body")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			f, err := r.run(ctx, "evaluate", `(async()=>{
 const check=(ok,msg)=>{if(!ok)throw new Error(msg)};
 const rejects=async(p,e)=>check(await p.then(()=>false,v=>v===e),"expected rejection: "+e);
 const turn=()=>new Promise(resolve=>setTimeout(resolve,0)),gate=()=>Promise.withResolvers();
 const reason=new Error("reason"),other=new Error("other");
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
