package host

const platformSource = `
const go=unpack(parse(native("init",0)));
const timers=new Map(),timerIds=new WeakMap();
function fireTimer(id){
 // A timer may have been cleared while its callback waited for the realm.
 timers.get(id)?.()
}
function timer(f,ms,repeat,args){
 const delay=+ms||1,id=go.startTimer(delay,fireTimer);
 const token={[Symbol.toPrimitive](){return id}};
 timerIds.set(token,id);
 timers.set(id,()=>{
  try{f(...args)}catch(e){clearTimer(id);throw e}
  if(!repeat)clearTimer(id);
  else if(timers.has(id))go.resetTimer(id,delay)
 });
 return token
}
function clearTimer(t){
 if(typeof t==="string"&&String(+t)===t)t=+t;
 const id=typeof t==="number"?t:timerIds.get(t);
 if(timers.delete(id))go.stopTimer(id)
}
Object.assign(globalThis,{global:globalThis,
 setTimeout:(f,ms,...args)=>timer(f,ms,false,args),clearTimeout:clearTimer,
 setInterval:(f,ms,...args)=>timer(f,ms,true,args),clearInterval:clearTimer,
 setImmediate:(f,...args)=>timer(f,0,false,args),clearImmediate:clearTimer,
 queueMicrotask:f=>Promise.resolve().then(f)
});
`

