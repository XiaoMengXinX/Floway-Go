package host

const bridgeSource = `(native=>{
"use strict";
delete globalThis.__floway;
const parse=JSON.parse,stringify=JSON.stringify;
const values=new WeakMap(),streams=new WeakSet(), refs=new Map(), ids=new WeakMap(), waiting=new Map();
let serial=0;
function hold(v){
 // Registered symbols and other primitives cannot be WeakMap keys.
 const object=v!==null&&(typeof v==="object"||typeof v==="function");
 let id=object&&ids.get(v);
 if(!id){id=++serial;if(object)ids.set(v,id)}
 refs.set(id,v);
 return id;
}
// Error properties stay in JS. Expose attached streams without invoking getters.
function errorStreams(error){
 const found=[],objects=new Set([error]);
 for(const obj of objects)for(const key of Reflect.ownKeys(obj)){
  if(obj===error&&key==="cause")continue;
  const v=Object.getOwnPropertyDescriptor(obj,key)?.value;
  if(streams.has(v))found.push(pack(v));
  else if(v&&typeof v==="object"&&!ArrayBuffer.isView(v))objects.add(v)
 }
 return found
}
function pack(v,seen=new Set(),retain=false,plain=false){
 if(v===undefined)return ["u"];
 if(typeof v==="number"&&(!isFinite(v)||Object.is(v,-0)))return ["n",Object.is(v,-0)?"-0":String(v)];
 if(typeof v==="function")return ["fn",hold(v)];
 if(v===null||typeof v!=="object"&&typeof v!=="symbol")return v;
 if(values.has(v))return ["native",values.get(v)];
 if(v instanceof StageRef)return ["ref",hold(v.value)];
 if(v instanceof CarriedField)return ["carried",pack(v.value,seen),pack(v.items,seen)];
 if(isLazyText(v))return ["lazy",pack(v.chunks,seen)];
 if(secrets.has(v))return ["secret",secrets.get(v)];
 if(JSON.isRawJSON(v))return ["raw",v.rawJSON];
 if(v instanceof Uint8Array)return ["bytes",v.toHex()];
 if(seen.has(v))return ["ref",hold(v)];
 seen.add(v);
 if(v instanceof Error){
  if(v instanceof UpstreamPluginDependencyUnavailableError)return ["upstreamDependency",v.contributionType,v.contributionId,v.message,hold(v)];
  const e=[isFailoverTransportError(v)?"transportError":"err",hold(v),v.name,v.message,v.stack,errorStreams(v)];
  if("cause" in v)e.push(pack(v.cause,seen));
  return e
 }
 if(v instanceof SidecarTaggedValue)return ["tagged",v.tag,pack(v.value,seen)];
 if(v instanceof ZodType)return ["schema",hold(v),v.optionalInput,v.type==="exactOptional"];
 if(Array.isArray(v)){
  const result=["a",...Array.from(v,x=>pack(x,seen,retain,plain))];
  seen.delete(v);
  return result
 }
 if(typeof v==="symbol"||!plain&&Object.getPrototypeOf(v)!==Object.prototype&&Object.getPrototypeOf(v)!==null)return ["ref",hold(v)];
 const result=["o",retain||ids.has(v)?hold(v):0];
 for(const k of Object.keys(v))result.push(k,pack(v[k],seen,retain,plain));
 seen.delete(v);
 return result
}
// undefined signals that serialization needs the original JS value. Read
// descriptors only: a getter may mutate a sibling later in traversal order.
function packData(v,seen=new Set()){
 if(v===null||typeof v==="string"||typeof v==="boolean")return v;
 if(typeof v==="number"||v===undefined)return pack(v,seen);
 // Keep root identity for hooks, but carry immutable numeric leaves by token.
 if(seen.size&&isRawNumber(v))return ["raw",v.rawJSON];
 if(typeof v!=="object"||cloneProxies.has(v)||seen.has(v))return;
 const array=Array.isArray(v),proto=Object.getPrototypeOf(v);
 if(array?proto!==Array.prototype:proto!==Object.prototype&&proto!==null)return;
 if(Object.hasOwn(v,lazyBrand)||JSON.isRawJSON(v))return;
 if("toJSON" in v&&!Object.getOwnPropertyDescriptor(v,"toJSON")?.enumerable)return;
 const keys=Object.keys(v),out=array?["a"]:["o",0];
 if(array&&keys.length!==v.length)return;
 seen.add(v);
 for(const k of keys){
  if(array&&k!==String(out.length-1))return;
  const d=Object.getOwnPropertyDescriptor(v,k);
  if(!("value" in d))return;
  const field=packData(d.value,seen);
  if(field===undefined)return;
  if(!array)out.push(k);
  out.push(field)
 }
 seen.delete(v);
 return out
}
function packStored(value,update=false){
 const data=packData(value);
 if(data!==undefined)return value!==null&&typeof value==="object"?["stored",hold(value),data]:data;
 // A hook may add a getter or a non-JSON element to an existing Go array.
 if(update&&Array.isArray(value)){
  // Go visits the existing array by index. Canonicalize it first, then run
  // all toJSON calls in the same turn, starting fresh on each traversal.
  let items;
  const encode=i=>{
   if(i===0||!items)items=storedJSON(value).map((value,k)=>actions.encodeRecord({value},String(k)));
   return items[i]??"null"
  };
  return ["liveArray",hold(value),value.length,pack(encode)]
 }
 const out=["o",hold(value)];
 if(value!==null&&typeof value==="object"&&!cloneProxies.has(value)){
  const proto=Object.getPrototypeOf(value);
  if(proto===Object.prototype||proto===null){
   for(const key of Object.keys(value)){
    const field=Object.getOwnPropertyDescriptor(value,key).value;
    if(typeof field!=="symbol")out.push(key,packRefs([field])[1])
   }
  }
 }
 return ["live",out]
}
// Apply Go edits to the same objects handed to subsequent registration hooks.
function updateData(target,data){
 for(const key of Object.keys(target))if(!Object.hasOwn(data,key))delete target[key];
 for(const key of Object.keys(data)){
  const old=Object.getOwnPropertyDescriptor(target,key),next=data[key];
  if(old&&Object.is(old.value,next))continue;
  if(old?.value&&next&&typeof old.value==="object"&&typeof next==="object"&&Array.isArray(old.value)===Array.isArray(next)){
   const raw=JSON.isRawJSON(old.value),nextRaw=JSON.isRawJSON(next);
   if(raw&&nextRaw&&old.value.rawJSON===next.rawJSON)continue;
   if(!raw&&!nextRaw){updateData(old.value,next);continue}
  }
  Object.defineProperty(target,key,{value:next,writable:true,enumerable:true,configurable:true})
 }
 if(Array.isArray(data)&&target.length!==data.length)target.length=data.length;
}
function thrownJSON(error){
 let packed;
 try{packed=pack(error);return stringify(packed)}
 catch(failure){
  // Keep the original exception when its cause cannot be represented as JSON.
  if(error instanceof Error){
   const e=packed?.[0]==="err"?packed.slice(0,6):["err",hold(error),error.name,error.message,error.stack,[]];
   const cause=Object.getOwnPropertyDescriptor(error,"cause");
   if(cause&&"value" in cause)e.push(["ref",hold(cause.value)]);
   return stringify(e)
  }
  if(failure instanceof TypeError)return stringify(pack(failure));
  return stringify(["ref",hold(error)])
 }
}
function packRefs(args){
 return ["a",...args.map(v=>v!==null&&(typeof v==="object"||typeof v==="function"||typeof v==="bigint")?["ref",hold(v)]:pack(v))]
}
const finalizers=new FinalizationRegistry(id=>native("release",id));
function unpack(a,updates){
 if(!Array.isArray(a))return a;
 switch(a[0]){
 case "pluginStorage":return pluginStorage(a[1],unpack(a[2]));
 case "u":return undefined;
 case "n":return Number(a[1].replace("Inf","Infinity"));
 case "lazy":return createLazyText(unpack(a[1]));
 case "raw":return JSON.rawJSON(a[1]);
 case "bytes":return Uint8Array.fromHex(a[1]);
 case "a":return a.slice(1).map(x=>unpack(x,updates));
 case "o":{
  const o={};for(let i=1;i<a.length;i+=2)Object.defineProperty(o,a[i],{value:unpack(a[i+1],updates),writable:true,enumerable:true,configurable:true});
  return o
 }
 case "tagged":return new SidecarTaggedValue(a[1],unpack(a[2]));
 case "ref":return refs.get(a[1]);
 case "stored":{
  const target=refs.get(a[1]),handle=unpack(a[2]);
  if(a.length>3)updateData(target,unpack(a[3]));
  updates?.push([handle,target]);
  return target
 }
 case "requestRef":{
  const body=unpack(a[1]);requestRefs.add(body);return body
 }
 case "requestBody":return nativeRequestBody(a[1],unpack(a[2]));
 case "services":return gatewayServices(unpack(a[1]),unpack(a[2]));
 case "aggregate":return new AggregateError(unpack(a[2]),a[1],a[3]==null?{}:{cause:unpack(a[3])});
 case "transport":{
  const cause=unpack(a[3]);
  if(a[1]==="HttpTransportError")return new H.HttpTransportError(cause,a[2]);
  const e=new Error(a[2],cause==null?{}:{cause});
  e.name=a[1];e[H.HTTP_TRANSPORT_FAILURE]=true;
  return Object.assign(e,unpack(a[4]))
 }
 case "upstreamDependency":return new UpstreamPluginDependencyUnavailableError(a[1],a[2],a[3]);
 case "error":{const e=new (globalThis[a[1]]??Error)(a[2]);if(e.name!==a[1])e.name=a[1];return e}
 case "ns":return modules[a[1]];
 case "import":return hostImport(a[1]);
 case "freeze":return freeze(unpack(a[1]));
 case "secret":return secret(a[1]);
 case "store":return Object.setPrototypeOf(unpack(a[1]),unpack(a[2]));
 case "map":return new Map(unpack(a[1]));
 case "native":{const v={};values.set(v,a[1]);if(a[2])streams.add(v);finalizers.register(v,a[1]);return v}
 case "fetch":{
  const fetch=unpack(a[1]);
  return makeFetcher(async(...args)=>{
   const result=await fetch(...args);
   if(result.error){result.error.cause=result.cause;throw result.error}
   return result
  })
 }
 case "go":{
  const id=a[1],ref=a[3]==="ref";
  const fn=a[2]?async function(...args){
   return new Promise((resolve,reject)=>{
    const token=++serial;waiting.set(token,[reject,resolve]);
    try{native("async",id,stringify(pack(args)),token)}catch(e){waiting.delete(token);reject(e)}
   })
  }:function(...args){
   const [ok,v]=unpack(parse(native("call",id,stringify(ref?packRefs(args):pack(args,new Set(),fn.retain)))));
   if(!ok)throw v;
   return v
  };
  finalizers.register(fn,id);
  return fn
 }
 }
}
// Strict writes need V8 diagnostics, while Reflect returns the target's boolean result.
const frozenTargets=new WeakMap();
for(const key of ["set","deleteProperty"])Reflect[key]=new Proxy(Reflect[key],{
 apply(fn,self,args){
  const target=frozenTargets.get(args[0]);
  if(target){
   if(key==="set"&&args.length===3)args.push(args[0]);
   args[0]=target
  }
  return Reflect.apply(fn,self,args)
 }
});
function freeze(o){
 const proxy=new Proxy(Object.freeze(o),{
  set(t,k){throw new TypeError(Object.hasOwn(t,k)?"Cannot assign to read only property '"+String(k)+"' of object '#<Object>'":"Cannot add property "+String(k)+", object is not extensible")},
  deleteProperty(t,k){if(Object.hasOwn(t,k))throw new TypeError("Cannot delete property '"+String(k)+"' of #<Object>");return true}
 });
 frozenTargets.set(proxy,o);
 return proxy
}
const imports=new Map();
function hostImport(id){
 if(imports.has(id))return imports.get(id);
 const resolve=unpack(["go",id,false]);
 function lookup(cache,key){
  if(typeof key==="string"&&!Object.hasOwn(cache,key)){
   const value=resolve(key);
   if(value!==undefined)Object.defineProperty(cache,key,{value})
  }
  return cache
 }
 const namespaces=new Proxy({}, {
  getOwnPropertyDescriptor(t,k){return Object.getOwnPropertyDescriptor(lookup(t,k),k)},
  get(t,k){return lookup(t,k)[k]}
 });
 const load=spec=>{
  if(!Object.hasOwn(namespaces,spec)){
   if(typeof spec==="symbol")throw new TypeError("Cannot convert a Symbol value to a string");
   throw new Error('Disallowed host module import: "'+String(spec)+'"')
  }
  return namespaces[spec]
 };
 imports.set(id,load);
 return load
}
function instantiate(side,id,mod,resolve){
 const factory=mod?.default;
 if(typeof factory!=="function")throw new Error('Plugin "'+id+'" '+side+' entry must default-export a factory function');
 const result=factory(resolve);
 if(result===null||typeof result!=="object"||typeof result.setup!=="function")throw new Error('Plugin "'+id+'" '+side+' factory must return an object with a setup(ctx) function');
 return result
}
`

