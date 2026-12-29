package host

const schemaCollectionSource = `
function derived(s,constructor,kind,def,optional=false){
 return Object.assign(typed(new ZodType(constructor,optional),kind,{innerType:s,...def}),{inner:s})
}
function branchUnion(options,exact=false){
 const type=exact?"xor":"union";
 return typed(new ZodType(value=>{
  const attempts=[];
  function finishUnion(results){
   const valid=results.filter(r=>!r.issues.length);
   if(valid.length===1||!exact&&valid.length)return valid[0];
   if(valid.length>1)return invalid(value,{code:"invalid_union",errors:[],inclusive:false},"Invalid input");
   return invalid(value,{code:"invalid_union",errors:results.map(r=>r.issues)},"Invalid input")
  }
  for(const member of options){
   const r=member.run(value);
   if(!exact&&!(r instanceof Promise)&&!r.issues.length)return r;
   attempts.push(r)
  }
  return attempts.some(r=>r instanceof Promise)?Promise.all(attempts).then(finishUnion):finishUnion(attempts)
 }),type,{options},{[exact?"oneOf":"anyOf"]:options.map(documentSchema)})
}
function enumSchema(values,p){
 const items=Array.isArray(values)?values:Object.values(values).filter(v=>typeof values[v]!=="number");
 const out=typed(new ZodType(v=>items.includes(v)?valid(v):invalid(v,{code:"invalid_value",values:items},message(p,"Invalid option: expected one of "+items.map(x=>JSON.stringify(x)).join("|")))),"enum",{entries:values},{enum:items});
 out.enum=Array.isArray(values)?Object.fromEntries(items.map(v=>[v,v])):values;out.options=items;
 out.extract=keys=>enumSchema(items.filter(k=>keys.includes(k)));
 out.exclude=keys=>enumSchema(items.filter(k=>!keys.includes(k)));
 return out
}
function resultList(list,combine){return list.some(x=>x instanceof Promise)?Promise.all(list).then(combine):combine(list)}
function recordSchema(key,s,p,mode){
 return typed(new ZodType(v=>{
  if(v===null||typeof v!=="object"||Array.isArray(v))return typeInvalid(v,"record");
  const pairs=[],problems=[];
  const keys=mode==="complete"&&key.options?key.options:Object.keys(v);
  for(const name of keys){
   if(name==="__proto__")continue;
   const result=key.safeParse(name);
   if(result.success)pairs.push([result.data,s.run(v[name]),Object.hasOwn(v,name)]);
   else if(mode==="loose")pairs.push([name,valid(v[name]),true]);
   else problems.push({code:"invalid_key",origin:"record",issues:result.error.issues,path:[name],message:"Invalid key in record"})
  }
  return chain(container({},pairs),r=>({value:r.value,issues:[...problems,...r.issues]}))
 }),"record",{keyType:key,valueType:s,mode},{type:"object",additionalProperties:documentSchema(s)})
}
function intersectionValue(a,b){
 if(Object.is(a,b))return a;
 if(Array.isArray(a)&&Array.isArray(b)&&a.length===b.length)return a.map((x,i)=>intersectionValue(x,b[i]));
 if(a&&b&&typeof a==="object"&&typeof b==="object"){
  const out={...a,...b};for(const k of Object.keys(a))if(Object.hasOwn(b,k))out[k]=intersectionValue(a[k],b[k]);return out
 }
 throw new Error("Unmergable intersection. Error path: []")
}
function instantiateFunction(def){
 const shape=def?.input,output=def?.output;
 const input=Array.isArray(shape)?z.tuple(shape):shape;
 const s=typed(new ZodType(v=>typeof v==="function"?valid(s.implement(v)):typeInvalid(v,"function")),"function",{input,output});
 s.implement=f=>function(...args){
  const value=f.apply(this,input?input.parse(args):args);return output?output.parse(value):value
 };
 s.implementAsync=f=>async function(...args){
  const value=await f.apply(this,input?await input.parseAsync(args):args);return output?output.parseAsync(value):value
 };
 s.input=items=>instantiateFunction({input:items,output});s.output=type=>instantiateFunction({input,output:type});
 return s
}
Object.assign(z,{
 array(s,p){return Object.assign(typed(base.array(s),"array",{element:s},{type:"array",items:documentSchema(s)}),{element:s})},
 literal(value,p){
  const values=Array.isArray(value)?value:[value];
  const schema=values.length===1?base.literal(values[0]):new ZodType(v=>values.includes(v)?valid(v):invalid(v,{code:"invalid_value",values},message(p,"Invalid input")));
  return Object.assign(typed(schema,"literal",{values},values.length===1?{const:values[0]}:{enum:values}),{values:new Set(values),value:values[0]})
 },
 object:(shape,p)=>typed(base.object(shape??{}),"object",{shape}),
 looseObject:(shape,p)=>typed(base.looseObject(shape??{}),"object",{shape}),
 strictObject:(shape,p)=>typed(base.strictObject(shape??{}),"object",{shape}),
 record:(k,s,p)=>recordSchema(k,s,p,"complete"),looseRecord:(k,s,p)=>recordSchema(k,s,p,"loose"),partialRecord:(k,s,p)=>recordSchema(k,s,p,"partial"),
 enum:enumSchema,nativeEnum:(v,p)=>enumSchema(v,p),keyof:s=>enumSchema(Object.keys(s.shape)),
 union:(options,p)=>branchUnion(options),xor:(options,p)=>branchUnion(options,true),
 discriminatedUnion(k,options,p){
  const index=new Map();
  for(const s of options){
   const field=s.shape[k];
   for(const v of field?.values??field?.options??[]){
    if(index.has(v))throw new Error('Duplicate discriminator value "'+v+'"');
    index.set(v,s)
   }
  }
  return typed(new ZodType(v=>{
   if(!v||typeof v!=="object"||Array.isArray(v))return typeInvalid(v,"object");
   const schema=index.get(v[k]);
   return schema?schema.run(v):{value:v,issues:[{code:"invalid_union",errors:[],note:"No matching discriminator",discriminator:k,path:[k],message:"Invalid input"}]}
  }),"discriminatedUnion",{discriminator:k,options,index})
 },
 getDiscriminatedOption:(s,value)=>s.def.index.get(value[s.def.discriminator]),
 intersection:(left,right)=>typed(new ZodType(v=>resultList([left.run(v),right.run(v)],([a,b])=>{
  const issues=a.issues.concat(b.issues);
  return {issues,value:issues.length?v:intersectionValue(a.value,b.value)}
 })),"intersection",{left,right}),
 tuple(items,rest,p){
  if(!(rest instanceof ZodType))rest=undefined;
  return typed(new ZodType(v=>{
   if(!Array.isArray(v))return typeInvalid(v,"tuple");
   const required=items.findLastIndex(s=>!s.optionalInput)+1;
   if(v.length<required||!rest&&v.length>items.length){
    const short=v.length<required,n=short?required:items.length;
    return invalid(v,{code:short?"too_small":"too_big",[short?"minimum":"maximum"]:n,inclusive:true,origin:"array"},"Too "+(short?"small":"big")+": expected array to have "+(short?">=":"<=")+n+" items")
   }
   return container([],v.map((x,i)=>[i,(items[i]??rest).run(x),true]))
  }),"tuple",{items,rest})
 },
 set:(s,p)=>typed(new ZodType(v=>v instanceof Set?chain(z.array(s).run([...v]),r=>({...r,value:new Set(r.value)})):typeInvalid(v,"set")),"set",{valueType:s}),
 map:(k,s,p)=>typed(new ZodType(v=>v instanceof Map?chain(z.array(z.tuple([k,s])).run([...v]),r=>({...r,value:new Map(r.value)})):typeInvalid(v,"map")),"map",{keyType:k,valueType:s}),
 lazy:getter=>typed(new ZodType(v=>getter().run(v)),"lazy",{getter}),
 promise:s=>derived(s,async v=>s.run(await v),"promise"),
 optional:s=>derived(s,v=>v===undefined?valid(v):s.run(v),"optional",{},true),
 exactOptional:s=>derived(s,v=>s.run(v),"exactOptional",{},true),
 nullable:s=>derived(s,v=>v===null?valid(v):s.run(v),"nullable",{},s.optionalInput),
 nullish:s=>z.optional(z.nullable(s)),
 nonoptional:(s,p)=>derived(s,v=>chain(s.run(v),r=>!r.issues.length&&r.value===undefined?typeInvalid(v,"nonoptional"):r),"nonoptional"),
 readonly:s=>derived(s,v=>chain(s.run(v),r=>r.issues.length?r:valid(Object.freeze(r.value))),"readonly"),
 success:s=>derived(s,v=>chain(s.run(v),r=>valid(!r.issues.length)),"success"),
 _default:(s,d)=>derived(s,v=>v===undefined?valid(typeof d==="function"?d():d):s.run(v),"default",{defaultValue:d},true),
 prefault:(s,d)=>derived(s,v=>s.run(v===undefined?typeof d==="function"?d():d:v),"prefault",{defaultValue:d},true),
 catch:(s,f)=>derived(s,v=>chain(s.run(v),r=>r.issues.length?valid(typeof f==="function"?f({value:v,error:new ZodError(r.issues)}):f):r),"catch",{catchValue:f}),
 custom:(f,p)=>typed(checked(z.unknown(),f??(()=>true),p),"custom",{fn:f}),
 instanceof:(cls,p={})=>typed(checked(z.unknown(),v=>v instanceof cls,p),"instanceof",{cls}),
 _function:instantiateFunction,function:instantiateFunction,
 transform:fn=>typed(new ZodType(v=>{
  const issues=[];return chain(fn(v,{issues,addIssue:i=>issues.push({code:"custom",path:[],...i})}),value=>({value,issues}))
 }),"transform",{transform:fn}),
 pipe:(input,output)=>typed(input.after(v=>output.run(v)),"pipe",{in:input,out:output}),
 preprocess:(f,s)=>typed(z.transform(f).after(v=>s.run(v)),"preprocess",{transform:f,out:s}),
 json:p=>z.lazy(()=>z.union([z.string(),z.number(),z.boolean(),z.null(),z.array(z.json(p)),z.record(z.string(),z.json(p))])),
 deepPartial(s){
  if(s instanceof ZodObject)return z.object(Object.fromEntries(Object.entries(s.shape).map(([k,v])=>[k,z.optional(z.deepPartial(v))])));
  if(s.element)return z.array(z.deepPartial(s.element));
  return s
 },
 templateLiteral(parts,p){
  const pattern=parts.map(x=>{
   if(!(x instanceof ZodType))return RegExp.escape(String(x));
   if(x.values||x.options)return "(?:"+[...x.values??x.options].map(v=>RegExp.escape(String(v))).join("|")+")";
   return x.type==="number"?"-?\\d+(?:\\.\\d+)?":x.type==="boolean"?"(?:true|false)":".*"
  }).join("");
  return typed(z.string().regex(new RegExp("^"+pattern+"$"),p),"templateLiteral",{parts})
 }
});
for(const [name,key,fields] of [
 ["Array","array",["element"]],["Record","record",["keyType","valueType"]],["Literal","literal",["values"]],
 ["Enum","enum",["entries"]],["Union","union",["options"]],["Xor","xor",["options"]],
 ["DiscriminatedUnion","discriminatedUnion",["discriminator","options"]],["Intersection","intersection",["left","right"]],
 ["Tuple","tuple",["items","rest"]],["Set","set",["valueType"]],["Map","map",["keyType","valueType"]],["Lazy","lazy",["getter"]],
 ["Promise","promise",["innerType"]],["Optional","optional",["innerType"]],["ExactOptional","exactOptional",["innerType"]],
 ["Nullable","nullable",["innerType"]],["NonOptional","nonoptional",["innerType"]],["Readonly","readonly",["innerType"]],
 ["Success","success",["innerType"]],["Default","default",["innerType","defaultValue"]],["Prefault","prefault",["innerType","defaultValue"]],
 ["Catch","catch",["innerType","catchValue"]],["Custom","custom",["fn"]],["InstanceOf","instanceof",["cls"]],
 ["Transform","transform",["transform"]],["Pipe","pipe",["in","out"]],["Preprocess","preprocess",["transform","out"]],
 ["TemplateLiteral","templateLiteral",["parts"]],["Function","function",null]
])schemaClass(name,key,d=>fields?z[key==="default"?"_default":key](...fields.map(k=>d[k])):z[key](d));
for(const key of ["optional","exactOptional","nullable","nullish","nonoptional","readonly","prefault","catch","pipe","transform","default"]){
 ZodType.prototype[key]=function(...args){
  if(key==="transform")return z.pipe(this,z.transform(args[0]));
  return z[key==="default"?"_default":key](this,...args)
 }
}
`
