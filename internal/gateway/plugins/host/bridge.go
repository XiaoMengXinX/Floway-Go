package host

const bridgeSource = `(native=>{
"use strict";
delete globalThis.__floway;
const parse=JSON.parse,stringify=JSON.stringify;
const values=new WeakMap(),streams=new WeakSet(), refs=new Map(), ids=new WeakMap(), waiting=new Map();
let serial=0;
function hold(v){
 let id=ids.get(v);
 if(!id){id=++serial;ids.set(v,id)}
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
 if(isLazyText(v))return ["lazy",pack(v.chunks,seen)];
 if(secrets.has(v))return ["secret",secrets.get(v)];
 if(JSON.isRawJSON(v))return ["raw",v.rawJSON];
 if(v instanceof Uint8Array)return ["bytes",v.toHex()];
 if(seen.has(v))return ["ref",hold(v)];
 seen.add(v);
 if(v instanceof Error){
  const e=["err",hold(v),v.name,v.message,v.stack,errorStreams(v)];
  if("cause" in v)e.push(pack(v.cause,seen));
  return e
 }
 if(v instanceof SidecarTaggedValue)return ["tagged",v.tag,pack(v.value,seen)];
 if(v instanceof ZodType)return ["schema",hold(v),v.optionalInput];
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
function packRefs(args){
 return ["a",...args.map(v=>v!==null&&(typeof v==="object"||typeof v==="function")?["ref",hold(v)]:pack(v))]
}
const finalizers=new FinalizationRegistry(id=>native("release",id));
function unpack(a){
 if(!Array.isArray(a))return a;
 switch(a[0]){
 case "u":return undefined;
 case "n":return Number(a[1].replace("Inf","Infinity"));
 case "lazy":return createLazyText(unpack(a[1]));
 case "raw":return JSON.rawJSON(a[1]);
 case "bytes":return Uint8Array.fromHex(a[1]);
 case "a":return a.slice(1).map(unpack);
 case "o":{
  const o={};for(let i=1;i<a.length;i+=2)Object.defineProperty(o,a[i],{value:unpack(a[i+1]),writable:true,enumerable:true,configurable:true});
  return o
 }
 case "tagged":return new SidecarTaggedValue(a[1],unpack(a[2]));
 case "ref":return refs.get(a[1]);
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
    native("async",id,stringify(pack(args)),token)
   })
  }:function(...args){
   const [ok,v]=parse(native("call",id,stringify(ref?packRefs(args):pack(args,new Set(),fn.retain))));
   if(!ok)throw unpack(v);
   return unpack(v)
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
const actions={
 modelsError:e=>pack(e instanceof UpstreamModelsUnavailableError?{httpResponse:e.httpResponse,displayResponse:e.displayResponse}:null),
 get:(o,key)=>pack(o[key],new Set(),true),
 snapshot:o=>pack(o,new Set(),true,true),
 validateRoutes:(fn,deps)=>typeof fn(deps)?.fetch==="function",
 hasFetch:v=>typeof v?.fetch==="function",
 route:(app,method,path)=>{
  const r=app.matching(method,path).find(r=>r.method!=="ALL"||!["*","/*"].includes(r.path));
  return r?r.method+" "+r.path:null
 },
 matches:(app,method,path)=>app.matching(method,path).some(r=>r.method!=="ALL"||!["*","/*"].includes(r.path)),
 request:async(app,url,init,env,prefix,variables)=>{
  const res=await app.fetch(new Request(url,init),env,undefined,prefix,variables);
  const reader=res.body?.getReader();
  return ["o",0,"status",res.status,"headers",pack([...res.headers]),"reader",reader?["ref",hold(reader)]:null]
 },
 read:async reader=>{const item=await reader.read();return item.done?null:pack(item.value)},
 cancel:async(reader,reason)=>pack(await reader.cancel(reason)),
 import:async name=>["ref",hold(await import(name))],
 instantiate:(...a)=>["ref",hold(instantiate(...a))],
 setup:async(m,c)=>{if(c.registerUpstream)c.registerUpstream.retain=true;await m.setup(c);return ["u"]},
 keys:m=>pack(Object.keys(m)),
 blueprint:(f,t,base,kind)=>{
  const r=Reflect.apply(f,t,[base]);
  if(typeof r!=="object"||r===null||r.kind!==kind)throw new Error('serializeBlueprint() must return an object with kind="'+kind+'"');
  return ["u"]
 },
 sync:(f,t,args)=>pack(Reflect.apply(f,t,args)),
 call:async(f,t,args)=>pack(await Reflect.apply(f,t,args)),
 schema:async(s,v)=>pack(await s.run(v)),
 evaluate:s=>{const v=(0,eval)(s);return v==null?pack(v):["ref",hold(v)]},
 inspect:(o,f)=>pack((0,eval)(f)(o)),
};
return function(id,op,input,dead){
 if(dead)for(const handle of dead)refs.delete(handle);
 if(op==="ticks")return drainTicks();
 const args=unpack(parse(input));
 if(op==="direct"){try{return stringify([true,actions.sync(...args)])}catch(e){return stringify([false,pack(e)])}}
 if(op==="resolve"){const pair=waiting.get(id);waiting.delete(id);pair[+args[0]](args[1]);return}
 // Encoding can throw after the promise settles. Complete the pending Go call in either case.
 const reply=(kind,v)=>{
  let payload;
  try{payload=stringify(kind==="ok"?v:pack(v))}
  catch(e){kind="throw";payload=stringify(pack(e))}
  native(kind,id,payload)
 };
 const reject=e=>reply("throw",e);
 try{
  const result=actions[op](...args);
  Promise.resolve(result).then(v=>reply("ok",v),reject)
 }catch(e){reject(e)}
}
})(__floway)`
