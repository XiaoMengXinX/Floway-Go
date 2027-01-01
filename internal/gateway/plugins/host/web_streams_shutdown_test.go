package host

import (
	"context"
	"testing"
	"time"
)

func TestWebStreamShutdown(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ name, body string }{
		{"errorCodes", `
 const reason=await ReadableStream.prototype.cancel.call({}).catch(e=>e);
 check(reason instanceof TypeError&&reason.code==="ERR_INVALID_THIS","cancel receiver");
 for(const ctor of [CompressionStream,DecompressionStream]){
  for(const [value,code] of [[Symbol(),"ERR_INVALID_ARG_TYPE"],["zstd","ERR_INVALID_ARG_VALUE"]]){
   let error;
   try{new ctor(value)}catch(e){error=e}
   check(error instanceof TypeError&&error.code===code,ctor.name+" "+code)
  }
 }`},
		{"preventCancel", `
 for(const highWaterMark of [1,2,3]){
  const reason=new Error("write"),writes=[];
  const src=new ReadableStream({start(c){for(let i=1;i<=5;i++)c.enqueue(i);c.close()}});
  const sink=new WritableStream({write(v,c){writes.push(v);if(v===2)c.error(reason)}},{highWaterMark});
  check(await src.pipeTo(sink,{preventCancel:true}).catch(e=>e)===reason,"pipe error");
  const rest=await Array.fromAsync(src);
  check(writes.join()==="1,2"&&rest.join()===[3,4,5].slice(highWaterMark-1).join(),"hwm "+highWaterMark+" writes "+writes+" rest "+rest)
 }`},
		{"startRejection", `
 for(const op of ["abort","cancel","close"]){
  const start=new Error("start"),reason=new Error(op);
  const t=new TransformStream({start(){return Promise.reject(start)}});
  const w=t.writable.getWriter(),r=t.readable.getReader();
  const [write,closed,read,end]=await Promise.allSettled([w.write(1),w.closed,r.closed,op==="cancel"?r.cancel(reason):w[op](reason)]);
  const expected=op==="close"?start:reason;
  check(write.reason===expected&&closed.reason===expected,op+" write "+write.reason+" closed "+closed.reason);
  check([read,end].every(v=>op==="cancel"?v.status==="fulfilled":v.reason===start),op+" read "+read.reason+" end "+end.reason)
 }`},
		{"blockedTransformCancel", `
 for(const action of ["error","terminate","throw"])for(const abort of [false,true]){
  let ctrl;
  const failure=new Error("cancel failed"),reason=new Error("abort");
  const t=new TransformStream({start(c){ctrl=c},async cancel(){
   await Promise.resolve();
   if(action==="throw")throw failure;
   ctrl[action](failure)
  }});
  const w=t.writable.getWriter(),r=t.readable.getReader();
  const write=w.write(1);
  await new Promise(resolve=>setTimeout(resolve,0));
  const [end,closed,chunk,stop]=await Promise.allSettled([r.cancel(),w.closed,write,abort?w.abort(reason):undefined]);
  const label=action+" abort="+abort;
  check(end.status==="rejected"&&end.reason===(action==="throw"?failure:closed.reason),label+" cancellation "+end.status);
  check(chunk.status==="rejected"&&chunk.reason===closed.reason,label+" write");
  if(abort)check(closed.reason===reason&&stop.reason===end.reason,label+" abort");
  else check(action==="terminate"?closed.reason?.code==="ERR_INVALID_STATE":closed.reason===failure,label+" cause")
 }`},
		{"controllerDuringShutdown", `
 for(const op of ["abort","cancel","close"])for(const action of ["terminate","error"])for(const started of [false,true]){
  let ctrl;
  const failure=new Error(action),reason=new Error(op);
  function finish(){ctrl[action](failure)}
  const t=new TransformStream({start(c){ctrl=c},cancel:finish,flush:finish});
  const w=t.writable.getWriter(),r=t.readable.getReader();
  if(started)await new Promise(resolve=>setTimeout(resolve,0));
  const [closed,read,end]=await Promise.allSettled([w.closed,r.closed,op==="cancel"?r.cancel(reason):w[op](reason)]);
  const label=op+" "+action+" started="+started;
  if(op==="cancel"){
   check(action==="error"?closed.reason===failure:closed.reason?.code==="ERR_INVALID_STATE"&&closed.reason.message==="Invalid state: TransformStream has been terminated",label+" writer "+closed.reason);
   check(read.status==="fulfilled"&&(started?end.reason===closed.reason:end.status==="fulfilled"),label+" cancel "+end.reason)
  }else{
   check(op==="abort"?closed.reason===reason:action==="error"?closed.reason===failure:closed.status==="fulfilled",label+" writer "+closed.reason);
   check([read,end].every(v=>action==="error"?v.reason===failure:v.status==="fulfilled"),label+" read "+read.reason+" end "+end.reason)
  }
 }`},
		{"invalidState", `
 let ctrl;
 const s=new ReadableStream({start(c){ctrl=c;c.close()}}),d=new WritableStream(),r=s.getReader(),w=d.getWriter();
 async function invalid(fn,message){
  const e=await Promise.resolve().then(fn).catch(e=>e);
  check(e instanceof TypeError&&e.code==="ERR_INVALID_STATE"&&e.message==="Invalid state: "+message,message+" got "+e)
 }
 for(const f of [()=>ctrl.close(),()=>ctrl.enqueue(1)])await invalid(f,"Controller is already closed");
 for(const f of [()=>s.getReader(),()=>s.cancel()])await invalid(f,"ReadableStream is locked");
 for(const f of [()=>d.getWriter(),()=>d.close(),()=>d.abort()])await invalid(f,"WritableStream is locked");
 await invalid(()=>s.pipeTo(d),"The ReadableStream is locked");
 r.releaseLock();
 await invalid(()=>s.pipeTo(d),"The WritableStream is locked");
 w.releaseLock();
 for(const f of [()=>w.write(),()=>w.close(),()=>w.abort(),()=>w.desiredSize])await invalid(f,"Writer is not bound to a WritableStream")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			f, err := r.run(ctx, "evaluate", `(async()=>{
 const check=(ok,msg)=>{if(!ok)throw new Error(msg)};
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