const entrySource = `
function upstreamRecordBase(rt,u){
 const defaults=rt.optionDefaultsForRecord?.(u)??rt.defaultOptions;
 return {
  id:u.id,name:u.name,enabled:u.enabled,usage_refresh_interval_minutes:u.usageRefreshIntervalMinutes,
  sort_order:u.sortOrder,created_at:u.createdAt,updated_at:u.updatedAt,
  option_overrides:{...u.optionOverrides},option_defaults:defaults,
  disabled_public_model_ids:[...u.disabledPublicModelIds],
  proxy_fallback_list:u.proxyFallbackList.map(({id,colos})=>colos===undefined?{id}:{id,colos:[...colos]}),
  model_prefix:u.modelPrefix==null?null:structuredClone(u.modelPrefix),hue:u.hue
 };
}
const actions={
 getModels:async(f,t,record,options)=>{
  options.signal=watchSignal(options.signal);
  const result=await Reflect.apply(f,t,[record,options]),iterator=result?.[Symbol.iterator];
  if(typeof iterator!=="function")throw new TypeError("(intermediate value) is not iterable");
  // Nullish entries fail at publication. Other primitives have no model fields.
  const models=Array.from({[Symbol.iterator]:()=>Reflect.apply(iterator,result,[])},
   m=>m==null||typeof m==="object"&&!Array.isArray(m)?m:{});
  return pack(models,new Set(),false,true)
 },
 modelsError:e=>pack(e instanceof UpstreamModelsUnavailableError?{httpResponse:e.httpResponse,displayResponse:e.displayResponse}:null),
 get:(o,key)=>pack(o[key],new Set(),true),
 snapshot:o=>pack(o,new Set(),true,true),
 repoFields:(o,keys)=>pack(Object.fromEntries(keys.map(k=>[k,o[k]]))),
 validateRoutes:(fn,deps)=>typeof fn(deps)?.fetch==="function",
 hasFetch:v=>typeof v?.fetch==="function",
 route:(app,method,path)=>{
  const r=app.matching(method,path).find(r=>r.method!=="ALL"||!["*","/*"].includes(r.path));
  return r?r.method+" "+r.path:null
 },
 matches:(app,method,path)=>app.matching(method,path).some(r=>r.method!=="ALL"||!["*","/*"].includes(r.path)),
 request:async(app,url,init,env,prefix,variables,watch)=>{
  if(env.bindings?.repo)env.bindings.repo=nativeRepo(env.bindings.repo);
  const controller=new AbortController();
  init.signal=controller.signal;
  let reader;
  const cancel=reason=>{
   if(!reader)return;
   // A tee branch can stay pending until its sibling closes.
   reader.cancel(reason).catch(()=>{});
   reader.releaseLock();
   reader=undefined
  };
  const reason=watch(reason=>{try{controller.abort(reason)}finally{cancel()}});
  if(reason!==undefined)controller.abort(reason);
  const res=await app.fetch(new Request(url,init),env,undefined,prefix,variables);
  const headers=pack([...res.headers]);
  if(init.method!=="HEAD")reader=res.body?.getReader();
  if(init.signal.aborted)cancel();
  const stream={cancel,async read(){
   const item=await reader.read();
   if(item.done){
    reader?.releaseLock();
    reader=undefined
   }else if(item.value===null){
    // The read action reserves null for EOF. Keep a null chunk invalid.
    return {done:false,value:undefined}
   }
   return item
  }};
  return ["o",0,"status",res.status,"headers",headers,"reader",reader?["ref",hold(stream)]:null]
 },
 read:async reader=>{const item=await reader.read();return item.done?null:pack(item.value)},
 cancel:async(reader,reason)=>pack(await reader.cancel(reason)),
 import:async name=>["ref",hold(await import(name))],
 instantiate:(...a)=>["ref",hold(instantiate(...a))],
 setup:async(m,c)=>{
  if(c.registerUpstream)c.registerUpstream.retain=true;
  if(c.registerModelsTransform||c.registerModelsFormatter)actions.bindModels(c);
  if(c.registerControlRoutes)c.registerControlRoutes=bindControlRoutes(c.registerControlRoutes);
  if(c.registerCustomModelMetadata)actions.bindMetadata(c);
  await m.setup(c);
  return ["u"]
 },
 keys:m=>pack(Object.keys(m)),
 blueprint:(f,t,base,kind)=>{
  const r=Reflect.apply(f,t,[base]);
  if(typeof r!=="object"||r===null||r.kind!==kind)throw new Error('serializeBlueprint() must return an object with kind="'+kind+'"');
  return ["u"]
 },
 serializeRecord:(f,t,args)=>{
  if(args[0]===null)args[0]=upstreamRecordBase(t.runtime,args[1]);
  return ["ref",hold({value:Reflect.apply(f,t,args)})]
 },
 serializeExports:async(groups,prior)=>{
  const rows=prior??[];
  // The serializer runs synchronously inside an async kind lease. Resume
  // first at lease completion, then at the next group or final JSON write.
  const serialize=async group=>{
   if(!group)return;
   const [reg,inputs]=group;
   for(const [index,u,manual] of inputs){
    const base=upstreamRecordBase(reg.runtime,u);
    rows.push([index,{value:reg.serializeFull(base,u,manual)}])
   }
  };
  const lease=async group=>{await serialize(group)};
  for(const group of groups)await lease(group);
  if(prior===null)return packRefs(rows.map(([,box])=>box));
  rows.sort((a,b)=>a[0]-b[0]);
  return pack(rows.map(([index,box])=>actions.encodeRecord(box,String(index))))
 },
 encodeExports:(rows,failed)=>pack(rows.map(([box,key],i)=>{
  try{return actions.encodeRecord(box,key)}
  catch(e){failed(i);throw e}
 })),
 dashboard:async(reg,inputs,allowed)=>{
  const ids=new Set(allowed);
  // Each row continues as soon as its projection settles. A later serializer
  // can resolve a promise awaited by an earlier projection.
  const results=await Promise.all(inputs.map(async ({u,includeQuota,full,manual,modelCount})=>{
   if(reg.projectResponse!==undefined&&typeof reg.projectResponse!=="function")
    throw new TypeError("registration.projectResponse is not a function");
   const extra=reg.projectResponse===undefined?undefined:await reg.projectResponse(u,{includeQuota});
   const rt=reg.runtime;
   const base=upstreamRecordBase(rt,u);
   const value=full?reg.serializeFull(base,u,manual):reg.serializeRedacted(base,u,manual);
   const row={...value};
   if(value==null)throw new TypeError("Cannot read properties of "+value+" (reading 'proxy_fallback_list')");
   const entries=value.proxy_fallback_list;
   if(entries==null)throw new TypeError("Cannot read properties of "+entries+" (reading 'filter')");
   const filter=entries.filter;
   if(typeof filter!=="function")throw new TypeError("entries.filter is not a function");
   row.proxy_fallback_list=Reflect.apply(filter,entries,[entry=>{
    if(entry==null)throw new TypeError("Cannot read properties of "+entry+" (reading 'id')");
    return ids.has(entry.id)
   }]);
   const remote=rt.requiresNetworkForModels?rt.requiresNetworkForModels(u):rt.catalogMode!=="local-manual";
   const {fetchedAt=null,lastError=null}=remote?u.modelsCache:{};
   const modelsCache={fetchedAt,lastError:lastError&&{message:lastError.message,at:lastError.at},modelCount};
   return {value:{...row,modelsCache,...extra}}
  }));
  return packRefs(results)
 },
 encodeRecords:rows=>pack(rows.map(([box,key,fields])=>actions.encodeRecord(box,key,fields))),
 encodeRecord:({value},key,fields)=>{
  if(fields)value={...value,...fields};
  // The holder supplies the property key to toJSON, including array indices.
  const text=stringify({__proto__:null,[key]:value},rawJSONReplacer);
  return text==="{}"?"null":text.slice(stringify(key).length+2,-1)
 },
 sync:(f,t,args)=>pack(Reflect.apply(f,t,args)),
 buildRequest:async(build,input)=>{
  const {url,method,headers,body}=await build(input)??{};
  const out=pack({url,method,headers});
  if(body!=null){
   const {kind}=body;
   if(kind==="json"){
    const d=cloneProxies.has(body)?null:Object.getOwnPropertyDescriptor(body,"value");
    const data=d&&"value" in d?packData(d.value):undefined;
    out.push("body",["o",0,"kind",kind,"value",data===undefined?["ref",hold(body)]:data])
   }else out.push("body",pack(kind==="multipart"?{kind,parts:body.parts}:{kind}))
  }
  return out
 },
 requestJSON:body=>packRequestJSON(body.value,"",new Set()),
 // Box synchronous results so Promise resolution never reads a plugin's then.
 storedHook:(f,t,args)=>({__proto__:null,value:Reflect.apply(f,t,args)}),
 encodeStored:value=>stringify(storedJSON(value),rawJSONReplacer)??"null",
 call:async(f,t,args)=>pack(await Reflect.apply(f,t,args)),
 mutateState:(f,state,version)=>pack(storedJSON(f(state,version))),
 schema:async(s,v)=>pack(await s.run(v)),
 evaluate:s=>{const v=(0,eval)(s);return v==null?pack(v):["ref",hold(v)]},
 inspect:(o,f)=>pack((0,eval)(f)(o)),
` + pluginJobActions + modelsCatalogActions + customMetadataActions + manualModelActions + `
};
return function(id,op,input,dead){
 if(dead)for(const handle of dead)refs.delete(handle);
 if(op==="ticks")return drainTicks();
 if(op==="resolve"){
  const [reject,resolve]=waiting.get(id);waiting.delete(id);
  try{const [ok,value]=unpack(parse(input));(ok?resolve:reject)(value)}catch(e){reject(e)}
  return
 }
 const updates=[],args=unpack(parse(input),updates);
 // Return mutations of plain hook inputs with the result of the same turn.
 const finish=v=>{
  if(!updates.length)return v;
  // Deferred getters can still mutate the hook's inputs during encoding.
  if(op==="storedHook"&&v?.[0]==="live")for(const [h] of updates)v.push(pack(h));
  return ["updated",v,...updates.map(([h,x])=>[pack(h),packStored(x,true)])]
 };
 if(op==="direct"){try{return stringify([true,finish(actions.sync(...args))])}catch(e){return "[false,"+thrownJSON(e)+"]"}}
 // Encoding can throw after the promise settles. Complete the pending Go call in either case.
 const reply=v=>{
  let payload;
  try{payload=stringify(finish(op==="storedHook"?packStored(v.value):v))}
  catch(e){native("throw",id,thrownJSON(e));return}
  native("ok",id,payload)
 };
 const reject=e=>{
  if((op==="serializeRecord"||op==="serializeExports"||op==="encodeExports"||op==="dashboard"||op==="encodeRecord"||op==="encodeRecords")&&!(e instanceof Error)){
   // Normalize non-Error causes before JS identity and JSON semantics are lost.
   let cause;
   try{cause=stringify(e,rawJSONReplacer)}catch{try{cause=stringify(String(e))}catch{}}
   native("throw",id,stringify(["recordError",typeof e==="string"?e:"",cause]));
   return
  }
  native("throw",id,thrownJSON(e))
 };
 try{
  const result=actions[op](...args);
  Promise.resolve(result).then(reply,reject)
 }catch(e){reject(e)}
}
})(__floway)`
