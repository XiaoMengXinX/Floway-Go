package host

const schemaParseSource = `
const config={};
const clone=(schema,def,options)=>{
 const next=Object.create(Object.getPrototypeOf(schema),Object.getOwnPropertyDescriptors(schema));
 if(def)next.def=def;
 if(options?.parent)next.parent=schema;
 return next
};
const withParser=(schema,fn)=>Object.assign(clone(schema),{run:fn});
function codec(input,output,params){
 const forward=value=>chain(input.run(value),r=>r.issues.length?r:chain(params.decode(r.value,r),v=>output.run(v)));
 const reverse=value=>chain(output.run(value),r=>r.issues.length?r:chain(params.encode(r.value,r),v=>input.run(v)));
 const schema=typed(new ZodType(forward),"codec",{in:input,out:output,...params});
 schema.reverse=reverse;return schema
}
schemaClass("Codec","codec",def=>codec(def.in,def.out,def));
function invertCodec(s){
 const d=s.def;return codec(d.out,d.in,{decode:d.encode,encode:d.decode})
}
function check(fn){return {apply:s=>s.after(v=>{const payload={value:v,issues:[]};return chain(fn(payload),()=>payload)})}}
function refine(fn,p={}){return {apply:s=>s.refine(fn,p)}}
function superRefine(fn,p){return {apply:s=>s.superRefine(fn)}}
ZodType.prototype.check=function(...checks){
 return checks.reduce((s,c)=>typeof c==="function"?check(c).apply(s):c.apply(s),this)
};
function overwrite(fn){return {apply:s=>s.transform(fn)}}
function property(key,schema,p){
 return {apply:s=>s.after(v=>chain(schema.run(v[key]),r=>({value:v,issues:r.issues.map(i=>({...i,path:[key,...i.path]}))})))}
}
function properties(shape,p){return {apply:s=>s.check(...Object.entries(shape).map(([k,s])=>property(k,s,p)))}}
const checks={
 gt:(v,n)=>v>n,gte:(v,n)=>v>=n,lt:(v,n)=>v<n,lte:(v,n)=>v<=n,
 multipleOf:(v,n)=>v%n===0,
 maxLength:(v,n)=>v.length<=n,minLength:(v,n)=>v.length>=n,length:(v,n)=>v.length===n,
 maxSize:(v,n)=>v.size<=n,minSize:(v,n)=>v.size>=n,size:(v,n)=>v.size===n,
 mime:(v,k)=>k.includes(v.type),includes:(v,x)=>v.includes(x),startsWith:(v,x)=>v.startsWith(x),endsWith:(v,x)=>v.endsWith(x),
 regex:(v,re)=>{re.lastIndex=0;return re.test(v)}
};
for(const [key,test] of Object.entries(checks)){
 z[key]=(arg,p)=>refine(v=>test(v,arg),p);
 if(!ZodType.prototype[key])ZodType.prototype[key]=function(arg,p){return this.check(z[key](arg,p))}
}
for(const [name,test] of Object.entries({positive:v=>v>0,negative:v=>v<0,nonpositive:v=>v<=0,nonnegative:v=>v>=0,lowercase:v=>v.toLowerCase()===v,uppercase:v=>v.toUpperCase()===v})){
 z[name]=p=>refine(test,p)
}
Object.assign(z,{check,refine,superRefine,overwrite,property,properties,codec,invertCodec,clone,withParser,
 trim:()=>overwrite(v=>v.trim()),normalize:form=>overwrite(v=>v.normalize(form)),toLowerCase:()=>overwrite(v=>v.toLowerCase()),toUpperCase:()=>overwrite(v=>v.toUpperCase()),
 slugify:()=>overwrite(v=>v.toLowerCase().trim().normalize("NFKD").replace(/[\u0300-\u036f]/g,"").replace(/[^a-z0-9\s-]/g,"").replace(/[\s-]+/g,"-").replace(/^-+|-+$/g,"")),
 describe:text=>({apply:s=>s.describe(text)}),meta:data=>({apply:s=>s.meta(data)}),
 config(next){if(next)Object.assign(config,next);return config},
 getErrorMap:()=>config.customError,setErrorMap:fn=>{config.customError=fn},
 input:s=>s.def?.in??s,output:s=>s.def?.out??s,
 toZod(){const s=arguments[0];return s instanceof ZodType?s:fromJSONSchema(s)},
 validate:(s,v,opts)=>s.safeParse(v,opts),validateAsync:async(s,v,opts)=>s.safeParseAsync(v,opts),
 ZodCompileAsyncError:class ZodCompileAsyncError extends Error{constructor(){super("Cannot compile async schema")}},
 ZodCompileUnsupportedError:class ZodCompileUnsupportedError extends Error{constructor(type){super("Unsupported schema type: "+type)}},
 compile(s,opts){return value=>{const r=s.run(value);if(r instanceof Promise)throw new z.ZodCompileAsyncError();return finish(r)}},
 ZodFirstPartyTypeKind:{},ZodIssueCode:Object.fromEntries(["invalid_type","too_big","too_small","invalid_format","not_multiple_of","unrecognized_keys","invalid_union","invalid_key","invalid_element","invalid_value","custom"].map(x=>[x,x])),
 util:{isObject:v=>v!==null&&typeof v==="object"&&!Array.isArray(v),isPlainObject:v=>v!==null&&typeof v==="object"&&Object.getPrototypeOf(v)===Object.prototype,clone,escapeRegex:RegExp.escape}
});
function parseAs(s,v,backward){
 return backward&&s.reverse?s.reverse(v):s.run(v)
}
for(const name of ["parse","encode","decode"]){
 const back=name==="encode",safe="safe"+name[0].toUpperCase()+name.slice(1);
 z[name]=function fn(s,v,params,caller){
  const result=parseAs(s,v,back);
  if(result instanceof Promise)throw new Error("Encountered Promise during synchronous parse. Use .parseAsync() instead.");
  return unbox(finish(result))
 };
 z[name+"Async"]=async function fn(s,v,params,caller){return unbox(finish(await parseAs(s,v,back)))};
 z[safe]=function(s,v,params){
  const result=parseAs(s,v,back);
  if(result instanceof Promise)throw new Error("Encountered Promise during synchronous parse. Use .parseAsync() instead.");
  return finish(result)
 };
 z[safe+"Async"]=async function(s,v,params){return finish(await parseAs(s,v,back))};
 for(const key of [name,safe,name+"Async",safe+"Async"])ZodType.prototype[key]=function(value,params){return z[key](this,value,params)}
}
for(const [name,fn] of Object.entries(z))if(typeof fn==="function"&&!name.startsWith("Zod")&&!name.startsWith("_Zod")){
 let key=name;
 if(name==="function"||name==="_function")key="_function";
 else if(["catch","enum","instanceof","null","undefined","void","overwrite","lowercase","uppercase","negative","nonnegative","positive","nonpositive","normalize","slugify","toLowerCase","toUpperCase","trim","property","properties",...Object.keys(checks)].includes(name))key="_"+name;
 else if(/^safe(Parse|Decode|Encode)/.test(name))key="";
 else if(/^(parse|decode|encode)(Async)?$/.test(name))key="fn";
 Object.defineProperty(fn,"name",{value:key,configurable:true})
}
z.core={...z,$ZodType:z.ZodType,$ZodError:z.ZodError};
`
