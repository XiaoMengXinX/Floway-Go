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

func TestStreamConstruction(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ expr, want string }{
		{"new ReadableStream({type:'unknown'})", "TypeError"},
		{"new ReadableStream({pull:1})", "TypeError"},
		{"new ReadableStream({start:Object.assign(c=>c.close(),{bind:null})}).locked", "false"},
		{"new ReadableStream({type:'bytes'}, {size:()=>1})", "RangeError"},
		{"new ReadableStream({}, {highWaterMark:-1})", "RangeError"},
		{"new WritableStream({}, {highWaterMark:NaN})", "RangeError"},
		{"new WritableStream({type:'bytes'})", "RangeError"},
		{"new WritableStream({write:1})", "TypeError"},
		{"new TransformStream({transform:1})", "TypeError"},
		{"new TransformStream({readableType:'bytes'})", "RangeError"},
		{"new ReadableStream({}, {size:0})", "TypeError"},
		{"new WritableStream({}, {highWaterMark:'2'}).getWriter().desiredSize", "2"},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			fn, err := r.run(t.Context(), "evaluate", "()=>{try{return String("+tc.expr+")}catch(e){return e.name}}")
			if err != nil {
				t.Fatal(err)
			}
			got, err := Call(t.Context(), &Function{fn.(*Reference)}, nil)
			if err != nil || got != tc.want {
				t.Fatalf("got %v, %v, want %s", got, err, tc.want)
			}
		})
	}
}

func TestCloneBufferTransfer(t *testing.T) {
	r := testRealm(t)
	fn, err := r.run(t.Context(), "evaluate", `() => {
 const data=Uint8Array.of(1,2,3),buffer=data.buffer;
 const fake=Object.create(ArrayBuffer.prototype,{detached:{value:false}});
 const proxy=Proxy.revocable({data},{});
 for(const [value,transfer] of [[data,[buffer,buffer]],[data,[data]],[()=>{},[buffer]],
  [data,[buffer,fake]],[new Proxy({buffer},{}),[buffer]],[{p:proxy.proxy},[buffer]]]){
  try{structuredClone(value,{transfer});return "invalid transfer accepted"}
  catch(e){if(e.name!=="DataCloneError"||buffer.byteLength!==3)throw e}
 }
 const resizable=new ArrayBuffer(4,{maxByteLength:10});
 const updated=structuredClone({resizable,get modify(){new Uint8Array(resizable)[0]=9;return 9}},{transfer:[resizable]});
 if(!updated.resizable.resizable||updated.resizable.maxByteLength!==10||new Uint8Array(updated.resizable)[0]!==9)return "late mutation lost";
 const plain=Uint8Array.of(7,8,9).buffer;
 Object.setPrototypeOf(plain,null);
 const changed=new ArrayBuffer(1,{maxByteLength:2});
 Object.defineProperty(changed,"byteLength",{get(){throw Error("read user property")}});
 const descriptor=Object.getOwnPropertyDescriptor(ArrayBuffer.prototype,"resize");
 let native;
 try{
  native=structuredClone({plain,changed,get update(){
   Object.defineProperty(ArrayBuffer.prototype,"resize",{configurable:true,get(){throw Error("read prototype")}});
  }},{transfer:[plain,changed]})
 }finally{Object.defineProperty(ArrayBuffer.prototype,"resize",descriptor)}
 if(new Uint8Array(native.plain).join()!=="7,8,9"||native.changed.byteLength!==1)return "lost buffer";
 const copy=structuredClone({data,buffer},{transfer:[buffer]});
 return !buffer.byteLength&&copy.data.buffer===copy.buffer&&copy.data.join()==="1,2,3"
}`)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Call(t.Context(), &Function{fn.(*Reference)}, nil); err != nil || got != true {
		t.Fatal(got, err)
	}
}

func TestRegisteredSymbolRoundTrip(t *testing.T) {
	r := testRealm(t)
	fn, err := r.run(t.Context(), "evaluate", `v=>v===undefined?Symbol.for("test"):v===Symbol.for("test")`)
	if err != nil {
		t.Fatal(err)
	}
	f := &Function{fn.(*Reference)}
	symbol, err := Call(t.Context(), f, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Call(t.Context(), f, nil, symbol); err != nil || got != true {
		t.Fatal(got, err)
	}
}
