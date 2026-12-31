package host

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"testing/iotest"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
)

type pluginTestFiles map[string][]byte

func (f pluginTestFiles) Get(_ context.Context, key string) ([]byte, error) { return f[key], nil }
func (f pluginTestFiles) GetStream(_ context.Context, key string) (io.ReadCloser, error) {
	if f[key] == nil {
		return nil, nil
	}
	return io.NopCloser(bytes.NewReader(f[key])), nil
}
func (f pluginTestFiles) Put(_ context.Context, key string, b []byte) error { f[key] = b; return nil }
func (f pluginTestFiles) PutStream(_ context.Context, key string, r io.Reader) error {
	b, err := io.ReadAll(r)
	if err == nil {
		f[key] = b
	}
	return err
}
func (f pluginTestFiles) DeleteKeys(_ context.Context, keys []string) error {
	for _, k := range keys {
		delete(f, k)
	}
	return nil
}

func TestPluginStorageKV(t *testing.T) {
	db := initRepoFixture(t)
	kv := plugins.PluginStorage{Kind: "kv", PluginID: "one", DB: db, Active: func() bool { return true }}
	other := kv
	other.PluginID = "two"
	runRepoScript(t, `
 const [kv,other]=extra;
 eq(await kv.get("a"),null);
 eq(await kv.set("a",{toJSON(){return {a:NaN,b:[undefined],c:undefined}}},{ttlMs:60000}),1);
 const first=await kv.get("a");
 eq(first.value,{a:null,b:[null]});
 eq(first.expiresAt-first.updatedAt,60000);
 eq(await other.get("a"),null);
 eq(await kv.setIfAbsent("a",0),{ok:false});
 eq(await kv.compareAndSet("a",2,1),{ok:false});
 eq(await kv.compareAndSet("a",1,4),{ok:true,version:2});
 eq((await kv.get("a")).expiresAt,first.expiresAt);
 eq(await kv.increment("a",-.5,{ttlMs:120000,ttlMode:"create-only"}),3.5);
 eq((await kv.get("a")).expiresAt,first.expiresAt);
 eq(await kv.increment("a"),4.5);
 eq(await kv.compareAndSet("a",4,"ok",{ttlMs:null}),{ok:true,version:5});
 eq((await kv.get("a")).expiresAt,null);
 eq(await kv.setIfAbsent("ab",1),{ok:true,version:1});
 const page=await kv.list({prefix:"a",limit:1});
 eq(page.nextCursor,"a");
 eq(page.items,[await kv.get("a")]);
 eq(await kv.list({cursor:page.nextCursor}),{items:[await kv.get("ab")],nextCursor:null});
 eq(await kv.delete("a"),true);
 eq(await kv.delete("a"),false);
 `, kv, other)
}

func TestPluginStorageFiles(t *testing.T) {
	db := initRepoFixture(t)
	blobs := pluginTestFiles{}
	files := plugins.PluginStorage{Kind: "files", PluginID: "one", DB: db, Files: blobs, Active: func() bool { return true }}
	runRepoScript(t, `
 const [files]=extra;
 const text=await files.put("a","你好",{ttlMs:60000});
 eq(text.contentType,"text/plain; charset=utf-8");
 eq(text.sizeBytes,6);
 eq(text.expiresAt-text.updatedAt,60000);
 eq(await files.head("a"),text);
 eq(await files.list(),{items:[text],nextCursor:null});
 const range=await files.get("a",{range:{offset:3,length:9}});
 eq(new TextDecoder().decode(range.data),"好");
 eq(range.sizeBytes,6);
 const input=ReadableStream.from([Uint8Array.of(1,2),new Uint8Array(),Uint8Array.of(3,4)]);
 const binary=await files.putStream("a",input);
 eq(input.locked,false);
 eq(binary.sizeBytes,4);
 eq(binary.expiresAt,null);
 eq(binary.contentType,"application/octet-stream");
 const stream=await files.getStream("a",{range:{offset:1,length:2}});
 eq(stream.sizeBytes,4);
 eq([...new Uint8Array(await new Response(stream.body).arrayBuffer())],[2,3]);
 eq(await Promise.all([files.head("a"),files.delete("a")]),[binary,true]);
 eq(await files.delete("a"),false);
 eq(await files.getStream("a"),null);
 await files.put("b",Uint8Array.of(1),{contentType:"x/y"});
 `, files)
	clear(blobs)
	runRepoScript(t, `
 const [files]=extra;
 eq((await files.head("b")).contentType,"x/y");
 eq(await files.get("b"),null);
 eq(await files.getStream("b"),null);
 `, files)
}