const nodeSource = `
const ticks=[];
function drainTicks(){
 if(!ticks.length)return false;
 while(ticks.length)ticks.shift()();
 return true
}
class Buffer extends Uint8Array{
 static isBuffer(v){return v instanceof Buffer}
 static alloc(size,fill=0){return new Buffer(size).fill(fill)}
 static from(v,encoding,byteLength){
  if(typeof v==="string"){
   switch(encoding?.toLowerCase()){
   case "base64":case "base64url":v=web.from64(v.replace(/-/g,"+").replace(/_/g,"/"));break;
   case "hex":v=Uint8Array.fromHex(v);break;
   case "ascii":case "latin1":case "binary":v=Uint8Array.from(v,c=>c.charCodeAt(0));break;
   default:v=web.encode(v)
   }
   return new Buffer(v)
  }
  return new Buffer(v,encoding,byteLength)
 }
 static concat(parts){return new Buffer(concat(parts))}
 static byteLength(value,enc){return Buffer.from(value,enc).byteLength}
 toString(encoding="utf8",start=0,end=this.length){
  const b=this.subarray(start,end);
  switch(encoding.toLowerCase()){
  case "hex":return b.toHex();
  case "base64":return web.base64(b);
  case "base64url":return web.base64(b).replace(/\+/g,"-").replace(/\//g,"_").replace(/=+$/,"");
  case "latin1":case "binary":return Array.from(b,x=>String.fromCharCode(x)).join("");
  default:return new TextDecoder(encoding,{ignoreBOM:true}).decode(b)
  }
 }
 toJSON(){return {type:"Buffer",data:Array.from(this)}}
}
class MessageEvent extends Event{
 #data;#origin;#lastEventId;#source;#ports;
 constructor(type,opts={}){
  super(...arguments);
  this.#data=opts?.data??null;this.#origin=String(opts?.origin??"");this.#lastEventId=String(opts?.lastEventId??"");
  this.#source=opts?.source??null;this.#ports=Object.freeze(Array.from(opts?.ports??[]))
 }
 get data(){return this.#data}
 get origin(){return this.#origin}
 get lastEventId(){return this.#lastEventId}
 get source(){return this.#source}
 get ports(){return this.#ports}
}
let newPorts;
class MessagePort extends EventTarget{
 #other;#queue=[];#active=false;#ref=false;
 constructor(token=undefined){
  super();
  if(token!==hostToken)throw Object.assign(new TypeError("Constructor cannot be called"),{code:"ERR_CONSTRUCT_CALL_INVALID"})
 }
 static {newPorts=()=>{
  const a=new MessagePort(hostToken),b=new MessagePort(hostToken);
  a.#other=b;b.#other=a;return [a,b]
 }}
 start(){
  this.#active=true;
  for(const e of this.#queue.splice(0))this.dispatchEvent(e)
 }
 ref(){this.#ref=true}
 unref(){this.#ref=false}
 hasRef(){return this.#ref}
 postMessage(message){
  const target=this.#other,data=structuredClone(message);
  if(!target)return;
  setImmediate(()=>{
   if(!target.#other)return;
   const e=new MessageEvent("message",{data});
   if(target.#active)target.dispatchEvent(e);else target.#queue.push(e)
  })
 }
 close(){if(this.#other)this.#other.#other=null;this.#other=null;this.#queue=[];this.#ref=false}
}
class MessageChannel{
 constructor(){[this.port1,this.port2]=newPorts()}
}
const channels=new Map();
class BroadcastChannel extends EventTarget{
 #name;#closed=false;
 constructor(name){
  super();
  if(!arguments.length)throw new TypeError("The name argument must be specified");
  this.#name=String(name);if(!channels.has(this.name))channels.set(this.name,new Set());channels.get(this.name).add(this)
 }
 get name(){return this.#name}
 postMessage(data){
  if(this.#closed)throw new DOMException("BroadcastChannel is closed.","InvalidStateError");
  for(const other of channels.get(this.name)){
   if(other===this)continue;
   const event=new MessageEvent("message",{data:structuredClone(data)});
   setImmediate(()=>{if(!other.#closed)other.dispatchEvent(event)})
  }
 }
 close(){this.#closed=true;const group=channels.get(this.name);group?.delete(this);if(!group?.size)channels.delete(this.name)}
}
for(const ctor of [MessagePort,BroadcastChannel]){
 webEventHandler(ctor,"message");
 webEventHandler(ctor,"messageerror")
}
class Performance extends EventTarget{
 #origin;
 constructor(token=undefined){super();checkConstructor(token);this.#origin=Date.now()-go.now()}
 get timeOrigin(){return this.#origin}
 now(){return go.now()}
}
class Navigator{
 constructor(token=undefined){checkConstructor(token)}
 get userAgent(){return "Node.js/26"}
}
const performance=new Performance(hostToken),navigator=new Navigator(hostToken);
const process={version:"v26.15.1",versions:{node:"26.15.1"},platform:go.os==="windows"?"win32":go.os,
 env:new Proxy({},{get:(env,k)=>Object.hasOwn(env,k)?env[k]:typeof k==="string"?go.platform.getEnvOptional(k,undefined)||undefined:undefined}),
 nextTick(f,...args){ticks.push(()=>f(...args))},
 getBuiltinModule(id){
  switch(id.replace(/^node:/,"")){
  case "buffer":return {Buffer,File,Blob};
  case "process":return process;
  case "perf_hooks":return {performance};
  case "util":return {TextEncoder,TextDecoder};
  case "stream/web":return {...streamTypes,TextDecoderStream,TextEncoderStream};
  case "timers":return {setTimeout,setImmediate,setInterval,clearTimeout,clearImmediate,clearInterval}
  }
 }
};
for(const ctor of [MessageEvent,MessagePort,MessageChannel,BroadcastChannel,Performance])webClass(ctor);
webMembers(Navigator.prototype,["userAgent"]);
webTag(console,"console");
Object.defineProperty(process,Symbol.toStringTag,{value:"process",writable:true});
webGlobals({Performance,Navigator,process,Buffer,MessagePort,MessageEvent,MessageChannel,BroadcastChannel,console});
let currentPerformance=performance;
Object.defineProperties(globalThis,{
 performance:{get:()=>currentPerformance,set:v=>{currentPerformance=v},enumerable:true,configurable:true},
 navigator:{get:()=>navigator,enumerable:true,configurable:true}
});
`
