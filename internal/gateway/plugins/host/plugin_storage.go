package host

import (
	"context"
	"errors"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func pluginStorageBindings(s plugins.PluginStorage) *jsonx.Object {
	return object("id", s.PluginID,
		"maxKey", shared.PluginStorageMaxKeyLength, "maxBytes", shared.PluginKVMaxValueBytes,
		"defaultLimit", shared.PluginStorageDefaultListLimit, "maxLimit", shared.PluginStorageMaxListLimit,
		"active", callback(func(context.Context, []any) (any, error) { return s.Active(), nil }),
		"open", callback(func(context.Context, []any) (any, error) {
			db := s.DB.PluginStorage.ForPlugin(s.PluginID)
			// Run SQLite calls in JS invocation order. Blob I/O stays asynchronous.
			sql := func(method any) callback { return callback(repoMethod(method)) }
			if s.Kind == "kv" {
				return object("get", sql(db.KVGet), "set", sql(db.KVSet),
					"setIfAbsent", sql(db.KVSetIfAbsent), "compareAndSet", sql(db.KVCompareAndSet),
					"increment", pluginIncrement(db), "delete", sql(db.KVDelete), "list", sql(db.KVList)), nil
			}
			return object("get", sql(db.FileGet), "put", sql(db.FilePut), "list", sql(db.FileList),
				"delete", sql(db.FileDelete), "blobs", storage(s.Files)), nil
		}))
}

func pluginIncrement(db *repo.ScopedPluginStorage) callback {
	increment := repoMethod(db.KVIncrement)
	return func(ctx context.Context, args []any) (any, error) {
		value, err := increment(ctx, args)
		if errors.Is(err, repo.ErrPluginKVNotNumeric) || errors.Is(err, repo.ErrPluginKVOverflow) {
			return nil, jsonx.TypeErrorf(`KV entry "%s" cannot be incremented because its current value is not a finite number or overflowed`, args[0])
		}
		return value, err
	}
}

const pluginStorageSource = `
function pluginStorage(kind,bindings){
 let store;
 function open(){return store??=bindings.open()}
 function gate(){
  if(!bindings.active()){
   const surface="ctx."+kind;
   throw Error('Plugin "'+bindings.id+'" cannot invoke '+surface+' during setup(ctx) or dry-run preflight; capture '+surface+' in setup(ctx) and call it inside runtime handlers instead.')
  }
 }
 function checkKey(key,label="Plugin storage key",prefix=false){
  if(typeof key!=="string")throw new TypeError(label+" must be a string");
  if(!prefix&&!key.length)throw new RangeError(label+" must not be empty");
  const nul=key.includes("\0");
  if(key.length>bindings.maxKey&&!(prefix&&nul))throw new RangeError(label+" exceeds maximum length of "+bindings.maxKey+" characters");
  if(nul)throw new RangeError(label+" must not contain NUL characters");
  return key.toWellFormed()
 }
 function optionsObject(value,label){
  if(value===undefined)return {};
  if(!value||typeof value!=="object"||Array.isArray(value))throw new TypeError(label+" must be an object");
  return value
 }
 function listOptions(options){
  const o=optionsObject(options,"Plugin storage list options");
  let {prefix,cursor,limit=bindings.defaultLimit}=o;
  if(prefix!==undefined)prefix=checkKey(prefix,"Plugin storage list prefix",true);
  if(cursor!==undefined)cursor=checkKey(cursor,"Plugin storage list cursor");
  if(typeof limit!=="number")throw new TypeError("Plugin storage list limit must be a positive integer");
  if(!Number.isSafeInteger(limit)||limit<1||limit>bindings.maxLimit)throw new RangeError("Plugin storage list limit must be an integer between 1 and "+bindings.maxLimit);
  return {prefix,cursor,limit}
 }
 function positive(n,message){
  if(typeof n!=="number")throw new TypeError(message);
  if(!Number.isSafeInteger(n)||n<1)throw new RangeError(message)
 }
 function expiry(ttl,now){
  if(ttl===undefined)return null;
  const message="Plugin storage ttlMs must be a finite positive integer";
  positive(ttl,message);
  if(!Number.isSafeInteger(now+ttl))throw new RangeError(message);
  return now+ttl
 }
 function incrementTTL(options,now){
  const {ttlMs,ttlMode}=optionsObject(options,"Plugin KV increment options");
  if(ttlMs===undefined){
   if(ttlMode!==undefined)throw new TypeError("Plugin KV increment ttlMode requires ttlMs");
   return null
  }
  if(ttlMode!==undefined&&ttlMode!=="reset"&&ttlMode!=="create-only")throw new TypeError('Plugin KV increment ttlMode must be "reset" or "create-only"');
  return {expiresAt:expiry(ttlMs,now),mode:ttlMode??"reset"}
 }
 function serialize(value){
  if(typeof value==="number"&&!Number.isFinite(value))throw new RangeError("Plugin KV numeric value must be finite");
  const json=JSON.stringify(value);
  if(json===undefined)throw new TypeError("Plugin KV value must be JSON-serializable");
  // UTF-8 needs at most three bytes per UTF-16 code unit.
  if(json.length>bindings.maxBytes||json.length>bindings.maxBytes/3&&web.encode(json).byteLength>bindings.maxBytes)
   throw new RangeError("Plugin KV serialized value exceeds maximum size of "+bindings.maxBytes+" UTF-8 bytes");
  return json
 }
 function entry({key,valueJson,version,expiresAt,updatedAt}){
  try{return {key,value:JSON.parse(valueJson),version,expiresAt,updatedAt}}
  catch(cause){throw Error('Stored plugin KV entry is malformed JSON for plugin "'+bindings.id+'" key "'+key+'"',{cause})}
 }
 function metadata({key,contentType,sizeBytes,expiresAt,updatedAt}){
  return {key,contentType,sizeBytes,expiresAt,updatedAt}
 }
 function conditional({ok,version}){return ok?{ok,version}:{ok}}
 async function list(options){
  gate();
  const query=listOptions(options);
  const {items,nextCursor}=await open().list(query,Date.now());
  return {items:(items??[]).map(kind==="kv"?entry:metadata),nextCursor}
 }
 async function write(method,key,value,options,version){
  gate();
  key=checkKey(key);
  const cas=method==="compareAndSet";
  if(cas)positive(version,"Plugin KV expectedVersion must be a positive integer");
  const json=serialize(value);
  const {ttlMs}=optionsObject(options,cas?"Plugin KV compareAndSet options":"Plugin storage options");
  const now=Date.now(),expiresAt=cas&&ttlMs==null?ttlMs:expiry(ttlMs,now);
  if(cas)return conditional(await open().compareAndSet(key,version,json,{set:expiresAt!==undefined,value:expiresAt},now));
  const result=await open()[method](key,json,expiresAt,now);
  return method==="set"?result:conditional(result)
 }
 if(kind==="kv")return {
  async get(key){
   gate();key=checkKey(key);
   const row=await open().get(key,Date.now());
   return row&&entry(row)
  },
  async set(key,value,options){return write("set",key,value,options)},
  async setIfAbsent(key,value,options){return write("setIfAbsent",key,value,options)},
  async compareAndSet(key,expectedVersion,value,options){return write("compareAndSet",key,value,options,expectedVersion)},
  async increment(key,delta=1,options){
   gate();key=checkKey(key);
   if(!Number.isFinite(delta))throw new (typeof delta==="number"?RangeError:TypeError)("Plugin KV increment delta must be a finite number");
   const now=Date.now(),ttl=incrementTTL(options,now);
   return open().increment(key,delta,ttl,now)
  },
  async delete(key){gate();key=checkKey(key);return open().delete(key,Date.now())},
  list
 };
 function readRange(options){
  const {range}=optionsObject(options,"Plugin file read options");
  if(range===undefined)return;
  const {offset,length}=optionsObject(range,"Plugin file read range");
  if(typeof offset!=="number"||typeof length!=="number")throw new TypeError("Plugin file read range offset and length must be numbers");
  return validateFileStoreByteRange({offset,length})
 }
 async function upload(blobs,storageKey,body){
  const reader=body.getReader();
  let size=0;
  try{
   await blobs.putStream(storageKey,async()=>{
    const {value,done}=await reader.read();
    if(done)return null;
    if(!(value instanceof Uint8Array))throw new TypeError("Plugin file storage stream must yield Uint8Array chunks");
    size+=value.byteLength;
    return value
   });
   return size
  }catch(e){await reader.cancel(e).catch(()=>{});throw e}
  finally{reader.releaseLock()}
 }
 async function put(key,data,options,stream){
  gate();key=checkKey(key);
  const text=typeof data==="string";
  if(stream){
   if(!(data instanceof ReadableStream))throw new TypeError("Plugin file storage body must be a ReadableStream")
  }else if(!text&&!(data instanceof Uint8Array))throw new TypeError("Plugin file storage data must be a Uint8Array or string");
  const opts=optionsObject(options,"Plugin file put options");
  let {contentType=text?"text/plain; charset=utf-8":"application/octet-stream"}=opts;
  if(typeof contentType!=="string"||!contentType.trim())throw new TypeError("Plugin file storage contentType must be a non-empty string");
  contentType=contentType.trim();
  const {ttlMs}=opts;
  expiry(ttlMs,Date.now());
  const storageKey="plugins-data/"+bindings.id+"/"+crypto.randomUUID();
  const db=open(),blobs=db.blobs;
  try{
   let sizeBytes;
   if(stream)sizeBytes=await upload(blobs,storageKey,data);
   else{
    const bytes=text?web.encode(data):data;
    sizeBytes=bytes.byteLength;
    await blobs.put(storageKey,bytes)
   }
   const updatedAt=Date.now(),expiresAt=expiry(ttlMs,updatedAt);
   const row={key,storageKey,contentType,sizeBytes,expiresAt,updatedAt};
   await db.put(row);
   return metadata(row)
  }catch(e){
   try{await blobs.deleteKeys([storageKey])}catch(cleanup){console.error(cleanup)}
   throw e
  }
 }
 async function read(key,options,stream){
  gate();key=checkKey(key);
  const range=readRange(options);
  const row=await open().get(key,Date.now());
  if(!row)return null;
  const get=open().blobs[stream?"getStream":"get"];
  const data=range?await get(row.storageKey,range.offset,range.length):await get(row.storageKey);
  if(data===null)return null;
  if(!stream)return {...metadata(row),data};
  return {...metadata(row),body:await fileBody(data,range?.length)}
 }
 return {
  async get(key,options){return read(key,options,false)},
  async getStream(key,options){return read(key,options,true)},
  async head(key){
   gate();key=checkKey(key);
   const row=await open().get(key,Date.now());
   return row&&metadata(row)
  },
  async put(key,data,options){return put(key,data,options,false)},
  async putStream(key,body,options){return put(key,body,options,true)},
  async delete(key){
   gate();key=checkKey(key);
   const {deleted,storageKey}=await open().delete(key,Date.now());
   if(storageKey!==null)await open().blobs.deleteKeys([storageKey]);
   return deleted
  },
  list
 }
}
`
