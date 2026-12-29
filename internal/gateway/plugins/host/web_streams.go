package host

const webStreamsSource = `
function queuingStrategy(name,size){
 return {[name]:class{
  #hwm;
  constructor(init){
   const hwm=init.highWaterMark;
   if(hwm===undefined)throw new TypeError("Missing highWaterMark");
   this.#hwm=Number(hwm)
  }
  get highWaterMark(){return this.#hwm}
  get size(){return size}
 }}[name]
}
const CountQueuingStrategy=queuingStrategy("CountQueuingStrategy",function size(){return 1});
const ByteLengthQueuingStrategy=queuingStrategy("ByteLengthQueuingStrategy",function size(chunk){return chunk.byteLength});
class ReadableStreamBYOBRequest{
 #controller;#view;
 constructor(key,controller,view){
  checkConstructor(key);
  this.#controller=controller;this.#view=view
 }
 get view(){return this.#view}
 _invalidate(){this.#view=this.#controller=null}
 respond(n){
  if(!this.view)throw new TypeError("Invalid state: BYOB request has been invalidated");
  this.#controller.enqueue(this.view.slice(0,n))
 }
}
function readableController(name){
 return {[name]:class{
  #stream;#hwm;#strategy;
  constructor(key,stream,hwm,strategy){
   checkConstructor(key);
   this.#stream=stream;this.#hwm=hwm;this.#strategy=strategy
  }
  get desiredSize(){const s=this.#stream;return "failure" in s?null:s.closed&&!s.queue.length?0:this.#hwm-s.size}
  enqueue(v){
   const s=this.#stream;
   if(s.closed)throw new TypeError("Invalid state: Controller is already closed");
   s.clearRequest();
   if(s.wait.length)s.wait.shift().resolve({value:v,done:false});
   else{
    const size=this.#strategy.size?.(v)??1;
    s.queue.push({value:v,size});s.size+=size
   }
   s.pull()
  }
  close(){
   const s=this.#stream;
   if(s.closed)throw new TypeError("Invalid state: Controller is already closed");
   s.closed=true;s.clearRequest();
   for(const p of s.wait.splice(0))p.resolve({done:true,value:p.view?.slice(0,0)});
   if(!s.queue.length)s.finish()
  }
  error(e){
   const s=this.#stream;
   if(s.closed&&!s.queue.length)return;
   s.closed=true;s.failure=e;s.src=undefined;s.queue=[];s.clearRequest();
   for(const p of s.wait.splice(0))p.reject(e);
   s.completion?.reject(e)
  }
 }}[name]
}
const ReadableStreamDefaultController=readableController("ReadableStreamDefaultController");
const ReadableByteStreamController=readableController("ReadableByteStreamController");
const byteControllers=new WeakMap();
Object.defineProperty(ReadableByteStreamController.prototype,"byobRequest",{
 configurable:true,enumerable:true,get(){return byteControllers.get(this).request}
});
const readableStates=new WeakMap();
function streamCompletion(){
 const p=Promise.withResolvers();p.promise.catch(()=>{});return p
}
function readableReader(name,byob){
 return {[name]:class{
  #stream;#completion=streamCompletion();
  constructor(stream){
   const s=readableStates.get(stream);
   if(!s)throw new TypeError("Expected a ReadableStream");
   if(s.completion)throw new TypeError("Invalid state: ReadableStream is locked");
   if(byob&&!(s.ctrl instanceof ReadableByteStreamController))throw new TypeError("Expected a byte stream");
   this.#stream=s;s.completion=this.#completion;
   if("failure" in s)s.completion.reject(s.failure);
   else if(s.closed&&!s.queue.length)s.completion.resolve()
  }
  get closed(){return this.#completion.promise}
  async read(view){
   const s=this.#stream;
   if(!s)throw new TypeError("Reader has been released");
   if(byob&&(!ArrayBuffer.isView(view)||!view.byteLength))throw new TypeError("Expected a non-empty view");
   s.disturbed=true;
   if("failure" in s)throw s.failure;
   if(s.queue.length){
    const {value,size}=s.queue.shift();s.size-=size;s.pull();
    if(s.closed&&!s.queue.length)s.finish();
    return {value,done:false}
   }
   if(s.closed)return {value:byob?view.slice(0,0):undefined,done:true};
   return new Promise((resolve,reject)=>{s.wait.push({resolve,reject,view:byob?view:undefined});s.pull()})
  }
  async cancel(reason){
   if(!this.#stream)throw new TypeError("Reader has been released");
   return this.#stream.cancel(reason)
  }
  releaseLock(){
   const s=this.#stream;if(!s)return;
   const error=new TypeError("Reader has been released");
   s.clearRequest();
   for(const p of s.wait.splice(0))p.reject(error);
   if(s.closed&&!s.queue.length)this.#completion=streamCompletion();
   this.#completion.reject(error);
   this.#stream=s.completion=undefined
  }
 }}[name]
}
const ReadableStreamDefaultReader=readableReader("ReadableStreamDefaultReader",false);
const ReadableStreamBYOBReader=readableReader("ReadableStreamBYOBReader",true);
class StreamIterator{
 #reader;#preventCancel;#pending;
 constructor(reader,preventCancel){this.#reader=reader;this.#preventCancel=preventCancel}
 #run(fn){
  const next=this.#pending?this.#pending.then(fn,fn):fn();
  this.#pending=next;return next
 }
 next(){return this.#run(async()=>{
  if(!this.#reader)return {done:true,value:undefined};
  try{
   const item=await this.#reader.read();
   if(item.done)this.#release();
   return item
  }catch(e){this.#release();throw e}
 })}
 #release(){this.#reader.releaseLock();this.#reader=undefined}
 return(value){return this.#run(async()=>{
  if(this.#reader){
   const closing=this.#preventCancel?undefined:this.#reader.cancel(value);
   this.#release();await closing
  }
  return {done:true,value}
 })}
}
const asyncIteratorPrototype=Object.getPrototypeOf(Object.getPrototypeOf((async function*(){}).prototype));
Object.setPrototypeOf(StreamIterator.prototype,asyncIteratorPrototype);
delete StreamIterator.prototype.constructor;
webTag(StreamIterator.prototype,"ReadableStream AsyncIterator");
class ReadableState{
 queue=[];wait=[];closed=false;started=false;pulling=false;size=0;
 request=null;
 constructor(source,strategy){
  this.src=source;
  const hwm=strategy.highWaterMark??(source.type==="bytes"?0:1);
  const Controller=source.type==="bytes"?ReadableByteStreamController:ReadableStreamDefaultController;
  this.ctrl=new Controller(hostToken,this,hwm,strategy);
  if(Controller===ReadableByteStreamController)byteControllers.set(this.ctrl,this);
  Promise.resolve(source.start?.(this.ctrl)).then(()=>{this.started=true;this.pull()},e=>this.ctrl.error(e))
 }
 finish(){this.src=undefined;this.completion?.resolve()}
 clearRequest(){
  this.request?._invalidate();this.request=null
 }
 pull(){
  if(!this.started||this.closed||!this.src.pull||!this.wait.length&&this.ctrl.desiredSize<=0)return;
  if(this.pulling){this.pullAgain=true;return}
  this.pulling=true;
  const view=this.wait[0]?.view;
  if(view)this.request??=new ReadableStreamBYOBRequest(hostToken,this.ctrl,view);
  try{
   Promise.resolve(this.src.pull(this.ctrl)).then(()=>{
    this.pulling=false;
    if(this.pullAgain){this.pullAgain=false;this.pull()}
   },e=>this.ctrl.error(e))
  }catch(e){this.ctrl.error(e)}
 }
 async cancel(reason){
  this.disturbed=true;
  if("failure" in this)throw this.failure;
  if(this.closed&&!this.queue.length)return;
  this.queue=[];this.closed=true;this.clearRequest();
  for(const p of this.wait.splice(0))p.resolve({done:true,value:undefined});
  const source=this.src;this.finish();
  await source.cancel?.(reason)
 }
}
class ReadableStream{
 constructor(source={},strategy={}){readableStates.set(this,new ReadableState(source,strategy))}
 get locked(){return !!readableStates.get(this).completion}
 getReader(options){
  const mode=options?.mode;
  if(mode===undefined)return new ReadableStreamDefaultReader(this);
  if(mode==="byob")return new ReadableStreamBYOBReader(this);
  throw new TypeError("Invalid reader mode")
 }
 static from(source){
  const it=source[Symbol.asyncIterator]?.()??source[Symbol.iterator]();
  return new ReadableStream({async pull(c){
   const item=await it.next();
   if(item.done)c.close();else c.enqueue(await item.value)
  },async cancel(reason){await it.return?.(reason)}},{highWaterMark:0})
 }
 tee(){
  const reader=this.getReader(),ctrl=[],reasons=[],cancelled=[false,false];
  const done=Promise.withResolvers();let reading;
  function pull(){
   if(!reading)reading=reader.read().then(({value,done:closed})=>{
    reading=null;
    ctrl.forEach((c,i)=>{if(!cancelled[i]){if(closed)c.close();else c.enqueue(value)}});
    if(closed)done.resolve()
   },e=>{ctrl.forEach(c=>c.error(e));done.resolve()});
   return reading
  }
  return [0,1].map(i=>new ReadableStream({
   start(c){ctrl[i]=c},pull,cancel(reason){
    reasons[i]=reason;cancelled[i]=true;
    if(cancelled[1-i])done.resolve(reader.cancel(reasons));
    return done.promise
   }
  }))
 }
 async cancel(reason){
  if(this.locked)throw new TypeError("Invalid state: ReadableStream is locked");
  return readableStates.get(this).cancel(reason)
 }
 values(options){const preventCancel=options?.preventCancel;return new StreamIterator(this.getReader(),preventCancel)}
 async pipeTo(w,options=undefined){return this.#pipe(w,options)}
 pipeThrough({writable,readable},options=undefined){
  if(!readableStates.has(readable))throw new TypeError("Expected a ReadableStream");
  this.#pipe(writable,options).catch(()=>{});return readable
 }
 #pipe(w,options){
  const dest=writableStates.get(w);
  if(!dest)throw new TypeError("Expected a WritableStream");
  if(options!=null&&Object(options)!==options)throw new TypeError("Expected pipe options");
  const {preventClose,preventAbort,preventCancel,signal}=options??{};
  if(signal!==undefined&&!(signal instanceof AbortSignal))throw new TypeError("Expected an AbortSignal");
  if(this.locked||dest.completion)throw new TypeError("Stream is locked");
  const reader=new ReadableStreamDefaultReader(this),writer=new WritableStreamDefaultWriter(w);
  const result=Promise.withResolvers();
  let stopping=false,writing;
  function stop(action){
   if(stopping)return;
   stopping=true;
   result.resolve(action())
  }
  const cancel=e=>{if(!preventCancel)return reader.cancel(e)};
  const abort=e=>{if(!preventAbort)return writer.abort(e)};
  const onAbort=()=>stop(async()=>{
   const e=signal.reason;
   if(writing)await writing.catch(()=>{});
   await Promise.all([abort(e),cancel(e)]);throw e
  });
  const onError=e=>stop(async()=>{await cancel(e);throw e});
  async function pump(){
   while(!stopping){
    let chunk;
    try{chunk=await reader.read()}catch(e){stop(async()=>{await abort(e);throw e});return}
    if(stopping)return;
    if(chunk.done){stop(()=>preventClose?undefined:writer.close());return}
    writing=writer.write(chunk.value);
    try{await writing}catch(e){onError(e);return}
    writing=undefined
   }
  }
  if(signal?.aborted)onAbort();
  else if("failure" in dest)onError(dest.failure);
  else if(dest.closed||dest.closing)onError(new TypeError("WritableStream is closed"));
  else{
   signal?.addEventListener("abort",onAbort);
   writer.closed.catch(onError);
   pump()
  }
  return result.promise.finally(()=>{
   signal?.removeEventListener("abort",onAbort);
   reader.releaseLock();writer.releaseLock()
  })
 }
}
Object.defineProperty(ReadableStream.prototype,Symbol.asyncIterator,{value:ReadableStream.prototype.values,writable:true,configurable:true});
class WritableStreamDefaultController{
 #stream;#abort=new AbortController();
 constructor(key,s){checkConstructor(key);this.#stream=s}
 get signal(){return this.#abort.signal}
 error(e){
  const s=this.#stream;
  if(s.closed||"failure" in s)return;
  s.failure=e;s.sink=undefined;s.completion?.reject(e)
 }
 _abort(reason){this.#abort.abort(reason);this.error(reason)}
}
class WritableStreamDefaultWriter{
 #stream;#completion=streamCompletion();#ready=Promise.resolve();
 constructor(stream){
  const s=writableStates.get(stream);
  if(!s)throw new TypeError("Expected a WritableStream");
  if(s.completion)throw new TypeError("Invalid state: WritableStream is locked");
  this.#stream=s;s.completion=this.#completion;
  if("failure" in s)s.completion.reject(s.failure);
  else if(s.closed)s.completion.resolve()
 }
 get closed(){return this.#completion.promise}
 get ready(){return !this.#stream||"failure" in this.#stream?this.closed:this.#ready}
 get desiredSize(){
  const s=this.#attached();
  return "failure" in s?null:s.closed?0:s.hwm-s.size
 }
 #attached(){
  if(!this.#stream)throw new TypeError("Writer has been released");
  return this.#stream
 }
 async write(v){return this.#attached().write(v)}
 async close(){return this.#attached().close()}
 async abort(e){return this.#attached().abort(e)}
 releaseLock(){
  const s=this.#stream;if(!s)return;
  if(s.closed||"failure" in s)this.#completion=streamCompletion();
  this.#completion.reject(new TypeError("Invalid state: Writer has been released"));
  this.#stream=s.completion=undefined
 }
}
const writableStates=new WeakMap();
class WritableState{
 size=0;
 constructor(sink,strategy){
  this.sink=sink;this.strategy=strategy;this.hwm=strategy.highWaterMark??1;
  this.ctrl=new WritableStreamDefaultController(hostToken,this);
  this.pending=Promise.resolve(sink.start?.(this.ctrl)).catch(e=>this.ctrl.error(e))
 }
 run(fn){
  const result=this.pending.then(()=>{
   if("failure" in this)throw this.failure;
   return fn()
  });
  this.pending=result.catch(e=>this.ctrl.error(e));
  return result
 }
 checkWritable(){
  if("failure" in this)throw this.failure;
  if(this.closed||this.closing)throw new TypeError("WritableStream is closed")
 }
 async write(v){
  this.checkWritable();
  const size=this.strategy.size?.(v)??1;this.size+=size;
  try{await this.run(()=>this.sink.write?.(v,this.ctrl))}finally{this.size-=size}
 }
 async close(){
  this.checkWritable();
  this.closing=true;
  await this.run(()=>this.sink.close?.());
  this.closed=true;this.sink=undefined;this.completion?.resolve()
 }
 async abort(e){
  if(this.closed||"failure" in this)return;
  const sink=this.sink;this.ctrl._abort(e);await this.pending;await sink.abort?.(e)
 }
}
class WritableStream{
 constructor(sink={},strategy={}){writableStates.set(this,new WritableState(sink,strategy))}
 get locked(){return !!writableStates.get(this).completion}
 async close(){
  if(this.locked)throw new TypeError("Invalid state: WritableStream is locked");
  return writableStates.get(this).close()
 }
 async abort(reason){
  if(this.locked)throw new TypeError("Invalid state: WritableStream is locked");
  return writableStates.get(this).abort(reason)
 }
 getWriter(){return new WritableStreamDefaultWriter(this)}
}
class TransformStreamDefaultController{
 #ctrl;
 constructor(key,ctrl){checkConstructor(key);this.#ctrl=ctrl}
 get desiredSize(){return this.#ctrl.desiredSize}
 enqueue(v){this.#ctrl.enqueue(v)}
 error(e){this.#ctrl.error(e)}
 terminate(){this.#ctrl.close()}
}
class TransformStream{
 #readable=new ReadableStream();#writable;
 get readable(){return this.#readable}
 get writable(){return this.#writable}
 constructor(t={}){
  const c=new TransformStreamDefaultController(hostToken,readableStates.get(this.#readable).ctrl);
  function fail(e){c.error(e);throw e}
  async function transform(v){
   try{if(t.transform)await t.transform(v,c);else c.enqueue(v)}catch(e){fail(e)}
  }
  this.#writable=new WritableStream({
   start:()=>Promise.resolve(t.start?.(c)).catch(fail),
   write:transform,
   async close(){try{await t.flush?.(c);c.terminate()}catch(e){fail(e)}},
   abort:e=>c.error(e)
  })
 }
}
class TextDecoderStream{
 #decoder;#stream;
 get encoding(){return this.#decoder.encoding}
 get fatal(){return this.#decoder.fatal}
 get ignoreBOM(){return this.#decoder.ignoreBOM}
 get readable(){return this.#stream.readable}
 get writable(){return this.#stream.writable}
 constructor(label,opts){
  const decoder=this.#decoder=new TextDecoder(label,opts);
  this.#stream=new TransformStream({transform(chunk,c){const v=decoder.decode(chunk,{stream:true});if(v)c.enqueue(v)},
   flush(c){const v=decoder.decode();if(v)c.enqueue(v)}})
 }
}
class TextEncoderStream{
 #stream;
 get encoding(){return "utf-8"}
 get readable(){return this.#stream.readable}
 get writable(){return this.#stream.writable}
 constructor(){
  const encoder=new TextEncoder();let tail="";
  this.#stream=new TransformStream({transform(chunk,c){
   let v=tail+String(chunk);tail="";
   if(/[\ud800-\udbff]$/.test(v)){tail=v.slice(-1);v=v.slice(0,-1)}
   if(v)c.enqueue(encoder.encode(v))
  },flush(c){if(tail)c.enqueue(encoder.encode(tail))}})
 }
}
function compressionStream(format,ctor){
 if(!["gzip","deflate","deflate-raw"].includes(format))throw new TypeError("Failed to construct '"+ctor.name+"': 1st argument '"+format+"' is not a valid enum value of type CompressionFormat.");
 const data=[];
 return new TransformStream({transform(chunk){data.push(bytes(chunk).slice())},flush(c){const input=concat(data);data.length=0;c.enqueue(web.compress(format,input,ctor===DecompressionStream))}})
}
class CompressionStream{
 #stream;
 constructor(format){this.#stream=compressionStream(format,CompressionStream)}
 get readable(){return this.#stream.readable}
 get writable(){return this.#stream.writable}
}
class DecompressionStream{
 #stream;
 constructor(format){this.#stream=compressionStream(format,DecompressionStream)}
 get readable(){return this.#stream.readable}
 get writable(){return this.#stream.writable}
}
const streamTypes={ReadableStream,WritableStream,TransformStream,CompressionStream,DecompressionStream,
 CountQueuingStrategy,ByteLengthQueuingStrategy,ReadableStreamDefaultReader,ReadableStreamBYOBReader,ReadableStreamBYOBRequest,
 ReadableStreamDefaultController,ReadableByteStreamController,WritableStreamDefaultWriter,WritableStreamDefaultController,TransformStreamDefaultController};
for(const ctor of Object.values(streamTypes))webClass(ctor);
webMembers(ReadableStream,["from"]);
webMembers(StreamIterator.prototype,["next","return"]);
webMembers(TextEncoderStream.prototype,["encoding","readable","writable"]);
webMembers(TextDecoderStream.prototype,["encoding","fatal","ignoreBOM","readable","writable"]);
webGlobals({...streamTypes,TextEncoderStream,TextDecoderStream});
`
