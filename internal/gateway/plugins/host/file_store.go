package host

const fileStoreSource = `
function validateFileStoreByteRange(range){
 const {offset}=range;
 if(!Number.isSafeInteger(offset)||offset<0)throw new RangeError("FileStore: invalid byte range offset ("+offset+")");
 const {length}=range;
 if(!Number.isSafeInteger(length)||length<0)throw new RangeError("FileStore: invalid byte range length ("+length+")");
 if(!Number.isSafeInteger(offset+length))throw new RangeError("FileStore: byte range exceeds safe integer bounds ("+offset+"+"+length+")");
 return range
}
function openFileStoreWriteStream(store,fileKey){
 let controller,demand=streamCompletion();
 const readable=new ReadableStream({
  start(c){controller=c},
  pull(){demand.resolve()},
  cancel(reason){demand.reject(reason)}
 },{highWaterMark:0});
 const writer=new WritableStream({
  start(c){c.signal.addEventListener("abort",()=>demand.reject(c.signal.reason))},
  async write(b){await demand.promise;demand=streamCompletion();controller.enqueue(b)},
  close(){controller.close()},
  abort(e){controller.error(e)}
 }).getWriter();
 const upload=store.putStream(fileKey,readable);
 upload.catch(e=>writer.abort(e).catch(()=>{}));
 async function complete(op){
  try{await op} catch(e){await upload;throw e}
 }
 return {fileKey,
  async write(b){if(b.byteLength!==0)await complete(writer.write(b))},
  async finish(){try{await complete(writer.close());await upload}finally{writer.releaseLock()}},
  async abort(reason){
   try{await writer.abort(reason).catch(()=>{});await upload.catch(()=>{})}finally{writer.releaseLock()}
  }
 }
}
class PackFileStore{
 #base;#prefix;#allocate;#writer;#key=null;#size=0;#total=0;#phase="writing";#busy=false;#entries=new Map();#parked;
 constructor({underlying,virtualKeyPrefix,allocatePackFileKey}){
  if(virtualKeyPrefix.length===0)throw Error("PackFileStore: virtualKeyPrefix must be non-empty");
  this.#base=underlying;this.#prefix=virtualKeyPrefix;this.#allocate=allocatePackFileKey
 }
 getPackFileKey(){return this.#key}
 async deleteKeys(keys){
  const other=[];
  for(const key of keys)if(key.startsWith(this.#prefix))this.#entries.delete(key);else other.push(key);
  if(other.length)await this.#base.deleteKeys(other)
 }
 async put(key,b){
  if(!key.startsWith(this.#prefix)){await this.#base.put(key,b);return}
  await this.#put(key,()=>this.#append(b))
 }
 async putStream(key,stream){
  if(!key.startsWith(this.#prefix)){await this.#base.putStream(key,stream);return}
  await this.#put(key,async reader=>{
   for(;;){
    const {done,value}=await reader.read();
    if(done)return;
    if(!(value instanceof Uint8Array))throw new TypeError("PackFileStore: putStream yielded a non-Uint8Array chunk");
    await this.#append(value)
   }
  },stream)
 }
 async #append(b){
  if(!b.byteLength)return;
  await this.#writer.write(b);this.#size+=b.byteLength
 }
 async #put(key,write,stream){
  if(this.#phase!=="writing")throw Error("PackFileStore: cannot write virtual key after "+this.#phase+" ("+key+")");
  if(this.#busy)throw Error("PackFileStore: concurrent writes to pack are not supported ("+key+")");
  if(this.#entries.has(key))throw Error("PackFileStore: duplicate virtual key ("+key+")");
  this.#busy=true;
  let reader;
  try{
   reader=stream?.getReader();
   if(!this.#writer){
    this.#key=await this.#allocate();
    this.#writer=openFileStoreWriteStream(this.#base,this.#key)
   }
   const offset=this.#size;
   await write(reader);
   this.#entries.set(key,{offset,length:this.#size-offset})
  }catch(e){await reader?.cancel(e).catch(()=>{});throw e}
  finally{reader?.releaseLock();this.#busy=false}
 }
 async commit(){
  if(this.#phase!=="writing")throw Error("PackFileStore: cannot commit in phase '"+this.#phase+"'");
  const writer=this.#writer;this.#writer=undefined;
  try{await writer?.finish()}catch(e){this.#phase="closed";throw e}
  this.#total=this.#size;this.#phase="readable";return this.#key
 }
 async close(reason){
  this.#phase="closed";
  const writer=this.#writer,parked=this.#parked;this.#writer=this.#parked=undefined;
  await Promise.all([writer?.abort(reason),this.#cancel(parked,reason)])
 }
 #range(key,range){
  if(this.#phase==="writing")throw Error("PackFileStore: cannot read virtual key before commit() ("+key+")");
  if(range!==undefined)validateFileStoreByteRange(range);
  const entry=this.#entries.get(key);
  if(this.#phase==="closed"||!entry)return null;
  if(!range)return {...entry};
  const skip=Math.min(entry.length,range.offset);
  return {offset:entry.offset+skip,length:Math.min(entry.length-skip,range.length)}
 }
 async get(key,range){
  if(!key.startsWith(this.#prefix))return range===undefined?this.#base.get(key):this.#base.get(key,range);
  const r=this.#range(key,range);
  if(!r)return null;
  return r.length?this.#base.get(this.#key,r):new Uint8Array()
 }
 async #cancel(cursor,reason){
  if(!cursor)return;
  await cursor.reader.cancel(reason).catch(()=>{});
  cursor.reader.releaseLock()
 }
 async #acquire(offset){
  const old=this.#parked;this.#parked=undefined;
  if(old){
   const gap=offset-old.pos;
   if(gap>=0&&gap<=65536)return old;
   await this.#cancel(old)
  }
  if(this.#phase!=="readable")throw Error("PackFileStore: pack closed before reading ("+this.#key+")");
  const stream=offset?await this.#base.getStream(this.#key,{offset,length:this.#total-offset}):await this.#base.getStream(this.#key);
  if(!stream)throw Error("PackFileStore: underlying pack object missing: "+this.#key);
  return {reader:stream.getReader(),pos:offset}
 }
 async #park(cursor){
  if(this.#phase!=="readable"||cursor.pos>=this.#total)return this.#cancel(cursor);
  const old=this.#parked;this.#parked=undefined;
  if(old)await this.#cancel(old);
  this.#parked=cursor
 }
 async getStream(key,range){
  if(!key.startsWith(this.#prefix))return range===undefined?this.#base.getStream(key):this.#base.getStream(key,range);
  const r=this.#range(key,range);
  if(!r)return null;
  if(!r.length)return new ReadableStream({start(c){c.close()}});
  const end=r.offset+r.length;
  let cursor,cancelled=false;
  const cancel=e=>{const active=cursor;cursor=undefined;return this.#cancel(active,e)};
  return new ReadableStream({
   pull:async c=>{
    try{
     cursor??=await this.#acquire(r.offset);
     if(cancelled)return cancel();
     while(!cursor.carry?.length){
      const {done,value}=await cursor.reader.read();
      if(cancelled)return;
      if(done){
       const where=cursor.pos<r.offset?"while skipping":"before expected end";
       cursor.reader.releaseLock();cursor=undefined;
       throw Error("PackFileStore: underlying pack object truncated "+where+" ("+this.#key+")")
      }
      const skip=Math.min(value.length,Math.max(0,r.offset-cursor.pos));
      cursor.pos+=skip;cursor.carry=value.subarray(skip)
     }
     const part=cursor.carry.subarray(0,end-cursor.pos);
     cursor.pos+=part.length;cursor.carry=cursor.carry.subarray(part.length);
     c.enqueue(part);
     if(cursor.pos===end){
      const done=cursor;cursor=undefined;await this.#park(done);if(!cancelled)c.close()
     }
    }catch(e){if(!cancelled){await cancel(e);throw e}}
   },
   cancel:e=>{cancelled=true;return cancel(e)}
  },{highWaterMark:0})
 }
}
Object.assign(PF,{validateFileStoreByteRange,openFileStoreWriteStream,PackFileStore});
`
