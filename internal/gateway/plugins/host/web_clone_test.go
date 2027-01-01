package host

import (
	"testing"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
)

func TestWebStructuredClone(t *testing.T) {
	r := testRealm(t)
	ctx := t.Context()
	module, err := r.load(ctx, "file:///clone/index.mjs", plugins.LoadOptions{
		PluginID: "clone", HostImport: ServerImport,
		Source: `export default resolve=>({setup(){
 const {cloneValue}=resolve("@floway-dev/upstream-control-plane");
 const check=(ok,label)=>{if(!ok)throw new Error(label)};
 const buffer=new ArrayBuffer(16),bytes=new Uint16Array(buffer,2,4),view=new DataView(buffer,4,5);
 view.setUint8(0,7);
 buffer.constructor=null;bytes.constructor=null;
 const date=new Date(123),pattern=/test/gi,error=new TypeError("bad");
 error.cause=error;pattern.lastIndex=3;
 const a=new Array(6);
 a[2]=a;
 Object.defineProperty(a,"__proto__",{value:date,enumerable:true});a.constructor=pattern;
 const source={a,bytes,view,buffer,date,pattern,error,map:new Map([[date,new Set([a,error,view,bytes,pattern])]])};
 for(const copy of [structuredClone,cloneValue]){
  const c=copy(source,{transfer:[]});
  check(c.view.buffer===c.buffer&&c.bytes.buffer===c.buffer&&buffer!==c.buffer,"buffer identity");
  check(c.view.byteOffset===4&&c.view.byteLength===5&&c.bytes.byteOffset===2&&c.bytes.length===4,"view bounds");
  check(c.view.getUint8(0)===7,"bytes");c.view.setUint8(0,9);
  check(view.getUint8(0)===7&&new Uint8Array(c.bytes.buffer)[4]===9,"independent storage");
  check(c.a.length===6&&!(0 in c.a)&&!(5 in c.a)&&c.a[2]===c.a,"sparse cycle");
  check(Object.getPrototypeOf(c.a)===Array.prototype&&c.a.__proto__===c.date&&c.a.constructor===c.pattern,"own fields");
  check(c.date.getTime()===123&&(c.date instanceof Date)===(copy===structuredClone),"date prototype");
  check(c.pattern.flags==="gi"&&c.pattern.lastIndex===0,"regexp");
  check(c.error instanceof TypeError&&c.error.message==="bad"&&c.error.cause===c.error,"error cycle");
  for(const v of [c.a,c.error,c.view,c.bytes,c.pattern])check(c.map.get(c.date).has(v),"alias")
 }
 const ex=new DOMException("bad","SyntaxError"),boxed=Object(42n);
 const extra=structuredClone([ex,ex,boxed,boxed],null);
 check(extra[0]===extra[1]&&extra[0].name==="SyntaxError"&&extra[0].message==="bad","DOMException");
 check(extra[2]===extra[3]&&extra[2]!==boxed&&extra[2].valueOf()===42n,"boxed bigint");
 check(!Object.hasOwn(structuredClone(new Error()),"cause"),"absent cause");
 for(const v of [()=>{},Symbol(),Object(Symbol()),Promise.resolve(),new WeakMap(),new WeakSet(),new WeakRef({}),new FinalizationRegistry(()=>{}),new URLSearchParams()]){
  try{structuredClone({v})}catch(e){if(e instanceof DOMException&&e.name==="DataCloneError"&&e.code===25)continue;throw e}
  throw new Error("expected DataCloneError")
 }
 for(const args of [[],[{},1]]){
  try{structuredClone(...args)}catch(e){if(e instanceof TypeError)continue;throw e}
  throw new Error("expected TypeError")
 }
}})`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := module.Setup(ctx, object()); err != nil {
		t.Fatal(err)
	}
}

func TestWebCloneViewBounds(t *testing.T) {
	_, err := testRealm(t).run(t.Context(), "inspect", nil, `()=>{
 for(const C of [Uint16Array,DataView]){
  const b=new ArrayBuffer(8,{maxByteLength:16}),v=new C(b,2,2);
  b.resize(0);
  let err;try{structuredClone(v,{transfer:[b]})}catch(e){err=e}
  if(err?.name!=="DataCloneError"||b.detached)throw Error(C.name+" out of bounds "+err);
  b.resize(8);
  for(const name of ["buffer","byteOffset","length","byteLength"])Object.defineProperty(v,name,{get(){throw Error(name)}});
  const copy=structuredClone(v);
  if(copy.byteOffset!==2||copy.byteLength!==(C===DataView?2:4))throw Error(C.name+" view bounds")
 }
}`)
	if err != nil {
		t.Fatal(err)
	}
}