func TestPluginStorageGate(t *testing.T) {
	kv := plugins.PluginStorage{Kind: "kv", PluginID: "one", Active: func() bool { return false }}
	files := kv
	files.Kind = "files"
	runRepoScript(t, `
 const [kv,files]=extra;
 for(const [api,methods] of [[kv,["get","set","setIfAbsent","compareAndSet","increment","delete","list"]],[files,["get","getStream","head","put","putStream","delete","list"]]]){
  for(const method of methods){
   const promise=api[method]();
   eq(promise instanceof Promise,true);
   const error=await promise.then(()=>null,e=>e);
   eq(error.name,"Error");
   const surface=api===kv?"ctx.kv":"ctx.files";
   eq(error.message,'Plugin "one" cannot invoke '+surface+' during setup(ctx) or dry-run preflight; capture '+surface+' in setup(ctx) and call it inside runtime handlers instead.');
  }
 }
 `, kv, files)
}

func TestPluginStorageValidation(t *testing.T) {
	kv := plugins.PluginStorage{Kind: "kv", PluginID: "one", DB: initRepoFixture(t), Active: func() bool { return true }}
	files := kv
	files.Kind = "files"
	files.Files = pluginTestFiles{}
	runRepoScript(t, `
 const [kv,files]=extra;
 const rejects=async(promise,cls)=>{
  const error=await promise.then(()=>null,e=>e);
  if(!(error instanceof cls))throw Error("expected "+cls.name+", got "+error)
 };
 for(const api of [kv,files]){
  await rejects(api.get(null),TypeError);
  for(const key of ["","a\0b","😀".repeat(257)])await rejects(api.get(key),RangeError);
  for(const opts of [null,[],true])await rejects(api.list(opts),TypeError);
  await rejects(api.list({limit:10001}),RangeError);
  await rejects(api.list({cursor:""}),RangeError);
  await rejects(api.list({prefix:"\0"}),RangeError);
  eq(await api.list({prefix:"",limit:10000}),{items:[],nextCursor:null});
 }
 for(const v of [undefined,Symbol(),()=>0,1n])await rejects(kv.set("k",v),TypeError);
 for(const v of [Infinity,-Infinity,NaN,"é".repeat(524288)])await rejects(kv.set("k",v),RangeError);
 for(const ttlMs of [0,-1,1.5,Number.MAX_SAFE_INTEGER])await rejects(kv.set("k",1,{ttlMs}),RangeError);
 await rejects(kv.increment("k",1,{ttlMode:"reset"}),TypeError);
 eq(await kv.get("k"),null);
 await kv.set("k","1");
 const error=await kv.increment("k").catch(e=>e);
 eq([error.name,error.message],["TypeError",'KV entry "k" cannot be incremented because its current value is not a finite number or overflowed']);
 eq((await kv.get("k")).version,1);
 await kv.set("k",Number.MAX_VALUE);
 await rejects(kv.increment("k",Number.MAX_VALUE),TypeError);
 eq((await kv.get("k")).version,2);
 await rejects(files.get("missing",{range:{offset:1,length:Number.MAX_SAFE_INTEGER}}),RangeError);
 await rejects(files.put("k",new ArrayBuffer(5)),TypeError);
 eq(await files.head("k"),null);
 `, kv, files)
}

func TestPluginStorageInvalidJSON(t *testing.T) {
	db := initRepoFixture(t)
	kv := plugins.PluginStorage{Kind: "kv", PluginID: "one", DB: db, Active: func() bool { return true }}
	if _, err := db.PluginStorage.ForPlugin("one").KVSet(t.Context(), "bad", "[", nil, 1); err != nil {
		t.Fatal(err)
	}
	runRepoScript(t, `
 const [kv]=extra;
 for(const p of [kv.get("bad"),kv.list()]){
  const error=await p.catch(e=>e);
  eq(error.message,'Stored plugin KV entry is malformed JSON for plugin "one" key "bad"');
  eq(error.cause instanceof SyntaxError,true)
 }
 eq(await kv.delete("bad"),true);
 await kv.set("\ud800",1);
 eq((await kv.get("\ud800")).key,"�");
 `, kv)
}

func TestPluginStorageUploadFailure(t *testing.T) {
	db := initRepoFixture(t)
	blobs := pluginTestFiles{}
	files := plugins.PluginStorage{Kind: "files", PluginID: "one", DB: db, Files: blobs, Active: func() bool { return true }}
	runRepoScript(t, `
 const [files]=extra;
 await files.put("key","original",{contentType:" text/plain "});
 let cancelled=false;
 const body=new ReadableStream({pull(c){c.enqueue("text")},cancel(){cancelled=true}},{highWaterMark:0});
 const e=await files.putStream("key",body).catch(e=>e);
 eq([e.name,e.message],["TypeError","Plugin file storage stream must yield Uint8Array chunks"]);
 eq([body.locked,cancelled],[false,true]);
 const old=await files.get("key");
 eq([old.contentType,new TextDecoder().decode(old.data)],["text/plain","original"]);
 `, files)
	if len(blobs) != 1 {
		t.Fatalf("unexpected blob count %d", len(blobs))
	}
}

