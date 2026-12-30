package host

import "testing"

func TestWebPipe(t *testing.T) {
	r := testRealm(t)
	ctx := t.Context()
	f, err := r.run(ctx, "evaluate", `(async()=>{
 const check=(ok,msg)=>{if(!ok)throw new Error(msg)};
 const reason=new Error("pipe");
 async function rejected(src,dst,p,expected=reason){
  const error=await p.then(()=>null,e=>e);
  check(expected===TypeError?error instanceof TypeError:error===expected,"pipe rejection");
  check(!src.locked&&!dst.locked,"pipe locks")
 }
 const values=[];
 const out=new WritableStream({write(v){values.push(v)},close(){values.push("close")}});
 await ReadableStream.from([1]).pipeTo(out,{preventClose:true});
 await ReadableStream.from([2]).pipeTo(out);
 check(values.join()==="1,2,close","preventClose");
 for(const prevent of [false,true]){
  let aborted,cancelled;
  const badSource=new ReadableStream({start(c){c.error(reason)}});
  const dst=new WritableStream({abort(e){aborted=e}});
  await rejected(badSource,dst,badSource.pipeTo(dst,{preventAbort:prevent}));
  check(aborted===(prevent?undefined:reason),"preventAbort");
  const src=new ReadableStream({start(c){c.enqueue(1)},cancel(e){cancelled=e}});
  const badSink=new WritableStream({write(){throw reason}});
  await rejected(src,badSink,src.pipeTo(badSink,{preventCancel:prevent}));
  check(cancelled===(prevent?undefined:reason),"preventCancel")
 }
 for(const preventCancel of [false,true])for(const preventAbort of [false,true]){
  const ac=new AbortController(),pull=Promise.withResolvers();
  let ctrl,aborted,cancelled;
  const src=new ReadableStream({pull(c){ctrl=c;pull.resolve()},cancel(e){cancelled=e}},{highWaterMark:0});
  const dst=new WritableStream({abort(e){aborted=e}});
  const p=src.pipeTo(dst,{signal:ac.signal,preventCancel,preventAbort});
  await pull.promise;ac.abort(reason);
  await rejected(src,dst,p);
  check(cancelled===(preventCancel?undefined:reason)&&aborted===(preventAbort?undefined:reason),"blocked abort");
  if(preventCancel){
   ctrl.enqueue(7);ctrl.close();
   check((await src.getReader().read()).value===7,"released pending read")
  }
  if(preventAbort)await dst.close()
 }
 for(const abortFirst of [false,true]){
  const ac=new AbortController(),pull=Promise.withResolvers(),events=[];
  const src=new ReadableStream({pull(c){pull.resolve(c)}},{highWaterMark:0});
  const dst=new WritableStream({
   async write(v,c){await Promise.resolve();check(!c.signal.aborted,"abort during write");events.push(v)},
   abort(e){events.push(e)}
  });
  const p=src.pipeTo(dst,{signal:ac.signal,preventCancel:true});
  const ctrl=await pull.promise;
  if(abortFirst)ac.abort(reason);
  ctrl.enqueue(42);
  if(!abortFirst)ac.abort(reason);
  ctrl.close();
  await rejected(src,dst,p);
  const remaining=await Array.fromAsync(src);
  check(events.pop()===reason,"sink abort reason");
  if(abortFirst)check(!events.length&&remaining.length===1&&remaining[0]===42,"retain chunk enqueued after abort");
  else check(events.length===1&&events[0]===42&&!remaining.length,"write chunk read before abort exactly once")
 }
 const ac=new AbortController(),blocked=new WritableStream({},{highWaterMark:0});
 const waiting=new ReadableStream();
 const pipe=waiting.pipeTo(blocked,{signal:ac.signal,preventCancel:true});
 ac.abort(reason);
 await rejected(waiting,blocked,pipe);
 let cancelled,controller;
 const src=new ReadableStream({cancel(e){cancelled=e}});
 const dst=new WritableStream({start(c){controller=c}});
 const pending=src.pipeTo(dst);
 await Promise.resolve();controller.error(reason);
 await rejected(src,dst,pending);
 check(cancelled===reason,"sink error during read");
 const closed=new WritableStream();
 await closed.close();
 let cause;
 const idle=new ReadableStream({cancel(e){cause=e}});
 await rejected(idle,closed,idle.pipeTo(closed),TypeError);
 check(cause instanceof TypeError,"closed destination");
 const cleanup=new Error("cancel");
 const failing=new ReadableStream({cancel(){throw cleanup}});
 const sink=new WritableStream();
 await rejected(failing,sink,failing.pipeTo(sink,{signal:AbortSignal.abort(reason)}),cleanup);
 let inputCancelled=false;
 const input=new ReadableStream({cancel(){inputCancelled=true}});
 const pair=new TransformStream();
 await rejected(input,pair.writable,input.pipeTo(pair.writable,{signal:null}),TypeError);
 let invalid=false;
 try{input.pipeThrough(pair,{signal:{}})}catch(e){invalid=e instanceof TypeError}
 check(invalid&&!input.locked&&!pair.writable.locked,"pipeThrough validation");
 const result=input.pipeThrough(pair,{signal:AbortSignal.abort(reason),preventCancel:true});
 check(result===pair.readable&&await result.getReader().read().catch(e=>e===reason),"pipeThrough signal");
 check(!inputCancelled,"pipeThrough preventCancel");
})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Call(ctx, &Function{f.(*Reference)}, nil); err != nil {
		t.Fatal(err)
	}
}
