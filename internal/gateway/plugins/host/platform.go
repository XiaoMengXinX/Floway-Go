package host

const platformSource = `
const go=unpack(parse(native("init",0)));
function nodeArgument(name,expected,value){
 const type=typeof value;
 const received=value==null?String(value):type==="object"?"an instance of "+(value.constructor?.name??"Object"):
  "type "+type+" ("+(type==="string"?"'"+value+"'":String(value)+(type==="bigint"?"n":""))+")";
 return Object.assign(new TypeError('The "'+name+'" argument must be '+expected+'. Received '+received),{code:"ERR_INVALID_ARG_TYPE"})
}
function checkCallback(f,name="callback"){
 if(typeof f!=="function")throw nodeArgument(name,"of type function",f)
}
const timers=new Map(),timerIds=new Map();
let timerState;
class TimerHandle{
 // A callback can capture its handle. QuickJS retains WeakMap keys reachable from their values.
 #state={ref:true};
 static {timerState=t=>t!==null&&typeof t==="object"&&#state in t?t.#state:undefined}
 ref(){const s=this.#state;if(!s.immediate||s.handle)s.ref=true;return this}
 unref(){this.#state.ref=false;return this}
 hasRef(){return this.#state.ref}
}
class Immediate extends TimerHandle{}
class Timeout extends TimerHandle{
 [Symbol.toPrimitive](){return timerState(this).id}
 refresh(){
  if(timerState(this).f)armTimer(this);
  return this
 }
}
function armTimer(token){
 const s=timerState(token);
 // A callback already waiting for the realm must keep the old native handle.
 if(s.handle){timers.delete(s.handle);go.stopTimer(s.handle)}
 const handle=go.startTimer(s.delay,fireTimer);
 if(!s.handle&&!s.immediate){s.id=handle;timerIds.set(handle,token)}
 s.handle=handle;
 timers.set(handle,token)
}
function stopTimer(s){
 if(!s.handle)return;
 timers.delete(s.handle);timerIds.delete(s.id);
 go.stopTimer(s.handle);
 s.handle=0
}
function fireTimer(handle){
 const token=timers.get(handle);
 if(!token)return;
 const s=timerState(token);
 if(s.immediate)s.ref=false;
 try{Reflect.apply(s.f,token,s.args)}catch(e){clearTimer(token);throw e}
 if(s.handle===handle){
  if(s.repeat)go.resetTimer(handle,s.delay);
  else stopTimer(s)
 }
 drainTicks()
}
function timer(f,ms,repeat,args,immediate=false){
 checkCallback(f);
 const n=+ms,delay=n>=1&&n<=2147483647?Math.trunc(n):1;
 const token=immediate?new Immediate():new Timeout();
 Object.assign(timerState(token),{f,args,repeat,immediate,delay});
 armTimer(token);
 return token
}
function clearTimer(t){
 if(typeof t==="string"&&String(+t)===t)t=+t;
 const s=timerState(typeof t==="number"?timerIds.get(t):t);
 if(!s)return;
 stopTimer(s);
 s.f=s.args=null;
 if(s.immediate)s.ref=false
}
Object.assign(globalThis,{global:globalThis,
 setTimeout:(f,ms,...args)=>timer(f,ms,false,args),clearTimeout:clearTimer,
 setInterval:(f,ms,...args)=>timer(f,ms,true,args),clearInterval:clearTimer,
 setImmediate:(f,...args)=>timer(f,0,false,args,true),clearImmediate:clearTimer,
 queueMicrotask:f=>{checkCallback(f);Promise.resolve().then(()=>f())}
});
`

const nodeSource = `
const ticks=[];
function drainTicks(){
 if(!ticks.length)return false;
 while(ticks.length)ticks.shift()();
 return true
}
` + bufferSource + `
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
function nodeRange(name,range,value){
 return Object.assign(new RangeError('The value of "'+name+'" is out of range. It must be '+range+'. Received '+value),{code:"ERR_OUT_OF_RANGE"})
}
function hrtime(previous){
 const ns=Math.trunc(go.now()*1e6);
 let sec=Math.floor(ns/1e9),nano=ns%1e9;
 if(previous!==undefined){
  if(!Array.isArray(previous))throw nodeArgument("time","an instance of Array",previous);
  if(previous.length!==2)throw nodeRange("time","2",previous.length);
  sec-=previous[0];nano-=previous[1];
  if(nano<0){sec--;nano+=1e9}
 }
 return [sec,nano]
}
hrtime.bigint=()=>BigInt(Math.trunc(go.now()*1e6));
const processListeners=new Map();
const process={version:"v26.15.1",versions:{node:"26.15.1"},platform:go.os==="windows"?"win32":go.os,
 env:new Proxy({},{
  get:(env,k)=>Object.hasOwn(env,k)?env[k]:typeof k==="string"?go.platform.getEnvOptional(k,undefined)||undefined:undefined,
  set:(env,k,v)=>Reflect.defineProperty(env,k,{value:""+v,enumerable:true,writable:true,configurable:true})
 }),
 hrtime,uptime:()=>go.now()/1000,
 nextTick(f,...args){checkCallback(f);ticks.push(()=>f(...args))},
 on(event,listener){
  checkCallback(listener,"listener");
  if(!processListeners.has(event))processListeners.set(event,[]);
  processListeners.get(event).push(listener);
  return this
 },
 off(event,listener){
  checkCallback(listener,"listener");
  const list=processListeners.get(event),i=list?.lastIndexOf(listener);
  if(i>=0){list.splice(i,1);if(!list.length)processListeners.delete(event)}
  return this
 },
 emit(event,...args){
  const list=processListeners.get(event);
  if(!list){if(event==="error")throw args[0];return false}
  for(const f of list.slice())Reflect.apply(f,this,args);
  return true
 },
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
process.removeListener=process.off;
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