func TestPluginStorageErrorOrder(t *testing.T) {
	kv := plugins.PluginStorage{Kind: "kv", PluginID: "one", Active: func() bool { return true }}
	files := kv
	files.Kind = "files"
	runRepoScript(t, `
 const [kv,files]=extra;
 for(const [call,cls,message] of [
  [()=>kv.set(null,NaN,null),TypeError,"Plugin storage key must be a string"],
  [()=>kv.set("",undefined,null),RangeError,"Plugin storage key must not be empty"],
  [()=>kv.set("x".repeat(512)+"\0",1),RangeError,"Plugin storage key exceeds maximum length of 512 characters"],
  [()=>kv.set("a",undefined,null),TypeError,"Plugin KV value must be JSON-serializable"],
  [()=>kv.compareAndSet("a",0,NaN,[]),RangeError,"Plugin KV expectedVersion must be a positive integer"],
  [()=>kv.compareAndSet("a",1,NaN,[]),RangeError,"Plugin KV numeric value must be finite"],
  [()=>kv.compareAndSet("a",1,0,[]),TypeError,"Plugin KV compareAndSet options must be an object"],
  [()=>kv.increment("a",Infinity,null),RangeError,"Plugin KV increment delta must be a finite number"],
  [()=>kv.increment("a",1,{ttlMode:"bad"}),TypeError,"Plugin KV increment ttlMode requires ttlMs"],
  [()=>kv.increment("a",1,{ttlMs:1,ttlMode:"bad"}),TypeError,'Plugin KV increment ttlMode must be "reset" or "create-only"'],
  [()=>kv.increment("a",1,{ttlMs:0,ttlMode:"bad"}),TypeError,'Plugin KV increment ttlMode must be "reset" or "create-only"'],
  [()=>kv.setIfAbsent("a",1,{ttlMs:null}),TypeError,"Plugin storage ttlMs must be a finite positive integer"],
  [()=>files.list({prefix:"x".repeat(512)+"\0"}),RangeError,"Plugin storage list prefix must not contain NUL characters"],
  [()=>files.list({limit:"3"}),TypeError,"Plugin storage list limit must be a positive integer"],
  [()=>files.put("x",false,null),TypeError,"Plugin file storage data must be a Uint8Array or string"],
  [()=>files.putStream("x",{},null),TypeError,"Plugin file storage body must be a ReadableStream"],
  [()=>files.put("x","",{contentType:" ",ttlMs:0}),TypeError,"Plugin file storage contentType must be a non-empty string"],
  [()=>files.getStream("x",{range:{offset:-1}}),TypeError,"Plugin file read range offset and length must be numbers"],
  [()=>files.get("x",{range:{offset:-1,length:0}}),RangeError,"FileStore: invalid byte range offset (-1)"]
 ]){
  const e=await call().catch(e=>e);
  eq([e.name,e.message],[cls.name,message])
 }
 `, kv, files)
}

func TestPluginStorageExpiry(t *testing.T) {
	db := initRepoFixture(t)
	blobs := pluginTestFiles{}
	kv := plugins.PluginStorage{Kind: "kv", PluginID: "one", DB: db, Active: func() bool { return true }}
	files := kv
	files.Kind = "files"
	files.Files = blobs
	runRepoScript(t, `
 const [kv,files]=extra;
 let now=100;
 Date.now=()=>now;
 await kv.set("a",1,{ttlMs:10});
 await kv.set("b",1,{ttlMs:10});
 const source=new ReadableStream({pull(c){now=105;c.enqueue(Uint8Array.of(1));c.close()}},{highWaterMark:0});
 const meta=await files.putStream("f",source,{ttlMs:5});
 eq([meta.updatedAt,meta.expiresAt],[105,110]);
 now=109;
 eq((await kv.get("a")).version,1);
 eq(await files.head("f"),meta);
 now=110;
 eq(await kv.get("a"),null);
 eq(await kv.compareAndSet("a",1,0),{ok:false});
 eq(await kv.delete("b"),false);
 eq(await kv.setIfAbsent("a",3),{ok:true,version:1});
 eq(await files.head("f"),null);
 eq(await files.delete("f"),false);
 `, kv, files)
	if len(blobs) != 0 {
		t.Fatal("expired blob survived delete")
	}
}

