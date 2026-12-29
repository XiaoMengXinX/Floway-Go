package host

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/platform"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
)

func TestFileStoreSDK(t *testing.T) {
	ctx := t.Context()
	module, err := testRealm(t).load(ctx, "file:///file-store/index.mjs", plugins.LoadOptions{
		PluginID: "file-store", HostImport: ServerImport,
		Source: `export default resolve=>({
 async setup(){
  const p=resolve("@floway-dev/platform"),check=(ok,label)=>{if(!ok)throw Error(label)};
  const range={offset:1,length:2};
  check(p.validateFileStoreByteRange(range)===range,"range identity");
  for(const [r,msg] of [[{offset:-1,get length(){throw Error("early length")}},"invalid byte range offset (-1)"],[{offset:1,length:0.5},"invalid byte range length (0.5)"],[{offset:Number.MAX_SAFE_INTEGER,length:1},"byte range exceeds safe integer bounds (9007199254740991+1)"]]){
   try{p.validateFileStoreByteRange(r);throw Error("range accepted")}catch(e){check(e instanceof RangeError&&e.message==="FileStore: "+msg,String(e))}
  }
  let data,opens=0,uploads=0;
  const base={
   async putStream(key,s){uploads++;check(key==="pack","key");data=await new Response(s).bytes()},
   async get(key,r){return r?data.slice(r.offset,r.offset+r.length):data},
   async getStream(key,r){opens++;return ReadableStream.from([await this.get(key,r)])}
  };
  const options={underlying:base,virtualKeyPrefix:"v:",allocatePackFileKey:async()=>"pack"};
  const pack=new p.PackFileStore(options);
  try{new p.PackFileStore({});throw Error("missing prefix")}catch(e){check(e instanceof TypeError,"prefix type")}
  try{new p.PackFileStore({...options,virtualKeyPrefix:""});throw Error("empty prefix")}catch(e){
   check(e.message==="PackFileStore: virtualKeyPrefix must be non-empty","prefix error")
  }
  const passthrough=new p.PackFileStore({...options,underlying:{
   async get(...args){return args},async getStream(...args){return args},
   async put(){return 1},async putStream(){return 2}
  }});
  for(const fn of ["get","getStream"]){
   check((await passthrough[fn]("outside")).length===1,fn+" arity");
   check((await passthrough[fn]("outside",range))[1]===range,fn+" range")
  }
  check(await passthrough.put("outside",data)===undefined&&await passthrough.putStream("outside",null)===undefined,"put results");
  try{p.openFileStoreWriteStream({putStream(){}},"bad");throw Error("sync upload")}catch(e){check(e instanceof TypeError,"upload type")}
  let received;
  const raw=p.openFileStoreWriteStream({async putStream(_,s){for await(const b of s)received=b}},"raw");
  const chunk={};
  await raw.write(chunk);await raw.finish();check(received===chunk,"missing byteLength");
  check(pack.getPackFileKey()===null,"early key");
  await pack.put("v:empty",new Uint8Array());
  await pack.put("v:a",Uint8Array.of(1,2,3));
  await pack.putStream("v:b",ReadableStream.from([new Uint8Array(),Uint8Array.of(4,5)]));
  check(await pack.commit()==="pack"&&uploads===1&&data.join()==="1,2,3,4,5","pack upload");
  check((await pack.get("v:a",range)).join()==="2,3","range");
  const a=await pack.getStream("v:a");
  check(opens===0,"prefetch");
  check((await new Response(a).bytes()).join()==="1,2,3","first slice");
  check((await new Response(await pack.getStream("v:b")).bytes()).join()==="4,5"&&opens===1,"reuse");
  const opened=Promise.withResolvers(),pending=Promise.withResolvers(),cancelled=Promise.withResolvers();
  base.getStream=()=>{opened.resolve();return pending.promise};
  const early=(await pack.getStream("v:a")).getReader();
  const read=early.read();await opened.promise;
  await early.cancel("early");await read;
  pending.resolve(new ReadableStream({cancel(reason){cancelled.resolve(reason)}}));
  check(await cancelled.promise===undefined,"late cancellation");
  const closing=Promise.withResolvers(),release=Promise.withResolvers();
  base.getStream=async()=>new ReadableStream({
   start(c){c.enqueue(Uint8Array.of(4,5))},
   cancel(){closing.resolve();return release.promise}
  });
  const last=(await pack.getStream("v:b")).getReader();
  check((await last.read()).value.join()==="4,5","last slice");
  await closing.promise;
  let finished=false;
  const done=last.read().then(r=>finished=r.done);
  await Promise.resolve();await Promise.resolve();
  check(!finished,"premature done");release.resolve();await done;check(finished,"missing done");
  const retiring=Promise.withResolvers(),retired=Promise.withResolvers(),controllers=[];
  base.getStream=async()=>new ReadableStream({
   start(c){controllers.push(c)},
   cancel(){retiring.resolve();return retired.promise}
  },{highWaterMark:0});
  const first=(await pack.getStream("v:a")).getReader(),second=(await pack.getStream("v:a")).getReader();
  const firstRead=first.read(),secondRead=second.read();
  await Promise.resolve();
  check(controllers.length===2,"independent active readers");
  controllers[0].enqueue(data);await firstRead;await first.closed;
  controllers[1].enqueue(data);await secondRead;await retiring.promise;
  const next=(await pack.getStream("v:b")).getReader(),nextRead=next.read();
  await Promise.resolve();
  check(controllers.length===3,"replacement visible before cancellation");
  controllers[2].enqueue(data.subarray(3));retired.resolve();
  await Promise.all([second.closed,nextRead,next.closed]);
  const deferred=await pack.getStream("v:a");
  await pack.close();
  try{await deferred.getReader().read();throw Error("read after close")}catch(e){
   check(e.message==="PackFileStore: pack closed before reading (pack)",String(e))
  }
  check(await pack.get("v:a")===null&&pack.getPackFileKey()==="pack","closed");
  const failure=Error("upload");
  const writer=p.openFileStoreWriteStream({async putStream(){throw failure}},"bad");
  try{await writer.write(Uint8Array.of(1));throw Error("write resolved")}catch(e){check(e===failure,"write failure")}
  await writer.abort()
 }
})`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := module.Setup(ctx, object()); err != nil {
		t.Fatal(err)
	}
}

type uploadStore struct {
	platform.FileStore
	data []byte
}

func (s *uploadStore) PutStream(_ context.Context, key string, r io.Reader) error {
	if key == "stop" {
		if _, err := io.ReadFull(r, make([]byte, 1)); err != nil {
			return err
		}
		return errors.New("store stopped")
	}
	b, err := io.ReadAll(r)
	s.data = b
	return err
}

func TestNativeFileUpload(t *testing.T) {
	store := new(uploadStore)
	platform.InitFileStore(store)
	t.Cleanup(func() { platform.InitFileStore(nil) })
	ctx := t.Context()
	module, err := testRealm(t).load(ctx, "file:///upload/index.mjs", plugins.LoadOptions{
		PluginID: "upload", HostImport: ServerImport,
		Source: `export default resolve=>({
 async setup(){
  const files=resolve("@floway-dev/platform").getFileStore();
  let pulls=0,cancelled=false;
  const src=new ReadableStream({
   pull(c){if(++pulls>1)throw Error("extra read");c.enqueue(Uint8Array.of(1,2))},
   cancel(){cancelled=true}
  },{highWaterMark:0});
  try{await files.putStream("stop",src);throw Error("upload resolved")}
  catch(e){if(e.message!=="store stopped")throw e}
  if(src.locked||!cancelled||pulls!==1)throw Error("failed upload cleanup");
  const ok=ReadableStream.from([new Uint8Array(),new Uint8Array(65536).fill(7),Uint8Array.of(8)]);
  await files.putStream("ok",ok);
  if(ok.locked)throw Error("stream still locked")
 }
})`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = module.Setup(ctx, object()); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(store.data, append(bytes.Repeat([]byte{7}, 65536), 8)) {
		t.Fatalf("unexpected upload (%d bytes)", len(store.data))
	}
}
