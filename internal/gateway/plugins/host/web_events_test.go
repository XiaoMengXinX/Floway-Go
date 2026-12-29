package host

import "testing"

func TestWebEventSemantics(t *testing.T) {
	r := testRealm(t)
	ctx := t.Context()
	fn, err := r.run(ctx, "evaluate", `(()=>{
 const check=(value,label)=>{if(!value)throw new Error(label)};
 for(const [key,value] of Object.entries({CONNECTING:0,OPEN:1,CLOSING:2,CLOSED:3})){
  for(const obj of [WebSocket,WebSocket.prototype]){
   const d=Object.getOwnPropertyDescriptor(obj,key);
   check(d.value===value&&d.enumerable&&!d.writable&&!d.configurable,key)
  }
 }
 const trusted=Object.getOwnPropertyDescriptor(Event.prototype,"isTrusted");
 check(trusted.enumerable&&!trusted.configurable&&!trusted.set&&trusted.get.call({})===false,"isTrusted descriptor");
 const rv=Object.getOwnPropertyDescriptor(Event.prototype,"returnValue");
 check(rv.enumerable&&rv.configurable&&typeof rv.set==="function","returnValue descriptor");
 const cancel=new Event("cancel",{cancelable:true}),fixed=new Event("fixed");
 cancel.returnValue="false";
 check(cancel.returnValue,"truthy returnValue");
 cancel.returnValue=0;cancel.returnValue=true;fixed.returnValue=false;
 check(!cancel.returnValue&&cancel.defaultPrevented&&fixed.returnValue,"returnValue cancellation");
 const ex=new DOMException("closed","InvalidStateError");
 check(ex instanceof Error&&ex.code===11&&ex.INVALID_STATE_ERR===11&&DOMException.ABORT_ERR===20,"DOMException");
 check(new DOMException("","toString").code===0,"unknown name");
 const event=new CustomEvent("go",{cancelable:true,bubbles:true,detail:42}),target=new EventTarget();
 check(event.target===null&&!event.isTrusted&&event.detail===42&&event.bubbles,"initial event");
 let count=0;
 function listen(e){
  count++;
  check(e.currentTarget===target&&e.composedPath()[0]===target&&e.eventPhase===Event.AT_TARGET,"dispatch");
  e.preventDefault()
 }
 target.addEventListener("go",listen,{once:true});
 target.addEventListener("go",listen);
 check(!target.dispatchEvent(event)&&event.defaultPrevented,"cancel");
 check(event.currentTarget===null&&event.target===target&&event.eventPhase===0&&!event.composedPath().length,"after dispatch");
 target.dispatchEvent(event);
 check(count===1,"once");
 const c=new AbortController(),s=c.signal;
 let abort;
 s.onabort=e=>abort=e;
 c.abort();c.abort("again");
 check(s===c.signal&&s.aborted&&s.reason.code===20&&abort.isTrusted&&abort.target===s,"abort");
 class Socket extends WebSocket{async _connect(){}}
 const socket=new Socket("ws://example.invalid"),events=[];
 for(const key of ["url","readyState","protocol","extensions","binaryType","bufferedAmount"]){
  const d=Object.getOwnPropertyDescriptor(WebSocket.prototype,key);
  check(!Object.hasOwn(socket,key)&&d.enumerable&&d.configurable&&typeof d.get==="function",key);
  check(typeof d.set===(key==="binaryType"?"function":"undefined"),key+" setter");
  if(key!=="binaryType")check(!Reflect.set(socket,key,"changed"),key+" readonly");
  let error;
  try{d.get.call({})}catch(e){error=e}
  check(error instanceof TypeError&&error.code==="ERR_INVALID_THIS",key+" receiver")
 }
 check(socket.url==="ws://example.invalid/"&&socket.readyState===socket.CONNECTING,"socket URL and state");
 check(socket.protocol===""&&socket.extensions===""&&socket.bufferedAmount===0&&socket.binaryType==="blob","socket defaults");
 socket.binaryType="arraybuffer";
 check(socket.binaryType==="arraybuffer","socket arraybuffer");
 socket.binaryType="invalid";
 check(socket.binaryType==="blob","socket binaryType reset");
 socket.onerror=socket.onclose=e=>events.push(e);
 socket._fail(ex);
 check(socket.readyState===socket.CLOSED,"socket failed state");
 const [error,close]=events;
 for(const instance of [event,target,ex,c,s,error,close]){
  check(Object.prototype.toString.call(instance)==="[object "+instance.constructor.name+"]","brand "+instance.constructor.name)
 }
 check(Object.prototype.toString.call(socket)==="[object WebSocket]","socket brand");
 check(error instanceof ErrorEvent&&error instanceof Event&&error.error===ex&&error.message==="closed","socket error");
 check(close instanceof CloseEvent&&close instanceof Event&&close.code===1006&&close.reason===""&&!close.wasClean,"socket close");
})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Call(ctx, &Function{fn.(*Reference)}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestWebPlatformBrands(t *testing.T) {
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(()=>{
 const check=(ok,key)=>{if(!ok)throw new Error(key)};
 const tag=Symbol.toStringTag;
 for(const ctor of [URL,URLSearchParams,URLPattern,Blob,File,FormData,TextEncoder,TextDecoder,
  MessageChannel,MessagePort,MessageEvent,BroadcastChannel,Crypto,CryptoKey,SubtleCrypto,Performance]){
  const d=Object.getOwnPropertyDescriptor(ctor.prototype,tag);
  check(d?.value===ctor.name&&d.configurable&&!d.enumerable&&!d.writable,ctor.name);
  check(!Object.getOwnPropertyDescriptor(globalThis,ctor.name).enumerable,ctor.name+" global")
 }
 for(const [x,name] of [[console,"console"],[process,"process"],[performance,"Performance"],[navigator,"Object"],
  [crypto,"Crypto"],[crypto.subtle,"SubtleCrypto"],[Buffer.alloc(0),"Uint8Array"]]){
  check(Object.prototype.toString.call(x)==="[object "+name+"]",name)
 }
 for(const ctor of [AbortSignal,Crypto,SubtleCrypto,CryptoKey,MessagePort]){
  let error;
  try{new ctor()}catch(e){error=e}
  check(error instanceof TypeError&&error.code===(ctor===MessagePort?"ERR_CONSTRUCT_CALL_INVALID":"ERR_ILLEGAL_CONSTRUCTOR"),ctor.name)
 }
})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Call(ctx, &Function{fn.(*Reference)}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestWebAssemblyInstance(t *testing.T) {
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(async()=>{
 const bytes=Uint8Array.of(0,97,115,109,1,0,0,0);
 const {module,instance}=await WebAssembly.instantiate(bytes);
 const copy=await WebAssembly.instantiate(module);
 for(const x of [instance,copy]){
  if(!(x instanceof WebAssembly.Instance)||Object.keys(x).length||
   Object.getPrototypeOf(x.exports)!==null||!Object.isFrozen(x.exports))throw new Error("instance exports")
 }
 for(const C of [WebAssembly.CompileError,WebAssembly.LinkError,WebAssembly.RuntimeError]){
  const e=new C("bad");
  if(e.name!==C.name||e.message!=="bad"||Object.keys(e).length)throw new Error(C.name)
 }
})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Call(ctx, &Function{fn.(*Reference)}, nil); err != nil {
		t.Fatal(err)
	}
}
