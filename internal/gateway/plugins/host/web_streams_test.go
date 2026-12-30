package host

import "testing"

func TestWebStreamBrands(t *testing.T) {
	r := testRealm(t)
	ctx := t.Context()
	f, err := r.run(ctx, "evaluate", `(async()=>{
 const check=(ok,msg)=>{if(!ok)throw new Error(msg)};
 function brand(obj,C,name=C.name){
  check(obj instanceof C&&obj.constructor===C&&globalThis[name]===C,name+" constructor");
  check(Object.prototype.toString.call(obj)==="[object "+name+"]",name+" tag");
  const d=Object.getOwnPropertyDescriptor(C.prototype,Symbol.toStringTag);
  check(d.configurable&&!d.enumerable&&!d.writable,name+" descriptor")
 }
 function getter(obj,key){
  const d=Object.getOwnPropertyDescriptor(Object.getPrototypeOf(obj),key);
  check(!Object.hasOwn(obj,key)&&d.enumerable&&d.configurable&&d.get&&!d.set,key+" getter")
 }
 for(const C of [CountQueuingStrategy,ByteLengthQueuingStrategy]){
  const strategy=new C({highWaterMark:1});brand(strategy,C);getter(strategy,"highWaterMark");getter(strategy,"size");
  check((strategy instanceof CountQueuingStrategy)===(C===CountQueuingStrategy),"strategy inheritance")
 }
 for(const C of [CompressionStream,DecompressionStream]){
  const s=new C("gzip");brand(s,C);
  check(!(s instanceof TransformStream)&&(s instanceof CompressionStream)===(C===CompressionStream),"compression inheritance")
 }
 for(const s of [new TextEncoderStream(),new TextDecoderStream()]){
  check(!(s instanceof TransformStream)&&Object.prototype.toString.call(s)==="[object Object]","text stream");
  getter(s,"readable");getter(s,"writable");getter(s,"encoding");
  brand(s.readable,ReadableStream);brand(s.writable,WritableStream)
 }
 let ctrl;
 const s=new ReadableStream({start(c){ctrl=c}});
 brand(ctrl,ReadableStreamDefaultController);
 const r=s.getReader();brand(r,ReadableStreamDefaultReader);
 getter(s,"locked");
 let aborted=false;
 const dest=new WritableStream({abort(){aborted=true}});
 check(await s.pipeTo(dest).then(()=>false,e=>e instanceof TypeError)&&!aborted&&!dest.locked,"locked pipe");
 const pending=r.read();r.releaseLock();
 check(await pending.catch(e=>e instanceof TypeError)&&!s.locked,"release pending read");
 ctrl.enqueue(1);ctrl.close();
 check(s.values===s[Symbol.asyncIterator],"values alias");
 const it=s.values();
 check(s.locked&&it[Symbol.asyncIterator]()===it&&it.constructor===Object&&Object.prototype.toString.call(it)==="[object ReadableStream AsyncIterator]","iterator");
 const [first,last]=await Promise.all([it.next(),it.next()]);
 check(first.value===1&&last.done&&!s.locked,"iterator completion");
 let cancelled;
 const source=new ReadableStream({cancel(v){cancelled=v}});
 await source.values({preventCancel:true}).return(1);
 check(!source.locked&&cancelled===undefined,"preventCancel");
 await source.values().return(2);
 check(!source.locked&&cancelled===2,"cancel");
 const buffered=new ReadableStream({start(c){c.enqueue(1);c.close()},cancel(v){cancelled=v}});
 await buffered.cancel(3);check(cancelled===3,"cancel before queue drains");
 let request;
 const b=new ReadableStream({type:"bytes",pull(c){
  ctrl=c;request=c.byobRequest;request.view[0]=7;request.respond(1);c.close()
 }});
 const byob=b.getReader({mode:"byob"});brand(byob,ReadableStreamBYOBReader);
 check(!(byob instanceof ReadableStreamDefaultReader)&&(await byob.read(new Uint8Array(2))).value[0]===7,"BYOB read");
 brand(ctrl,ReadableByteStreamController);brand(request,ReadableStreamBYOBRequest);
 getter(ctrl,"byobRequest");getter(request,"view");
 check(request.view===null&&ctrl.byobRequest===null,"invalidate request");
 await byob.closed;byob.releaseLock();
 const w=new WritableStream({start(c){ctrl=c}});
 brand(ctrl,WritableStreamDefaultController);getter(w,"locked");
 const initial=w.getWriter(),closed=initial.closed;initial.releaseLock();
 for(const p of [closed,initial.ready,initial.write(1)]){
  check(await p.then(()=>false,e=>e instanceof TypeError),"released writer")
 }
 const writer=w.getWriter();brand(writer,WritableStreamDefaultWriter);
 check(w.locked,"writer lock");await writer.close();await writer.closed;writer.releaseLock();
 check(!w.locked,"writer release");
 const gate=Promise.withResolvers(),calls=[];
 const ordered=new WritableStream({start(){return gate.promise},write(v){calls.push(v)},close(){calls.push("close")}});
 const out=ordered.getWriter();
 const writes=[out.write(1),out.write(2),out.close()];
 await Promise.resolve();check(!calls.length,"wait for start");
 gate.resolve();await Promise.all(writes);check(calls.join()==="1,2,close","write order");
 const failure=new Error("transform");
 const broken=new TransformStream({transform(){throw failure}});
 const read=broken.readable.getReader().read(),write=broken.writable.getWriter().write(1);
 for(const p of [read,write])check(await p.then(()=>false,e=>e===failure),"transform error");
 const t=new TransformStream({start(c){ctrl=c}});brand(t,TransformStream);brand(ctrl,TransformStreamDefaultController);
 const pipe=ReadableStream.from([42]).pipeTo(t.writable);
 const result=await t.readable.getReader().read();
 await pipe;
 check(!t.writable.locked&&result.value===42,"pipe")
})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Call(ctx, &Function{f.(*Reference)}, nil); err != nil {
		t.Fatal(err)
	}
}
