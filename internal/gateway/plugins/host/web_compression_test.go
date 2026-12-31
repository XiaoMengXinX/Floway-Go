package host

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"hash/crc32"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWebCompressionStream(t *testing.T) {
	r := testRealm(t)
	const incremental = `
  const stream=new CompressionStream(format),w=stream.writable.getWriter();
  const data=new Uint8Array(196608);
  let x=1;
  for(let i=0;i<data.length;i++){
   x^=x<<13;x^=x>>>17;x^=x<<5;data[i]=x
  }
  let encoded=0,decoded=0;
  const first=Promise.withResolvers();
  const output=stream.readable.pipeThrough(new TransformStream({transform(v,c){
   encoded+=v.length;c.enqueue(v)
  }})).pipeThrough(new DecompressionStream(format));
  const consume=(async()=>{
   for await(const chunk of output){
    first.resolve();
    for(const b of chunk)if(b!==data[decoded++])throw new Error(format+" data mismatch")
   }
  })();
  for(let i=0;i<data.length;i+=32768)await w.write(data.subarray(i,i+32768));
  await first.promise;
  check(encoded>32768&&decoded>0,format+" before close: "+[encoded,decoded]);
  await w.close();await consume;
  check(decoded===data.length,format+" length: "+decoded)`
	for _, tc := range []struct{ name, body string }{
		{"incremental/gzip", `const format="gzip";` + incremental},
		{"incremental/deflate", `const format="deflate";` + incremental},
		{"incremental/deflate-raw", `const format="deflate-raw";` + incremental},
		{"split", `
 for(const [format,parts] of Object.entries(samples)){
  const stream=new DecompressionStream(format),w=stream.writable.getWriter(),r=stream.readable.getReader();
  for(const [i,hex] of parts.entries()){
   for(const b of Uint8Array.fromHex(hex))await w.write(Uint8Array.of(b));
   await readText(r,format,i===0?"hello":" world!")
  }
  await w.close();check((await r.read()).done,format+" done")
 }`},
		{"beforeTrailer", `
 for(const [format,tail] of [["gzip",8],["deflate",4]]){
  const data=Uint8Array.fromHex(samples[format].join(""));
  const stream=new DecompressionStream(format),w=stream.writable.getWriter(),r=stream.readable.getReader();
  await w.write(data.subarray(0,-tail));
  await readText(r,format,"hello world!");
  await w.write(data.subarray(-tail));await w.close();
  check((await r.read()).done,format+" after trailer")
 }`},
		{"empty", `
 for(const format of formats){
  for(const input of [[],[new Uint8Array()]]){
   const out=ReadableStream.from(input).pipeThrough(new CompressionStream(format)).pipeThrough(new DecompressionStream(format));
   check((await out.getReader().read()).done,format+" empty output")
  }
 }`},
		{"corruptWrite", `
 for(const [format,tail,truncate] of [["gzip",8,0],["gzip",8,4],["gzip",4,0],["deflate",4,0]]){
  const bytes=Uint8Array.fromHex(samples[format].join(""));
  bytes[bytes.length-tail]^=1;
  const d=new DecompressionStream(format),r=d.readable.getReader(),w=d.writable.getWriter();
  const result=r.read().then(x=>"delivered "+x.value?.length,e=>e.code);
  await w.write(bytes.subarray(0,bytes.length-truncate));
  const code=await w.close().catch(e=>e.code);
  check(code==="Z_DATA_ERROR"&&await result===code,format+" corrupt write: "+code+"/"+await result)
 }
 for(const id of [1,2]){
  const d=new DecompressionStream("deflate"),w=d.writable.getWriter();
  await w.write(Uint8Array.of(0x78,0x20,0,0,0,id));
  const code=await w.close().catch(e=>e.code);
  check(code==="Z_NEED_DICT","dictionary "+id+": "+code)
 }`},
		{"errors", `
 for(const [format,parts] of Object.entries(samples)){
  const data=Uint8Array.fromHex(parts.join(""));
  const badTrailers=format==="gzip"?[8,4]:format==="deflate"?[4]:[];
  for(const [chunks,code] of [
   ...badTrailers.map(n=>{
    const tail=data.slice(-n);tail[0]^=1;
    return [[data.subarray(0,-n),tail],"Z_DATA_ERROR"]
   }),
   [[Uint8Array.of(255,255)],"Z_DATA_ERROR"],
   [[data.subarray(0,-1)],"Z_BUF_ERROR"],
   [[data,Uint8Array.of(0)],"ERR_TRAILING_JUNK_AFTER_STREAM_END"]
  ]){
   const stream=new DecompressionStream(format),w=stream.writable.getWriter(),r=stream.readable.getReader();
   for(const chunk of chunks)await w.write(chunk);
   const errors=await Promise.all([w.close(),w.closed,r.closed].map(p=>p.catch(e=>e)));
   for(const e of errors)check(e instanceof TypeError&&e.code===code,format+" "+code+" got "+e+" "+e?.code)
  }
 }`},
		{"closing", `
 for(const C of [CompressionStream,DecompressionStream]){
  const stream=new C("gzip"),writer=stream.writable.getWriter();
  await writer.write(C===CompressionStream?new TextEncoder().encode("hello world!"):Uint8Array.fromHex(samples.gzip.join("")));
  const close=writer.close(),abort=writer.abort(new Error("late abort"));
  const body=C===CompressionStream?stream.readable.pipeThrough(new DecompressionStream("gzip")):stream.readable;
  const [text]=await Promise.all([new Response(body).text(),close,abort,writer.closed]);
  check(text==="hello world!","lost output on "+C.name)
 }`},
		{"lateAbort", `
 const data=new Uint8Array(1<<20);
 data[0]=17;data[data.length-1]=42;
 const compressed=await new Response(ReadableStream.from([data]).pipeThrough(new CompressionStream("gzip"))).arrayBuffer();
 const stream=new DecompressionStream("gzip"),writer=stream.writable.getWriter();
 await writer.write(new Uint8Array(compressed));
 let closed=false;
 const close=writer.close().then(()=>{closed=true});
 await turn();check(!closed,"expected backpressure");
 const abort=writer.abort(new Error("late abort"));
 const [bytes]=await Promise.all([new Response(stream.readable).bytes(),close,abort,writer.closed]);
 check(bytes.length===data.length&&bytes[0]===17&&bytes.at(-1)===42,"truncated decompressed body")`},
		{"cancel", `
 for(const C of [CompressionStream,DecompressionStream]){
  const stream=new C("gzip"),w=stream.writable.getWriter(),r=stream.readable.getReader();
  await w.write(Uint8Array.of(31));
  const e=new Error("cancelled");
  await r.cancel(e);
  check(await w.closed.catch(reason=>reason===e),"cancel reason "+C.name)
 }
 const bytes=new Uint8Array(1<<20);
 const compressed=await new Response(ReadableStream.from([bytes]).pipeThrough(new CompressionStream("gzip"))).arrayBuffer();
 for(const side of ["read","write"]){
  const stream=new DecompressionStream("gzip"),w=stream.writable.getWriter(),r=stream.readable.getReader();
  await w.write(new Uint8Array(compressed));
  const e=new Error("stop");
  if(side==="read"){
   let closed=false;
   const close=w.close().then(()=>closed=true,reason=>reason);
   await turn();check(!closed,"closed with a full readable queue");
   await r.cancel(e);check(await close===e,"close after cancel")
  }else{
   await w.abort(e);check(await r.closed.catch(reason=>reason===e),"abort reason")
  }
  check(await w.closed.catch(reason=>reason===e),"writer reason "+side)
 }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			f, err := r.run(ctx, "evaluate", `(async()=>{
 const check=(ok,msg)=>{if(!ok)throw new Error(msg)};
 const turn=()=>new Promise(resolve=>setTimeout(resolve,0));
 async function readText(r,format,expected){
  let text="";
  while(text.length<expected.length){
   const {value,done}=await r.read();
   check(!done,format+" early end");
   text+=new TextDecoder().decode(value)
  }
  check(text===expected,format+" expected "+expected+", got "+text)
 }
 // Node zlib streams with Z_SYNC_FLUSH after "hello", then end(" world!").
 const samples={
  gzip:["1f8b0800000000000013ca48cdc9c907000000ffff","5328cf2fca495104006dc2b4030c000000"],
  deflate:["789cca48cdc9c907000000ffff","5328cf2fca495104001e89047e"],
  "deflate-raw":["ca48cdc9c907000000ffff","5328cf2fca49510400"]
 };
 const formats=Object.keys(samples);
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

func TestWebGzipOptionalHeader(t *testing.T) {
	var compressed, out bytes.Buffer
	w := gzip.NewWriter(&compressed)
	w.Extra = []byte{1, 2, 3}
	w.Name = strings.Repeat("x", 5000)
	w.Comment = "comment"
	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	// gzip.Writer emits the optional fields without FHCRC.
	n := 10 + 2 + len(w.Extra) + len(w.Name) + 1 + len(w.Comment) + 1
	header := compressed.Next(n)
	header[3] |= 2
	data := binary.LittleEndian.AppendUint16(header[:n:n], uint16(crc32.ChecksumIEEE(header)))
	data = append(data, compressed.Bytes()...)
	if err := decompressTo("gzip", &out, bytes.NewReader(data)); err != nil || out.String() != "hello" {
		t.Fatalf("decoded %q, err %v", out.String(), err)
	}
	data[n] ^= 1
	out.Reset()
	if err := decompressTo("gzip", &out, bytes.NewReader(data)); err == nil || out.Len() != 0 {
		t.Fatalf("bad header CRC decoded %q, err %v", out.String(), err)
	}
}

func TestGzipChecksumOutputBoundary(t *testing.T) {
	// Node gzipSync on repeated "A", with the low bit of the CRC flipped.
	// The last output buffer is discarded even when it is exactly full.
	r := testRealm(t)
	for _, tc := range []struct {
		size, delivered int
		input           string
	}{
		{16384, 0, "1f8b0800000000000013edc13101000000c2a06ceb5fca183e40010000000000000000000000000000006f03adc34a9600400000"},
		{16385, 16384, "1f8b0800000000000013edc13101000000c2a06ceb5fca183e400100000000000000000000000000000077038a3b2f0c01400000"},
		{32768, 16384, "1f8b0800000000000013edc181000000008020b6fda516a90a0000000000000000000000000000000000000000000000000000000000000018dfde336700800000"},
		{50000, 49152, "1f8b0800000000000013edc1010d000000c2a06cef5fca1e0e280000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000009e0ce6050ad350c30000"},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		f, err := r.run(ctx, "evaluate", `(async()=>{
 const d=new DecompressionStream("gzip"),w=d.writable.getWriter();
 const output=(async()=>{
  let total=0;
  try{for await(const chunk of d.readable)total+=chunk.length}
  catch(e){if(e.code==="Z_DATA_ERROR")return String(total);throw e}
  throw Error("corrupt stream succeeded")
 })();
 await w.write(Uint8Array.fromHex("`+tc.input+`"));
 await w.close().catch(()=>{});
 return output
})`)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		got, err := Call(ctx, &Function{f.(*Reference)}, nil)
		cancel()
		if err != nil || got != strconv.Itoa(tc.delivered) {
			t.Errorf("size %d: delivered %v before error, want %d (err %v)", tc.size, got, tc.delivered, err)
		}
	}
}
