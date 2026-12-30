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
function streamStrategy(strategy,defaultMark,bytes=false){
 const {size,highWaterMark=defaultMark}=strategy??{};
 if(size!==undefined&&typeof size!=="function")throw new TypeError("Expected a size function");
 if(bytes&&size!==undefined)throw new RangeError("Byte streams cannot specify a size function");
 const mark=+highWaterMark;
 if(!(mark>=0))throw new RangeError("Invalid highWaterMark");
 return {size,highWaterMark:mark}
}
function streamCallbacks(source,names){
 const callbacks={};
 for(const name of names){
  const fn=source[name];
  if(!fn)continue;
  if(typeof fn!=="function")throw new TypeError(name+" must be a function");
  callbacks[name]=Function.prototype.bind.call(fn,source)
 }
 return callbacks
}
function chunkSize(strategy,chunk,ctrl){
 try{
  const size=strategy.size;
  if(size===undefined)return 1;
  const raw=size(chunk),n=Number(raw);
  if(!Number.isFinite(n)||n<0)
   throw Object.assign(new RangeError("The argument 'size' is invalid. Received "+String(raw)),{code:"ERR_INVALID_ARG_VALUE"});
  return n
 }catch(e){ctrl.error(e);throw e}
}
class ReadInto{
 filled=0;
 constructor(view){
  this.type=view.constructor;this.width=view.BYTES_PER_ELEMENT??1;
  this.transfer(view)
 }
 transfer({buffer,byteOffset,byteLength}){
  this.bytes=new Uint8Array(buffer.transfer(),byteOffset,byteLength)
 }
 result(){
  const {buffer,byteOffset}=this.bytes;
  return new this.type(buffer.transfer(),byteOffset,this.filled/this.width)
 }
}
class ReadableStreamBYOBRequest{
 #stream;#view;
 constructor(key,stream,view){
  checkConstructor(key);
  this.#stream=stream;this.#view=view
 }
 get view(){return this.#view}
 _invalidate(){this.#view=this.#stream=null}
 respond(n){
  const s=this.#stream;
  if(!s)throw streamStateError("BYOB request has been invalidated");
  if(!Number.isInteger(n)||n<0||n>this.view.byteLength||s.closed!==(n===0))
   throw Object.assign(new TypeError("The argument 'bytesWritten' is invalid. Received "+n),{code:"ERR_INVALID_ARG_VALUE"});
  const into=s.pullInto;
  into.filled+=n;
  if(s.releasedInto||into.filled<into.width)s.reclaimRequest();
  else{
   s.clearRequest();
   const extra=into.filled%into.width;
   if(extra){
    into.filled-=extra;
    s.queue.push({value:into.bytes.slice(into.filled,into.filled+extra),size:extra});s.size+=extra
   }
  }
  s.drainBytes();s.pull()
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
   if(s.byteStream){
    if(!ArrayBuffer.isView(v)||!v.byteLength)throw streamStateError("chunk ArrayBuffer is zero-length or detached");
    if(s.request||s.releasedInto)s.reclaimRequest();
    const {byteOffset,byteLength}=v;
    const value=new Uint8Array(v.buffer.transfer(),byteOffset,byteLength);
    s.queue.push({value,size:byteLength});s.size+=byteLength;
    s.drainBytes()
   }else if(s.wait.length)s.wait.shift().resolve({value:v,done:false});
   else{
    const size=chunkSize(this.#strategy,v,this);
    s.queue.push({value:v,size});s.size+=size
   }
   s.pull()
  }
  close(){
   const s=this.#stream;
   if(s.closed)throw new TypeError("Invalid state: Controller is already closed");
   if(s.pullInto?.filled){
    const error=streamStateError("Partial read");this.error(error);throw error
   }
   s.closed=true;
   if(!s.wait[0]?.into)for(const p of s.wait.splice(0))p.resolve({done:true,value:undefined});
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
 configurable:true,enumerable:true,get(){
  const s=byteControllers.get(this),into=s.pullInto;
  if(!into)return null;
  return s.request??=new ReadableStreamBYOBRequest(hostToken,s,into.bytes.subarray(into.filled))
 }
});
const readableStates=new WeakMap();
function streamStateError(message){
 return Object.assign(new TypeError("Invalid state: "+message),{code:"ERR_INVALID_STATE"})
}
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
   if(byob&&!ArrayBuffer.isView(view))throw Object.assign(new TypeError('The "view" argument must be an instance of Buffer, TypedArray, or DataView. Received '+String(view)),{code:"ERR_INVALID_ARG_TYPE"});
   if(byob&&!view.byteLength)throw streamStateError("View or Viewed ArrayBuffer is zero-length or detached");
   if(!s)throw streamStateError("The reader is not attached to a stream");
   s.disturbed=true;
   if("failure" in s)throw s.failure;
   if(byob){
    const into=new ReadInto(view);
    return new Promise((resolve,reject)=>{
     s.wait.push({resolve,reject,into});s.drainBytes();s.pull()
    })
   }
   if(s.queue.length){
    const {value,size}=s.queue.shift();s.size-=size;s.pull();
    if(s.closed&&!s.queue.length)s.finish();
    return {value,done:false}
   }
   if(s.closed)return {value:undefined,done:true};
   return new Promise((resolve,reject)=>{s.wait.push({resolve,reject});s.pull()})
  }
  async cancel(reason){
   if(!this.#stream)throw streamStateError("The reader is not attached to a stream");
   return this.#stream.cancel(reason)
  }
  releaseLock(){
   const s=this.#stream;if(!s)return;
   const error=streamStateError("Releasing reader");
   // The source can still respond to the first pull after the reader releases it.
   s.releasedInto??=s.wait[0]?.into;
   for(const p of s.wait.splice(0))p.reject(error);
   if(s.closed&&!s.queue.length)this.#completion=streamCompletion();
   this.#completion.reject(streamStateError("Reader released"));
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
  this.#pending=next;
  const clear=()=>{if(this.#pending===next)this.#pending=undefined};
  next.then(clear,clear);return next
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
  const type=source.type;
  if(type!==undefined&&type!=="bytes")throw new TypeError("Invalid readable stream type");
  this.src=streamCallbacks(source,["start","pull","cancel"]);
  const bytes=type==="bytes",Controller=bytes?ReadableByteStreamController:ReadableStreamDefaultController;
  strategy=streamStrategy(strategy,bytes?0:1,bytes);
  this.ctrl=new Controller(hostToken,this,strategy.highWaterMark,strategy);
  this.byteStream=Controller===ReadableByteStreamController;
  if(this.byteStream)byteControllers.set(this.ctrl,this);
  Promise.resolve(this.src.start?.(this.ctrl)).then(()=>{this.started=true;this.pull()},e=>this.ctrl.error(e))
 }
 finish(){this.src=undefined;this.completion?.resolve()}
 get pullInto(){return this.releasedInto??this.wait[0]?.into}
 clearRequest(){
  this.request?._invalidate();this.request=null;this.releasedInto=undefined
 }
 reclaimRequest(){
  const into=this.pullInto;
  into.transfer(into.bytes);
  if(this.releasedInto&&into.filled){
   this.queue.push({value:into.bytes.slice(0,into.filled),size:into.filled});this.size+=into.filled
  }
  this.clearRequest()
 }
 drainBytes(){
  while(this.wait.length){
   const {into,resolve}=this.wait[0];
   if(!into){
    if(!this.queue.length)break;
    const {size,value}=this.queue.shift();this.size-=size;
    this.wait.shift();resolve({value,done:false});continue
   }
   const available=Math.min(into.bytes.length,into.filled+this.size);
   if(this.closed&&available>0&&available<into.width){
    this.ctrl.error(streamStateError("ReadableStream closed"));return
   }
   // Leave incomplete elements in the queue once a view can be returned.
   const end=available<into.width?available:available-available%into.width;
   while(into.filled<end){
    const part=this.queue[0],n=Math.min(end-into.filled,part.size);
    into.bytes.set(part.value.subarray(0,n),into.filled);into.filled+=n;
    this.size-=n;part.size-=n;
    if(part.size)part.value=part.value.subarray(n);else this.queue.shift()
   }
   if(into.filled<into.width&&!this.closed)break;
   this.wait.shift();this.clearRequest();
   resolve({value:into.result(),done:!into.filled})
  }
  if(this.closed&&!this.queue.length)this.finish()
 }
 hasDemand(){return !this.closed&&(this.wait.length>0||this.ctrl.desiredSize>0)}
 pull(){
  if(!this.started||!this.hasDemand()||!this.src.pull)return;
  if(this.pulling){this.pullAgain=true;return}
  this.pulling=true;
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
  const source=this,byteStream=readableStates.get(this).byteStream;
  const ctrl=[],reasons=[],cancelled=[false,false],done=Promise.withResolvers();
  let reader,reading;
  function setReader(options){
   const current=reader=source.getReader(options);
   current.closed.catch(e=>{
    if(reader!==current)return;
    ctrl.forEach(c=>c.error(e));done.resolve()
   })
  }
  setReader();
  function pull(controller){
   if(reading)return reading;
   const view=controller.byobRequest?.view;
   if(!!view!==(reader instanceof ReadableStreamBYOBReader)){
    reader.releaseLock();setReader(view?{mode:"byob"}:undefined)
   }
   reading=reader.read(view&&new Uint8Array(view.byteLength)).then(({value,done:closed})=>{
    reading=null;
    if(closed){
     ctrl.forEach((c,i)=>{
      if(cancelled[i])return;
      try{c.close()}catch(e){
       // Keep a partial BYOB element's failure local to its branch.
       if(byteControllers.get(c)?.failure!==e)throw e;
       return
      }
      c.byobRequest?.respond(0)
     });
     done.resolve();return
    }
    const second=byteStream&&!cancelled[0]&&!cancelled[1]?value.slice():value;
    if(!cancelled[0])ctrl[0].enqueue(value);
    if(!cancelled[1])ctrl[1].enqueue(second)
   });
   return reading
  }
  return [0,1].map(i=>new ReadableStream({
   type:byteStream?"bytes":undefined,start(c){ctrl[i]=c},pull,cancel(reason){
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
  if(this.locked||dest.writer)throw new TypeError("Stream is locked");
  const reader=new ReadableStreamDefaultReader(this),writer=new WritableStreamDefaultWriter(w);
  const result=Promise.withResolvers(),drained=Promise.withResolvers();
  let stopping=false,transferring=false;
  function stop(action){
   if(stopping)return;
   stopping=true;
   result.resolve(action())
  }
  const cancel=e=>{if(!preventCancel)return reader.cancel(e)};
  const abort=e=>{if(!preventAbort)return writer.abort(e)};
  const onAbort=()=>stop(async()=>{
   const e=signal.reason;
   if(transferring){
    // Withdraw the pipe's sole pending read before a later enqueue can satisfy it.
    // Once dequeued, the chunk belongs to the pump through the end of its write.
    const pending=readableStates.get(this).wait.shift();
    if(pending)pending.reject(e);
    else await drained.promise
   }
   await Promise.all([abort(e),cancel(e)]);throw e
  });
  const onError=e=>stop(async()=>{await cancel(e);throw e});
  async function pump(){
   while(!stopping){
    let chunk;
    try{
     if(writer.desiredSize<=0){
      await Promise.race([writer.ready,reader.closed]);
      if(stopping)return
     }
     transferring=true;
     chunk=await reader.read()
    }catch(e){
     if("failure" in dest)onError(e);
     else stop(async()=>{await abort(e);throw e});
     return
    }
    if(chunk.done){stop(()=>preventClose?undefined:writer.close());return}
    try{await writer.write(chunk.value)}catch(e){onError(e);return}
    transferring=false
   }
  }
  if(signal?.aborted)onAbort();
  else if("failure" in dest)onError(dest.failure);
  else if(dest.closed||dest.closing)onError(new TypeError("WritableStream is closed"));
  else{
   signal?.addEventListener("abort",onAbort);
   writer.closed.catch(onError);
   pump().then(drained.resolve)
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
  s.failure=e;s.sink=undefined;s.writer?.error(e)
 }
 _abort(reason){this.#abort.abort(reason);this.error(reason)}
}
class WriterPromises{
 closed=streamCompletion();ready=streamCompletion();blocked=true;
 update(blocked){
  if(blocked===this.blocked)return;
  this.blocked=blocked;
  if(blocked)this.ready=streamCompletion();else this.ready.resolve()
 }
 error(e){
  if(!this.blocked)this.ready=streamCompletion();
  this.ready.reject(e);this.closed.reject(e)
 }
}
class WritableStreamDefaultWriter{
 #stream;#promises=new WriterPromises();
 constructor(stream){
  const s=writableStates.get(stream);
  if(!s)throw new TypeError("Expected a WritableStream");
  if(s.writer)throw new TypeError("Invalid state: WritableStream is locked");
  this.#stream=s;s.writer=this.#promises;
  if("failure" in s)s.writer.error(s.failure);
  else{
   s.updateReady();
   if(s.closed)s.writer.closed.resolve()
  }
 }
 get closed(){return this.#promises.closed.promise}
 get ready(){return this.#promises.ready.promise}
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
  if(s.closed||"failure" in s)this.#promises=new WriterPromises();
  this.#promises.error(new TypeError("Invalid state: Writer has been released"));
  this.#stream=s.writer=undefined
 }
}
const writableStates=new WeakMap();
class WritableState{
 size=0;
 constructor(sink,strategy){
  if(sink.type!==undefined)throw new RangeError("Invalid writable stream type");
  this.sink=streamCallbacks(sink,["start","write","close","abort"]);
  this.strategy=streamStrategy(strategy,1);this.hwm=this.strategy.highWaterMark;
  this.ctrl=new WritableStreamDefaultController(hostToken,this);
  this.pending=Promise.resolve(this.sink.start?.(this.ctrl)).catch(e=>this.ctrl.error(e))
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
 updateReady(){
  if(!("failure" in this))this.writer?.update(!this.closing&&this.size>=this.hwm)
 }
 async write(v){
  this.checkWritable();
  const size=chunkSize(this.strategy,v,this.ctrl);
  this.size+=size;this.updateReady();
  try{await this.run(()=>this.sink.write?.(v,this.ctrl))}
  finally{this.size-=size;this.updateReady()}
 }
 async close(){
  this.checkWritable();
  this.closing=true;this.updateReady();
  await this.run(()=>this.sink.close?.());
  this.closed=true;this.sink=undefined;this.writer?.closed.resolve()
 }
 async abort(e){
  if(this.closed||"failure" in this)return;
  const sink=this.sink;this.ctrl._abort(e);await this.pending;await sink.abort?.(e)
 }
}
class WritableStream{
 constructor(sink={},strategy={}){writableStates.set(this,new WritableState(sink,strategy))}
 get locked(){return !!writableStates.get(this).writer}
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
 #ctrl;#failWritable;
 constructor(key,ctrl,failWritable){checkConstructor(key);this.#ctrl=ctrl;this.#failWritable=failWritable}
 get desiredSize(){return this.#ctrl.desiredSize}
 enqueue(v){this.#ctrl.enqueue(v)}
 error(e){this.#ctrl.error(e);this.#failWritable(e)}
 terminate(){
  this.#ctrl.close();
  this.#failWritable(streamStateError("TransformStream has been terminated"))
 }
}
class TransformStream{
 #readable;#writable;
 get readable(){return this.#readable}
 get writable(){return this.#writable}
 constructor(t={},writableStrategy,readableStrategy){
  if(t.readableType!==undefined||t.writableType!==undefined)throw new RangeError("Invalid transformer type");
  t=streamCallbacks(t,["start","transform","flush","cancel"]);
  let writable,blocked,finishing;
  // Both endpoints share one transformer cleanup, including concurrent shutdown.
  function finish(action){return finishing??=action()}
  function failWritable(e){
   writable.error(e);blocked?.reject(e)
  }
  this.#readable=new ReadableStream({
   pull(){blocked?.resolve()},
   cancel:e=>finish(async()=>{
    try{await t.cancel?.(e)}catch(error){failWritable(error);throw error}
    failWritable(e)
   })
  },{highWaterMark:readableStrategy?.highWaterMark??0,size:readableStrategy?.size});
  const readable=readableStates.get(this.#readable);
  const c=new TransformStreamDefaultController(hostToken,readable.ctrl,failWritable);
  function fail(e){c.error(e);throw e}
  this.#writable=new WritableStream({
   start(ctrl){writable=ctrl;return Promise.resolve(t.start?.(c)).catch(fail)},
   write:async v=>{
    if(!readable.hasDemand()){
     blocked=Promise.withResolvers();
     try{await blocked.promise}finally{blocked=undefined}
     // A read can unblock this write just before cancellation starts.
     if(finishing)await finishing;
     const state=writableStates.get(this.#writable);
     if("failure" in state)throw state.failure
    }
    try{if(t.transform)await t.transform(v,c);else c.enqueue(v)}catch(e){fail(e)}
   },
   close:()=>finish(async()=>{
    try{await t.flush?.(c)}catch(e){fail(e)}
    if("failure" in readable)throw readable.failure;
    if(!readable.closed)readable.ctrl.close()
   }),
   abort:e=>finish(async()=>{
    try{await t.cancel?.(e)}catch(error){fail(error)}
    readable.ctrl.error(e)
   })
  },writableStrategy??{})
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
 const highWaterMark=65536;
 let codec,output,input,blocked,draining;
 function fail(e){
  codec?.();codec=undefined;
  blocked?.reject(e);output.error(e);input.error(e)
 }
 const readable=new ReadableStream({
  start(c){output=c},
  pull(){blocked?.resolve()},
  cancel:fail
 },new ByteLengthQueuingStrategy({highWaterMark}));
 async function pump(data){
  const state=writableStates.get(writable);
  if("failure" in state)throw state.failure;
  try{
   codec??=web.compress(format,ctor===DecompressionStream);
   let offset=0;
   do{
    const part=data?.subarray(offset,offset+highWaterMark)??null;
    offset+=part?.length??0;
    for(let out=codec(part);out;out=codec(undefined)){
     if(out.code){
      codec=undefined;
      // Let pending reads consume complete chunks before error() clears the queue.
      if(output.desiredSize<highWaterMark)await new Promise(resolve=>ticks.push(resolve));
      const e=Object.assign(new TypeError(out.message),{code:out.code});
      if(out.cause)e.cause=Object.assign(out.cause,{code:out.code});
      throw e
     }
     if(output.desiredSize<=0){
      blocked=Promise.withResolvers();
      try{await blocked.promise}finally{blocked=undefined}
      if("failure" in state)throw state.failure
     }
     output.enqueue(out)
    }
   }while(data&&offset<data.length);
   if(!data){codec=undefined;output.close()}
  }catch(e){fail(e);throw e}
 }
 const writable=new WritableStream({
  start(c){
   input=c;
   c.signal.addEventListener("abort",()=>fail(c.signal.reason),{once:true})
  },
  async write(chunk){
   if(draining)await draining;
   let data;
   try{
    if(chunk===null)throw Object.assign(new TypeError("May not write null values to stream"),{code:"ERR_STREAM_NULL_VALUES"});
    if(typeof chunk!=="string"&&!ArrayBuffer.isView(chunk)&&!(chunk instanceof ArrayBuffer))
     throw Object.assign(new TypeError("Invalid compression stream chunk"),{code:"ERR_INVALID_ARG_TYPE"});
    data=bytes(chunk)
   }catch(e){fail(e);throw e}
   // A small write is accepted while the codec waits for readable capacity.
   draining=pump(data);
   if(data.length>=highWaterMark)return draining;
   draining.catch(()=>{})
  },
  async close(){
   if(draining)await draining;
   await pump(null)
  }
 },{highWaterMark,size:v=>ArrayBuffer.isView(v)||v instanceof ArrayBuffer?v.byteLength:1});
 return {readable,writable}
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
