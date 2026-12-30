package host

import (
	"testing"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
)

func TestLibraryExports(t *testing.T) {
	ctx := t.Context()
	module, err := testRealm(t).load(ctx, "file:///library-exports/index.mjs", plugins.LoadOptions{
		PluginID: "library-exports", HostImport: ServerImport,
		Source: `export default resolve=>({
 async setup(){
  const j=resolve("@floway-dev/json-shared");
  const check=(ok,label)=>{if(!ok)throw Error(label)};
  const raw=JSON.rawJSON("true");
  check(j.isRawJson(raw)&&!j.isRawNumber(raw)&&!j.isJsonNumber(raw)&&!j.isRawJson({rawJSON:"true"}),"raw predicate");
  check(j.isRawNumber(JSON.rawJSON("-0"))&&j.replaceJsonValue(raw,"")===raw,"raw identity");
  check(new TextDecoder().decode(j.encodeJsonBody([raw,JSON.rawJSON('"\\u0061"')]))==='[true,"\\u0061"]',"raw encoding");
  const result={toJSON(){throw Error("second replacement")}};
  let reads=0;
  const source={get toJSON(){reads++;return function(key){check(this===source&&key==="1","receiver");return result}}};
  check(j.replaceJsonValue(source,"1")===result&&reads===1,"replacement");
  check(j.replaceJsonValue(Object.assign(new Boolean(false),{valueOf:()=>true}),"")===false,"boolean slot");
  check(j.replaceJsonValue(Object.assign(()=>0,{toJSON:()=>1}),"")===undefined,"function");
  const blob=(encoding,n)=>({kind:"blob",blob:{fileKey:"k",encoding,rawByteLength:n,textByteLength:n,jsonEscapedByteLength:n}});
  const text=j.createLazyText([blob("utf8",8)]),binary=j.createLazyText([blob("base64-binary",12)]);
  const calls=[],data=new TextEncoder().encode("abcdefgh");
  const store={async get(key,range){
   check(this===store&&key==="k","store receiver");
   calls.push(range?[range.offset,range.length]:null);
   return range?data.slice(0,range.length):data
  }};
  check(await j.readLazyTextPrefix("a😀b",2)==="a😀","UTF-16 cut");
  check(await j.readLazyTextPrefix(text,1,store)==="a","text prefix");
  check((await j.readLazyBase64PrefixBytes(binary,2,store)).toHex()==="6162","binary prefix");
  check((await j.readLazyBase64Bytes(binary,store)).toHex()===data.toHex(),"full read");
  check(JSON.stringify(calls)==="[[0,4],[0,2],null]","ranges");
  const cause=new Error("read");
  async function fails(p,message,expected){
   try{await p}catch(e){
    check(e instanceof j.LazyTextBlobError&&e.name==="LazyTextBlobError"&&e.message===message&&e.cause===expected,String(e));
    return
   }
   throw Error("expected "+message)
  }
  await fails(j.readLazyTextPrefix(text,1,{get(){throw cause}}),"Failed to read external lazy-text blob: k",cause);
  await fails(j.readLazyTextPrefix(text,1,{get:()=>data.slice(0,3)}),"External lazy-text blob truncated: k (expected at least 4 bytes, got 3)");
  const p=resolve("@floway-dev/upstream/client-profiles");
  check(p.FINGERPRINT_PREFIX_CHARS===21&&p.firstUserFingerprintNeedsPrefix(text)&&!p.firstUserFingerprintNeedsPrefix(j.concatTextValues("字".repeat(7),text)),"fingerprint");
  const d=resolve("@floway-dev/translate/decision");
  const parts=[{name:"request",value:JSON.stringify({model:"m",state:"[a]",assets:{"[a]":{part:"image"}},questions:{q:{type:"noul",instructions:"Same?"}}})},
   {name:"image",value:{lazyBase64:binary,byteLength:12}}];
  await fails(d.parseSystemOneMultipartRequest(parts),"Cannot unspill LazyText without a fileStore");
  const parsed=await d.parseSystemOneMultipartRequest(parts,{get(key,range){
   check(key==="k"&&range.offset===0&&range.length===8,"multipart range");
   return Uint8Array.of(137,80,78,71,13,10,26,10)
  }});
  check(parsed.model==="m"&&j.isLazyText(parsed.request.raw.assets["[a]"].data_base64),"lazy asset");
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

func TestAttemptRetentionExport(t *testing.T) {
	ctx := t.Context()
	module, err := testRealm(t).load(ctx, "file:///retention/index.mjs", plugins.LoadOptions{
		PluginID: "retention", HostImport: ServerImport,
		Source: `export default resolve=>({
 async setup(){
  const {createAttemptRetentionController:create}=resolve("@floway-dev/upstream");
  const scope=new AbortController(),client=new AbortController();
  const options={scopeSignal:scope.signal,clientSignal:client.signal,drainTimeoutMs:1};
  let retained=0,timeout;
  const done=new Promise(resolve=>{timeout=resolve});
  const hooks={...options,onTimeout(reason){if(this!==hooks)throw Error("timeout receiver");timeout(reason)}};
  const a=create(hooks);
  hooks.onRetained=function(){if(this!==hooks)throw Error("retained receiver");retained++};
  if(Object.keys(a).join()!=="signal,control,retained,abort,dispose"||Object.keys(a.control).join()!=="foregroundAborted,arm,disarm")throw Error("controller fields");
  const stopped=create(options);
  stopped.control.arm();
  stopped.abort("stop");
  const b=create(options),c=create(options),d=create(options);
  a.control.arm();b.control.arm();d.dispose();d.dispose();
  client.abort("client");
  if(!a.control.foregroundAborted||a.retained||a.signal.aborted)throw Error("client alone");
  scope.abort("scope");
  if(!a.retained||retained!==1||a.signal.aborted||c.signal.reason!=="scope"||d.signal.aborted)throw Error("scope");
  if(!stopped.retained||stopped.signal.reason!=="stop")throw Error("prior abort");
  stopped.dispose();
  b.control.disarm();
  if(b.signal.reason!=="client"||!b.retained||create(options).signal.reason!=="scope")throw Error("disarm");
  const reason=await done;
  if(reason!==a.signal.reason||reason.message!=="Client disconnect drain timeout")throw Error("timeout");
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