type pluginDeleteFailure struct{ pluginTestFiles }

func (pluginDeleteFailure) DeleteKeys(context.Context, []string) error {
	return errors.New("delete failed")
}

func TestPluginStorageDeleteFailure(t *testing.T) {
	db := initRepoFixture(t)
	files := plugins.PluginStorage{Kind: "files", PluginID: "one", DB: db, Files: pluginDeleteFailure{pluginTestFiles{}}, Active: func() bool { return true }}
	runRepoScript(t, `
 const [files]=extra;
 await files.put("a","abc");
 const e=await files.delete("a").catch(e=>e);
 eq(e.message,"delete failed");
 eq(await files.head("a"),null);
 `, files)
}

func TestPluginStorageKVOrder(t *testing.T) {
	kv := plugins.PluginStorage{Kind: "kv", PluginID: "one", DB: initRepoFixture(t), Active: func() bool { return true }}
	runRepoScript(t, `
 const [kv]=extra;
 eq(await Promise.all([kv.set("k","first"),kv.set("k","second")]),[1,2]);
 eq((await kv.get("k")).value,"second");
 eq(await Promise.all([kv.setIfAbsent("a",1),kv.setIfAbsent("a",2)]),[{ok:true,version:1},{ok:false}]);
 const [failed,deleted,row]=await Promise.all([kv.increment("k").catch(e=>e.name),kv.delete("k"),kv.get("k")]);
 eq([failed,deleted,row],["TypeError",true,null]);
 `, kv)
}

func TestPluginStorageFileStream(t *testing.T) {
	for _, tc := range []struct{ name, script string }{
		{"range", `const r=await reader({offset:1,length:1});eq([...(await r.read()).value],[2]);await closed(r)`},
		{"empty", `await closed(await reader({offset:1,length:0}))`},
		{"chunk", `const r=await reader();eq((await r.read()).value.length,65536);eq((await r.read()).done,true)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := plugins.PluginStorage{Kind: "files", PluginID: "one", DB: initRepoFixture(t), Files: pluginTestFiles{}, Active: func() bool { return true }}
			runRepoScript(t, `
 const [files]=extra;
 const bytes=new Uint8Array(65536);bytes[1]=2;
 await files.put("k",bytes);
 const reader=async range=>(await files.getStream("k",{range})).body.getReader();
 async function closed(r){
  eq(await Promise.race([r.closed.then(()=>true),Promise.resolve().then(()=>false)]),true);
  eq((await r.read()).done,true)
 }
 `+tc.script, files)
		})
	}
}

type pluginReadStore struct {
	pluginTestFiles
	stream *pluginTestReader
}

func (f pluginReadStore) GetStream(context.Context, string) (io.ReadCloser, error) {
	return f.stream, nil
}

type pluginTestReader struct {
	io.Reader
	closes   int
	closeErr error
}

func (r *pluginTestReader) Close() error {
	r.closes++
	return r.closeErr
}

func TestPluginStorageRangeCleanup(t *testing.T) {
	for _, tc := range []struct {
		name     string
		source   io.Reader
		closeErr error
		script   string
	}{
		{"complete", iotest.OneByteReader(bytes.NewReader([]byte("ab"))), nil, `
  eq([...(await r.read()).value],[97]);
  eq([...(await r.read()).value],[98]);
  eq(await Promise.race([r.closed.then(()=>true),Promise.resolve().then(()=>false)]),true)
 `},
		{"cancel", bytes.NewReader([]byte("ab")), nil, `await r.cancel();await r.closed;eq((await r.read()).done,true)`},
		{"cancel error", bytes.NewReader([]byte("ab")), errors.New("close failed"), `eq(await r.cancel().catch(e=>e.message),"close failed");await r.closed`},
		{"read error", iotest.ErrReader(errors.New("read failed")), errors.New("close failed"), `
  const failure=await r.read().catch(e=>e);
  eq(failure.message,"read failed");
  eq(await r.closed.catch(e=>e===failure),true)
 `},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := &pluginTestReader{Reader: tc.source, closeErr: tc.closeErr}
			files := plugins.PluginStorage{Kind: "files", PluginID: "one", DB: initRepoFixture(t), Files: pluginReadStore{pluginTestFiles{}, stream}, Active: func() bool { return true }}
			runRepoScript(t, `
 const [files]=extra;
 await files.put("k","ab");
 const r=(await files.getStream("k",{range:{offset:0,length:2}})).body.getReader();
 `+tc.script, files)
			if stream.closes != 1 {
				t.Fatalf("close count = %d", stream.closes)
			}
		})
	}
}
