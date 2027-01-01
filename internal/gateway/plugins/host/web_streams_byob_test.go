package host

import (
	"context"
	"testing"
	"time"
)

func TestWebStreamBYOB(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ name, body string }{
		{"replacementView", `
 let c;
 const r=new ReadableStream({type:"bytes",start(ctrl){c=ctrl}}).getReader({mode:"byob"});
 const pending=r.read(new Uint16Array(new ArrayBuffer(12),2,4),{min:2});
 const req=c.byobRequest;
 for(const v of [new Uint8Array(12),new Uint8Array(new ArrayBuffer(10),2,4),new Uint8Array(new ArrayBuffer(12),2,10)]){
  let error;try{req.respondWithNewView(v)}catch(e){error=e}
  check(error instanceof RangeError&&error.code==="ERR_INVALID_ARG_VALUE"&&v.byteLength&&req.view,"invalid replacement")
 }
 const buffer=req.view.buffer.transfer();
 new Uint8Array(buffer,2,3).set([1,2,3]);
 req.respondWithNewView(new DataView(buffer,2,3));
 const next=c.byobRequest;
 check(!buffer.byteLength&&req.view===null&&next.view.byteOffset===5,"transferred prefix");
 next.view.set([4,5]);next.respondWithNewView(next.view.subarray(0,2));
 const item=await pending;
 check(!item.done&&item.value instanceof Uint16Array&&item.value.byteOffset===2&&new Uint8Array(item.value.buffer,2,4).join()==="1,2,3,4","returned elements");
 check((await r.read(new Uint8Array(2))).value.join()==="5","retained trailing byte");
 const end=r.read(new Uint8Array(4)),last=c.byobRequest;
 c.close();last.respondWithNewView(last.view.subarray(0,0));
 check((await end).done&&last.view===null,"closed replacement")`},
		{"autoReplacement", `
 const reader=new ReadableStream({type:"bytes",autoAllocateChunkSize:4,pull(c){
  const req=c.byobRequest,view=Uint8Array.of(1,2,3,4);
  req.respondWithNewView(view);c.close()
 }}).getReader();
 check((await reader.read()).value.join()==="1,2,3,4"&&(await reader.read()).done,"full allocation")`},
		{"minimum", `
 let n=0;
 const reader=new ReadableStream({type:"bytes",pull(c){
  const req=c.byobRequest,v=req.view;
  check(v.byteOffset===1+n&&v.byteLength===5-n,"remaining view");
  v[0]=++n;req.respond(1);
  check(req.view===null&&v.buffer.byteLength===0,"respond transfer");
  if(n===3)c.close()
 }}).getReader({mode:"byob"});
 const view=new Uint8Array(new ArrayBuffer(8),1,5),pending=reader.read(view,{min:3});
 check(view.buffer.byteLength===0,"read transfer");
 const {value,done}=await pending;
 check(!done&&value.join()==="1,2,3"&&value.byteOffset===1&&value.buffer.byteLength===8,"minimum result");
 await reader.closed`},
		{"elements", `
 let c;
 const r=new ReadableStream({type:"bytes",start(ctrl){c=ctrl;c.enqueue(Uint8Array.of(1,2))}}).getReader({mode:"byob"});
 const first=r.read(new Uint16Array(4),{min:3}),second=r.read(new DataView(new ArrayBuffer(5),1,3),{min:3});
 const req=c.byobRequest,v=req.view;
 check(v.byteOffset===2,"queued prefix");
 c.enqueue(Uint8Array.of(3,4));
 check(req.view===null&&v.buffer.byteLength===0,"enqueue transfer");
 const next=c.byobRequest;
 next.view.set([5,6,7]);next.respond(3);
 check(c.byobRequest.view.byteOffset===2,"unaligned remainder");
 c.enqueue(Uint8Array.of(8,9));c.close();
 const a=await first,b=await second;
 check(!a.done&&a.value instanceof Uint16Array&&a.value.length===3&&new Uint8Array(a.value.buffer,0,6).join()==="1,2,3,4,5,6","typed result");
 check(!b.done&&b.value instanceof DataView&&b.value.byteOffset===1&&b.value.byteLength===3&&new Uint8Array(b.value.buffer,1,3).join()==="7,8,9","DataView result")`},
		{"close", `
 let c;
 const r=new ReadableStream({type:"bytes",start(ctrl){c=ctrl}}).getReader({mode:"byob"});
 const first=r.read(new Uint16Array(4),{min:3});
 c.enqueue(Uint8Array.of(1,2));
 const req=c.byobRequest,v=req.view;
 c.close();await r.closed;
 const second=r.read(new Uint8Array(4));
 check(c.byobRequest===req,"pending close");req.respond(0);
 const a=await first,b=await second;
 check(a.done&&a.value.length===1&&new Uint8Array(a.value.buffer,0,2).join()==="1,2","short final view");
 check(b.done&&b.value.length===0&&v.buffer.byteLength===0&&c.byobRequest===null,"closed views");
 const buffered=new ReadableStream({type:"bytes",start(c){c.enqueue(Uint8Array.of(1,2));c.close()}}).getReader({mode:"byob"});
 const err=await buffered.read(new Uint8Array(4),{min:3}).catch(e=>e);
 check(err.message==="Invalid state: ReadableStream closed"&&await buffered.closed.catch(e=>e)===err,"closed queue below minimum")`},
		{"partialElement", `
 let c,err;
 const r=new ReadableStream({type:"bytes",start(ctrl){c=ctrl}}).getReader({mode:"byob"});
 const pending=r.read(new Uint16Array(4),{min:3}).catch(e=>e);
 c.byobRequest.respond(3);
 try{c.close()}catch(e){err=e}
 check(err instanceof TypeError&&err.message==="Invalid state: Partial read","incomplete element");
 check(await pending===err&&await r.closed.catch(e=>e)===err,"partial rejection")`},
		{"autoAllocate", `
 let c;
 const r=new ReadableStream({type:"bytes",autoAllocateChunkSize:4,start(ctrl){c=ctrl}}).getReader();
 check(c.byobRequest===null,"idle");
 const first=r.read(),second=r.read(),req=c.byobRequest,v=req.view;
 check(v instanceof Uint8Array&&v.length===4,"allocation");
 v.set([1,2]);req.respond(2);
 check(req.view===null&&v.buffer.byteLength===0,"response transfer");
 const next=c.byobRequest,allocated=next.view,chunk=new Uint8Array(new ArrayBuffer(9),2,5);
 chunk.set([3,4,5,6,7]);c.enqueue(chunk);
 check(next.view===null&&allocated.buffer.byteLength===0&&chunk.buffer.byteLength===0,"enqueue transfer");
 const a=await first,b=await second;
 check(!a.done&&a.value.join()==="1,2"&&a.value.buffer.byteLength===4,"allocated result");
 check(!b.done&&b.value.join()==="3,4,5,6,7"&&b.value.byteOffset===2&&b.value.buffer.byteLength===9,"enqueued result");
 const end=r.read(),last=c.byobRequest;
 c.close();const result=await end;
 check(result.done&&result.value===undefined&&c.byobRequest===last,"default close");
 last.respond(0);check(last.view===null&&c.byobRequest.view.length===4,"closed allocation")`},
		{"releaseOnClose", `
 for(const byob of [false,true]){
  let c;
  const s=new ReadableStream({type:"bytes",autoAllocateChunkSize:4,start(ctrl){c=ctrl}});
  const first=s.getReader(byob?{mode:"byob"}:{}),pending=first.read(new Uint8Array(6),{min:3}).catch(e=>e);
  const req=c.byobRequest,v=req.view;
  first.releaseLock();
  const read=s.getReader({mode:"byob"}).read(new Uint8Array(3),{min:2});
  c.close();req.respond(0);
  const result=await read;
  check(await pending instanceof TypeError&&result.done&&result.value.length===0,"reader handover");
  check(v.buffer.byteLength===0&&c.byobRequest===null,"released view")
 }`},
		{"detached", `
 let c;
 const reader=new ReadableStream({type:"bytes",autoAllocateChunkSize:4,start(ctrl){c=ctrl}}).getReader();
 const pending=reader.read(),req=c.byobRequest,chunk=Uint8Array.of(1);
 req.view.buffer.transfer();
 let response,enqueue;
 try{req.respond(1)}catch(e){response=e}
 try{c.enqueue(chunk)}catch(e){enqueue=e}
 check(response?.message==="Invalid state: Viewed ArrayBuffer is detached","detached response");
 check(enqueue?.message==="Invalid state: Destination ArrayBuffer is detached"&&chunk.buffer.byteLength===0,"detached destination");
 await reader.cancel();check((await pending).done,"cancel detached read")`},
		{"cancelAndError", `
 for(const byob of [false,true])for(const cancel of [false,true]){
  let c,reason;
  const r=new ReadableStream({type:"bytes",autoAllocateChunkSize:8,start(ctrl){c=ctrl},cancel(e){reason=e}}).getReader(byob?{mode:"byob"}:{});
  const pending=r.read(new Uint8Array(4),{min:3}).catch(e=>e);
  if(byob)c.byobRequest.respond(1);
  const req=c.byobRequest,v=req.view,error=new Error("stop");
  check(v.length===(byob?3:8),"reader capacity");
  if(cancel){
   await r.cancel(error);const item=await pending;
   check(reason===error&&item.done&&item.value===undefined,"cancel");await r.closed
  }else{
   c.error(error);
   check(await pending===error&&await r.closed.catch(e=>e)===error,"error identity")
  }
  check(c.byobRequest===null&&req.view===null&&v.buffer.byteLength>0,"invalidated request");
  let stale;try{req.respond(1)}catch(e){stale=e}
  check(stale?.code==="ERR_INVALID_STATE"&&stale.message==="Invalid state: This BYOB request has been invalidated","stale request")
 }`},
		{"validation", `
 const r=new ReadableStream({type:"bytes",start(c){c.close()}}).getReader({mode:"byob"});
 for(const view of [new Uint16Array(2),new DataView(new ArrayBuffer(2))]){
  for(const [min,code,msg] of [[0,"ERR_INVALID_ARG_VALUE","must be greater than 0"],[1.5,"ERR_INVALID_ARG_VALUE","must be an integer"],["2","ERR_INVALID_ARG_TYPE","property must be of type number"],[3,"ERR_OUT_OF_RANGE",view instanceof DataView?"view.byteLength":"view.length"]]){
   const err=await r.read(view,{min}).catch(e=>e);
   check(err.code===code&&err.message.includes(msg)&&view.byteLength>0,"minimum "+min+": "+err)
  }
  const end=await r.read(view,{min:2});
  check(end.done&&end.value.byteLength===0&&view.buffer.byteLength===0,"closed transfer")
 }
 for(const size of [0,-1,1.5,"4"]){
  let err;try{new ReadableStream({type:"bytes",autoAllocateChunkSize:size})}catch(e){err=e}
  check(err?.code===(size===0?"ERR_INVALID_ARG_VALUE":"ERR_INTERNAL_ASSERTION"),"allocation "+size)
 }`},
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
