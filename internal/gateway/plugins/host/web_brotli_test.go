package host

import (
	"context"
	"testing"
	"time"
)

func TestWebBrotliStream(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ name, body string }{
		{"encode", `
 for(const [chunks,hex] of [[[],"3b"],[[""],"3b"],[["he","","llo"],hello]]){
  const data=ReadableStream.from(chunks.map(x=>new TextEncoder().encode(x)));
  const bytes=await new Response(data.pipeThrough(new CompressionStream({toString:()=>"brotli"}))).bytes();
  check(bytes.toHex()===hex,bytes.toHex())
 }`},
		{"encoderChunks", `
 const data=new Uint8Array(98304);
 let x=1;
 for(let i=0;i<data.length;i++){
  x^=x<<13;x^=x>>>17;x^=x<<5;data[i]=x
 }
 const stream=ReadableStream.from([data]).pipeThrough(new CompressionStream("brotli"));
 let size=0;
 for await(const chunk of stream){
  check(chunk.length<=16384,"oversize encoder chunk");
  size+=chunk.length
 }
 check(size>=data.length,"missing encoder output")`},
		{"split", `
 const d=new DecompressionStream("brotli"),w=d.writable.getWriter(),r=d.readable.getReader();
 for(const b of Uint8Array.fromHex(hello.slice(0,-2)))await w.write(Uint8Array.of(b));
 let text="";
 while(text.length<5)text+=new TextDecoder().decode((await r.read()).value);
 check(text==="hello",text);
 await w.write(Uint8Array.of(3));await w.close();
 check((await r.read()).done,"expected EOF")`},
		{"errors", `
 const prefix=hello.slice(0,-2),junk="ERR_TRAILING_JUNK_AFTER_STREAM_END";
 for(const [parts,code,errno,delivered] of [
  [[],"Z_BUF_ERROR",-5,false],[[""],"Z_BUF_ERROR",-5,false],
  [[prefix],"Z_BUF_ERROR",-5,true],[[prefix+"ff"],"ERR__ERROR_FORMAT_PADDING_2",-15,false],
  [["11"],"ERR__ERROR_FORMAT_WINDOW_BITS",-13,false],
  [[hello+"00"],junk,undefined,true],[[hello,"3b"],junk,undefined,true]
 ]){
  const d=new DecompressionStream("brotli"),w=d.writable.getWriter(),r=d.readable.getReader();
  const first=r.read().then(x=>new TextDecoder().decode(x.value),e=>e.code);
  for(const part of parts)await w.write(Uint8Array.fromHex(part));
  const errors=await Promise.all([w.close(),w.closed,r.closed].map(p=>p.catch(e=>e)));
  for(const e of errors){
   check(e instanceof TypeError&&e.code===code,parts+" expected "+code+" got "+e?.code);
   check(e.cause?.errno===errno,parts+" errno "+e.cause?.errno);
   if(errno)check(e.cause.code===code&&e.cause.message===(errno===-5?"unexpected end of file":"Decompression failed"),String(e.cause))
  }
  check(await first===(delivered?"hello":code),parts+" first "+await first)
 }`},
		{"cancelDuringWrite", `
 for(const action of ["abort","cancel"]){
  const c=new CompressionStream("brotli"),w=c.writable.getWriter(),reason=new Error(action);
  const write=w.write(new Uint8Array(128*1024));
  await new Promise(resolve=>process.nextTick(resolve));
  const end=action==="abort"?w.abort(reason):c.readable.cancel(reason);
  const [writing,closed,stopped]=await Promise.allSettled([write,w.closed,end]);
  check(writing.reason===reason&&closed.reason===reason&&stopped.status==="fulfilled",action+" "+writing.status+" "+closed.status+" "+stopped.status)
 }`},
		{"backpressure", `
 const data=new Uint8Array(1<<18);data[0]=17;data[data.length-1]=42;
 const encoded=await new Response(ReadableStream.from([data]).pipeThrough(new CompressionStream("brotli"))).bytes();
 for(const action of ["cancel","abort","drain"]){
  const d=new DecompressionStream("brotli"),w=d.writable.getWriter(),reason=new Error(action);
  await w.write(encoded);
  if(action==="abort"){
   await w.abort(reason);
   check(await d.readable.getReader().closed.catch(e=>e===reason),"abort reason")
  }else{
   let closed=false;
   const close=w.close().then(()=>closed=true,e=>e);
   await new Promise(resolve=>setTimeout(resolve,0));check(!closed,"premature close");
   if(action==="cancel"){
    await d.readable.cancel(reason);check(await close===reason,"cancel reason")
   }else{
    let n=0;
    for await(const chunk of d.readable){
     check(chunk.length<=16384,"oversize chunk");
     for(const b of chunk)check(b===data[n++],"mismatch")
    }
    check(await close&&n===data.length,"incomplete output")
   }
  }
 }
 const c=new CompressionStream("brotli"),writer=c.writable.getWriter(),stop=new Error("stop");
 await writer.write(data);await c.readable.cancel(stop);
 check(await writer.closed.catch(e=>e===stop),"encoder cancel")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			f, err := r.run(ctx, "evaluate", `(async()=>{
 const check=(ok,msg)=>{if(!ok)throw new Error(msg)};
 const hello="0b028068656c6c6f03";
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

// The host drains ticks after microtasks but before the next async callback.
// Observe the turn boundary without relying on a wall-clock timer.
func TestWebBrotliYields(t *testing.T) {
	r := testRealm(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	fn, err := r.run(ctx, "evaluate", `async () => {
  let ended=false;
  const data=new Uint8Array(128*1024);
  const stream=ReadableStream.from([data]).pipeThrough(new CompressionStream("brotli"));
  const done=new Response(stream).bytes().then(bytes=>{ended=true;return bytes.length});
  await new Promise(resolve=>process.nextTick(resolve));
  const yielded=!ended;
  return (await done)>0&&yielded
 }`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Call(ctx, &Function{fn.(*Reference)}, nil)
	if err != nil || got != true {
		t.Fatalf("Brotli yielded to the next tick: %v, err: %v", got, err)
	}
}
