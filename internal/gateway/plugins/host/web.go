package host

import (
	"context"
	"encoding/base64"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func parseURL(_ context.Context, a []any) (any, error) {
	var u *weburl.URL
	var err error
	if len(a) < 2 || a[1] == jsonx.Undefined {
		u, err = weburl.Parse(str(a[0]))
	} else {
		u, err = weburl.Parse(str(a[1]))
		if err == nil {
			u, err = u.Resolve(str(a[0]))
		}
	}
	if err != nil {
		return nil, jsonx.TypeErrorf("Invalid URL")
	}
	if len(a) == 4 {
		u.SetComponent(str(a[2]), str(a[3]))
	}
	return object("href", u.String(), "origin", u.Origin(), "protocol", u.Protocol(), "username", u.Username(), "password", u.Password(), "host", u.Host(), "hostname", u.Hostname(), "port", u.Port(), "pathname", u.Pathname(), "search", u.Search(), "hash", u.Hash()), nil
}

func webBindings() *jsonx.Object {
	return object("url", callback(parseURL),
		"encode", callback(func(_ context.Context, a []any) (any, error) { return []byte(jsonx.ToWellFormed(str(a[0]))), nil }),
		"jisState", callback(func(context.Context, []any) (any, error) { return goHandle{&jisState{}}, nil }),
		"decode", callback(decodeText), "label", callback(encodingLabel),
		"compress", callback(compression), "encodeForm", callback(encodeForm), "decodeForm", callback(decodeForm),
		"base64", callback(func(_ context.Context, a []any) (any, error) {
			return base64.StdEncoding.EncodeToString(a[0].([]byte)), nil
		}),
		"from64", callback(func(_ context.Context, a []any) (any, error) {
			b, e := jsonx.DecodeForgivingBase64(str(a[0]))
			return b, e
		}))
}

var webSource = `
const web=go.web;
function webGlobals(bindings){
 for(const [name,value] of Object.entries(bindings)){
  Object.defineProperty(globalThis,name,{value,configurable:true,writable:true,enumerable:false})
 }
}
function webTag(target,name){
 Object.defineProperty(target,Symbol.toStringTag,{value:name,configurable:true})
}
function webMembers(target,names){
 for(const key of names)Object.defineProperty(target,key,{enumerable:true})
}
function webClass(ctor){
 webTag(ctor.prototype,ctor.name);
 webMembers(ctor.prototype,Object.getOwnPropertyNames(ctor.prototype).filter(k=>k!=="constructor"&&!k.startsWith("_")))
}
const hostToken=Symbol();
class Navigator{
 #languages;
 get hardwareConcurrency(){return go.cpus}
 get language(){return this.languages[0]}
 get languages(){return this.#languages??=Object.freeze([new Intl.DateTimeFormat().resolvedOptions().locale])}
 get platform(){
  if(go.os==="darwin")return "MacIntel";
  if(go.os==="windows")return "Win32";
  const arch=({amd64:"x86_64",386:"i686"})[go.arch]??go.arch;
  return go.os[0].toUpperCase()+go.os.slice(1)+" "+arch
 }
 constructor(token=undefined){checkConstructor(token)}
 get userAgent(){return "Node.js/26"}
}
const navigator=new Navigator(hostToken);

function checkConstructor(token){
 if(token!==hostToken)throw Object.assign(new TypeError("Illegal constructor"),{code:"ERR_ILLEGAL_CONSTRUCTOR"})
}
function webConstants(ctor,values){
 for(const [key,value] of Object.entries(values)){
  for(const target of [ctor,ctor.prototype])Object.defineProperty(target,key,{value,enumerable:true})
 }
}
const domErrorNames=["IndexSizeError",null,"HierarchyRequestError","WrongDocumentError","InvalidCharacterError",null,
 "NoModificationAllowedError","NotFoundError","NotSupportedError","InUseAttributeError","InvalidStateError","SyntaxError",
 "InvalidModificationError","NamespaceError","InvalidAccessError",null,"TypeMismatchError","SecurityError","NetworkError",
 "AbortError","URLMismatchError","QuotaExceededError","TimeoutError","InvalidNodeTypeError","DataCloneError"];
class DOMException extends Error{
 #name;#message;
 constructor(message="",name="Error"){
  const options=name!==null&&typeof name==="object"?name:undefined;
  super(undefined,options);
  this.#message=String(message);this.#name=String(options?options.name:name)
 }
 get name(){return this.#name}
 get message(){return this.#message}
 get code(){return domErrorNames.indexOf(this.#name)+1}
}
webConstants(DOMException,{INDEX_SIZE_ERR:1,DOMSTRING_SIZE_ERR:2,HIERARCHY_REQUEST_ERR:3,WRONG_DOCUMENT_ERR:4,
 INVALID_CHARACTER_ERR:5,NO_DATA_ALLOWED_ERR:6,NO_MODIFICATION_ALLOWED_ERR:7,NOT_FOUND_ERR:8,NOT_SUPPORTED_ERR:9,
 INUSE_ATTRIBUTE_ERR:10,INVALID_STATE_ERR:11,SYNTAX_ERR:12,INVALID_MODIFICATION_ERR:13,NAMESPACE_ERR:14,
 INVALID_ACCESS_ERR:15,VALIDATION_ERR:16,TYPE_MISMATCH_ERR:17,SECURITY_ERR:18,NETWORK_ERR:19,ABORT_ERR:20,
 URL_MISMATCH_ERR:21,QUOTA_EXCEEDED_ERR:22,TIMEOUT_ERR:23,INVALID_NODE_TYPE_ERR:24,DATA_CLONE_ERR:25});
const eventStates=new WeakMap();
class Event{
 #type;#cancelable;#bubbles;#composed;#timeStamp=go.now();#prevented=false;#stopped=false;
 constructor(type,opts={}){
  if(!arguments.length)throw new TypeError('The "type" argument must be specified');
  this.#type=String(type);this.#cancelable=!!opts?.cancelable;this.#bubbles=!!opts?.bubbles;this.#composed=!!opts?.composed;
  eventStates.set(this,{target:null,currentTarget:null,trusted:false,immediate:false})
 }
 get type(){return this.#type}
 get cancelable(){return this.#cancelable}
 get bubbles(){return this.#bubbles}
 get composed(){return this.#composed}
 get timeStamp(){return this.#timeStamp}
 get target(){return eventStates.get(this).target}
 get currentTarget(){return eventStates.get(this).currentTarget}
 get srcElement(){return this.target}
 get eventPhase(){return this.currentTarget?2:0}
 get isTrusted(){return eventStates.get(this)?.trusted??false}
 static {Object.defineProperty(this.prototype,"isTrusted",{enumerable:true,configurable:false})}
 get defaultPrevented(){return this.#prevented}
 get returnValue(){
  if(!eventStates.has(this))throw Object.assign(new TypeError('Value of "this" must be of type Event'),{code:"ERR_INVALID_THIS"});
  return !this.#prevented
 }
 set returnValue(value){
  if(!eventStates.has(this))throw Object.assign(new TypeError('Value of "this" must be of type Event'),{code:"ERR_INVALID_THIS"});
  if(!value&&this.#cancelable)this.#prevented=true
 }
 get cancelBubble(){return this.#stopped}
 set cancelBubble(value){if(value)this.stopPropagation()}
 composedPath(){return this.currentTarget?[this.currentTarget]:[]}
 preventDefault(){if(this.#cancelable)this.#prevented=true}
 stopPropagation(){this.#stopped=true}
 stopImmediatePropagation(){this.#stopped=true;eventStates.get(this).immediate=true}
 initEvent(type,bubbles=false,cancelable=false){
  if(this.currentTarget)return;
  this.#type=String(type);this.#bubbles=!!bubbles;this.#cancelable=!!cancelable;this.#prevented=this.#stopped=false
 }
}
for(const [value,key] of ["NONE","CAPTURING_PHASE","AT_TARGET","BUBBLING_PHASE"].entries())Object.defineProperty(Event,key,{value,enumerable:true});
class CustomEvent extends Event{
 #detail;
 constructor(type,opts={}){super(...arguments);this.#detail=opts?.detail??null}
 get detail(){return this.#detail}
}
class CloseEvent extends Event{
 #wasClean;#code;#reason;
 constructor(type,opts={}){
  super(...arguments);
  this.#wasClean=!!opts?.wasClean;this.#code=(Math.trunc(opts?.code)%65536)||0;
  this.#reason=opts?.reason===undefined?"":String(opts.reason)
 }
 get wasClean(){return this.#wasClean}
 get code(){return this.#code}
 get reason(){return this.#reason}
}
class ErrorEvent extends Event{
 #message;#filename;#lineno;#colno;#error;
 constructor(type,opts){
  super(...arguments);
  this.#message=opts?.message===undefined?"":String(opts.message);this.#filename=opts?.filename===undefined?"":String(opts.filename);
  this.#lineno=(Math.trunc(opts?.lineno)%4294967296)||0;this.#colno=(Math.trunc(opts?.colno)%4294967296)||0;this.#error=opts?.error
 }
 get message(){return this.#message}
 get filename(){return this.#filename}
 get lineno(){return this.#lineno}
 get colno(){return this.#colno}
 get error(){return this.#error}
}
webGlobals({CloseEvent,ErrorEvent});
let observeAbortSignal;
class EventTarget{
 #listeners=new Map();
 addEventListener(type,f,opts){
  if(f==null||opts?.signal?.aborted)return;
  if(typeof f!=="function"&&typeof f!=="object")throw new TypeError("Invalid event listener");
  const key=String(type),capture=typeof opts==="boolean"?opts:!!opts?.capture;
  if(!this.#listeners.has(key))this.#listeners.set(key,new Set());
  const listeners=this.#listeners.get(key);
  for(const l of listeners)if(l.f===f&&l.capture===capture)return;
  const listener={f,capture,once:!!opts?.once};
  listeners.add(listener);
  if(key==="abort"&&listeners.size===1)observeAbortSignal(this,true);
  const signal=opts?.signal;
  if(signal!=null){
   const target=new WeakRef(this),ref=new WeakRef(listener);
   signal.addEventListener("abort",()=>target.deref()?.#removeListener(key,ref.deref()),{once:true})
  }
 }
 #removeListener(key,listener){
  const listeners=this.#listeners.get(key);
  if(listeners.delete(listener)&&key==="abort"&&!listeners.size)observeAbortSignal(this,false)
 }
 removeEventListener(type,f,opts){
  const key=String(type),listeners=this.#listeners.get(key),capture=typeof opts==="boolean"?opts:!!opts?.capture;
  for(const l of listeners??[])if(l.f===f&&l.capture===capture)this.#removeListener(key,l)
 }
 dispatchEvent(e){
  const state=eventStates.get(e);
  if(!state)throw new TypeError("Expected an Event");
  if(state.currentTarget)throw Object.assign(new Error("The event is already being dispatched"),{code:"ERR_EVENT_RECURSION"});
  state.target=state.currentTarget=this;
  try{
   const key=e.type,listeners=this.#listeners.get(key);
   // Node saves the next listener before invoking the current one.
   const it=listeners?.values();
   for(let l=it?.next().value;l&&!state.immediate;){
    const current=l;l=it.next().value;
    if(!listeners.has(current))continue;
    if(current.once)this.#removeListener(key,current);
    const f=current.f;
    try{if(typeof f==="function")f.call(this,e);else f.handleEvent?.(e)}
    catch(error){
     process.nextTick(()=>{
      if(!process.emit?.("uncaughtException",error,"uncaughtException"))console.error(error)
     })
    }
   }
   return !e.defaultPrevented
  }finally{state.currentTarget=null;state.immediate=false}
 }
}
function webEventHandler(ctor,type){
 // The listener owns the handler. A strong WeakMap value can root its target in QuickJS.
 const handlers=new WeakMap();
 Object.defineProperty(ctor.prototype,"on"+type,{enumerable:true,configurable:true,
  get(){return handlers.get(this)?.deref()?.fn??null},
  set(fn){
   const old=handlers.get(this)?.deref();
   if(typeof fn!=="function"){
    if(old){this.removeEventListener(type,old.listener);handlers.delete(this)}
   }else if(old)old.fn=fn;
   else{
    const handler={fn,listener:e=>handler.fn.call(this,e)};
    handlers.set(this,new WeakRef(handler));this.addEventListener(type,handler.listener);
    if(type==="message"&&this instanceof MessagePort)this.start()
   }
  }
 })
}
let abortSignal,listenForAbort;
class AbortSignal extends EventTarget{
 #reason;#link;#dependents;#abortListeners;
 static #released=new FinalizationRegistry(ref=>AbortSignal.#unlink(ref.deref()));
 static #unlink(link){
  if(!link)return;
  for(const ref of link.sources)ref.deref()?.#dependents.delete(link)
 }
 constructor(token=undefined){super();checkConstructor(token)}
 get aborted(){return this.#reason!==undefined}
 get reason(){return this.#reason}
 throwIfAborted(){if(this.aborted)throw this.reason}
 static abort(reason){const c=new AbortController();c.abort(reason);return c.signal}
 static timeout(ms){const c=new AbortController();setTimeout(()=>c.abort(new DOMException("The operation was aborted due to timeout","TimeoutError")),ms);return c.signal}
 static any(signals){
  const sources=new Set();
  for(const s of signals){
   if(s.#reason!==undefined)return AbortSignal.abort(s.#reason);
   if(!s.#link)sources.add(s);
   else for(const ref of s.#link.sources){
    const source=ref.deref();
    if(source)sources.add(source)
   }
  }
  const signal=new AbortSignal(hostToken);
  // Share one ordered entry across sources. Only abort listeners keep the dependent alive.
  const link=signal.#link={sources:Array.from(sources,s=>new WeakRef(s)),ref:new WeakRef(signal)};
  for(const source of sources)(source.#dependents??=new Set()).add(link);
  AbortSignal.#released.register(signal,new WeakRef(link),link);
  return signal
 }
 static {observeAbortSignal=(target,active)=>{
  if(#link in target&&target.#link)target.#link.observed=active?target:undefined
 }}
 static {listenForAbort=(signal,callback)=>{
  const listeners=signal.#abortListeners??=new Set();
  function remove(){
   listeners.delete(listener);signal.removeEventListener("abort",listener)
  }
  function listener(){remove();callback()}
  listeners.add(listener);signal.addEventListener("abort",listener);
  return remove
 }}
 static {abortSignal=(source,reason)=>{
  if(source.#reason!==undefined)return;
  // All dependent reasons are observable during the source event.
  const signals=[source];
  source.#reason=reason;
  for(const link of source.#dependents??[]){
   const signal=link.observed??link.ref.deref();
   AbortSignal.#released.unregister(link);
   AbortSignal.#unlink(link);
   if(!signal)continue;
   signal.#reason=reason;
   signal.#link=undefined;
   signals.push(signal)
  }
  for(const signal of signals){
   const event=new Event("abort");eventStates.get(event).trusted=true;signal.dispatchEvent(event);
   // Internal listeners still run when a public listener stops propagation.
   for(const listener of signal.#abortListeners??[])listener()
  }
 }}
}
webEventHandler(AbortSignal,"abort");
class AbortController{
 #signal=new AbortSignal(hostToken);
 get signal(){return this.#signal}
 abort(reason=new DOMException("This operation was aborted","AbortError")){
  abortSignal(this.#signal,reason)
 }
}
for(const ctor of [DOMException,Event,CustomEvent,CloseEvent,ErrorEvent,EventTarget,AbortController])
 webMembers(ctor.prototype,Object.getOwnPropertyNames(ctor.prototype).filter(key=>key!=="constructor"));
webMembers(AbortSignal.prototype,["aborted"]);
class TextEncoder{
 get encoding(){return "utf-8"}
 encode(s=""){return web.encode(String(s))}
 encodeInto(s,target){
  if(typedArrayName.call(target)!=="Uint8Array")throw nodeArgument("dest","an instance of Uint8Array",target);
  let read=0,written=0;
  for(const c of s){
   const b=this.encode(c);if(b.length+written>target.length)break;
   target.set(b,written);written+=b.length;read+=c.length
  }
  return {read,written}
 }
}
const bytes=v=>typeof v==="string"?web.encode(v):ArrayBuffer.isView(v)?new Uint8Array(v.buffer,v.byteOffset,v.byteLength):new Uint8Array(v);
const concat=parts=>{const out=new Uint8Array(parts.reduce((n,b)=>n+b.length,0));let offset=0;for(const b of parts){out.set(b,offset);offset+=b.length}return out};
class TextDecoder{
 #state;#encoding;#fatal;#ignoreBOM;#tail;#bomSeen;
 constructor(label="utf-8",opts={}){
  label=label.trim().toLowerCase();this.#encoding=web.label(label);if(!this.#encoding)throw new RangeError('The "'+label+'" encoding is not supported');
  this.#fatal=!!opts.fatal;this.#ignoreBOM=!!opts.ignoreBOM;this.#tail=new Uint8Array()
 }
 get encoding(){return this.#encoding}
 get fatal(){return this.#fatal}
 get ignoreBOM(){return this.#ignoreBOM}
 #inputError(v,stream){
  let message;
  if(this.#encoding==="windows-1252"||this.#encoding==="utf-8"&&stream){
   let received;
   if(v===null)received="null";
   else if(typeof v==="object")received=v.constructor?.name?"an instance of "+v.constructor.name:"[Object: null prototype] {}";
   else if(typeof v==="function")received="function "+v.name;
   else{
    let value=String(v);
    if(typeof v==="string"){
     if(value.length>28)value=value.slice(0,25)+"...";
     value=value.includes("'")?JSON.stringify(value):"'"+value+"'"
    }else if(typeof v==="bigint")value+="n";
    received="type "+typeof v+" ("+value+")"
   }
   message='The "input" argument must be an instance of ArrayBuffer or ArrayBufferView. Received '+received
  }else{
   const arg=this.#encoding==="utf-8"?"list":"input";
   message='The "'+arg+'" argument must be an instance of SharedArrayBuffer, ArrayBuffer or ArrayBufferView.'
  }
  return Object.assign(new TypeError(message),{code:"ERR_INVALID_ARG_TYPE"})
 }
 decode(v,opts={}){
  const stream=!!opts.stream;
  if(v!==undefined&&!ArrayBuffer.isView(v)&&!(v instanceof ArrayBuffer)&&
     !(typeof SharedArrayBuffer!=="undefined"&&v instanceof SharedArrayBuffer))throw this.#inputError(v,stream);
  const input=bytes(v),data=this.#tail.length?concat([this.#tail,input]):input;
  let result;
  try{
   // A fatal chunk can change the active character set before it throws.
   if(stream&&this.#encoding==="iso-2022-jp")this.#state??=web.jisState();
   result=this.#state?web.decode(data,this.#fatal,this.#encoding,stream,this.#state):web.decode(data,this.#fatal,this.#encoding,stream)
  }catch(e){
   this.#tail=new Uint8Array();
   if(!stream){this.#bomSeen=false;this.#state=undefined}
   if(e instanceof TypeError)e.code="ERR_ENCODING_INVALID_ENCODED_DATA";
   throw e
  }
  if(!stream)this.#state=undefined;
  this.#tail=result.tail;
  if(this.#encoding!=="utf-8"&&this.#encoding!=="utf-16le"&&this.#encoding!=="utf-16be")return result.text;
  const skip=this.#ignoreBOM||this.#bomSeen;
  this.#bomSeen=stream&&(this.#bomSeen||result.text.length>0);
  return skip?result.text:result.text.replace(/^\uFEFF/,"")
 }
}
function dec(s){
 s=s.replace(/\+/g," ");
 if(!/%[a-f\d]{2}/i.test(s))return s;
 try{return decodeURIComponent(s)}catch{
  const raw=s.replace(/%([a-f\d]{2})/gi,(_,hex)=>String.fromCharCode(parseInt(hex,16)));
  const data=new Uint8Array(raw.length);
  for(let i=0;i<raw.length;i++)data[i]=raw.charCodeAt(i);
  return new TextDecoder("utf-8",{ignoreBOM:true}).decode(data)
 }
}
const paramString=v=>"".concat(v).toWellFormed();
const enc=s=>encodeURIComponent(s).replace(/%20/g,"+").replace(/[!'()~]/g,c=>"%"+c.charCodeAt(0).toString(16).toUpperCase());
// Pair iterators of one interface share a prototype, including keys() and values().
function pairMethods(C,entries){
 const proto=Object.create(Object.getPrototypeOf(Object.getPrototypeOf([][Symbol.iterator]())));
 const cursors=new WeakMap();
 webTag(proto,C.name+" Iterator");
 proto.next=function next(){
  const cursor=cursors.get(this),pair=entries(cursor.target)[cursor.index];
  if(!pair)return {value:undefined,done:true};
  cursor.index++;
  return {value:cursor.part===2?pair.slice():pair[cursor.part],done:false}
 };
 function iterator(target,part){
  const it=Object.create(proto);
  cursors.set(it,{target,part,index:0});
  return it
 }
 Object.assign(C.prototype,{
  keys(){return iterator(this,0)},
  values(){return iterator(this,1)},
  entries(){return iterator(this,2)},
  forEach(fn,self){for(const [k,v] of this)fn.call(self,v,k,this)}
 });
 Object.defineProperty(C.prototype,Symbol.iterator,{value:C.prototype.entries,configurable:true,writable:true})
}
function replacePair(items,key,value){
 const i=items.findIndex(([k])=>k===key);
 if(i<0)items.push([key,value]);
 else{
  items[i]=[key,value];
  for(let n=items.length-1;n>i;n--)if(items[n][0]===key)items.splice(n,1)
 }
}
const searchItems=new WeakMap();
let bindSearch;
function requireSearchArgs(count,required=1){
 if(count>=required)return;
 const message=required===1?'The "name" argument must be specified':'The "name" and "value" arguments must be specified';
 throw Object.assign(new TypeError(message),{code:"ERR_MISSING_ARGS"})
}
class URLSearchParams{
 // QuickJS retains a WeakMap key if its value closes over the owning URL.
 #update;
 static {bindSearch=(params,update)=>{params.#update=update}}
 #changed(){this.#update?.(this.toString())}
 constructor(init=""){
  searchItems.set(this,[]);
  if(init===null||typeof init!=="object"&&typeof init!=="function"){
   for(const pair of paramString(init).replace(/^\?/,"").split("&")){
    if(!pair)continue;
    const i=pair.indexOf("=");
    if(i<0)this.append(dec(pair),"");else this.append(dec(pair.slice(0,i)),dec(pair.slice(i+1)))
   }
  }else if(init[Symbol.iterator]==null){
   for(const [k,v] of Object.entries(init))this.append(k,v)
  }else{
   if(typeof init[Symbol.iterator]!=="function")throw Object.assign(new TypeError("Query pairs must be iterable"),{code:"ERR_ARG_NOT_ITERABLE"});
   for(const pair of init){
    const tuple=[];
    if(Object(pair)===pair&&typeof pair[Symbol.iterator]==="function"){
     for(const v of pair){tuple.push(v);if(tuple.length>2)break}
    }
    if(tuple.length!==2)throw Object.assign(new TypeError("Each query pair must be an iterable [name, value] tuple"),{code:"ERR_INVALID_TUPLE"});
    this.append(tuple[0],tuple[1])
   }
  }
 }
 get size(){return searchItems.get(this).length}
 append(k,v){
  requireSearchArgs(arguments.length,2);
  searchItems.get(this).push([paramString(k),paramString(v)]);this.#changed()
 }
 delete(k,v=undefined){
  requireSearchArgs(arguments.length);
  k=paramString(k);if(v!==undefined)v=paramString(v);
  searchItems.set(this,searchItems.get(this).filter(([a,b])=>a!==k||v!==undefined&&b!==v));this.#changed()
 }
 getAll(k){
  requireSearchArgs(arguments.length);
  k=paramString(k);return searchItems.get(this).filter(([a])=>a===k).map(([,v])=>v)
 }
 get(k){
  requireSearchArgs(arguments.length);
  k=paramString(k);return searchItems.get(this).find(([a])=>a===k)?.[1]??null
 }
 has(k,v=undefined){
  requireSearchArgs(arguments.length);
  k=paramString(k);if(v!==undefined)v=paramString(v);
  return searchItems.get(this).some(([a,b])=>a===k&&(v===undefined||b===v))
 }
 set(k,v){
  requireSearchArgs(arguments.length,2);
  replacePair(searchItems.get(this),paramString(k),paramString(v));this.#changed()
 }
 sort(){searchItems.get(this).sort(([a],[b])=>a<b?-1:a>b?1:0);this.#changed()}
 toString(){return searchItems.get(this).map(([k,v])=>enc(k)+"="+enc(v)).join("&")}
}
pairMethods(URLSearchParams,x=>searchItems.get(x));
class URL{
 #url;#params;
 constructor(s,base){
  this.#url=web.url(String(s),base===undefined?base:String(base));
 }
 get href(){return this.#url.href}
 set href(value){this.#url=web.url(String(value));this.#syncParams()}
 get origin(){return this.#url.origin}
 get searchParams(){
  if(!this.#params){
   this.#params=new URLSearchParams(this.#url.search);
   bindSearch(this.#params,query=>{this.#url=web.url(this.#url.href,undefined,"search",query)})
  }
  return this.#params
 }
 #syncParams(){
  if(this.#params)searchItems.set(this.#params,searchItems.get(new URLSearchParams(this.#url.search)))
 }
 static {
  for(const key of ["protocol","username","password","host","hostname","port","pathname","search","hash"]){
   Object.defineProperty(this.prototype,key,{enumerable:true,configurable:true,
    get(){return this.#url[key]},
    set(value){
     this.#url=web.url(this.href,undefined,key,String(value));
     if(key==="search")this.#syncParams()
    }
   })
  }
 }
 static parse(s,b){try{return new URL(s,b)}catch{return null}}
 static canParse(s,b){return !!URL.parse(s,b)}
 toString(){return this.href}
 toJSON(){return this.href}
}
const httpToken=/^[!#$%&'*+.^_\x60|~0-9A-Za-z-]+$/;
function byteString(value){
 const s="".concat(value);
 for(let i=0;i<s.length;i++)if(s.charCodeAt(i)>255)throw new TypeError("Cannot convert argument to a ByteString because the character at index "+i+" has a value of "+s.charCodeAt(i)+" which is greater than 255.");
 return s
}
function headerName(key,op,count){
 if(count===0)throw new TypeError("Headers."+op+": 1 argument required, but 0 found.");
 if(typeof key==="symbol")throw new TypeError("Headers."+op+": name is a symbol, which cannot be converted to a ByteString.");
 const name=byteString(key);
 if(!httpToken.test(name))throw new TypeError('Headers.'+op+': "'+name+'" is an invalid header name.');
 return name.toLowerCase()
}
const immutableHeaders=new WeakSet();
class Headers{
 #values=new Map();#pairs;
 static {pairMethods(this,x=>x.#pairs??=[...x.#values.keys()].sort().flatMap(k=>
  k==="set-cookie"?x.getSetCookie().map(v=>[k,v]):[[k,x.get(k)]]))}
 constructor(init=[]){
  if(init===null||typeof init!=="object"&&typeof init!=="function")throw new TypeError("Headers constructor: Argument 1 could not be converted to one of: sequence<sequence<ByteString>>, record<ByteString, ByteString>.");
  if(!init[Symbol.iterator]){
   for(const [k,v] of Object.entries(init))this.append(k,v);
   return
  }
  let i=0;
  for(const pair of init){
   if(typeof pair==="string"||typeof pair?.[Symbol.iterator]!=="function"){
    const detail=typeof pair==="string"?' ("'+pair+'")':pair!==null&&typeof pair==="object"?"":" ("+String(pair)+")";
    throw new TypeError("Headers constructor: init["+i+"]"+detail+" is not iterable.")
   }
   const entry=Array.isArray(pair)?pair:[...pair];
   if(entry.length!==2)throw new TypeError("Headers constructor: expected name/value pair to be length 2, found "+entry.length+".");
   this.append(entry[0],entry[1]);i++
  }
 }
 #willChange(){
  if(immutableHeaders.has(this))throw new TypeError("immutable");
  this.#pairs=undefined
 }
 #line(k,v,op){
  k=headerName(k,op);v=byteString(v).replace(/^[\t\n\r ]+|[\t\n\r ]+$/g,"");
  if(/[\r\n\0]/.test(v))throw new TypeError('Headers.'+op+': "'+v+'" is an invalid header value.');
  this.#willChange();return [k,v]
 }
 append(k,v){[k,v]=this.#line(k,v,"append");if(!this.#values.has(k))this.#values.set(k,[]);this.#values.get(k).push(v)}
 set(k,v){[k,v]=this.#line(k,v,"set");this.#values.set(k,[v])}
 get(k){k=headerName(k,"get",arguments.length);return this.#values.get(k)?.join(k==="cookie"?"; ":", ")??null}
 delete(k){k=headerName(k,"delete",arguments.length);this.#willChange();this.#values.delete(k)}
 has(k){return this.#values.has(headerName(k,"has",arguments.length))}
 getSetCookie(){return [...this.#values.get("set-cookie")??[]]}
}
const blobBytes=new WeakMap();
class Blob{
 #type;
 constructor(parts=[],opts={}){
  const type=String(opts?.type??"");
  this.#type=/[^\x20-\x7e]/.test(type)?"":type.toLowerCase();
  blobBytes.set(this,concat(Array.from(parts,x=>x instanceof Blob?blobBytes.get(x):
   ArrayBuffer.isView(x)||x instanceof ArrayBuffer?bytes(x):web.encode(String(x)))))
 }
 get size(){return blobBytes.get(this).length}
 get type(){return this.#type}
 async text(){return new TextDecoder().decode(blobBytes.get(this))}
 async arrayBuffer(){return (await this.bytes()).buffer}
 async bytes(){return blobBytes.get(this).slice()}
 stream(){return streamBytes(blobBytes.get(this).slice())}
 textStream(){return this.stream().pipeThrough(new TextDecoderStream())}
 slice(start,end,type){return new Blob([blobBytes.get(this).subarray(start,end)],{type})}
}
class File extends Blob{
 #name;#lastModified;
 constructor(parts,name,opts){
  super(parts,opts);this.#name=String(name);this.#lastModified=Number(opts?.lastModified??Date.now())
 }
 get name(){return this.#name}
 get lastModified(){return this.#lastModified}
}
function formValue(value,name){
 if(!(value instanceof Blob)){
  if(name!==undefined)throw new TypeError("Expected a Blob");
  return String(value)
 }
 if(value instanceof File&&name===undefined)return value;
 return new File([value],name===undefined?"blob":name,{type:value.type,lastModified:value.lastModified})
}
class FormData{
 #items=[];
 static {pairMethods(this,x=>x.#items)}
 append(k,v,name){this.#items.push([String(k),formValue(v,name)])}
 delete(k){k=String(k);this.#items=this.#items.filter(([a])=>a!==k)}
 get(k){k=String(k);return this.#items.find(([a])=>a===k)?.[1]??null}
 getAll(k){k=String(k);return this.#items.filter(([a])=>a===k).map(([,v])=>v)}
 has(k){return this.get(k)!==null}
 set(k,v,name){replacePair(this.#items,String(k),formValue(v,name))}
}
` + webStreamsSource + `
function streamBytes(b){return new ReadableStream({start(c){c.enqueue(b);c.close()}})}
function streamIteratorBody(iterator){
 return new ReadableStream({
  async pull(c){
   const {value,done}=await iterator.next();
   if(done){c.close();return}
   if(value instanceof Uint8Array){c.enqueue(value);return}
   const type=typeof value;
   if(type==="string"||value instanceof ArrayBuffer||ArrayBuffer.isView(value)||type==="object"&&value?.length!==undefined){
    c.enqueue(Buffer.from(value));return
   }
   const received=value==null?String(value):type==="object"?"an instance of "+value.constructor?.name:
    "type "+type+" ("+String(value)+(type==="bigint"?"n":"")+")";
   throw Object.assign(new TypeError("The first argument must be of type string or an instance of Buffer, ArrayBuffer, or Array or an Array-like Object. Received "+received),{code:"ERR_INVALID_ARG_TYPE"})
  },
  async cancel(reason){await iterator.return?.(reason)}
 },{highWaterMark:0})
}
const bodies=new WeakMap();
function initBody(owner,body,headers){
 let type;
 if(body instanceof FormData){
  const form=web.encodeForm([...body].map(([k,v])=>v instanceof File?[k,v.name,v.type,blobBytes.get(v)]:[k,v]));
  type=form.type;body=form.data
 }else if(body instanceof Blob){
  type=body.type;body=blobBytes.get(body).slice()
 }else if(body instanceof URLSearchParams){
  type="application/x-www-form-urlencoded;charset=UTF-8";body=web.encode(body.toString())
 }else if(ArrayBuffer.isView(body)||body instanceof ArrayBuffer){
  body=bytes(body).slice()
 }else if(body!=null&&!(body instanceof ReadableStream)){
  if(typeof body[Symbol.asyncIterator]==="function")body=streamIteratorBody(body[Symbol.asyncIterator]());
  else{type="text/plain;charset=UTF-8";body=web.encode(String(body))}
 }
 if(type&&!headers.has("content-type"))headers.set("content-type",type);
 if(body instanceof ReadableStream){
  if(body.locked||readableStates.get(body).disturbed)throw new TypeError("Response body object should not be disturbed or locked")
 }else body=body==null?null:streamBytes(body);
 bodies.set(owner,{body,headers})
}
function cloneBody(owner,message){
 if(!owner.body)return null;
 if(owner.bodyUsed||owner.body.locked)throw new TypeError(message);
 const [a,b]=owner.body.tee();bodies.get(owner).body=a;return b
}
function usableBody(owner){
 if(owner.bodyUsed||owner.body?.locked)throw new TypeError("Body is unusable: Body has already been read");
 return owner.body
}
async function readBodyBytes(reader,signal){
 const parts=[];
 for(;;){
  const {done,value:b}=await reader.read();
  signal?.throwIfAborted();
  if(done)return concat(parts);
  if(!(b instanceof Uint8Array))throw new TypeError("Received non-Uint8Array chunk");
  parts.push(b)
 }
}
function* mimeFields(value,separator){
 let start=0,quoted=false;
 for(let i=0;i<=value.length;i++){
  if(i===value.length||!quoted&&value[i]===separator){
   let end=i;
   while(start<end&&(value[start]===" "||value[start]==="\t"))start++;
   while(end>start&&(value[end-1]===" "||value[end-1]==="\t"))end--;
   yield value.slice(start,end);
   start=i+1
  }else if(quoted&&value[i]==="\\"&&i+1<value.length)i++;
  else if(value[i]==='"'&&(quoted||separator===","||value.indexOf("=",start)===i-1))quoted=!quoted
 }
}
function bodyMime(headers){
 let essence="",params,charset;
 for(const item of mimeFields(headers.get("content-type")??"",",")){
  const fields=mimeFields(item,";"),next=fields.next().value.toLowerCase(),parts=next.split("/");
  if(next==="*/*"||parts.length!==2||!parts.every(part=>httpToken.test(part)))continue;
  params=new Map();
  for(const field of fields){
   const eq=field.indexOf("=");
   if(eq<1||eq===field.length-1)continue;
   const name=field.slice(0,eq).toLowerCase();
   if(!httpToken.test(name)||params.has(name))continue;
   let value=field.slice(eq+1);
   if(value[0]==='"')value=value.slice(1).replace(/\\(.)|".*$/g,(_,escaped)=>escaped??"");
   if(!/[^\t\x20-\x7e\x80-\xff]/.test(value))params.set(name,value)
  }
  // Fetch carries the first charset across consecutive values of the same type.
  if(next!==essence)charset=params.get("charset");
  else if(charset!==undefined&&!params.has("charset"))params.set("charset",charset);
  essence=next
 }
 return {essence,params}
}
function mimeValue(value){
 return httpToken.test(value)?value:'"'+value.replace(/["\\]/g,"\\$&")+'"'
}
const bodyMethods={
 get headers(){return bodies.get(this).headers},
 get body(){return bodies.get(this).body},
 get bodyUsed(){return !!readableStates.get(this.body)?.disturbed},
 textStream(){return (usableBody(this)??streamBytes(new Uint8Array())).pipeThrough(new TextDecoderStream())},
 async bytes(){
  const body=usableBody(this);
  return body?readBodyBytes(body.getReader()):new Uint8Array()
 },
 async arrayBuffer(){return (await this.bytes()).buffer},
 async text(){return new TextDecoder().decode(await this.bytes())},
 async json(){return JSON.parse(await this.text())},
 async blob(){
  const data=await this.bytes(),{essence,params}=bodyMime(this.headers);
  let type=essence;
  if(params)for(const [name,value] of params)type+=";"+name+"="+mimeValue(value);
  return new Blob([data],{type})
 },
 async formData(){
  const bytes=await this.bytes(),{essence,params}=bodyMime(this.headers),data=new FormData();
  if(essence==="multipart/form-data"){
   const type=essence+";boundary="+mimeValue(params.get("boundary")??"");
   for(const [k,v,t,b] of web.decodeForm(type,bytes))data.append(k,b?new File([b],v,{type:t}):v)
  }else if(essence==="application/x-www-form-urlencoded"){
   const text=new TextDecoder("utf-8",{ignoreBOM:true}).decode(bytes);
   for(const [k,v] of new URLSearchParams(text))data.append(k,v)
  }else{
   throw new TypeError('Content-Type was not one of "multipart/form-data" or "application/x-www-form-urlencoded".')
  }
  return data
 }
}
function requestMethod(method){
 if(!httpToken.test(method))throw new TypeError("'"+method+"' is not a valid HTTP method.");
 const upper=method.toUpperCase();
 if(["CONNECT","TRACE","TRACK"].includes(upper))throw new TypeError("'"+method+"' HTTP method is unsupported.");
 return ["DELETE","GET","HEAD","OPTIONS","POST","PUT"].includes(upper)?upper:method
}
class Request{
 #url;#method;#signal;#options;#streamBody;
 static {Object.defineProperty(this.prototype,"attribute",{value:undefined,enumerable:true})}
 static #enums={
  cache:["default","no-store","reload","no-cache","force-cache","only-if-cached"],
  credentials:["same-origin","omit","include"],
  duplex:["half"],
  mode:["cors","same-origin","no-cors"],
  priority:["high","low","auto"],
  redirect:["follow","manual","error"],
  referrerPolicy:["","no-referrer","no-referrer-when-downgrade","same-origin","origin","strict-origin","origin-when-cross-origin","strict-origin-when-cross-origin","unsafe-url"]
 };
 static #readInit(input){
  const init={};
  for(const key of ["body","cache","credentials","dispatcher","duplex","headers","integrity","keepalive","method","mode","priority","redirect","referrer","referrerPolicy","signal","window"]){
   const value=input?.[key];
   if(value===undefined)continue;
   if(key==="headers"){init.headers=new Headers(value);continue}
   if(key==="signal"&&value!==null&&!(value instanceof AbortSignal))throw new TypeError("RequestInit: Expected signal to be an instance of AbortSignal.");
   const choices=Request.#enums[key];
   if(choices||key==="integrity"||key==="referrer"){
    if(key==="priority"&&typeof value==="symbol")throw new TypeError("undefined: undefined.priority is a symbol, which cannot be converted to a DOMString.");
    const s="".concat(value);
    if(choices&&!choices.includes(s)){
     if(key==="priority")throw new TypeError("undefined: "+s+" is not an accepted type. Expected one of high, low, auto.");
     throw new TypeError("Invalid Request "+key+": "+s)
    }
    init[key]=s
   }else init[key]=key==="method"?byteString(value):value
  }
  return init
 }
 constructor(input,init={}){
  const source=input instanceof Request?input:null;
  const cloning=init===hostToken;
  init=cloning?{}:Request.#readInit(init);
  const url=source?.url??String(input),u=URL.parse(url);
  if(!u)throw new TypeError("Failed to parse URL from "+url);
  if(u.username||u.password)throw new TypeError("Request cannot be constructed from a URL that includes credentials: "+url);
  if(init.window!=null)throw new TypeError("'window' option 'client' must be null");
  this.#url=u.href;this.#method=init.method===undefined?source?.method??"GET":requestMethod(init.method);
  const previous=source?.#options;
  const inheritReferrer=source&&Object.keys(init).length===0;
  let referrer=inheritReferrer?previous.referrer:"about:client";
  if(init.referrer!==undefined){
   referrer=init.referrer===""?"":URL.parse(init.referrer)?.href;
   if(referrer===undefined)throw new TypeError("Invalid referrer URL")
  }
  this.#options={
   cache:init.cache??previous?.cache??"default",
   credentials:init.credentials??previous?.credentials??"same-origin",
   mode:init.mode??previous?.mode??"cors",
   redirect:init.redirect??previous?.redirect??"follow",
   integrity:init.integrity??previous?.integrity??"",
   keepalive:init.keepalive===undefined?previous?.keepalive??false:!!init.keepalive,
   referrer,referrerPolicy:inheritReferrer?previous.referrerPolicy:init.referrerPolicy??""
  };
  if(this.cache==="only-if-cached"&&this.mode!=="same-origin")throw new TypeError("'only-if-cached' can be set only with 'same-origin' mode");
  if(this.mode==="no-cors"&&!["GET","HEAD","POST"].includes(this.method))throw new TypeError("Unsupported method in no-cors mode");
  this.#streamBody=init.body==null?source?.#streamBody??false:init.body instanceof ReadableStream||typeof init.body[Symbol.asyncIterator]==="function";
  if(this.#streamBody&&this.mode==="no-cors")throw new TypeError("Unsupported stream body in no-cors mode");
  if(init.body!=null&&this.#streamBody&&this.keepalive)throw new TypeError("keepalive");
  const headers=init.headers??new Headers(source?.headers);
  let body=cloning?cloneBody(source,"unusable"):init.body??source?.body;
  if(body!=null&&["GET","HEAD"].includes(this.method))throw new TypeError("Request with GET/HEAD method cannot have body.");
  if(init.body!=null&&this.#streamBody&&init.duplex===undefined)throw new TypeError("RequestInit: duplex option is required when sending a body.");
  const signal=init.signal===undefined?source?.signal:init.signal;
  const controller=new AbortController();
  if(signal?.aborted)controller.abort(signal.reason);
  else signal?.addEventListener("abort",()=>controller.abort(signal.reason),{once:true});
  this.#signal=controller.signal;
  if(!cloning&&init.body==null&&source?.body){
   if(source.bodyUsed||body.locked)throw new TypeError("Cannot construct a Request with a Request object that has already been used.");
   const reader=body.getReader();
   readableStates.get(body).disturbed=true;
   body=new ReadableStream({
    async pull(c){const item=await reader.read();if(item.done)c.close();else c.enqueue(item.value)},
    cancel:reason=>reader.cancel(reason)
   },{highWaterMark:0})
  }
  initBody(this,body,headers)
 }
 get url(){return this.#url}
 get method(){return this.#method}
 get signal(){return this.#signal}
 get duplex(){return "half"}
 get cache(){return this.#options.cache}
 get credentials(){return this.#options.credentials}
 get destination(){return ""}
 get integrity(){return this.#options.integrity}
 get isHistoryNavigation(){return false}
 get isReloadNavigation(){return false}
 get keepalive(){return this.#options.keepalive}
 get mode(){return this.#options.mode}
 get redirect(){return this.#options.redirect}
 get referrer(){return this.#options.referrer}
 get referrerPolicy(){return this.#options.referrerPolicy}
 clone(){return new Request(this,hostToken)}
}
function immutableResponse(response){
 immutableHeaders.add(response.headers);
 return response
}
let responseFromFetch;
class Response{
 #status;#statusText;#url="";#type="default";#redirected=false;
 static {responseFromFetch=(body,init)=>{
  const r=new Response(body,init);
  r.#type="basic";r.#url=init.url;r.#redirected=init.redirected;
  return immutableResponse(r)
 }}
 constructor(body=null,init){
  init??={};
  this.#status=Number(init.status??200);
  const {statusText=""}=init;
  this.#statusText=byteString(statusText);
  if(!(this.status>=200&&this.status<=599))throw new RangeError('init["status"] must be in the range of 200 to 599, inclusive.');
  if(/[\x00-\x08\x0a-\x1f\x7f]/.test(this.statusText))throw new TypeError("Invalid statusText");
  if(body!=null&&[204,205,304].includes(this.status))throw new TypeError("Response constructor: Invalid response status code "+this.status);
  initBody(this,body,new Headers(init.headers))
 }
 get type(){return this.#type}
 get url(){return this.#url}
 get redirected(){return this.#redirected}
 get status(){return this.#status}
 get statusText(){return this.#statusText}
 get ok(){return this.status>=200&&this.status<300}
 clone(){
  if(this.type==="error")return Response.error();
  const body=cloneBody(this,"Response.clone: Body has already been consumed.");
  if(this.#type==="basic")return responseFromFetch(body,this);
  const copy=new Response(body,this);
  return immutableHeaders.has(this.headers)?immutableResponse(copy):copy
 }
 static json(v,init={}){
  if(!arguments.length)throw new TypeError("Response.json: 1 argument required, but 0 found.");
  const body=JSON.stringify(v);
  if(body===undefined)throw new TypeError("Value is not JSON serializable");
  const h=new Headers(init?.headers);
  if(!h.has("content-type"))h.set("content-type","application/json");
  return new Response(body,{headers:h,status:init?.status,statusText:init?.statusText})
 }
 static redirect(url,status=302){
  url=String(url);status=Math.trunc(status)%65536||0;
  const parsed=URL.parse(url);
  if(!parsed)throw new TypeError("Failed to parse URL from "+url);
  if(![301,302,303,307,308].includes(status))throw new RangeError("Invalid status code "+status);
  return immutableResponse(new Response(null,{status,headers:{location:parsed.href}}))
 }
 static error(){const r=new Response();r.#type="error";r.#status=0;return immutableResponse(r)}
}
for(const ctor of [Request,Response])Object.defineProperties(ctor.prototype,Object.getOwnPropertyDescriptors(bodyMethods));
function makeFetcher(f){return async(input,init)=>{
 const req=new Request(input,init),signal=req.signal;
 signal.throwIfAborted();
 const options={method:req.method,headers:[...req.headers],redirect:req.redirect,body:null};
 if(req.body){
  const reader=req.body.getReader();
  const abort=()=>reader.cancel(signal.reason).catch(()=>{});
  signal.addEventListener("abort",abort,{once:true});
  try{options.body=await readBodyBytes(reader,signal)}
  finally{signal.removeEventListener("abort",abort);reader.releaseLock()}
  signal.throwIfAborted()
 }
 const {context,cancel}=go.deps.fetchContext();
 try{
  const r=await raceSignal(f(req.url,options,context),signal);
  signal.throwIfAborted();
  const response=responseFromFetch(readBody(r.reader,signal,cancel),r);
  if(!r.reader)cancel();
  return response
 }catch(e){cancel();throw e}
}}
// Host clones use the host Date prototype across the realm boundary.
const hostDatePrototype=Object.create(Object.prototype,Object.getOwnPropertyDescriptors(Date.prototype));
const typedArrayName=Object.getOwnPropertyDescriptor(Object.getPrototypeOf(Uint8Array.prototype),Symbol.toStringTag).get;
// QuickJS exposes no isProxy intrinsic. Record proxies at creation so the
// clone algorithm can reject them without invoking traps or detaching buffers.
const cloneProxies=new WeakSet();
Proxy.revocable=new Proxy(Proxy.revocable,{apply(target,self,args){
 const pair=Reflect.apply(target,self,args);cloneProxies.add(pair.proxy);return pair
}});
globalThis.Proxy=new Proxy(Proxy,{construct(target,args){
 const proxy=Reflect.construct(target,args);cloneProxies.add(proxy);return proxy
}});
const bufferProperty=key=>Function.prototype.call.bind(Object.getOwnPropertyDescriptor(ArrayBuffer.prototype,key).get);
const bufferDetached=bufferProperty("detached"),bufferLength=bufferProperty("byteLength");
const bufferResizable=bufferProperty("resizable"),bufferLimit=bufferProperty("maxByteLength");
const transferBuffer=Function.prototype.call.bind(ArrayBuffer.prototype.transfer);
const resizeBuffer=Function.prototype.call.bind(ArrayBuffer.prototype.resize);
const cloneBytes=Uint8Array,copyBytes=Function.prototype.call.bind(Uint8Array.prototype.set);
const eachTransfer=Function.prototype.call.bind(Map.prototype.forEach);
function checkTransfer(buffer){
 try{if(!bufferDetached(buffer))return}catch{}
 throw new DOMException("Invalid transfer","DataCloneError")
}
const typedPrototype=Object.getPrototypeOf(Uint8Array.prototype);
const cloneViewGetters=[typedPrototype,DataView.prototype].map(proto=>
 ["buffer","byteOffset",proto===typedPrototype?"length":"byteLength"].map(k=>
  Function.prototype.call.bind(Object.getOwnPropertyDescriptor(proto,k).get)));
const validateTypedArray=Function.prototype.call.bind(typedPrototype.values);
function cloneView(v,clone){
 const name=typedArrayName.call(v),[buffer,offset,length]=cloneViewGetters[name===undefined?1:0];
 const source=buffer(v),copy=clone(source);
 try{
  // Out-of-bounds typed arrays report zero length, just like valid empty ones.
  if(name!==undefined&&bufferResizable(source))validateTypedArray(v);
  const C=name===undefined?DataView:globalThis[name];
  return new C(copy,offset(v),length(v))
 }catch{throw new DOMException("Invalid buffer view","DataCloneError")}
}
function cloneGraph(value,datePrototype,transfers){
 const seen=new Map();
 function clone(v){
  if(typeof v==="function"||typeof v==="symbol")throw new DOMException(String(v)+" could not be cloned.","DataCloneError");
  if(v===null||typeof v!=="object")return v;
  if(cloneProxies.has(v))throw new DOMException("Proxy could not be cloned.","DataCloneError");
  if(seen.has(v))return seen.get(v);
  let o;
  if(transfers?.has(v)||v instanceof ArrayBuffer){
   checkTransfer(v);
   o=new ArrayBuffer(bufferLength(v),bufferResizable(v)?{maxByteLength:bufferLimit(v)}:undefined);
   if(transfers?.has(v))transfers.set(v,o);
   else new Uint8Array(o).set(new Uint8Array(v))
  }else if(v instanceof Date||Object.getPrototypeOf(v)===hostDatePrototype)o=Object.setPrototypeOf(new Date(Date.prototype.getTime.call(v)),datePrototype);
  else if(v instanceof RegExp)o=new RegExp(v.source,v.flags);
  else if(ArrayBuffer.isView(v))o=cloneView(v,clone);
  else if(v instanceof DOMException)o=new DOMException(v.message,v.name);
  else if(v instanceof Error){
   const name=v.name,C=[TypeError,RangeError,ReferenceError,SyntaxError,URIError,EvalError].find(c=>c.name===name)??Error;
   const message=Object.getOwnPropertyDescriptor(v,"message"),cause=Object.getOwnPropertyDescriptor(v,"cause");
   o=new C(message?.value);
   const stack=Object.getOwnPropertyDescriptor(v,"stack")?.value;
   if(typeof stack==="string")Object.defineProperty(o,"stack",{value:stack,writable:true,configurable:true});
   seen.set(v,o);
   if(cause&&"value" in cause)Object.defineProperty(o,"cause",{value:clone(cause.value),writable:true,configurable:true});
   return o
  }else if(v instanceof Map){
   o=new Map();seen.set(v,o);
   for(const [k,x] of Map.prototype.entries.call(v))o.set(clone(k),clone(x));
   return o
  }else if(v instanceof Set){
   o=new Set();seen.set(v,o);
   for(const x of Set.prototype.values.call(v))o.add(clone(x));
   return o
  }else if(v instanceof File)o=new File([v],v.name,v);
  else if(v instanceof Blob)o=new Blob([v],v);
  else if(v instanceof Number||v instanceof String||v instanceof Boolean||v instanceof BigInt)o=Object(v.valueOf());
  else if(v instanceof Promise||v instanceof WeakMap||v instanceof WeakSet||v instanceof Symbol||
   v instanceof WeakRef||v instanceof FinalizationRegistry||
   v instanceof URL||v instanceof URLSearchParams||v instanceof Headers||v instanceof Request||v instanceof Response||
   v instanceof FormData||v instanceof ReadableStream||v instanceof WritableStream||v instanceof TransformStream)
   throw new DOMException("Value could not be cloned.","DataCloneError");
  else{
   o=Array.isArray(v)?new Array(v.length):{};
   seen.set(v,o);
   for(const k of Object.keys(v))if(Object.hasOwn(v,k))
    Object.defineProperty(o,k,{value:clone(v[k]),enumerable:true,writable:true,configurable:true});
   return o
  }
  seen.set(v,o);
  return o
 }
 return clone(value)
}
function structuredClone(value,options=undefined){
 if(!arguments.length||options!=null&&typeof options!=="object"&&typeof options!=="function")throw new TypeError("Invalid structuredClone arguments");
 const transfer=options?.transfer;
 if(transfer===undefined)return cloneGraph(value,Date.prototype);
 const buffers=new Map();
 for(const buffer of transfer){
  if(buffer===null||typeof buffer!=="object")throw new TypeError("Expected a transferable object");
  checkTransfer(buffer);
  if(buffers.has(buffer))
   throw new DOMException("Invalid or duplicate transfer","DataCloneError");
  buffers.set(buffer,null)
 }
 // Getters can change or detach a buffer while the graph is being read.
 const result=cloneGraph(value,Date.prototype,buffers);
 // Use captured intrinsics throughout the commit, including map traversal.
 eachTransfer(buffers,(copy,buffer)=>{
  checkTransfer(buffer);
  if(!copy)return;
  if(bufferResizable(copy))resizeBuffer(copy,bufferLength(buffer));
  copyBytes(new cloneBytes(copy),new cloneBytes(buffer))
 });
 eachTransfer(buffers,(_,buffer)=>transferBuffer(buffer,0));
 return result
}
webGlobals({URL,URLSearchParams,Request,Response,Headers,Blob,File,FormData,EventTarget,Event,CustomEvent,DOMException,AbortSignal,AbortController,TextEncoder,TextDecoder});
globalThis.structuredClone=structuredClone;
const rawValue=JSON.rawJSON, isRaw=JSON.isRawJSON, rawObjects=new WeakMap();
JSON.rawJSON=function rawJSON(text){
 const native=rawValue(text);
 const result=new Proxy(native,{get(target,key){
  if(key===Symbol.toPrimitive)return ()=>{throw new TypeError("Cannot convert object to primitive value")};
  if(key==="toJSON")return ()=>native;
  return target[key]
 }});
 rawObjects.set(result,native);return result
};
JSON.isRawJSON=function isRawJSON(value){return rawObjects.has(value)||isRaw(value)};
// Stringify calls toJSON only once. Unwrap raw proxies after that call and any user replacer.
function rawJSONReplacer(key,value){return rawObjects.get(value)??value}
JSON.stringify=new Proxy(stringify,{apply(fn,self,[value,replacer,space]){
 if(typeof replacer==="function"){
  const replace=replacer;
  replacer=function(key,v){return rawJSONReplacer(key,Reflect.apply(replace,this,[key,v]))}
 }else if(!Array.isArray(replacer))replacer=rawJSONReplacer;
 return fn(value,replacer,space)
}});
JSON.parse=function(text,reviver){try{return parse(text,reviver)}catch(e){go.parse(String(text));throw e}};

const URLPattern=(()=>{
 const module={};
` + urlPatternSource + `
 const Pattern=module.exports.URLPattern;
 // Web IDL reads each dictionary member once, in lexicographic order.
 function patternInput(input,construct=false){
  if(typeof input==="string")return input;
  if(input!=null&&Object(input)!==input){
   const msg=construct?"Input must be an object or a string":"URLPattern input needs to be a string or an object";
   throw argumentError(msg)
  }
  const init={};
  for(const key of ["baseURL","hash","hostname","password","pathname","port","protocol","search","username"]){
   const value=input?.[key];
   if(typeof value==="string")init[key]=value
  }
  return init
 }
 function argumentError(message){
  return Object.assign(new TypeError(message),{code:"ERR_INVALID_ARG_TYPE"})
 }
 function URLPattern(input={},base,options){
  if(!new.target)throw new TypeError("Class constructor URLPattern cannot be invoked without 'new'");
  input=patternInput(input,true);
  if(arguments.length>=3){
   if(base!=null&&typeof base!=="string")throw argumentError("second argument must be a string");
   if(options!=null&&Object(options)!==options)throw argumentError("options must be an object");
   base??=""
  }else if(typeof base!=="string"){
   if(base!=null&&Object(base)!==base)throw argumentError("second argument must be a string or object");
   options=base;base=undefined
  }
  const flags={ignoreCase:!!options?.ignoreCase};
  return Reflect.construct(Pattern,base===undefined?[input,flags]:[input,base,flags],new.target)
 }
 URLPattern.prototype=Pattern.prototype;
 URLPattern.prototype.constructor=URLPattern;
 const {exec,test}=Pattern.prototype;
 function match(pattern,method,input,base){
  input=patternInput(input);
  if(base!==undefined){
   if(base===null)base="";
   if(typeof base!=="string")throw argumentError("baseURL must be a string");
   if(typeof input!=="string")throw Object.assign(new TypeError("Failed to "+method.name+" URLPattern"),{code:"ERR_OPERATION_FAILED"})
  }
  return method.call(pattern,input,base)
 }
 Object.assign(URLPattern.prototype,{
  exec(input={},base){
   const result=match(this,exec,input,base);
   if(!result)return result;
   const out=Object.create(null);
   for(const key of ["hash","hostname","inputs","password","pathname","port","protocol","search","username"]){
    const value=result[key];
    out[key]=key==="inputs"?value:{groups:value.groups,input:value.input}
   }
   return out
  },
  test(input={},base){return match(this,test,input,base)}
 });
 for(const [key,d] of Object.entries(Object.getOwnPropertyDescriptors(URLPattern.prototype))){
  if(d.get)Object.defineProperty(URLPattern.prototype,key,{enumerable:true,configurable:false})
 }
 return URLPattern
})();

const socketStates=new WeakMap();
function socketState(socket){
 const state=socketStates.get(socket);
 if(!state)throw Object.assign(new TypeError("Illegal invocation"),{code:"ERR_INVALID_THIS"});
 return state
}
class WebSocket extends EventTarget{
 get url(){return socketState(this).url.href}
 get readyState(){return socketState(this).readyState}
 get protocol(){return socketState(this).protocol}
 get extensions(){return socketState(this).extensions}
 get bufferedAmount(){return socketState(this).bufferedAmount}
 get binaryType(){return socketState(this).binaryType}
 set binaryType(value){socketState(this).binaryType=value==="arraybuffer"?"arraybuffer":"blob"}
 constructor(url,protocols=undefined){
  super();
  socketStates.set(this,{url:new URL(url),readyState:WebSocket.CONNECTING,protocol:"",extensions:"",bufferedAmount:0,binaryType:"blob"});
  this._conn=null;
  const list=typeof protocols==="string"?[protocols]:protocols==null?[]:Array.from(protocols);
  this._connect(list).catch(error=>this._fail(error));
 }
 async _connect(subprotocols){
  const state=socketState(this),u=state.url;
  if(u.protocol!=="ws:"&&u.protocol!=="wss:")throw new TypeError("WebSocket URL must use ws: or wss:");
  const dial=PF.getSocketDial();
  const stream=await dial.connect(u.hostname,u.port?Number(u.port):(u.protocol==="wss:"?443:80),{tls:u.protocol==="wss:"});
  const conn=await H.wsConnectOnStream(stream,{host:u.host,path:u.pathname+u.search,headers:[],subprotocols});
  this._conn=conn;
  const headers=new Headers(conn.responseHeaders);
  state.protocol=headers.get("sec-websocket-protocol")??"";
  state.extensions=headers.get("sec-websocket-extensions")??"";
  if(state.readyState===WebSocket.CLOSING||state.readyState===WebSocket.CLOSED){conn.close(1000,"");return}
  state.readyState=WebSocket.OPEN;
  this.dispatchEvent(new Event("open"));
  this._read(conn).catch(error=>this._fail(error));
 }
 async _read(conn){
  const state=socketState(this);
  try{
   for await(const message of conn.readable){
    if(state.readyState!==WebSocket.OPEN)break;
    let data=message;
    if(message&&message.kind==="text")data=message.text;
    else if(message&&message.kind==="binary"){const bytes=message.bytes instanceof Uint8Array?message.bytes:new Uint8Array(message.bytes);data=state.binaryType==="arraybuffer"?bytes.buffer.slice(bytes.byteOffset,bytes.byteOffset+bytes.byteLength):new Blob([bytes])}
    this.dispatchEvent(new MessageEvent("message",{data}));
   }
  }catch(error){this._fail(error);return}
  let info={code:1006,reason:"",wasClean:false};
  try{const closed=await conn.closed;if(closed)info={code:closed.code??1006,reason:closed.reason??"",wasClean:!!closed.wasClean}}catch{}
  state.readyState=WebSocket.CLOSED;
  this.dispatchEvent(new CloseEvent("close",info));
 }
 _fail(error){
  const state=socketState(this);
  if(state.readyState===WebSocket.CLOSED)return;
  state.readyState=WebSocket.CLOSED;
  this.dispatchEvent(new ErrorEvent("error",{error,message:error?.message}));
  this.dispatchEvent(new CloseEvent("close",{code:1006}));
 }
 send(data){
  const state=socketState(this);
  if(state.readyState!==WebSocket.OPEN)throw new DOMException("WebSocket is not open","InvalidStateError");
  if(!(data instanceof Blob||ArrayBuffer.isView(data)||data instanceof ArrayBuffer))data=String(data);
  const size=typeof data==="string"?web.encode(data).byteLength:data instanceof Blob?data.size:data.byteLength;
  state.bufferedAmount+=size;
  const send=async()=>{
   try{
    if(typeof data==="string")await this._conn.sendText(data);
    else if(data instanceof Blob)await this._conn.sendBinary(await data.arrayBuffer());
    else if(ArrayBuffer.isView(data))await this._conn.sendBinary(data.buffer.slice(data.byteOffset,data.byteOffset+data.byteLength));
    else await this._conn.sendBinary(data);
   }finally{state.bufferedAmount-=size}
  };
  send().catch(error=>this._fail(error));
 }
 close(code=1000,reason=""){
  const state=socketState(this);
  if(state.readyState===WebSocket.CLOSING||state.readyState===WebSocket.CLOSED)return;
  state.readyState=WebSocket.CLOSING;
  if(this._conn)this._conn.close(code,String(reason));
  else state.readyState=WebSocket.CLOSED;
 }
}
webConstants(WebSocket,{CONNECTING:0,OPEN:1,CLOSING:2,CLOSED:3});
webMembers(WebSocket.prototype,["url","readyState","protocol","extensions","binaryType","bufferedAmount","close","send"]);
for(const type of ["open","error","close","message"])webEventHandler(WebSocket,type);

const WebAssembly=(()=>{
 const wasm=go.wasm;
 class CompileError extends Error{}
 class LinkError extends Error{}
 class RuntimeError extends Error{}
 for(const ctor of [CompileError,LinkError,RuntimeError]){
  Object.defineProperties(ctor.prototype,{
   name:{value:ctor.name,writable:true,configurable:true},
   message:{value:"",writable:true,configurable:true}
  })
 }
 function bytesOf(source){
  if(source instanceof Module)return source._bytes;
  if(source instanceof Uint8Array)return source;
  if(ArrayBuffer.isView(source))return new Uint8Array(source.buffer,source.byteOffset,source.byteLength);
  if(source instanceof ArrayBuffer)return new Uint8Array(source);
  if(Array.isArray(source))return Uint8Array.from(source);
  throw new TypeError("WebAssembly: argument must be a BufferSource");
 }
 function resolveImports(imports){
  return (namespace,name,signature)=>{
   const mod=imports!=null?imports[namespace]:null;
   const fn=mod!=null?mod[name]:null;
   if(typeof fn!=="function")throw new LinkError("Import "+namespace+"."+name+" is not a function");
   const params=signature?.params??[];const results=signature?.results??[];
   return (...args)=>{
    const converted=args.map((arg,i)=>params[i]===0x7e&&typeof arg==="string"?BigInt(arg):arg);
    const result=fn(...converted);
    if(results.length===1&&results[0]===0x7e&&typeof result==="bigint")return result.toString();
    if(results.length>1&&Array.isArray(result))return result.map((item,i)=>results[i]===0x7e&&typeof item==="bigint"?item.toString():item);
    return result;
   };
  };
 }
 function adaptExports(exports){
  const normalized=Object.create(null);
  for(const [name,value] of Object.entries(exports??{})){
   if(value&&typeof value==="object"&&typeof value.call==="function"&&value.params!==undefined){
    const params=value.params??[],results=value.results??[];
    normalized[name]=function(...args){
     const converted=args.map((arg,i)=>params[i]===0x7e&&typeof arg==="bigint"?arg.toString():arg);
     const result=value.call(...converted);
     if(Array.isArray(result)){
      const decoded=result.map((item,i)=>results[i]===0x7e&&typeof item==="string"?BigInt(item):item);
      return decoded.length<=1?decoded[0]:decoded;
     }
     return result;
    };
   }else if(value&&typeof value==="object"&&typeof value.read==="function"&&typeof value.write==="function"&&typeof value.grow==="function"){
    normalized[name]={
     get buffer(){return value.read()},
     grow(delta){const previous=value.grow(delta);if(previous<0)throw new RangeError("Maximum memory size exceeded");return previous},
     read(){return value.read()},
     write(bytes){return value.write(bytes)}
    };
   }else normalized[name]=value;
  }
  return Object.freeze(normalized);
 }
 class Module{
  constructor(source){this._bytes=bytesOf(source);try{this._info=wasm.describe(this._bytes)}catch(error){throw new CompileError(error.message??String(error))}}
  static imports(module){return (module._info.imports??[]).map(item=>({module:item.module,name:item.name,kind:item.kind}))}
  static exports(module){return (module._info.exports??[]).map(item=>({name:item.name,kind:item.kind}))}
  static customSections(module,name){return (module._info.sections??[]).filter(item=>item.name===name).map(item=>item.data)}
 }
 class Instance{
  #exports;
  get exports(){return this.#exports}
  constructor(module,imports={}){
   if(!(module instanceof Module))throw new TypeError("WebAssembly.Instance requires a Module");
   try{this.#exports=adaptExports(wasm.instantiate(module._bytes,resolveImports(imports)))}
   catch(error){if(error instanceof LinkError)throw error;throw new RuntimeError(error.message??String(error))}
  }
 }
 function validate(source){try{wasm.describe(bytesOf(source));return true}catch{return false}}
 async function compile(source){return new Module(source)}
 webMembers(Instance.prototype,["exports"]);
 async function instantiate(source,imports={}){
  if(source instanceof Module)return new Instance(source,imports);
  const module=new Module(source);
  return {module,instance:new Instance(module,imports)}
 }
 return{Module,Instance,CompileError,LinkError,RuntimeError,validate,compile,instantiate};
})();

const Temporal=(()=>{
 const NS=1000000n;
 const pad=(n,w=2)=>String(n).padStart(w,"0");
 const iso=ns=>{
  const ms=Math.floor(Number(ns/NS));const sub=ns-BigInt(ms)*NS;const date=new Date(ms);
  let out=date.toISOString().slice(0,19);
  if(sub>0n)out+="."+pad(sub.toString(),9).replace(/0+$/,"");
  return out+"Z";
 };
 class Instant{
  constructor(ns){if(typeof ns!=="bigint")throw new TypeError("Temporal.Instant expects bigint");this._ns=ns}
  static fromEpochMilliseconds(ms){if(!Number.isFinite(ms))throw new RangeError("Invalid epoch milliseconds");return new Instant(BigInt(Math.trunc(ms))*NS)}
  static fromEpochNanoseconds(ns){return new Instant(BigInt(ns))}
  static from(input){
   if(input instanceof Instant)return input;
   if(typeof input==="string"){
    if(!/(?:Z|[+-]\d\d:\d\d)$/.test(input))throw new RangeError("Invalid Instant string");
    const ms=Date.parse(input);if(Number.isNaN(ms))throw new RangeError("Invalid Instant string");
    const match=/\.(\d+)(?:Z|[+-]\d\d:\d\d)$/.exec(input);
    const sub=match?BigInt((match[1]+"000000000").slice(0,9)):0n;
    return new Instant(BigInt(ms)*NS+sub);
   }
   throw new TypeError("Invalid Instant input");
  }
  get epochMilliseconds(){return Number(this._ns/NS)}
  get epochNanoseconds(){return this._ns}
  toString(){return iso(this._ns)}
  toZonedDateTimeISO(timeZone="UTC"){return ZonedDateTime.fromEpochNanoseconds(this._ns,timeZone)}
  equals(other){return other instanceof Instant&&other.epochNanoseconds===this._ns}
 }
 class PlainDate{
  constructor(year,month,day){const date=new Date(Date.UTC(year,month-1,day));if(date.getUTCFullYear()!==year||date.getUTCMonth()!==month-1||date.getUTCDate()!==day)throw new RangeError("Invalid PlainDate");Object.assign(this,{year,month,day})}
  static from(input){
   if(input instanceof PlainDate)return input;
   if(typeof input==="string"){const match=/^([+-]?\d{4,6})-(\d\d)-(\d\d)$/.exec(input);if(!match)throw new RangeError("Invalid PlainDate");return new PlainDate(Number(match[1]),Number(match[2]),Number(match[3]))}
   if(input&&typeof input==="object")return new PlainDate(Number(input.year),Number(input.month),Number(input.day));
   throw new TypeError("Invalid PlainDate input");
  }
  toString(){const year=this.year<0||this.year>9999?(this.year<0?"-":"+")+pad(Math.abs(this.year),6):pad(this.year,4);return year+"-"+pad(this.month)+"-"+pad(this.day)}
 }
 class PlainTime{
  constructor(hour=0,minute=0,second=0,millisecond=0,microsecond=0,nanosecond=0){
   if(hour<0||hour>23||minute<0||minute>59||second<0||second>59||millisecond<0||millisecond>999||microsecond<0||microsecond>999||nanosecond<0||nanosecond>999)throw new RangeError("Invalid PlainTime");
   Object.assign(this,{hour,minute,second,millisecond,microsecond,nanosecond});
  }
  static from(input){
   if(input instanceof PlainTime)return input;
   if(typeof input==="string"){const match=/^(\d\d)(?::(\d\d)(?::(\d\d)(?:\.(\d+))?)?)?$/.exec(input);if(!match)throw new RangeError("Invalid PlainTime");const frac=(match[4]??"").padEnd(9,"0");return new PlainTime(Number(match[1]),Number(match[2]??0),Number(match[3]??0),Number(frac.slice(0,3)),Number(frac.slice(3,6)),Number(frac.slice(6,9)))}
   if(input&&typeof input==="object")return new PlainTime(Number(input.hour??0),Number(input.minute??0),Number(input.second??0),Number(input.millisecond??0),Number(input.microsecond??0),Number(input.nanosecond??0));
   throw new TypeError("Invalid PlainTime input");
  }
  toString(){let out=pad(this.hour)+":"+pad(this.minute)+":"+pad(this.second);const frac=pad(this.millisecond,3)+pad(this.microsecond,3)+pad(this.nanosecond,3);if(frac!=="000000000")out+="."+frac.replace(/0+$/,"");return out}
 }
 class PlainDateTime{
  constructor(year,month,day,hour=0,minute=0,second=0,millisecond=0,microsecond=0,nanosecond=0){const date=new PlainDate(year,month,day);const time=new PlainTime(hour,minute,second,millisecond,microsecond,nanosecond);Object.assign(this,{year,month,day,hour,minute,second,millisecond,microsecond,nanosecond,date,time})}
  static from(input){
   if(input instanceof PlainDateTime)return input;
   if(typeof input==="string"){const [d,t]=input.split("T");const date=PlainDate.from(d);const time=t?PlainTime.from(t):new PlainTime();return new PlainDateTime(date.year,date.month,date.day,time.hour,time.minute,time.second,time.millisecond,time.microsecond,time.nanosecond)}
   if(input&&typeof input==="object"){const date=PlainDate.from(input);const time=input.time?PlainTime.from(input.time):new PlainTime(Number(input.hour??0),Number(input.minute??0),Number(input.second??0),Number(input.millisecond??0),Number(input.microsecond??0),Number(input.nanosecond??0));return new PlainDateTime(date.year,date.month,date.day,time.hour,time.minute,time.second,time.millisecond,time.microsecond,time.nanosecond)}
   throw new TypeError("Invalid PlainDateTime input");
  }
  toString(){return this.date.toString()+"T"+this.time.toString()}
 }
 class ZonedDateTime{
  constructor(instant,timeZone="UTC"){this._instant=instant;this.timeZoneId=TimeZone.from(timeZone).id}
  static fromEpochNanoseconds(ns,timeZone="UTC"){return new ZonedDateTime(Instant.fromEpochNanoseconds(ns),timeZone)}
  static fromEpochMilliseconds(ms,timeZone="UTC"){return new ZonedDateTime(Instant.fromEpochMilliseconds(ms),timeZone)}
  get epochNanoseconds(){return this._instant.epochNanoseconds}
  get epochMilliseconds(){return this._instant.epochMilliseconds}
  instant(){return this._instant}
  toString(){return this._instant.toString().slice(0,19)+"["+this.timeZoneId+"]"}
 }
 class Duration{
  constructor(years=0,months=0,weeks=0,days=0,hours=0,minutes=0,seconds=0,milliseconds=0,microseconds=0,nanoseconds=0){Object.assign(this,{years,months,weeks,days,hours,minutes,seconds,milliseconds,microseconds,nanoseconds})}
  static from(input){
   if(input instanceof Duration)return input;
   if(typeof input==="string"){const match=/^([+-]?\d+)Y?([+-]?\d+)M?([+-]?\d+)W?([+-]?\d+)D?T?([+-]?\d+)H?([+-]?\d+)M?([+-]?\d+(?:\.\d+)?)S?$/.exec(input);if(!match)throw new RangeError("Invalid Duration");return new Duration(Number(match[1]),Number(match[2]),Number(match[3]),Number(match[4]),Number(match[5]),Number(match[6]),Number(match[7]))}
   if(input&&typeof input==="object")return new Duration(Number(input.years??0),Number(input.months??0),Number(input.weeks??0),Number(input.days??0),Number(input.hours??0),Number(input.minutes??0),Number(input.seconds??0),Number(input.milliseconds??0),Number(input.microseconds??0),Number(input.nanoseconds??0));
   throw new TypeError("Invalid Duration input");
  }
  toString(){let out="";if(this.years)out+=this.years+"Y";if(this.months)out+=this.months+"M";if(this.weeks)out+=this.weeks+"W";if(this.days)out+=this.days+"D";let time="";if(this.hours)time+=this.hours+"H";if(this.minutes)time+=this.minutes+"M";if(this.seconds||this.milliseconds||this.microseconds||this.nanoseconds)time+=(this.seconds+this.milliseconds/1000+this.microseconds/1e6+this.nanoseconds/1e9)+"S";if(time)out+="T"+time;return out||"PT0S"}
 }
 class TimeZone{constructor(id="UTC"){this.id=String(id)}static from(input){return input instanceof TimeZone?input:new TimeZone(input?.id??input??"UTC")}toString(){return this.id}}
 class Calendar{constructor(id="iso8601"){this.id=String(id)}static from(input){return input instanceof Calendar?input:new Calendar(input?.id??input??"iso8601")}toString(){return this.id}}
 return{
  Instant,PlainDate,PlainTime,PlainDateTime,ZonedDateTime,Duration,TimeZone,Calendar,
  Now:{
   instant:()=>Instant.fromEpochMilliseconds(Date.now()),
   timeZoneId:()=>"UTC",
   zonedDateTimeISO:(timeZone="UTC")=>ZonedDateTime.fromEpochMilliseconds(Date.now(),timeZone),
   plainDateTimeISO:()=>{const d=new Date();return new PlainDateTime(d.getUTCFullYear(),d.getUTCMonth()+1,d.getUTCDate(),d.getUTCHours(),d.getUTCMinutes(),d.getUTCSeconds(),d.getUTCMilliseconds())},
   plainDateISO:()=>{const d=new Date();return new PlainDate(d.getUTCFullYear(),d.getUTCMonth()+1,d.getUTCDate())},
   plainTimeISO:()=>{const d=new Date();return new PlainTime(d.getUTCHours(),d.getUTCMinutes(),d.getUTCSeconds(),d.getUTCMilliseconds())}
  }
 };
})();

webGlobals({URLPattern,WebSocket,WebAssembly,Temporal});
for(const ctor of [URL,URLSearchParams,URLPattern,Headers,Request,Response,Blob,File,FormData,TextEncoder,TextDecoder])webClass(ctor);
webMembers(URL,["parse","canParse"]);
webMembers(Response,["json","redirect","error"]);
for(const ctor of [EventTarget,Event,CustomEvent,CloseEvent,ErrorEvent,DOMException,AbortSignal,AbortController,WebSocket]){
 webTag(ctor.prototype,ctor.name)
}
webTag(WebAssembly,"WebAssembly");
webTag(WebAssembly.Module.prototype,"WebAssembly.Module");
webTag(WebAssembly.Instance.prototype,"WebAssembly.Instance");
`
