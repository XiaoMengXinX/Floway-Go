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
function chunkSize({size},chunk){
 if(size===undefined)return 1;
 const raw=size(chunk),n=Number(raw);
 if(!Number.isFinite(n)||n<0)
  throw Object.assign(new RangeError("The argument 'size' is invalid. Received "+String(raw)),{code:"ERR_INVALID_ARG_VALUE"});
 return n
}
function invalidStreamProperty(name,value,reason="is invalid"){
 const received=Object.is(value,-0)?"-0":String(value);
 return Object.assign(new TypeError("The property '"+name+"' "+reason+". Received "+received),{code:"ERR_INVALID_ARG_VALUE"})
}
function readMinimum(view,options){
 if(!ArrayBuffer.isView(view))throw nodeArgument("view","an instance of Buffer, TypedArray, or DataView",view);
 if(options!=null&&typeof options!=="object"&&typeof options!=="function")throw nodeArgument("options","of type object",options);
 if(!view.byteLength)throw streamStateError("View or Viewed ArrayBuffer is zero-length or detached");
 const min=options?.min??1;
 if(typeof min!=="number"){
  const error=nodeArgument("options.min","of type number",min);
  error.message=error.message.replace(" argument "," property ");throw error
 }
 if(!Number.isInteger(min))throw invalidStreamProperty("options.min",min,"must be an integer");
 if(min<=0)throw invalidStreamProperty("options.min",min,"must be greater than 0");
 const limit=view instanceof DataView?"byteLength":"length";
 if(min>view[limit])throw nodeRange("options.min","<= view."+limit,min);
 return min
}
class ReadInto{
 filled=0;
 constructor(view,min=1){
  this.auto=typeof view==="number";
  if(this.auto)view=new Uint8Array(view);
  this.type=view.constructor;this.width=view.BYTES_PER_ELEMENT??1;
  this.minimum=min*this.width;
  this.offset=view.byteOffset;this.capacity=view.byteLength;this.bufferSize=view.buffer.byteLength;
  if(this.auto)this.bytes=view;else this.transfer(view)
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
  if(!s)throw streamStateError("This BYOB request has been invalidated");
  if(!this.view.buffer.byteLength)throw streamStateError("Viewed ArrayBuffer is detached");
  if(!Number.isInteger(n)||n<0||n>this.view.byteLength||s.closed!==(n===0)){
   const ErrorType=!s.closed&&n>this.view.byteLength?RangeError:TypeError;
   throw Object.assign(new ErrorType("The argument 'bytesWritten' is invalid. Received "+n),{code:"ERR_INVALID_ARG_VALUE"})
  }
  this.#respond(s,n)
 }
 respondWithNewView(view){
  if(!ArrayBuffer.isView(view))throw nodeArgument("view","an instance of Buffer, TypedArray, or DataView",view);
  const s=this.#stream;
  if(!s)throw streamStateError("This BYOB request has been invalidated");
  const {buffer,byteOffset,byteLength}=view,into=s.pullInto;
  if(s.closed!==(byteLength===0))throw streamStateError(s.closed?"View is not zero-length":"View is zero-length");
  // The source may have transferred the original buffer before supplying its replacement.
  if(byteOffset!==into.offset+into.filled||buffer.byteLength!==into.bufferSize||into.filled+byteLength>into.capacity){
   // Node truncates the inspected argument after 128 characters.
   let received=view instanceof DataView?"DataView { byteLength: "+byteLength+", byteOffset: "+byteOffset+" }":
    view.constructor.name+"("+view.length+") [ "+view.subarray(0,128).join(", ")+" ]";
   if(received.length>128)received=received.slice(0,128)+"...";
   throw Object.assign(new RangeError("The argument 'view' is invalid. Received "+received),{code:"ERR_INVALID_ARG_VALUE"})
  }
  into.bytes=new Uint8Array(buffer,into.offset,into.capacity);
  this.#respond(s,byteLength)
 }
 #respond(s,n){
  const into=s.pullInto;
  if(s.closed){
   if(s.releasedInto||s.closedInto)into.transfer(into.bytes);
   s.clearRequest();s.drainBytes();return
  }
  into.filled+=n;
  if(s.releasedInto||into.filled<into.minimum)s.reclaimRequest();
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
  _releaseStrategy(){this.#strategy.size=undefined}
  enqueue(v){
   const s=this.#stream;
   if(s.closed)throw streamStateError("Controller is already closed");
   if(s.byteStream){
    if(!ArrayBuffer.isView(v)||!v.byteLength)throw streamStateError("chunk ArrayBuffer is zero-length or detached");
    const {byteOffset,byteLength}=v;
    const value=new Uint8Array(v.buffer.transfer(),byteOffset,byteLength);
    if(s.request||s.releasedInto){
     if(!s.pullInto.bytes.buffer.byteLength)throw streamStateError("Destination ArrayBuffer is detached");
     s.reclaimRequest()
    }
    s.queue.push({value,size:byteLength});s.size+=byteLength;
    s.drainBytes()
   }else if(s.wait.length)s.wait.shift().resolve({value:v,done:false});
   else{
    let size;
    try{size=chunkSize(this.#strategy,v)}catch(e){this.error(e);throw e}
    if(s.closed&&!s.queue.length)return;
    s.queue.push({value:v,size});s.size+=size
   }
   s.pull()
  }
  close(){
   const s=this.#stream;
   if(s.closed)throw streamStateError("Controller is already closed");
   const into=s.pullInto;
   if(into&&into.filled%into.width){
    const error=streamStateError("Partial read");this.error(error);throw error
   }
   s.closed=true;
   // Default reads finish on close, but the source can still respond(0).
   const pending=s.wait[0]?.into;
   if(!pending||pending.auto){
    s.closedInto=pending;
    for(const p of s.wait.splice(0))p.resolve({done:true,value:undefined})
   }
   if(!s.queue.length)s.finish()
  }
  error(e){
   const s=this.#stream;
   if(s.closed&&!s.queue.length)return;
   s.closed=true;s.failure=e;s.src=undefined;s.queue=[];s.clearRequest();this._releaseStrategy();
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
   if(s.completion)throw streamStateError("ReadableStream is locked");
   if(byob&&!(s.ctrl instanceof ReadableByteStreamController))throw new TypeError("Expected a byte stream");
   this.#stream=s;s.completion=this.#completion;
   if("failure" in s)s.completion.reject(s.failure);
   else if(s.closed&&!s.queue.length)s.completion.resolve()
  }
  get closed(){return this.#completion.promise}
  async read(view,options=undefined){
   const s=this.#stream;
   const min=byob&&readMinimum(view,options);
   if(!s)throw streamStateError("The reader is not attached to a stream");
   s.disturbed=true;
   if("failure" in s)throw s.failure;
   if(byob){
    const into=new ReadInto(view,min);
    return new Promise((resolve,reject)=>{
     if(s.wait.push({resolve,reject,into})===1)s.drainBytes();
     s.pull()
    })
   }
   if(s.queue.length){
    const {value,size}=s.queue.shift();s.size-=size;s.pull();
    if(s.closed&&!s.queue.length)s.finish();
    return {value,done:false}
   }
   if(s.closed)return {value:undefined,done:true};
   const into=s.autoAllocateChunkSize&&new ReadInto(s.autoAllocateChunkSize);
   return new Promise((resolve,reject)=>{s.wait.push({resolve,reject,into});s.pull()})
  }
  cancel(reason){
   if(!this.#stream)return Promise.reject(streamStateError("The reader is not attached to a stream"));
   return this.#stream.cancel(reason)
  }
  releaseLock(){
   const s=this.#stream;if(!s)return;
   const error=streamStateError("Releasing reader");
   // The source can still respond to the first pull after the reader releases it.
   s.releasedInto=s.pullInto;s.closedInto=undefined;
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
  if(this.byteStream){
   const size=source.autoAllocateChunkSize;
   if(size===0)throw invalidStreamProperty("source.autoAllocateChunkSize",size);
   if(size!==undefined&&(!Number.isInteger(size)||size<0))
    throw Object.assign(new Error("This is caused by either a bug in Node.js or incorrect usage of Node.js internals.\nPlease open an issue with this stack trace at https://github.com/nodejs/node/issues\n"),{code:"ERR_INTERNAL_ASSERTION"});
   this.autoAllocateChunkSize=size;
   byteControllers.set(this.ctrl,this)
  }
  Promise.resolve(this.src.start?.(this.ctrl)).then(()=>{this.started=true;this.pull()},e=>this.ctrl.error(e))
 }
 finish(){this.src=undefined;this.ctrl._releaseStrategy();this.completion?.resolve()}
 get pullInto(){return this.releasedInto??this.wait[0]?.into??this.closedInto}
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
   // enqueue supplies a whole chunk to a default reader, independent of its allocation.
   if(!into||into.auto&&!into.filled){
    if(!this.queue.length)break;
    const {size,value}=this.queue.shift();this.size-=size;
    this.wait.shift();resolve({value,done:false});continue
   }
   const available=Math.min(into.bytes.length,into.filled+this.size);
   const done=this.closed&&!this.queue.length;
   if(this.closed&&this.queue.length&&available<into.minimum){
    this.ctrl.error(streamStateError("ReadableStream closed"));return
   }
   // Leave incomplete elements in the queue once a view can be returned.
   const end=available<into.minimum?available:available-available%into.width;
   while(into.filled<end){
    const part=this.queue[0],n=Math.min(end-into.filled,part.size);
    into.bytes.set(part.value.subarray(0,n),into.filled);into.filled+=n;
    this.size-=n;part.size-=n;
    if(part.size)part.value=part.value.subarray(n);else this.queue.shift()
   }
   if(into.filled<into.minimum&&!this.closed)break;
   this.wait.shift();this.clearRequest();
   resolve({value:into.result(),done})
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
 cancel(reason){
  const s=readableStates.get(this);
  if(!s)return Promise.reject(Object.assign(new TypeError('Value of "this" must be of type ReadableStream'),{code:"ERR_INVALID_THIS"}));
  if(s.completion)return Promise.reject(streamStateError("ReadableStream is locked"));
  return s.cancel(reason)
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
  if(this.locked)throw streamStateError("The ReadableStream is locked");
  if(dest.writer)throw streamStateError("The WritableStream is locked");
  const reader=new ReadableStreamDefaultReader(this),writer=new WritableStreamDefaultWriter(w);
  const source=readableStates.get(this),result=Promise.withResolvers();
  source.disturbed=true;
  let stopping=false,lastWrite,removeAbortListener;
  function stop(action){
   if(stopping)return;
   stopping=true;
   // Withdraw only an unsatisfied read. A dequeued chunk still belongs to the pipe.
   if(source.wait.length){
    source.releasedInto=source.pullInto;
    source.wait.shift().resolve({done:true})
   }
   result.resolve(action())
  }
  async function drain(){
   // An erroring sink may never settle its in-flight write.
   if("failure" in dest)return;
   // Let an already fulfilled read submit its write. Sink writes run in order.
   await Promise.resolve();
   await lastWrite
  }
  const cancel=e=>{if(!preventCancel&&!("failure" in source))return reader.cancel(e)};
  const abort=e=>{if(!preventAbort)return writer.abort(e)};
  const onAbort=()=>stop(async()=>{
   const e=signal.reason;
   await drain();
   await Promise.all(["failure" in dest?undefined:abort(e),cancel(e)]);throw e
  });
  const onError=e=>stop(async()=>{await cancel(e);throw e});
  const onSourceError=e=>stop(async()=>{await drain();await abort(e);throw e});
  const onClose=()=>stop(async()=>{
   if(dest.closed||dest.closing)return;
   await drain();
   if(preventClose)return;
   await writer.close()
  });
  function write(value){
   lastWrite=writer.write(value);
   // writer.closed carries the stored error after the in-flight operation settles.
   lastWrite.catch(()=>{})
  }
  function pump(){
   while(!stopping){
    if(source.closed&&!source.queue.length){
     if("failure" in source)onSourceError(source.failure);else onClose();
     return
    }
    if(dest.backpressure){writer.ready.then(pump,()=>{});return}
    if(!source.queue.length){
     const read=Promise.withResolvers();
     if(source.autoAllocateChunkSize)read.into=new ReadInto(source.autoAllocateChunkSize);
     source.wait.push(read);
     read.promise.then(({value,done})=>{if(!done){write(value);pump()}},onSourceError);
     source.pull();return
    }
    const {value,size}=source.queue.shift();source.size-=size;
    source.pull();
    if(source.closed&&!source.queue.length)source.finish();
    // A previously fulfilled ready promise can deliver one read while the sink errors.
    const erroring="failure" in dest;
    write(value);
    if(erroring||dest.closed||dest.closing)return;
    // A throwing size algorithm bypasses backpressure. Let writer.closed stop the pipe.
    if("failure" in dest&&!dest.backpressure){Promise.resolve().then(pump);return}
   }
  }
  if(signal?.aborted)onAbort();
  else if("failure" in source)onSourceError(source.failure);
  else if(dest.errored)onError(dest.failure);
  else if(source.closed&&!source.queue.length)onClose();
  else if(dest.closed||dest.closing){
   // Node starts one read before checking whether the destination is closing.
   pump();
   if("failure" in source)onSourceError(source.failure);
   else if(source.closed&&!source.queue.length)onClose();
   else onError(streamStateError("Destination WritableStream is closed"))
  }
  else{
   if(signal)removeAbortListener=listenForAbort(signal,onAbort);
   reader.closed.then(onClose,onSourceError);
   writer.closed.catch(onError);
   pump()
  }
  return result.promise.finally(()=>{
   removeAbortListener?.();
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
  if(this.#stream.closed||"failure" in this.#stream)return;
  this.#stream.strategy.size=undefined;
  this.#stream.error(e)
 }
 _abort(reason){this.#abort.abort(reason)}
}
class WriterPromises{
 closed=streamCompletion();ready=streamCompletion();blocked=true;
 update(blocked){
  if(blocked===this.blocked)return;
  this.blocked=blocked;
  if(blocked)this.ready=streamCompletion();else this.ready.resolve()
 }
 rejectReady(e){
  if(!this.blocked)this.ready=streamCompletion();
  this.ready.reject(e)
 }
}
class WritableStreamDefaultWriter{
 #stream;#promises=new WriterPromises();
 constructor(stream){
  const s=writableStates.get(stream);
  if(!s)throw new TypeError("Expected a WritableStream");
  if(s.writer)throw streamStateError("WritableStream is locked");
  this.#stream=s;s.writer=this.#promises;
  if("failure" in s){
   s.writer.rejectReady(s.failure);
   if(s.errored)s.writer.closed.reject(s.failure)
  }else{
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
  if(!this.#stream)throw streamStateError("Writer is not bound to a WritableStream");
  return this.#stream
 }
 #request(method,value){
  try{return this.#attached()[method](value)}catch(e){return Promise.reject(e)}
 }
 write(v){return this.#request("write",v)}
 close(){return this.#request("close")}
 abort(e){return this.#request("abort",e)}
 releaseLock(){
  const s=this.#stream;if(!s)return;
  const e=streamStateError("Writer has been released");
  if(s.closed||"failure" in s){
   this.#promises.closed.reject(e);this.#promises=new WriterPromises()
  }
  this.#promises.rejectReady(e);this.#promises.closed.reject(e);
  this.#stream=s.writer=undefined
 }
}
const writableStates=new WeakMap();
function callSink(fn,...args){
 try{return Promise.resolve(fn?.(...args))}catch(e){return Promise.reject(e)}
}
class WritableState{
 size=0;queue=[];busy=true;
 constructor(sink,strategy){
  if(sink.type!==undefined)throw new RangeError("Invalid writable stream type");
  this.sink=streamCallbacks(sink,["start","write","close","abort"]);
  this.strategy=streamStrategy(strategy,1);this.hwm=this.strategy.highWaterMark;
  this.ctrl=new WritableStreamDefaultController(hostToken,this);
  Promise.resolve(this.sink.start?.(this.ctrl)).then(()=>this.advance(),e=>{
   this.error(e);this.advance()
  })
 }
 error(e){
  if(this.closed||"failure" in this)return;
  this.failure=e;this.writer?.rejectReady(e);
  // An active start, write or close owns its result until the sink settles.
  if(!this.busy)this.finishError()
 }
 async finishError(){
  this.errored=true;
  const {failure,sink,aborting}=this;
  this.sink=this.aborting=undefined;this.strategy.size=undefined;
  for(const request of this.queue)request.reject(failure);
  this.queue=[];
  if(aborting){
   if(aborting.wasErroring)aborting.reject(failure);
   else{
    try{await callSink(sink.abort,failure);aborting.resolve()}
    catch(e){aborting.reject(e)}
   }
  }
  this.closing?.reject(failure);this.closing=undefined;
  this.writer?.closed.reject(failure)
 }
 advance(){
  if("failure" in this){this.finishError();return}
  const write=this.queue.shift();
  if(!write&&!this.closing){this.busy=false;return}
  this.busy=true;
  if(!write)this.strategy.size=undefined;
  const result=write?callSink(this.sink.write,write.value,this.ctrl):callSink(this.sink.close);
  result.then(()=>{
   if(write){
    write.resolve();this.size-=write.size;this.updateReady();this.advance()
   }else{
    // A successful in-flight close supersedes a pending abort.
    this.closed=true;delete this.failure;this.sink=undefined;
    this.closing.resolve();this.aborting?.resolve();this.writer?.closed.resolve();
    this.closing=this.aborting=undefined
   }
  },e=>{
   if(write)write.reject(e);
   else{
    this.closing.reject(e);this.aborting?.reject(e);
    this.closing=this.aborting=undefined
   }
   this.error(e);this.advance()
  })
 }
 get backpressure(){return this.size>=this.hwm}
 updateReady(){
  if(!("failure" in this))this.writer?.update(!this.closed&&!this.closing&&this.backpressure)
 }
 write(v){
  const writer=this.writer;
  let size;
  try{size=chunkSize(this.strategy,v)}catch(e){this.ctrl.error(e)}
  // size() can release the writer or change the stream state synchronously.
  if(this.writer!==writer)throw streamStateError("Mismatched WritableStreams");
  if(this.errored)throw this.failure;
  if(this.closed||this.closing)throw streamStateError("WritableStream is closed");
  if("failure" in this)throw this.failure;
  const request=Promise.withResolvers();
  request.value=v;request.size=size;this.queue.push(request);
  this.size+=size;this.updateReady();
  if(!this.busy)this.advance();
  return request.promise
 }
 close(){
  if(this.errored)throw this.failure;
  if(this.closing)throw streamStateError("Failure to close WritableStream");
  if(this.closed)throw streamStateError("WritableStream is closed");
  this.closing=Promise.withResolvers();this.updateReady();
  if(!this.busy)this.advance();
  return this.closing.promise
 }
 abort(e){
  if(this.closed||this.errored)return Promise.resolve();
  this.ctrl._abort(e);
  if(this.closed||this.errored)return Promise.resolve();
  if(this.aborting)return this.aborting.promise;
  const request=this.aborting=Promise.withResolvers();
  request.wasErroring="failure" in this;
  if(!request.wasErroring)this.error(e);
  return request.promise
 }
}
class WritableStream{
 constructor(sink={},strategy={}){writableStates.set(this,new WritableState(sink,strategy))}
 get locked(){return !!writableStates.get(this).writer}
 async close(){
  if(this.locked)throw streamStateError("WritableStream is locked");
  return writableStates.get(this).close()
 }
 abort(reason){
  if(this.locked)return Promise.reject(streamStateError("WritableStream is locked"));
  return writableStates.get(this).abort(reason)
 }
 getWriter(){return new WritableStreamDefaultWriter(this)}
}
class TransformStreamDefaultController{
 #readable;#failWritable;
 constructor(key,readable,failWritable){checkConstructor(key);this.#readable=readable;this.#failWritable=failWritable}
 get desiredSize(){return this.#readable.ctrl.desiredSize}
 enqueue(v){
  if(this.#readable.closed)throw streamStateError("Unable to enqueue");
  this.#readable.ctrl.enqueue(v)
 }
 error(e){this.#readable.ctrl.error(e);this.#failWritable(e)}
 terminate(){
  if(!this.#readable.closed)this.#readable.ctrl.close();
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
  function finish(action){
   if(!finishing){
    // Publish the promise before flush or cancel can reenter the other endpoint.
    const {promise,resolve,reject}=Promise.withResolvers();
    finishing=promise;
    action().then(resolve,reject)
   }
   return finishing
  }
  function failWritable(e){
   writable.error(e);blocked?.resolve()
  }
  this.#readable=new ReadableStream({
   pull(){blocked?.resolve()},
   cancel:e=>finish(async()=>{
    // Adopt the cancel result before observing writes unblocked by the controller.
    try{await new Promise(resolve=>resolve(t.cancel?.(e)))}catch(error){failWritable(error);throw error}
    const state=writableStates.get(this.#writable);
    if(state.errored)throw state.failure;
    failWritable(e)
   })
  },{highWaterMark:readableStrategy?.highWaterMark??0,size:readableStrategy?.size});
  const readable=readableStates.get(this.#readable);
  const c=new TransformStreamDefaultController(hostToken,readable,failWritable);
  function fail(e){c.error(e);throw e}
  this.#writable=new WritableStream({
   start(ctrl){
    writable=ctrl;
    // Let WritableState settle start after any synchronous cancellation.
    return Promise.resolve(t.start?.(c)).catch(e=>{readable.ctrl.error(e);throw e})
   },
   write:async v=>{
    if(!readable.hasDemand()){
     blocked=Promise.withResolvers();
     try{await blocked.promise}finally{blocked=undefined}
     // A read can unblock this write just before cancellation starts.
     const state=writableStates.get(this.#writable);
     if(!("failure" in state)&&finishing)await finishing;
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
    if("failure" in readable)throw readable.failure;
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
 if(typeof format==="symbol")throw Object.assign(new TypeError("Failed to construct '"+ctor.name+"': 1st argument is a Symbol and cannot be converted to a string."),{code:"ERR_INVALID_ARG_TYPE"});
 format=String(format);
 if(!["gzip","deflate","deflate-raw","brotli"].includes(format))throw Object.assign(new TypeError("Failed to construct '"+ctor.name+"': 1st argument '"+format+"' is not a valid enum value of type CompressionFormat."),{code:"ERR_INVALID_ARG_VALUE"});
 const highWaterMark=65536;
 let codec,output,input,blocked,draining,stopped;
 function release(e){
  stopped={reason:e};
  codec?.();codec=undefined;
  blocked?.reject(e);output.error(e)
 }
 function abort(){release(input.signal.reason)}
 function fail(e){release(e);input.error(e)}
 const readable=new ReadableStream({
  start(c){output=c},
  pull(){blocked?.resolve()},
  cancel:fail
 },new ByteLengthQueuingStrategy({highWaterMark}));
 async function pump(data){
  if(stopped)throw stopped.reason;
  try{
   codec??=web.compress(format,ctor===DecompressionStream);
   let offset=0;
   do{
    const part=data?.subarray(offset,offset+highWaterMark)??null;
    offset+=part?.length??0;
    for(let out=codec(part);out;out=codec(undefined)){
     if(out instanceof Promise){
      // Only the pending step owns the iterator. Defer stop until it yields.
      const resume=codec;codec=undefined;
      out=await out;
      if(!out?.code&&(data||out))codec=resume;
      if(stopped)throw stopped.reason;
      if(!out)break
     }
     if(out.code){
      codec=undefined;
      // Let pending reads consume complete chunks before error() clears the queue.
      if(output.desiredSize<highWaterMark)await new Promise(resolve=>ticks.push(resolve));
      const e=Object.assign(new TypeError(out.message),{code:out.code});
      if(out.cause)e.cause=Object.assign(out.cause,{code:out.code});
      if(format==="brotli"&&e.cause){
       // BROTLI_DECODER_ERROR_FORMAT_* values run from -1 through -17.
       const names=["EXUBERANT_NIBBLE","RESERVED","EXUBERANT_META_NIBBLE","SIMPLE_HUFFMAN_ALPHABET",
        "SIMPLE_HUFFMAN_SAME","CL_SPACE","HUFFMAN_SPACE","CONTEXT_MAP_REPEAT","BLOCK_LENGTH_1",
        "BLOCK_LENGTH_2","TRANSFORM","DICTIONARY","WINDOW_BITS","PADDING_1","PADDING_2","DISTANCE","BLOCK_SWITCH"];
       e.cause.errno=e.code==="Z_BUF_ERROR"?-5:-1-names.indexOf(e.code.slice("ERR__ERROR_FORMAT_".length))
      }
      throw e
     }
     if(output.desiredSize<=0){
      blocked=Promise.withResolvers();
      try{await blocked.promise}finally{blocked=undefined}
      if(stopped)throw stopped.reason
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
   c.signal.addEventListener("abort",abort,{once:true})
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
   // Once the sink starts closing it owns the flush, even if the writer aborts.
   input.signal.removeEventListener("abort",abort);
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
